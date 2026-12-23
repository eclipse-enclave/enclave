// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

// Package kitspec reads the part of the sandbox kit spec v3 that Enclave
// supports: https://github.com/docker/sandbox-kit-spec. It is written from the
// spec text. Decoding is strict, so a declaration is either understood or
// refused and never dropped unnoticed.
package kitspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"

	yaml "sigs.k8s.io/yaml/goyaml.v3"
)

// SchemaVersion is the schemaVersion of a v3 descriptor.
const SchemaVersion = "3"

// The kinds of a descriptor.
const (
	KindWorkload = "workload"
	KindMixin    = "mixin"
)

// Descriptor is a validated v3 descriptor.
type Descriptor struct {
	SchemaVersion string       `yaml:"schemaVersion"`
	Kind          string       `yaml:"kind"`
	DisplayName   string       `yaml:"displayName"`
	Author        string       `yaml:"author"`
	Description   string       `yaml:"description"`
	SourceURL     string       `yaml:"sourceUrl"`
	IconURL       string       `yaml:"iconUrl"`
	Version       string       `yaml:"version"`
	Licenses      []string     `yaml:"licenses"`
	Provides      []string     `yaml:"provides"`
	Requires      []string     `yaml:"requires"`
	Integrates    []string     `yaml:"integrates"`
	Conflicts     []string     `yaml:"conflicts"`
	Capabilities  []Capability `yaml:"capabilities"`
}

// document adds the v3 root fields that Enclave refuses. Knowing them keeps
// the error apart from the one for a misspelled field.
type document struct {
	Descriptor `yaml:",inline"`

	Args             map[string]any `yaml:"args"`
	Build            string         `yaml:"build"`
	Dockerfile       string         `yaml:"dockerfile"`
	Kits             []any          `yaml:"kits"`
	ProvidesFrom     map[string]any `yaml:"providesFrom"`
	ProvidesCommands any            `yaml:"providesCommands"`
}

// Capability is one entry of a descriptor's capabilities.
type Capability struct {
	Type        string         `yaml:"type"`
	Name        string         `yaml:"name"`
	Optional    bool           `yaml:"optional"`
	Description string         `yaml:"description"`
	Config      map[string]any `yaml:"config"`
	// Source is diagnostic metadata that a publisher adds.
	Source struct {
		Kit  string `yaml:"kit"`
		Path string `yaml:"path"`
	} `yaml:"source"`

	Group             any      `yaml:"group"`
	DeclarationBlocks []string `yaml:"declarationBlocks"`

	// Credential and NetworkPolicy hold the decoded config of an entry with
	// the type of the same name, and are nil on every other entry.
	Credential    *Credential    `yaml:"-"`
	NetworkPolicy *NetworkPolicy `yaml:"-"`
}

var capabilityTypePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?/[a-z0-9]([a-z0-9-]*[a-z0-9])?@[1-9][0-9]*$`)

// Parse decodes and validates a descriptor.
func Parse(data []byte) (*Descriptor, error) {
	// The build scripts read the spec with yq, which evaluates every YAML
	// document in the file. A second document would reach the image without
	// being validated here.
	documents := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if err := documents.Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the document is empty")
		}
		return nil, err
	}
	if err := documents.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected a single YAML document")
	}
	if err := checkStrings(&root); err != nil {
		return nil, err
	}

	var doc document
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	if err := doc.checkSupported(); err != nil {
		return nil, err
	}
	if err := doc.validate(); err != nil {
		return nil, err
	}
	return &doc.Descriptor, nil
}

// checkStrings refuses what no string of a descriptor may hold, in keys and
// values alike and also in the config of an unknown capability: NUL, and a
// reference to an arg, as Enclave has no args to expand it with.
func checkStrings(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		value := node.Value
		if node.ShortTag() == "!!binary" {
			if err := node.Decode(&value); err != nil {
				return err
			}
		}
		if strings.ContainsRune(value, 0) {
			return fmt.Errorf("line %d: a string must not contain NUL", node.Line)
		}
		if argReferencePattern.MatchString(value) {
			return fmt.Errorf("line %d: ${{ kit.args }} references are not supported", node.Line)
		}
	}
	for _, child := range node.Content {
		if err := checkStrings(child); err != nil {
			return err
		}
	}
	return nil
}

var argReferencePattern = regexp.MustCompile(`\$\{\{\s*kit\.args\b`)

func (d *Descriptor) validate() error {
	if d.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schemaVersion must be %q (got %q)", SchemaVersion, d.SchemaVersion)
	}
	if d.Kind != KindWorkload && d.Kind != KindMixin {
		return fmt.Errorf("kind must be %q or %q (got %q)", KindWorkload, KindMixin, d.Kind)
	}
	if d.Version != "" && !versionPattern.MatchString(d.Version) {
		return fmt.Errorf("version: invalid version %q", d.Version)
	}
	if d.IconURL != "" {
		if icon, err := url.Parse(d.IconURL); err != nil || icon.Scheme != "https" || icon.Host == "" {
			return fmt.Errorf("iconUrl must be an absolute https URL (got %q)", d.IconURL)
		}
	}
	if err := d.validateReferences(); err != nil {
		return err
	}
	return d.validateCapabilities()
}

func (d *document) checkSupported() error {
	switch {
	case d.Kind == "set" || len(d.Kits) != 0:
		return errors.New("kit sets are not supported")
	case d.Build != "" || d.Dockerfile != "" || len(d.Args) != 0:
		return errors.New("build, dockerfile and args are not supported; " +
			"Enclave builds from the extension's install.sh and sibling files")
	case len(d.ProvidesFrom) != 0 || d.ProvidesCommands != nil:
		return errors.New("providesFrom and providesCommands are not supported")
	}
	return nil
}

// VersionedProvides returns the provides entries, with the descriptor's version
// on those that state none.
func (d *Descriptor) VersionedProvides() []string {
	if d.Version == "" {
		return d.Provides
	}
	provides := make([]string, 0, len(d.Provides))
	for _, entry := range d.Provides {
		if !strings.Contains(entry, "@") {
			entry = strings.TrimSpace(entry) + "@" + d.Version
		}
		provides = append(provides, entry)
	}
	return provides
}

func (d *Descriptor) validateReferences() error {
	for _, entry := range d.Provides {
		if _, err := ParseProvide(entry); err != nil {
			return err
		}
	}
	for _, entry := range d.Requires {
		if _, err := ParseRequire(entry); err != nil {
			return err
		}
	}
	for _, entry := range d.Integrates {
		if _, err := ParseIntegrate(entry); err != nil {
			return err
		}
	}
	for _, entry := range d.Conflicts {
		if _, err := ParseConflict(entry); err != nil {
			return err
		}
	}
	return nil
}

func (d *Descriptor) validateCapabilities() error {
	policyIndex := -1
	for i := range d.Capabilities {
		capability := &d.Capabilities[i]
		where := fmt.Sprintf("capabilities[%d]", i)
		if capability.Group != nil || len(capability.DeclarationBlocks) != 0 {
			return fmt.Errorf("%s: capability groups are not supported", where)
		}
		if !capabilityTypePattern.MatchString(capability.Type) {
			return fmt.Errorf("%s: type %q is not <namespace>/<name>@<version>", where, capability.Type)
		}
		for j, other := range d.Capabilities[:i] {
			if sameRequest(*capability, other) {
				return fmt.Errorf("%s repeats capabilities[%d]", where, j)
			}
		}
		switch capability.Type {
		case CapabilityCredential:
			capability.Credential = new(Credential)
			if err := capability.DecodeConfig(capability.Credential); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
			if err := capability.Credential.validate(); err != nil {
				return fmt.Errorf("%s: credential@1 %w", where, err)
			}
		case CapabilityNetworkPolicy, capabilityNetworkPolicyV2:
			if policyIndex >= 0 {
				return fmt.Errorf("%s: network-policy is already declared at capabilities[%d]", where, policyIndex)
			}
			policyIndex = i
			if capability.Type != CapabilityNetworkPolicy {
				continue
			}
			capability.NetworkPolicy = new(NetworkPolicy)
			if err := capability.DecodeConfig(capability.NetworkPolicy); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
		}
	}
	return d.validateCredentials()
}

// sameRequest ignores name and description, which are display labels.
func sameRequest(a Capability, b Capability) bool {
	if a.Type != b.Type || a.Optional != b.Optional {
		return false
	}
	return len(a.Config) == 0 && len(b.Config) == 0 || reflect.DeepEqual(a.Config, b.Config)
}

// DecodeConfig decodes the entry's config into out, a pointer to a struct with
// json tags. A field that out does not have is an error, and so is one that
// differs only in case, which encoding/json alone would accept.
func (c Capability) DecodeConfig(out any) error {
	if err := checkFields(c.Config, reflect.TypeOf(out), "config"); err != nil {
		return fmt.Errorf("%s: %w", c.Type, err)
	}
	data, err := json.Marshal(c.Config)
	if err != nil {
		return fmt.Errorf("%s: %w", c.Type, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s: %w", c.Type, err)
	}
	return nil
}

var jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()

// checkFields reports the first mapping key in value that has no field of
// exactly that name in the type it decodes into.
func checkFields(value any, target reflect.Type, path string) error {
	for target.Kind() == reflect.Pointer {
		target = target.Elem()
	}
	if reflect.PointerTo(target).Implements(jsonUnmarshalerType) {
		return nil
	}
	switch value := value.(type) {
	case map[string]any:
		switch target.Kind() {
		case reflect.Struct:
			fields := map[string]reflect.Type{}
			for i := range target.NumField() {
				field := target.Field(i)
				if name, _, _ := strings.Cut(field.Tag.Get("json"), ","); name != "" && name != "-" {
					fields[name] = field.Type
				}
			}
			for _, key := range slices.Sorted(maps.Keys(value)) {
				field, ok := fields[key]
				if !ok {
					return fmt.Errorf("unknown field %q", path+"."+key)
				}
				if err := checkFields(value[key], field, path+"."+key); err != nil {
					return err
				}
			}
		case reflect.Map:
			for key, child := range value {
				if err := checkFields(child, target.Elem(), path+"."+key); err != nil {
					return err
				}
			}
		}
	case []any:
		if target.Kind() == reflect.Slice {
			for i, child := range value {
				if err := checkFields(child, target.Elem(), fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
