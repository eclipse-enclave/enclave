// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package theia

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"enclave/internal/config"
)

func TestLoadPreferences_DefaultsOnly(t *testing.T) {
	got, err := LoadPreferences(Inputs{Home: t.TempDir(), ProjectDir: t.TempDir(), Variant: VariantTheia, Yolo: true})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if got["ai-features.chat.defaultToolConfirmation"] != "always_allow" {
		t.Fatalf("missing default: %v", got)
	}
}

func TestLoadPreferences_GlobalOverride(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	writeJSON(t, filepath.Join(config.HostToolConfigDir(home, "theia"), "preferences.json"),
		map[string]any{
			"ai-features.chat.defaultToolConfirmation": "ask",
			"editor.fontSize":                          14,
		})

	got, err := LoadPreferences(Inputs{Home: home, ProjectDir: project, Variant: VariantTheia, Yolo: true})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if got["ai-features.chat.defaultToolConfirmation"] != "ask" {
		t.Fatalf("global override not applied: %v", got)
	}
	if got["editor.fontSize"].(float64) != 14 {
		t.Fatalf("global key missing: %v", got)
	}
}

func TestLoadPreferences_ProjectBeatsGlobal(t *testing.T) {
	home := t.TempDir()
	// loadProject resolves the hash-keyed config-root path via the real host
	// home, so anchor HOME inside the test tempdir. The package TestMain unsets
	// the XDG roots so they cannot override this home.
	t.Setenv("HOME", home)
	project := t.TempDir()
	writeJSON(t, filepath.Join(config.HostToolConfigDir(home, "theia"), "preferences.json"),
		map[string]any{"key.x": "global"})
	projectConfigPath := config.ProjectConfigJSONPath(project)
	if projectConfigPath == "" {
		t.Fatal("ProjectConfigJSONPath returned empty path")
	}
	writeJSON(t, projectConfigPath,
		map[string]any{"theia": map[string]any{"preferences": map[string]any{"key.x": "project"}}})

	got, err := LoadPreferences(Inputs{Home: home, ProjectDir: project, Variant: VariantTheia, Yolo: true})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if got["key.x"] != "project" {
		t.Fatalf("project should override global: %v", got)
	}
}

func TestLoadPreferences_MissingFilesAreNotErrors(t *testing.T) {
	if _, err := LoadPreferences(Inputs{Home: t.TempDir(), ProjectDir: t.TempDir(), Variant: VariantTheia, Yolo: true}); err != nil {
		t.Fatalf("missing files should be silent, got %v", err)
	}
}

func TestLoadPreferences_YoloDisabledSkipsDefaults(t *testing.T) {
	got, err := LoadPreferences(Inputs{Home: t.TempDir(), ProjectDir: t.TempDir(), Variant: VariantTheia})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty map when yolo disabled and no overrides, got %v", got)
	}
}

func TestLoadPreferences_YoloDisabledSendsOnlyTheOption(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	writeJSON(t, filepath.Join(config.HostToolConfigDir(home, "theia"), "preferences.json"),
		map[string]any{"ai-features.chat.toolConfirmation": map[string]any{"writeFile": "always_allow"}})
	writeJSON(t, config.ProjectConfigJSONPath(project),
		map[string]any{"theia": map[string]any{"preferences": map[string]any{"editor.fontSize": 16}}})
	got, err := LoadPreferences(Inputs{
		Home:       home,
		ProjectDir: project,
		Variant:    VariantTheia,
		Configured: map[string]any{"editor.tabSize": 2},
	})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if len(got) != 1 || got["editor.tabSize"] != 2 {
		t.Fatalf("yolo disabled must send only the preferences option, not the defaults or legacy files: %v", got)
	}
}

func TestEffective_YoloDisabledListsOnlyTheOption(t *testing.T) {
	home := t.TempDir()
	writeJSON(t, filepath.Join(config.HostToolConfigDir(home, "theia"), "preferences.json"),
		map[string]any{"editor.fontSize": 16})
	got, err := Effective(Inputs{
		Home:       home,
		Variant:    VariantTheia,
		Configured: map[string]any{"editor.tabSize": 2},
	})
	if err != nil {
		t.Fatalf("Effective: %v", err)
	}
	if len(got) != 1 || got[0].Key != "editor.tabSize" || got[0].Source != SourceConfig {
		t.Fatalf("yolo disabled must list only the preferences option: %v", got)
	}
}

func TestDefaultPreferences_NoDefaultChatAgent(t *testing.T) {
	if _, ok := DefaultPreferences["ai-features.chat.defaultChatAgent"]; ok {
		t.Fatal("the default chat agent is the user's choice, not a built-in default")
	}
}

