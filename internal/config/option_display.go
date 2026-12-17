// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"enclave/internal/model"
)

// This file derives the per-option display values used by `enclave config`
// (default/defaults/cli/effective value and effective source) generically from
// an OptionDef, via reflection over the model.Options / Defaults /
// model.OptionSources field named by the def, keyed on the option Kind. It
// replaces five closures that scripts/gen_options.go previously emitted per
// option. Only the `yolo` kind needs bespoke handling.

func optField(v any, name string) reflect.Value {
	return reflect.ValueOf(v).FieldByName(name)
}

func optString(v any, name string) string { return optField(v, name).String() }

func optBool(v any, name string) bool { return optField(v, name).Bool() }

func optSlice(v any, name string) []string {
	f := optField(v, name)
	if f.IsNil() {
		return nil
	}
	return f.Interface().([]string)
}

// displaySlice reads a list for display; raw layers can hold a rejected
// pass_env NAME=value entry whose value must not be printed.
func displaySlice(def OptionDef, v any, name string) []string {
	values := optSlice(v, name)
	if values == nil || def.Name != "pass_env" {
		return values
	}
	redacted := make([]string, len(values))
	for i, value := range values {
		redacted[i] = RedactListEntry(def.Name, value)
	}
	return redacted
}

func optMap(v any, name string) map[string]string {
	f := optField(v, name)
	if f.Len() == 0 {
		return nil
	}
	return f.Interface().(map[string]string)
}

// mapEntries renders a map as sorted KEY=value entries, nil when empty.
func mapEntries(values map[string]string) []string {
	if len(values) == 0 {
		return nil
	}
	entries := make([]string, 0, len(values))
	for key, value := range values {
		entries = append(entries, key+"="+value)
	}
	sort.Strings(entries)
	return entries
}

func optJSONMap(v any, name string) map[string]any {
	f := optField(v, name)
	if f.Len() == 0 {
		return nil
	}
	return f.Interface().(map[string]any)
}

// jsonMapEntries renders a JSON-valued map as sorted key=<json> entries, nil
// when empty. A removal shows as key=null.
func jsonMapEntries(values map[string]any) []string {
	if len(values) == 0 {
		return nil
	}
	entries := make([]string, 0, len(values))
	for key, value := range values {
		// Values decoded from JSON always encode again.
		encoded, _ := json.Marshal(value)
		entries = append(entries, key+"="+string(encoded))
	}
	sort.Strings(entries)
	return entries
}

// FormatPreferences renders a preferences map the way `enclave config` shows
// JSON maps: sorted key=<json> entries.
func FormatPreferences(values map[string]any) string {
	return formatSlice(jsonMapEntries(values))
}

func optBoolPtr(v any, name string) *bool {
	f := optField(v, name)
	if f.IsNil() {
		return nil
	}
	return f.Interface().(*bool)
}

func optSource(sources model.OptionSources, name string) model.OptionSource {
	return optField(sources, name).Interface().(model.OptionSource)
}

// OptionDefaultValue returns the built-in default value (from resolved Options)
// for display, with a bool reporting whether it is considered "set".
func OptionDefaultValue(def OptionDef, opts model.Options) (string, bool) {
	switch def.Kind {
	case OptionKindYolo:
		return "tool-default", true
	case OptionKindBool:
		return boolValue(optBool(opts, def.OptionField))
	case OptionKindStringSlice:
		return sliceValue(displaySlice(def, opts, def.OptionField))
	case OptionKindStringMap:
		return sliceValue(mapEntries(optMap(opts, def.OptionField)))
	case OptionKindJSONMap:
		return sliceValue(jsonMapEntries(optJSONMap(opts, def.OptionField)))
	default:
		return stringValue(optString(opts, def.OptionField), def.DefaultRequire)
	}
}

// OptionDefaultsValue returns the value a config Defaults layer (global,
// project, or tool override) contributes for display.
func OptionDefaultsValue(def OptionDef, defaults Defaults) (string, bool) {
	if def.DefaultsField == "" {
		return "", false
	}
	switch def.Kind {
	case OptionKindYolo, OptionKindBool:
		return boolPtrValue(optBoolPtr(defaults, def.DefaultsField))
	case OptionKindStringSlice:
		return sliceValue(displaySlice(def, defaults, def.DefaultsField))
	case OptionKindStringMap:
		return sliceValue(mapEntries(optMap(defaults, def.DefaultsField)))
	case OptionKindJSONMap:
		return sliceValue(jsonMapEntries(optJSONMap(defaults, def.DefaultsField)))
	default:
		return stringValue(optString(defaults, def.DefaultsField), false)
	}
}

