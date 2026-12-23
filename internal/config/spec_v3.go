// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"errors"
	"fmt"
	"slices"

	"enclave/internal/domainpattern"
	"enclave/internal/kitspec"
)

// decodeV3Spec reads a sandbox kit spec v3 descriptor into the same
// specDocument a v1 document decodes to. The Enclave fields come from the
// config of the one EnclaveRuntimeCapability entry.
func decodeV3Spec(data []byte, specPath string) (specDocument, error) {
	descriptor, err := kitspec.Parse(data)
	if err != nil {
		return specDocument{}, fmt.Errorf("invalid %s: %w", specPath, err)
	}

	var doc specDocument
	found := false
	var credentials []*kitspec.Credential
	var policy *kitspec.NetworkPolicy
	var bindings v3Bindings
	for _, capability := range descriptor.Capabilities {
		switch capability.Type {
		case kitspec.CapabilityCredential:
			if !capability.Optional {
				return specDocument{}, fmt.Errorf("%s: credential@1 %q requires optional: true", specPath, capability.Credential.Service)
			}
			credentials = append(credentials, capability.Credential)
			continue
		case kitspec.CapabilityNetworkPolicy:
			if capability.Optional {
				return specDocument{}, fmt.Errorf("%s: network-policy@1 requires optional: false", specPath)
			}
			policy = capability.NetworkPolicy
			continue
		}
		if known, err := bindings.add(capability); err != nil {
			return specDocument{}, fmt.Errorf("%s: %w", specPath, err)
		} else if known {
			continue
		}
		if capability.Type != EnclaveRuntimeCapability {
			if !capability.Optional {
				return specDocument{}, fmt.Errorf("%s: unsupported required capability %q", specPath, capability.Type)
			}
			specWarn(fmt.Sprintf("%s: skipping unsupported optional capability %q", specPath, capability.Type))
			continue
		}
		if found || capability.Optional {
			return specDocument{}, fmt.Errorf("%s: exactly one required %s capability is needed", specPath, EnclaveRuntimeCapability)
		}
		if err := refuseMovedFields(capability.Config); err != nil {
			return specDocument{}, fmt.Errorf("%s: %w", specPath, err)
		}
		if err := capability.DecodeConfig(&doc); err != nil {
			return specDocument{}, fmt.Errorf("parse %s: %w", specPath, err)
		}
		found = true
	}
	if !found {
		return specDocument{}, fmt.Errorf("%s: a required %s capability is needed", specPath, EnclaveRuntimeCapability)
	}
	// The capability config decodes into the whole specDocument, which also
	// has the fields that a v3 descriptor states at its root.
	if doc.SchemaVersion != "" || doc.Kind != "" || doc.DisplayName != "" || doc.Description != "" {
		return specDocument{}, fmt.Errorf("%s: schemaVersion, kind, displayName and description belong at the "+
			"descriptor root, not in the %s config", specPath, EnclaveRuntimeCapability)
	}
	if doc.Name == "" {
		return specDocument{}, fmt.Errorf("%s: the %s config needs a name", specPath, EnclaveRuntimeCapability)
	}

	for _, credential := range credentials {
		if err := bindAPIKeyCredential(&doc, credential); err != nil {
			return specDocument{}, fmt.Errorf("%s: credential@1 %q: %w", specPath, credential.Service, err)
		}
	}
	if err := bindings.apply(&doc); err != nil {
		return specDocument{}, fmt.Errorf("%s: %w", specPath, err)
	}
	if policy != nil {
		if err := bindNetworkPolicy(&doc, policy, credentials); err != nil {
			return specDocument{}, fmt.Errorf("%s: network-policy@1: %w", specPath, err)
		}
	}

	doc.SchemaVersion = SpecSchemaVersionV3
	doc.DisplayName = descriptor.DisplayName
	doc.Description = descriptor.Description
	doc.Provides = descriptor.VersionedProvides()
	doc.Requires = descriptor.Requires
	doc.Integrates = descriptor.Integrates
	doc.Conflicts = descriptor.Conflicts
	doc.Kind = KindMixin
	if descriptor.Kind == kitspec.KindWorkload {
		doc.Kind = KindSandbox
	}
	return doc, nil
}

// refuseMovedFields reports the fields of the v1 body that a v3 descriptor
// states in capabilities of their own, even when they are empty.
func refuseMovedFields(config map[string]any) error {
	if _, ok := config["credentials"]; ok {
		return fmt.Errorf("credentials does not belong in the %s config: declare each credential with %s, "+
			"and what that cannot say with %s", EnclaveRuntimeCapability, kitspec.CapabilityCredential, credentialBindingCapability)
	}
	if _, ok := config["network"]; ok {
		return fmt.Errorf("network does not belong in the %s config: allowed and denied hosts go into %s, "+
			"the hosts and headers of a credential into apiKey.inject of its %s",
			EnclaveRuntimeCapability, kitspec.CapabilityNetworkPolicy, kitspec.CapabilityCredential)
	}
	return nil
}

