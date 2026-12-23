// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	kitspec "github.com/docker/sandbox-kit-spec/v3/spec"
	yamlv3 "gopkg.in/yaml.v3"
)

// decodeV3Spec reads a sandbox kit spec v3 descriptor into the same
// specDocument a v1 document decodes to. The reference parser judges the
// descriptor; the Enclave fields come from the config of the one
// EnclaveRuntimeCapability entry.
func decodeV3Spec(data []byte, specPath string) (specDocument, error) {
	// The build scripts read the spec with yq, which evaluates every YAML
	// document in the file, while the parser below reads only the first. A
	// second document would reach the image without being validated here.
	decoder := yamlv3.NewDecoder(bytes.NewReader(data))
	var node yamlv3.Node
	if err := decoder.Decode(&node); err != nil {
		return specDocument{}, fmt.Errorf("parse %s: %w", specPath, err)
	}
	if err := decoder.Decode(&node); !errors.Is(err, io.EOF) {
		return specDocument{}, fmt.Errorf("%s: expected a single YAML document", specPath)
	}

	descriptor, err := kitspec.Decode(data)
	if err != nil {
		return specDocument{}, fmt.Errorf("parse %s: %w", specPath, err)
	}
	warnings, err := kitspec.ValidateRaw(data, descriptor)
	if err != nil {
		return specDocument{}, fmt.Errorf("invalid %s: %w", specPath, err)
	}
	for _, warning := range warnings {
		specWarn(fmt.Sprintf("%s: %s", specPath, warning))
	}

	// Enclave builds the image itself and takes the session's features from
	// the user's selection. A declaration it cannot honor is refused, so that
	// its meaning is not lost without notice.
	if descriptor.Kind == kitspec.KindSet || len(descriptor.Kits) != 0 {
		return specDocument{}, fmt.Errorf("%s: kit sets are not supported", specPath)
	}
	if descriptor.Build != "" || descriptor.Dockerfile != "" || len(descriptor.Args) != 0 {
		return specDocument{}, fmt.Errorf("%s: build, dockerfile and args are not supported; "+
			"Enclave builds from the extension's install.sh and sibling files", specPath)
	}
	if len(descriptor.ProvidesFrom) != 0 || len(descriptor.Integrates) != 0 || len(descriptor.Conflicts) != 0 {
		return specDocument{}, fmt.Errorf("%s: providesFrom, integrates and conflicts are not supported yet", specPath)
	}
	// Only one direction is resolved so far: a workload requires, a mixin
	// provides.
	if descriptor.Kind != kitspec.KindMixin && len(descriptor.Provides) != 0 {
		return specDocument{}, fmt.Errorf("%s: provides is only supported on a mixin yet", specPath)
	}
	if descriptor.Kind != kitspec.KindWorkload && len(descriptor.Requires) != 0 {
		return specDocument{}, fmt.Errorf("%s: requires is only supported on a workload yet", specPath)
	}

	var doc specDocument
	found := false
	var credential *kitspec.Credential
	var policy *kitspec.PhasedNetwork
	for _, capability := range descriptor.Capabilities {
		if capability.Group != nil {
			return specDocument{}, fmt.Errorf("%s: capability groups are not supported", specPath)
		}
		switch capability.Type {
		case kitspec.CapabilityCredential:
			if descriptor.Kind != kitspec.KindMixin || credential != nil {
				return specDocument{}, fmt.Errorf("%s: only one credential@1 on a mixin is supported", specPath)
			}
			if !capability.Optional {
				return specDocument{}, fmt.Errorf("%s: credential@1 requires optional: true", specPath)
			}
			credential = new(kitspec.Credential)
			if err := kitspec.DecodeCapabilityConfig(capability, credential); err != nil {
				return specDocument{}, fmt.Errorf("parse %s: %w", specPath, err)
			}
			continue
		case kitspec.CapabilityNetworkPolicy:
			if capability.Optional || policy != nil {
				return specDocument{}, fmt.Errorf("%s: expected one network-policy@1 with optional: false", specPath)
			}
			policy = new(kitspec.PhasedNetwork)
			if err := kitspec.DecodeCapabilityConfig(capability, policy); err != nil {
				return specDocument{}, fmt.Errorf("parse %s: %w", specPath, err)
			}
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
		if err := kitspec.DecodeCapabilityConfig(capability, &doc); err != nil {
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

	if credential != nil || policy != nil {
		if err := bindAPIKeyCredential(&doc, credential, policy); err != nil {
			return specDocument{}, fmt.Errorf("%s: %w", specPath, err)
		}
	}

	doc.SchemaVersion = SpecSchemaVersionV3
	doc.DisplayName = descriptor.DisplayName
	doc.Description = descriptor.Description
	doc.Provides = descriptor.Provides
	doc.Requires = descriptor.Requires
	switch descriptor.Kind {
	case kitspec.KindWorkload:
		doc.Kind = KindSandbox
	case kitspec.KindMixin:
		doc.Kind = KindMixin
	default:
		return specDocument{}, fmt.Errorf("%s: unsupported kind %q", specPath, descriptor.Kind)
	}
	return doc, nil
}

// authoredKind is how a spec of the given schema version spells kind: v3
// calls a tool a workload.
func authoredKind(schemaVersion string, kind string) string {
	if schemaVersion == SpecSchemaVersionV3 && kind == KindSandbox {
		return kitspec.KindWorkload
	}
	return kind
}

// bindAPIKeyCredential uses the container variable as the host lookup name.
func bindAPIKeyCredential(doc *specDocument, c *kitspec.Credential, policy *kitspec.PhasedNetwork) error {
	if c == nil || policy == nil {
		return errors.New("credential@1 and network-policy@1 must be declared together")
	}
	if doc.Credentials != nil || doc.Network != nil {
		return errors.New("credential@1 cannot be combined with runtime credentials or network")
	}
	if len(c.Phase) != 1 || c.Phase[0] != "runtime" {
		return errors.New("credential@1 only supports phase runtime")
	}
	if c.OAuth != nil {
		return errors.New("credential@1 oauth is not supported")
	}
	key := c.APIKey
	if key == nil || key.Name == "" {
		return errors.New("credential@1 requires apiKey.name")
	}
	if !key.ProxyManaged {
		return errors.New("credential@1 requires apiKey.proxyManaged true")
	}
	if len(key.Inject) == 0 {
		return errors.New("credential@1 requires at least one apiKey.inject rule")
	}
	first := key.Inject[0]
	domains := make(map[string]string, len(key.Inject))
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
		if strings.Contains(rule.Domain, "*") {
			return errors.New("apiKey.inject domain wildcard would match more than one label in Enclave")
		}
		domains[rule.Domain] = c.Service
	}
	if policy.Install != nil || policy.Runtime == nil || policy.Runtime.Deny != nil {
		return errors.New("network-policy@1 supports only runtime.allow, no install or runtime.deny")
	}
	if !slices.Equal(slices.Sorted(maps.Keys(domains)), slices.Sorted(slices.Values(policy.Runtime.Allow))) {
		return errors.New("network-policy@1 runtime.allow must match the apiKey.inject domains exactly")
	}

	// Release hosts already join the session allow list.
	doc.Credentials = &specCredentials{Sources: map[string]specCredentialSource{
		c.Service: {Env: []string{key.Name}},
	}}
	doc.Network = &specNetwork{
		ServiceDomains: domains,
		ServiceAuth:    map[string]specServiceAuth{c.Service: {HeaderName: first.Header, ValueFormat: first.Format}},
	}
	return nil
}
