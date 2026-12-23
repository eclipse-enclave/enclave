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

	"enclave/internal/kitspec"
)

// The Enclave capabilities for what credential@1 cannot say.
const (
	// #nosec G101 -- a capability type name, not a credential.
	credentialBindingCapability = "org.eclipse.enclave/credential-binding@1"
	hostVariableCapability      = "org.eclipse.enclave/host-variable@1"
)

// credentialBinding is the config of credentialBindingCapability. It adds to
// the credential@1 of the same service, with the fields of the v1 format.
type credentialBinding struct {
	Service             string                     `json:"service"`
	Env                 []string                   `json:"env"`
	File                *specCredentialFile        `json:"file"`
	Priority            string                     `json:"priority"`
	APIKey              *bool                      `json:"apiKey"`
	Placeholder         *specCredentialPlaceholder `json:"placeholder"`
	RequiredValuePrefix string                     `json:"requiredValuePrefix"`
	HostsFrom           string                     `json:"hostsFrom"`
}

// hostVariable is the config of hostVariableCapability: variables that select
// the host of a self-hosted instance. The session gets their value unchanged.
type hostVariable struct {
	Name string   `json:"name"`
	Env  []string `json:"env"`
}

// v3Bindings collects the Enclave credential capabilities of a descriptor, as
// they can stand before the credential they refer to.
type v3Bindings struct {
	bindings      []credentialBinding
	hostVariables []hostVariable
}

// add decodes capability if it is one of the collected types.
func (b *v3Bindings) add(capability kitspec.Capability) (bool, error) {
	var err error
	switch capability.Type {
	case credentialBindingCapability:
		var binding credentialBinding
		err = capability.DecodeConfig(&binding)
		b.bindings = append(b.bindings, binding)
	case hostVariableCapability:
		var variable hostVariable
		err = capability.DecodeConfig(&variable)
		b.hostVariables = append(b.hostVariables, variable)
	default:
		return false, nil
	}
	if err == nil && capability.Optional {
		err = fmt.Errorf("%s requires optional: false", capability.Type)
	}
	return true, err
}

// apply adds the collected capabilities to doc, which must already hold every
// credential@1 of the descriptor.
func (b *v3Bindings) apply(doc *specDocument) error {
	// Whether a binding names the variable in hostsFrom.
	named := map[string]bool{}
	for _, variable := range b.hostVariables {
		if err := bindHostVariable(doc, variable); err != nil {
			return fmt.Errorf("host-variable@1 %q: %w", variable.Name, err)
		}
		named[variable.Name] = false
	}
	bound := map[string]bool{}
	for _, binding := range b.bindings {
		if bound[binding.Service] {
			return fmt.Errorf("credential-binding@1 %q is declared twice", binding.Service)
		}
		bound[binding.Service] = true
		if err := bindCredential(doc, binding, named); err != nil {
			return fmt.Errorf("credential-binding@1 %q: %w", binding.Service, err)
		}
	}
	// Any other variable would reach the session unprotected, without being
	// declared as the credential it may be.
	for _, variable := range b.hostVariables {
		if !named[variable.Name] {
			return fmt.Errorf("host-variable@1 %q: no credential-binding@1 names it in hostsFrom", variable.Name)
		}
	}
	return nil
}

func bindHostVariable(doc *specDocument, variable hostVariable) error {
	if variable.Name == "" {
		return errors.New("name is required")
	}
	if len(variable.Env) == 0 {
		return errors.New("env needs at least one variable")
	}
	if doc.Credentials == nil {
		return errors.New("the spec declares no credential@1 to select a host for")
	}
	if _, ok := doc.Credentials.Sources[variable.Name]; ok {
		return errors.New("the name is already taken by another host-variable@1 or a credential@1 service")
	}
	doc.Credentials.Sources[variable.Name] = specCredentialSource{Env: variable.Env, APIKey: new(bool)}
	return nil
}

func bindCredential(doc *specDocument, binding credentialBinding, hostVariables map[string]bool) error {
	var auth specServiceAuth
	declared := false
	if doc.Network != nil {
		auth, declared = doc.Network.ServiceAuth[binding.Service]
	}
	if !declared {
		return errors.New("no credential@1 declares this service")
	}
	source := doc.Credentials.Sources[binding.Service]
	if binding.Env != nil {
		if name := source.Env[0]; !slices.Contains(binding.Env, name) {
			return fmt.Errorf("env must contain %q, the apiKey.name of the credential@1", name)
		}
		source.Env = binding.Env
	}
	if binding.HostsFrom != "" {
		if _, ok := hostVariables[binding.HostsFrom]; !ok {
			return fmt.Errorf("hostsFrom: no host-variable@1 is named %q", binding.HostsFrom)
		}
		hostVariables[binding.HostsFrom] = true
	}
	source.File = binding.File
	source.Priority = binding.Priority
	source.APIKey = binding.APIKey
	source.Placeholder = binding.Placeholder
	doc.Credentials.Sources[binding.Service] = source

	auth.RequiredValuePrefix = binding.RequiredValuePrefix
	auth.HostsFromCredential = binding.HostsFrom
	doc.Network.ServiceAuth[binding.Service] = auth
	return nil
}
