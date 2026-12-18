// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package theia

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"enclave/internal/config"
)

// DefaultPreferences are applied in yolo sessions when no override sets them.
// They make the in-IDE AI agent usable without per-action confirmation,
// matching the trust model of an Enclave session.
var DefaultPreferences = map[string]any{
	"ai-features.AiEnable.enableAI":            true,
	"ai-features.agentMode.enabled":            true,
	"ai-features.chat.defaultToolConfirmation": "always_allow",
	"ai-features.chat.toolConfirmation": map[string]any{
		"shellExecute": "always_allow",
	},
	"ai-features.agentSettings": map[string]any{
		"Coder": map[string]any{
			"capabilityOverrides": map[string]any{
				"shell-execution": true,
			},
		},
	},
}

// Inputs selects the preference layers for one IDE launch.
type Inputs struct {
	// Home is the host home; empty skips the legacy global file.
	Home string
	// ProjectDir is the project directory; empty skips the legacy project key.
	ProjectDir string
	// Variant selects the legacy global preferences file.
	Variant Variant
	// Configured is the preferences option, already merged across the config
	// layers (top level and tool_overrides, global then project). Nil values
	// are removals.
	Configured map[string]any
	// Yolo sends the built-in defaults and the legacy files. The preferences
	// option is sent either way.
	Yolo bool
}

// LoadPreferences returns the preferences to pass on launch, merged from
// these layers, highest wins:
//
//  1. built-in DefaultPreferences, only in yolo sessions
//  2. legacy global file, only in yolo sessions:
//     ~/.config/enclave/tools/<variant>/preferences.json (flat map);
//     theia-next falls back to tools/theia/preferences.json when its own file
//     does not exist
//  3. legacy project key, only in yolo sessions:
//     {"theia":{"preferences":{...}}} in the project config.json
//  4. the preferences option from config (Inputs.Configured), in every session
//
// A JSON null removes the key, including a built-in default, unless a higher
// layer sets it again. Both roots honor $XDG_CONFIG_HOME on Linux (ignored on
// macOS).
func LoadPreferences(in Inputs) (map[string]any, error) {
	values, _, err := mergePreferences(in)
	return values, err
}

// PrefSource identifies where an effective preference value came from.
type PrefSource string

const (
	SourceDefault       PrefSource = "default"
	SourceLegacyGlobal  PrefSource = "legacy_global"
	SourceLegacyProject PrefSource = "legacy_project"
	SourceConfig        PrefSource = "config"
)

// EffectivePref is one resolved preference plus the layer that supplied it.
type EffectivePref struct {
	Key    string     `json:"key"`
	Value  any        `json:"value"`
	Source PrefSource `json:"source"`
}

// Effective returns the merged preference set (same layers and null removal
// as LoadPreferences) with each value tagged by its source layer, sorted by
// key. It shows exactly what will be sent to the IDE, so removed keys are not
// listed.
func Effective(in Inputs) ([]EffectivePref, error) {
	values, source, err := mergePreferences(in)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]EffectivePref, 0, len(keys))
	for _, k := range keys {
		out = append(out, EffectivePref{Key: k, Value: values[k], Source: source[k]})
	}
	return out, nil
}

// LegacyFileWarning is a deprecation warning for one legacy preference file.
type LegacyFileWarning struct {
	Path    string
	Message string
}

// LegacyFileWarnings returns one deprecation warning per legacy preference
// file that sets preferences for the variant: its global preferences.json (or
// the theia fallback) and the project config.json when it has a "theia" key.
// Read errors yield no warning; LoadPreferences reports them.
func LegacyFileWarnings(home, projectDir string, variant Variant) []LegacyFileWarning {
	var warnings []LegacyFileWarning
	if home != "" {
		path, err := globalPreferencesSource(home, variant)
		if err != nil {
			return nil
		}
		prefs, err := readPrefsFile(path)
		if err != nil {
			return nil
		}
		if len(prefs) > 0 {
			message := fmt.Sprintf("Theia preferences in %s are deprecated and apply only in yolo sessions; "+
				"move them to \"tool_overrides\": {\"%s\": {\"preferences\": {...}}} in config.json",
				path, variant.orDefault())
			warnings = append(warnings, LegacyFileWarning{Path: path, Message: message})
		}
	}
	if projectDir != "" {
		prefs, err := loadProject(projectDir)
		if err != nil {
			return nil
		}
		if len(prefs) > 0 {
			path := config.ProjectConfigJSONPath(projectDir)
			// The legacy key applies to both variants, like a top-level
			// preferences option.
			message := fmt.Sprintf("Theia preferences under \"theia\" in %s are deprecated and apply only in yolo sessions; "+
				"move them to a top-level \"preferences\" in the same file", path)
			warnings = append(warnings, LegacyFileWarning{Path: path, Message: message})
		}
	}
	return warnings
}