// OptionCLIValue returns the value for display only when this option's effective
// source is the command line.
func OptionCLIValue(def OptionDef, opts model.Options) (string, bool) {
	if optSource(opts.Sources, def.SourceField) != model.SourceCLI {
		return "", false
	}
	switch def.Kind {
	case OptionKindYolo:
		if opts.YoloOverride != nil {
			return boolValue(*opts.YoloOverride)
		}
		return "", false
	case OptionKindBool:
		return boolValue(optBool(opts, def.OptionField))
	case OptionKindStringSlice:
		return sliceValue(displaySlice(def, opts, def.OptionField))
	case OptionKindStringMap:
		return sliceValue(mapEntries(optMap(opts, def.OptionField)))
	case OptionKindJSONMap:
		return sliceValue(jsonMapEntries(optJSONMap(opts, def.OptionField)))
	default:
		return stringValue(optString(opts, def.OptionField), true)
	}
}

// OptionEffectiveValue returns the resolved effective value for display.
func OptionEffectiveValue(def OptionDef, opts model.Options) string {
	switch def.Kind {
	case OptionKindYolo:
		if opts.YoloOverride != nil {
			return fmt.Sprintf("%t", *opts.YoloOverride)
		}
		if opts.ConfigDefaultYolo != nil {
			return fmt.Sprintf("%t", *opts.ConfigDefaultYolo)
		}
		return "tool-default"
	case OptionKindBool:
		return fmt.Sprintf("%t", optBool(opts, def.OptionField))
	case OptionKindStringSlice:
		return formatSlice(displaySlice(def, opts, def.OptionField))
	case OptionKindStringMap:
		return formatSlice(mapEntries(optMap(opts, def.OptionField)))
	case OptionKindJSONMap:
		return formatSlice(jsonMapEntries(optJSONMap(opts, def.OptionField)))
	default:
		return optString(opts, def.OptionField)
	}
}

// OptionEffectiveSource returns the source that won for this option.
func OptionEffectiveSource(def OptionDef, sources model.OptionSources) model.OptionSource {
	return optSource(sources, def.SourceField)
}

// OptionTypedEffectiveValue returns the resolved value as a bool, string, or
// non-nil []string, map[string]string, or map[string]any. Yolo depends on the tool profile and returns nil.
func OptionTypedEffectiveValue(def OptionDef, opts model.Options) any {
	switch def.Kind {
	case OptionKindYolo:
		return nil
	case OptionKindBool:
		return optBool(opts, def.OptionField)
	case OptionKindStringSlice:
		if values := displaySlice(def, opts, def.OptionField); values != nil {
			return values
		}
		return []string{}
	case OptionKindStringMap:
		if values := optMap(opts, def.OptionField); values != nil {
			return values
		}
		return map[string]string{}
	case OptionKindJSONMap:
		if values := optJSONMap(opts, def.OptionField); values != nil {
			return values
		}
		return map[string]any{}
	default:
		return optString(opts, def.OptionField)
	}
}

// HasDirectives reports whether the option is configured as a directive list
// that a run resolves rather than uses as is.
func (def OptionDef) HasDirectives() bool {
	return def.Apply == ApplySliceMergeFeature || def.Apply == ApplySliceMergeHost
}

// OptionDirectives returns the directives configured for an option with
// HasDirectives, or nil when none are configured.
func OptionDirectives(def OptionDef, opts model.Options) []string {
	return optSlice(opts, def.OptionField)
}

// OptionTypedDefaultsValue returns the typed value a config Defaults layer sets
// and whether it sets one, using the same rules as OptionDefaultsValue.
func OptionTypedDefaultsValue(def OptionDef, defaults Defaults) (any, bool) {
	if def.DefaultsField == "" {
		return nil, false
	}
	switch def.Kind {
	case OptionKindYolo, OptionKindBool:
		if value := optBoolPtr(defaults, def.DefaultsField); value != nil {
			return *value, true
		}
	case OptionKindStringSlice:
		if values := displaySlice(def, defaults, def.DefaultsField); values != nil {
			return values, true
		}
	case OptionKindStringMap:
		if values := optMap(defaults, def.DefaultsField); values != nil {
			return values, true
		}
	case OptionKindJSONMap:
		if values := optJSONMap(defaults, def.DefaultsField); values != nil {
			return values, true
		}
	default:
		if value := optString(defaults, def.DefaultsField); strings.TrimSpace(value) != "" {
			return value, true
		}
	}
	return nil, false
}