func TestLoadPreferences_ConfiguredBeatsLegacyLayers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := t.TempDir()
	writeJSON(t, GlobalPreferencesPath(home, VariantTheia),
		map[string]any{"key.x": "global", "key.y": "global"})
	writeJSON(t, config.ProjectConfigJSONPath(project),
		map[string]any{"theia": map[string]any{"preferences": map[string]any{"key.x": "project"}}})

	got, err := LoadPreferences(Inputs{
		Home:       home,
		ProjectDir: project,
		Variant:    VariantTheia,
		Configured: map[string]any{"key.x": "config"},
		Yolo:       true,
	})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if got["key.x"] != "config" {
		t.Fatalf("the preferences option must beat the legacy layers: %v", got)
	}
	if got["key.y"] != "global" {
		t.Fatalf("legacy keys the option does not set must stay: %v", got)
	}
}

func TestLoadPreferences_ConfiguredNullRemovesDefaultAndLegacyValue(t *testing.T) {
	home := t.TempDir()
	writeJSON(t, GlobalPreferencesPath(home, VariantTheia), map[string]any{"key.x": "global"})

	got, err := Effective(Inputs{
		Home:    home,
		Variant: VariantTheia,
		Configured: map[string]any{
			"key.x":                         nil,
			"ai-features.agentMode.enabled": nil,
			"editor.fontSize":               14,
		},
		Yolo: true,
	})
	if err != nil {
		t.Fatalf("Effective: %v", err)
	}
	sources := map[string]PrefSource{}
	for _, pref := range got {
		sources[pref.Key] = pref.Source
	}
	if _, ok := sources["key.x"]; ok {
		t.Fatalf("a configured null must remove a legacy value: %v", got)
	}
	if _, ok := sources["ai-features.agentMode.enabled"]; ok {
		t.Fatalf("a configured null must remove a default: %v", got)
	}
	if sources["editor.fontSize"] != SourceConfig {
		t.Fatalf("configured value must be tagged config: %v", got)
	}
}

func TestLegacyFileWarnings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := t.TempDir()
	if got := LegacyFileWarnings(home, project, VariantTheiaNext); len(got) != 0 {
		t.Fatalf("no legacy files must yield no warnings: %v", got)
	}

	writeJSON(t, GlobalPreferencesPath(home, VariantTheia), map[string]any{"key.x": "global"})
	writeJSON(t, config.ProjectConfigJSONPath(project),
		map[string]any{"theia": map[string]any{"preferences": map[string]any{"key.x": "project"}}})

	got := LegacyFileWarnings(home, project, VariantTheiaNext)
	if len(got) != 2 {
		t.Fatalf("expected a warning per legacy file, got %v", got)
	}
	if got[0].Path != GlobalPreferencesPath(home, VariantTheia) ||
		!strings.Contains(got[0].Message, got[0].Path) ||
		!strings.Contains(got[0].Message, `"theia-next"`) {
		t.Fatalf("warning must name the fallback file and the variant: %+v", got[0])
	}
	if got[1].Path != config.ProjectConfigJSONPath(project) {
		t.Fatalf("warning must name the project config: %+v", got[1])
	}
}

func TestLegacyFileWarnings_IgnoresProjectConfigWithoutTheiaKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := t.TempDir()
	writeJSON(t, config.ProjectConfigJSONPath(project), map[string]any{"yolo": true})
	if got := LegacyFileWarnings(home, project, VariantTheia); len(got) != 0 {
		t.Fatalf("a project config without theia preferences is not deprecated: %v", got)
	}
}

func TestLoadPreferences_BadGlobalJSON(t *testing.T) {
	home := t.TempDir()
	dir := config.HostToolConfigDir(home, "theia")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "preferences.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPreferences(Inputs{Home: home, Variant: VariantTheia, Yolo: true}); err == nil {
		t.Fatal("expected parse error for malformed JSON")
	}
}

func TestLoadPreferences_NullRemovesDefault(t *testing.T) {
	home := t.TempDir()
	writeJSON(t, GlobalPreferencesPath(home, VariantTheia),
		map[string]any{"ai-features.agentMode.enabled": nil, "editor.fontSize": 14})

	got, err := LoadPreferences(Inputs{Home: home, Variant: VariantTheia, Yolo: true})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if _, ok := got["ai-features.agentMode.enabled"]; ok {
		t.Fatalf("null must remove the built-in default: %v", got)
	}
	if got["ai-features.chat.defaultToolConfirmation"] != "always_allow" {
		t.Fatalf("other defaults must stay: %v", got)
	}
	if got["editor.fontSize"].(float64) != 14 {
		t.Fatalf("other overrides must stay: %v", got)
	}
}

