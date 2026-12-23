// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package kitspec

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// The capability types whose config this package decodes.
const (
	// #nosec G101 -- a capability type name, not a credential.
	CapabilityCredential    = "com.docker.sandbox/credential@1"
	CapabilityNetworkPolicy = "com.docker.sandbox/network-policy@1"

	// capabilityNetworkPolicyV2 is known only because a descriptor may not
	// declare it next to version 1.
	capabilityNetworkPolicyV2 = "com.docker.sandbox/network-policy@2"
)

// The phases of a credential or a network policy.
const (
	PhaseInstall = "install"
	PhaseRuntime = "runtime"
)

// Credential is the config of CapabilityCredential.
type Credential struct {
	Service string  `json:"service"`
	Phase   Phases  `json:"phase"`
	APIKey  *APIKey `json:"apiKey"`
	// OAuth is kept as it was written; nil means it was not declared.
	OAuth json.RawMessage `json:"oauth"`
}

// APIKey is how a credential presents an API key.
type APIKey struct {
	Name         string       `json:"name"`
	ProxyManaged bool         `json:"proxyManaged"`
	Inject       []InjectRule `json:"inject"`
}

// InjectRule sets the credential on requests to a domain.
type InjectRule struct {
	Domain   string `json:"domain"`
	Header   string `json:"header"`
	Format   string `json:"format"`
	Scheme   string `json:"scheme"`
	Username string `json:"username"`
}

// Phases is written as one phase or as a list of them.
type Phases []string

// UnmarshalJSON accepts both spellings.
func (p *Phases) UnmarshalJSON(data []byte) error {
	var phase string
	if json.Unmarshal(data, &phase) == nil && phase != "" {
		*p = Phases{phase}
		return nil
	}
	var phases []string
	if err := json.Unmarshal(data, &phases); err != nil {
		return errors.New("phase must be a phase or a list of phases")
	}
	*p = phases
	return nil
}

// NetworkPolicy is the config of CapabilityNetworkPolicy.
type NetworkPolicy struct {
	Install *NetworkRules `json:"install"`
	Runtime *NetworkRules `json:"runtime"`
}

// NetworkRules are the hosts of one phase.
type NetworkRules struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

var (
	servicePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	portPattern    = regexp.MustCompile(`:[0-9]+$`)
)

func (c *Credential) validate() error {
	if !servicePattern.MatchString(c.Service) {
		return fmt.Errorf("service %q is not a lowercase name with hyphens", c.Service)
	}
	if len(c.Phase) == 0 {
		return fmt.Errorf("%q needs a phase", c.Service)
	}
	for i, phase := range c.Phase {
		if phase != PhaseInstall && phase != PhaseRuntime {
			return fmt.Errorf("%q: phase must be %q or %q (got %q)", c.Service, PhaseInstall, PhaseRuntime, phase)
		}
		if slices.Contains(c.Phase[:i], phase) {
			return fmt.Errorf("%q lists phase %q twice", c.Service, phase)
		}
	}
	if c.APIKey == nil {
		if c.OAuth == nil {
			return fmt.Errorf("%q needs apiKey or oauth", c.Service)
		}
		return nil
	}
	if c.APIKey.Name == "" && len(c.APIKey.Inject) == 0 {
		return fmt.Errorf("%q: apiKey needs a name or inject rules", c.Service)
	}
	if c.APIKey.Name != "" && !envNamePattern.MatchString(c.APIKey.Name) {
		return fmt.Errorf("%q: apiKey.name %q is not an environment variable name", c.Service, c.APIKey.Name)
	}
	for i, rule := range c.APIKey.Inject {
		if rule.Domain == "" {
			return fmt.Errorf("%q: apiKey.inject[%d] needs a domain", c.Service, i)
		}
	}
	return nil
}

// validateCredentials checks what credential entries owe to each other and to
// the network policy: one owner per service and phase, and no inject domain
// that the session could not reach.
func (d *Descriptor) validateCredentials() error {
	var policy NetworkPolicy
	policyV2 := false
	for _, capability := range d.Capabilities {
		if capability.NetworkPolicy != nil {
			policy = *capability.NetworkPolicy
		}
		policyV2 = policyV2 || capability.Type == capabilityNetworkPolicyV2
	}
	type owned struct{ service, phase string }
	owners := map[owned]bool{}
	for _, capability := range d.Capabilities {
		credential := capability.Credential
		if credential == nil {
			continue
		}
		for _, phase := range credential.Phase {
			key := owned{credential.Service, phase}
			if owners[key] {
				return fmt.Errorf("credential@1 %q is declared twice for phase %s", credential.Service, phase)
			}
			owners[key] = true
			if credential.APIKey == nil {
				continue
			}
			rules := policy.Runtime
			if phase == PhaseInstall {
				rules = policy.Install
			}
			for _, rule := range credential.APIKey.Inject {
				if !rules.allows(rule.Domain) {
					if policyV2 {
						return errors.New("credential@1 needs a network-policy@1; network-policy@2 is not supported")
					}
					return fmt.Errorf("credential@1 %q: inject domain %q is missing from network-policy@1 %s.allow",
						credential.Service, rule.Domain, phase)
				}
			}
		}
	}
	return nil
}

// allows reports whether domain is listed. Only the same text counts, apart
// from ports and an entry for every host: how far a wildcard reaches is up to
// the runtime.
func (r *NetworkRules) allows(domain string) bool {
	if r == nil {
		return false
	}
	domain = portPattern.ReplaceAllString(domain, "")
	return slices.ContainsFunc(r.Allow, func(entry string) bool {
		entry = portPattern.ReplaceAllString(entry, "")
		return entry == domain || entry == "*" || entry == "**"
	})
}