// mergePreferences layers the defaults, the legacy files and the configured
// preferences and records the layer each surviving key came from. A null
// value deletes the key from both maps.
func mergePreferences(in Inputs) (map[string]any, map[string]PrefSource, error) {
	values := map[string]any{}
	source := map[string]PrefSource{}
	if in.Yolo {
		for k, v := range DefaultPreferences {
			values[k] = v
			source[k] = SourceDefault
		}
	}
	apply := func(overrides map[string]any, layer PrefSource) {
		for k, v := range overrides {
			if v == nil {
				delete(values, k)
				delete(source, k)
				continue
			}
			values[k] = v
			source[k] = layer
		}
	}
	// The deprecated files were yolo-only before the preferences option and
	// may hold always_allow settings written under that rule, so they stay so.
	if in.Yolo && in.Home != "" {
		global, err := loadGlobal(in.Home, in.Variant)
		if err != nil {
			return nil, nil, fmt.Errorf("load global %s preferences: %w", in.Variant.orDefault(), err)
		}
		apply(global, SourceLegacyGlobal)
	}
	if in.Yolo && in.ProjectDir != "" {
		project, err := loadProject(in.ProjectDir)
		if err != nil {
			return nil, nil, fmt.Errorf("load project theia preferences: %w", err)
		}
		apply(project, SourceLegacyProject)
	}
	apply(in.Configured, SourceConfig)
	return values, source, nil
}

// GlobalPreferences returns the global override map the variant reads (nil if
// unset), including the theia fallback for theia-next.
func GlobalPreferences(home string, variant Variant) (map[string]any, error) {
	return loadGlobal(home, variant)
}

// ProjectPreferences returns the project override map (nil if unset).
func ProjectPreferences(projectDir string) (map[string]any, error) { return loadProject(projectDir) }

// GlobalPreferencesPath is the variant's own global override file. Theia Next
// reads tools/theia/preferences.json instead while this file does not exist.
func GlobalPreferencesPath(home string, variant Variant) string {
	return filepath.Join(config.HostToolConfigDir(home, string(variant.orDefault())), "preferences.json")
}

// globalPreferencesSource returns the global override file the variant reads:
// its own file, or for theia-next the theia file while its own is missing.
func globalPreferencesSource(home string, variant Variant) (string, error) {
	path := GlobalPreferencesPath(home, variant)
	if variant.orDefault() == VariantTheia {
		return path, nil
	}
	_, err := os.Stat(path)
	if err == nil {
		return path, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return GlobalPreferencesPath(home, VariantTheia), nil
}

func loadGlobal(home string, variant Variant) (map[string]any, error) {
	path, err := globalPreferencesSource(home, variant)
	if err != nil {
		return nil, err
	}
	return readPrefsFile(path)
}

// orDefault maps an unset variant to theia, the variant the override files
// were first keyed by.
func (v Variant) orDefault() Variant {
	if v == "" {
		return VariantTheia
	}
	return v
}

func loadProject(projectDir string) (map[string]any, error) {
	path := config.ProjectConfigJSONPath(projectDir)
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- path is resolved by application config logic.
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var wrapper struct {
		Theia struct {
			Preferences map[string]any `json:"preferences"`
		} `json:"theia"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return wrapper.Theia.Preferences, nil
}

func readPrefsFile(path string) (map[string]any, error) {
	// #nosec G304 -- callers pass enclave-managed preference paths.
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var prefs map[string]any
	if err := json.Unmarshal(raw, &prefs); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return prefs, nil
}