func TestLoadPreferences_ProjectNullRemovesGlobalAndProjectValueRestores(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := t.TempDir()
	writeJSON(t, GlobalPreferencesPath(home, VariantTheia),
		map[string]any{"key.x": "global", "ai-features.agentMode.enabled": nil})
	writeJSON(t, config.ProjectConfigJSONPath(project),
		map[string]any{"theia": map[string]any{"preferences": map[string]any{
			"key.x":                         nil,
			"ai-features.agentMode.enabled": false,
		}}})

	got, err := LoadPreferences(Inputs{Home: home, ProjectDir: project, Variant: VariantTheia, Yolo: true})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if _, ok := got["key.x"]; ok {
		t.Fatalf("project null must remove the global value: %v", got)
	}
	if got["ai-features.agentMode.enabled"] != false {
		t.Fatalf("a project value must restore a key the global layer removed: %v", got)
	}
}

func TestEffective_OmitsRemovedKeysAndTagsSources(t *testing.T) {
	home := t.TempDir()
	writeJSON(t, GlobalPreferencesPath(home, VariantTheia),
		map[string]any{"ai-features.AiEnable.enableAI": nil, "ai-features.agentMode.enabled": false})

	got, err := Effective(Inputs{Home: home, Variant: VariantTheia, Yolo: true})
	if err != nil {
		t.Fatalf("Effective: %v", err)
	}
	sources := map[string]PrefSource{}
	for _, pref := range got {
		sources[pref.Key] = pref.Source
	}
	if _, ok := sources["ai-features.AiEnable.enableAI"]; ok {
		t.Fatalf("removed key must not be listed: %v", got)
	}
	if sources["ai-features.agentMode.enabled"] != SourceLegacyGlobal {
		t.Fatalf("overridden default must be tagged legacy_global: %v", got)
	}
	if sources["ai-features.chat.defaultToolConfirmation"] != SourceDefault {
		t.Fatalf("untouched default must be tagged default: %v", got)
	}
	if len(got) != len(DefaultPreferences)-1 {
		t.Fatalf("expected %d entries, got %v", len(DefaultPreferences)-1, got)
	}
}

func TestLoadPreferences_TheiaNextReadsOwnFile(t *testing.T) {
	home := t.TempDir()
	writeJSON(t, GlobalPreferencesPath(home, VariantTheia), map[string]any{"key.x": "theia", "key.y": "theia"})
	writeJSON(t, GlobalPreferencesPath(home, VariantTheiaNext), map[string]any{"key.x": "next"})

	next, err := LoadPreferences(Inputs{Home: home, Variant: VariantTheiaNext, Yolo: true})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if next["key.x"] != "next" {
		t.Fatalf("theia-next must read its own file: %v", next)
	}
	if _, ok := next["key.y"]; ok {
		t.Fatalf("an existing theia-next file replaces the theia file, it is not merged: %v", next)
	}

	theiaPrefs, err := LoadPreferences(Inputs{Home: home, Variant: VariantTheia, Yolo: true})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if theiaPrefs["key.x"] != "theia" {
		t.Fatalf("theia must keep reading its own file: %v", theiaPrefs)
	}
}

func TestLoadPreferences_TheiaNextFallsBackToTheiaFile(t *testing.T) {
	home := t.TempDir()
	writeJSON(t, GlobalPreferencesPath(home, VariantTheia), map[string]any{"key.x": "theia"})

	got, err := LoadPreferences(Inputs{Home: home, Variant: VariantTheiaNext, Yolo: true})
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if got["key.x"] != "theia" {
		t.Fatalf("theia-next must fall back to the theia file: %v", got)
	}
}

func TestGlobalPreferencesPath_PerVariant(t *testing.T) {
	home := t.TempDir()
	if got, want := GlobalPreferencesPath(home, VariantTheiaNext), filepath.Join(config.HostToolConfigDir(home, "theia-next"), "preferences.json"); got != want {
		t.Fatalf("theia-next path = %q, want %q", got, want)
	}
	if got, want := GlobalPreferencesPath(home, ""), filepath.Join(config.HostToolConfigDir(home, "theia"), "preferences.json"); got != want {
		t.Fatalf("unset variant path = %q, want %q", got, want)
	}
}

func writeJSON(t *testing.T, path string, payload any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}