// authoredKind is how a spec of the given schema version spells kind: v3
// calls a tool a workload.
func authoredKind(schemaVersion string, kind string) string {
	if schemaVersion == SpecSchemaVersionV3 && kind == KindSandbox {
		return kitspec.KindWorkload
	}
	return kind
}

// bindAPIKeyCredential adds c to the credentials of doc. The container variable
// is also the name of the host variable that holds the key, unless a
// credential-binding@1 names more.
func bindAPIKeyCredential(doc *specDocument, c *kitspec.Credential) error {
	if len(c.Phase) != 1 || c.Phase[0] != kitspec.PhaseRuntime {
		return errors.New("only phase runtime is supported")
	}
	if c.OAuth != nil {
		return fmt.Errorf("oauth is not supported; declare a login token with apiKey, "+
			"and set apiKey: false in its %s", credentialBindingCapability)
	}
	key := c.APIKey
	if key == nil || key.Name == "" {
		return errors.New("apiKey.name is required")
	}
	if !key.ProxyManaged {
		return errors.New("apiKey.proxyManaged must be true")
	}
	if len(key.Inject) == 0 {
		return errors.New("at least one apiKey.inject rule is required")
	}
	first := key.Inject[0]
	hosts := make([]string, 0, len(key.Inject))
	for _, rule := range key.Inject {
		if rule.Scheme != "" || rule.Username != "" {
			return errors.New("apiKey.inject scheme and username are not supported")
		}
		if rule.Header == "" || rule.Header != first.Header {
			return errors.New("apiKey.inject rules require the same non-empty header")
		}
		if rule.Format != first.Format {
			return errors.New("apiKey.inject rules require the same format")
		}
		host, err := policyHost(rule.Domain)
		if err != nil {
			return fmt.Errorf("apiKey.inject domain %w", err)
		}
		hosts = append(hosts, host)
	}

	if doc.Credentials == nil {
		doc.Credentials = &specCredentials{Sources: map[string]specCredentialSource{}}
		doc.Network = &specNetwork{ServiceAuth: map[string]specServiceAuth{}}
	}
	doc.Credentials.Sources[c.Service] = specCredentialSource{Env: []string{key.Name}}
	// serviceDomains has room for one service per host only.
	doc.Network.ServiceAuth[c.Service] = specServiceAuth{HeaderName: first.Header, ValueFormat: first.Format, Hosts: hosts}
	return nil
}

// bindNetworkPolicy turns the runtime rules into the allowed and denied domains
// of doc. The inject domains of credentials are left out, because a session
// always allows the hosts it releases a credential to.
func bindNetworkPolicy(doc *specDocument, policy *kitspec.NetworkPolicy, credentials []*kitspec.Credential) error {
	if policy.Install != nil {
		return errors.New("install is not supported, the image build has unrestricted network access")
	}
	if policy.Runtime == nil {
		return nil
	}
	var released []string
	for _, credential := range credentials {
		released = append(released, doc.Network.ServiceAuth[credential.Service].Hosts...)
	}
	var allowed, denied []string
	for _, entry := range policy.Runtime.Allow {
		host, err := policyHost(entry)
		if err != nil {
			return fmt.Errorf("runtime.allow entry %w", err)
		}
		if !slices.Contains(released, host) {
			allowed = append(allowed, host)
		}
	}
	for _, entry := range policy.Runtime.Deny {
		host, err := policyHost(entry)
		if err != nil {
			return fmt.Errorf("runtime.deny entry %w", err)
		}
		denied = append(denied, host)
	}
	if len(allowed) == 0 && len(denied) == 0 {
		return nil
	}
	if doc.Network == nil {
		doc.Network = &specNetwork{}
	}
	doc.Network.AllowedDomains = allowed
	doc.Network.DeniedDomains = denied
	return nil
}

// policyHost normalizes a host of a v3 capability. The gateway filters by host
// name, so it has no way to honor a port, and dropping one would grant more
// than the author wrote.
func policyHost(entry string) (string, error) {
	host, err := domainpattern.Normalize(entry)
	if err != nil {
		return "", fmt.Errorf("%q is not supported: %w", entry, err)
	}
	if host == "" {
		return "", errors.New(`"" is empty`)
	}
	return host, nil
}
