// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"enclave/internal/model"
)

func TestValidateExtensionsUserAllowlistInvalidIncludeErrors(t *testing.T) {
	paths := newValidationPaths(t)
	createValidToolExtension(t, paths.ToolsDir, "claude")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude", model.AllowlistFilename), "conf-file=/tmp/not-allowed.conf\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Errors, "invalid conf-file include") {
		t.Fatalf("expected invalid include error, got errors=%v", validation.Errors)
	}
}

func TestValidateExtensionsUserAllowlistBuiltInIncludeAccepted(t *testing.T) {
	paths := newValidationPaths(t)
	createValidToolExtension(t, paths.ToolsDir, "claude")
	writeValidationFile(t, filepath.Join(paths.AllowlistsDir, "fragments", "base.conf"), "server=/example.com/8.8.8.8\n")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude", model.AllowlistFilename), "conf-file=/etc/dnsmasq.allowlists/fragments/base.conf\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if containsText(validation.Errors, "invalid conf-file include") {
		t.Fatalf("expected valid include, got errors=%v", validation.Errors)
	}
}

func TestValidateExtensionsUserGoDirWarnsAndPartialOverrideNeedsNoManifest(t *testing.T) {
	paths := newValidationPaths(t)
	createValidToolExtension(t, paths.ToolsDir, "claude")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude", "go", "README.md"), "ignored\n")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude", "templates", "custom.json"), "{}\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Warnings, "go/ handlers are ignored") {
		t.Fatalf("expected go/ warning, got warnings=%v", validation.Warnings)
	}
	if containsText(validation.Warnings, "missing spec.yaml in user extension") {
		t.Fatalf("partial override should not warn about missing spec.yaml, warnings=%v", validation.Warnings)
	}
	if len(validation.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", validation.Errors)
	}
}

// Only commands/host/ contributes verbs, and the whole tree is kept out of the
// build context, so a misspelled or unsupported subdirectory ships nothing
// anywhere. Warning is the only way the author or the user finds out, which
// also covers an extension written against a newer enclave.
func TestValidateExtensionsUnsupportedCommandsSubdirWarns(t *testing.T) {
	paths := newValidationPaths(t)
	createValidToolExtension(t, paths.ToolsDir, "claude")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude",
		model.CommandsDirName, model.CommandsHostDirName, "vnc-viewer"), "#!/bin/sh\n")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude",
		model.CommandsDirName, model.CommandsSessionDirName, "in-session"), "#!/bin/sh\n")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude",
		model.CommandsDirName, "hosts", "typo"), "#!/bin/sh\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	for _, want := range []string{"ignoring commands/session", "ignoring commands/hosts"} {
		if !containsText(validation.Warnings, want) {
			t.Fatalf("expected %q, got warnings=%v", want, validation.Warnings)
		}
	}
	if containsText(validation.Warnings, "ignoring commands/host ") {
		t.Fatalf("commands/host is the supported directory, warnings=%v", validation.Warnings)
	}
	if len(validation.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", validation.Errors)
	}
}

func TestValidateExtensionsCommandsEntryNameOnOneLine(t *testing.T) {
	paths := newValidationPaths(t)
	createValidToolExtension(t, paths.ToolsDir, "claude")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude",
		model.CommandsDirName, "unused\x1b[2K\rrow\nnext", "x"), "#!/bin/sh\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Warnings, "ignoring commands/unused?[2K?row?next (") {
		t.Fatalf("warnings = %q", validation.Warnings)
	}
	for _, warning := range validation.Warnings {
		if strings.ContainsAny(warning, "\n\r\x1b") {
			t.Errorf("warning carries control characters: %q", warning)
		}
	}
}

// A tool extension with only commands/host/ is the supported layout and must
// stay silent, so the warning above cannot become background noise.
func TestValidateExtensionsHostCommandsOnlyIsQuiet(t *testing.T) {
	paths := newValidationPaths(t)
	createValidToolExtension(t, paths.ToolsDir, "claude")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude",
		model.CommandsDirName, model.CommandsHostDirName, "vnc-viewer"), "#!/bin/sh\n")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude",
		model.CommandsDirName, model.CommandsHostDirName, "README.md"), "# not a command\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if containsText(validation.Warnings, "ignoring commands/") {
		t.Fatalf("supported layout should warn about nothing, warnings=%v", validation.Warnings)
	}
}

func TestValidateExtensionsUserOnlyToolMissingSpecWarnsAndSkips(t *testing.T) {
	paths := newValidationPaths(t)
	// A user-only tool directory that exists but never got a spec.yaml (for
	// example, a leftover README from a partial/abandoned override) should be
	// skipped with a warning rather than validated.
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "my-tool", "README.md"), "not a spec\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Warnings, "tool \"my-tool\": missing spec.yaml in user extension (skipping)") {
		t.Fatalf("expected missing spec warning, got warnings=%v", validation.Warnings)
	}
	if len(validation.Errors) != 0 {
		t.Fatalf("expected no errors, got %v", validation.Errors)
	}
}

func TestValidateExtensionsBuiltinToolMissingSpecErrors(t *testing.T) {
	paths := newValidationPaths(t)
	// A builtin tool directory with supporting files but no spec.yaml at all.
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "broken", model.InstallScriptFilename), "#!/usr/bin/env bash\n")
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "broken", model.AllowlistFilename), "server=/example.com/8.8.8.8\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Errors, "tool \"broken\": missing spec.yaml") {
		t.Fatalf("expected missing spec.yaml error, got errors=%v", validation.Errors)
	}
}

func TestValidateExtensionsBuiltinToolBadIdentityErrors(t *testing.T) {
	paths := newValidationPaths(t)
	// spec.yaml's name field does not match its directory name.
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", SpecFilename), toolSpecYAML("wrong-name"))
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", model.InstallScriptFilename), "#!/usr/bin/env bash\n")
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", model.AllowlistFilename), "server=/example.com/8.8.8.8\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Errors, "invalid spec.yaml") {
		t.Fatalf("expected invalid spec.yaml identity error, got errors=%v", validation.Errors)
	}
}

func TestValidateExtensionsBuiltinToolBadIdentityReportedOnce(t *testing.T) {
	paths := newValidationPaths(t)
	// A tool whose spec.yaml name mismatches its directory fails to load as both
	// a model.Extension and a model.Profile — both call LoadSpec, which surfaces
	// the same identity error. It must be reported exactly once, not per load.
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", SpecFilename), toolSpecYAML("wrong-name"))
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", model.InstallScriptFilename), "#!/usr/bin/env bash\n")
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", model.AllowlistFilename), "server=/example.com/8.8.8.8\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	invalidCount := 0
	for _, e := range validation.Errors {
		if strings.Contains(e, "invalid spec.yaml") {
			invalidCount++
		}
	}
	if invalidCount != 1 {
		t.Fatalf("expected identity mismatch reported exactly once, got %d: %v", invalidCount, validation.Errors)
	}
}

func TestValidateExtensionsBuiltinToolBadSettingsErrors(t *testing.T) {
	paths := newValidationPaths(t)
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", SpecFilename), `
schemaVersion: "1"
kind: sandbox
name: claude
sandbox:
  entrypoint: { run: [claude] }
  settingsFile: claude-settings.json
`)
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", model.InstallScriptFilename), "#!/usr/bin/env bash\n")
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", model.AllowlistFilename), "server=/example.com/8.8.8.8\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Errors, "settings_target set without settings_file") &&
		!containsText(validation.Errors, "settings_file set without settings_target") {
		t.Fatalf("expected settings_file/settings_target mismatch error, got errors=%v", validation.Errors)
	}
}

func TestValidateExtensionsBuiltinToolMissingSettingsTemplateErrors(t *testing.T) {
	paths := newValidationPaths(t)
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", SpecFilename), `
schemaVersion: "1"
kind: sandbox
name: claude
sandbox:
  entrypoint: { run: [claude] }
  settingsFile: claude-settings.json
  settingsTarget: .claude/settings.json
`)
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", model.InstallScriptFilename), "#!/usr/bin/env bash\n")
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "claude", model.AllowlistFilename), "server=/example.com/8.8.8.8\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Errors, "missing template") {
		t.Fatalf("expected missing template error, got errors=%v", validation.Errors)
	}
}

func TestValidateExtensionsBuiltinFeatureMissingSpecErrors(t *testing.T) {
	paths := newValidationPaths(t)
	writeValidationFile(t, filepath.Join(paths.FeaturesDir, "broken-feature", model.InstallScriptFilename), "#!/usr/bin/env bash\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Errors, "feature \"broken-feature\": missing spec.yaml") {
		t.Fatalf("expected missing spec.yaml error, got errors=%v", validation.Errors)
	}
}

func TestValidateExtensionsBuiltinFeatureBadIdentityErrors(t *testing.T) {
	paths := newValidationPaths(t)
	writeValidationFile(t, filepath.Join(paths.FeaturesDir, "devtools", SpecFilename), `
schemaVersion: "1"
kind: mixin
name: wrong-name
`)

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if !containsText(validation.Errors, "feature \"devtools\": invalid spec.yaml") {
		t.Fatalf("expected invalid spec.yaml identity error, got errors=%v", validation.Errors)
	}
}

func TestValidateExtensionsSkipsDotDirectories(t *testing.T) {
	paths := newValidationPaths(t)
	writeValidationFile(t, filepath.Join(paths.UserFeaturesDir, ".incoming-99", "foo", SpecFilename), `{"schemaVersion":"1","kind":"mixin","name":"foo"}`)

	result, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if len(result.Errors) != 0 || len(result.Warnings) != 0 {
		t.Fatalf("expected no findings for a dot directory, got %+v", result)
	}
}

// TestValidateExtensionDirReportsOnlyThatDirectory covers what the extension
// installer needs: the staged copy it just wrote is validated, and nothing
// beside it is — not a built-in, and not another directory in the same root.
func TestValidateExtensionDirReportsOnlyThatDirectory(t *testing.T) {
	paths := newValidationPaths(t)
	writeValidationFile(t, filepath.Join(paths.UserFeaturesDir, "broken", SpecFilename), "schemaVersion: \"1\"\nkind: mixin\nname: mismatched\n")
	writeValidationFile(t, filepath.Join(paths.UserFeaturesDir, "sound", SpecFilename), "schemaVersion: \"1\"\nkind: mixin\nname: sound\n")

	result := ValidateExtensionDir(filepath.Join(paths.UserFeaturesDir, "broken"), model.KindFeature, paths)
	if len(result.Errors) != 1 || !containsText(result.Errors, "feature \"broken\"") {
		t.Fatalf("expected exactly one error for the named directory, got %+v", result)
	}

	result = ValidateExtensionDir(filepath.Join(paths.UserFeaturesDir, "sound"), model.KindFeature, paths)
	if len(result.Errors) != 0 || len(result.Warnings) != 0 {
		t.Fatalf("expected no findings for a valid directory, got %+v", result)
	}
}

// TestValidateExtensionDirValidatesShadowingOverride covers a staged install
// that shadows a built-in: no built-in pass runs beside it, so an invalid spec
// has to be caught here.
func TestValidateExtensionDirValidatesShadowingOverride(t *testing.T) {
	paths := newValidationPaths(t)
	createValidToolExtension(t, paths.ToolsDir, "claude")
	writeValidationFile(t, filepath.Join(paths.UserToolsDir, "claude", SpecFilename), toolSpecYAML("wrong-name"))

	result := ValidateExtensionDir(filepath.Join(paths.UserToolsDir, "claude"), model.KindTool, paths)
	if !containsText(result.Errors, "tool \"claude\": invalid spec.yaml") {
		t.Fatalf("expected the shadowing override's spec to be validated, got %+v", result)
	}
}

// TestValidateExtensionsRealTreeHasZeroErrors ensures every built-in tool and
// feature manifest validates cleanly.
func TestValidateExtensionsRealTreeHasZeroErrors(t *testing.T) {
	paths := realRepoPaths(t)

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if len(validation.Errors) != 0 {
		t.Fatalf("expected zero errors validating the real extensions/ tree, got: %v", validation.Errors)
	}
}

func newValidationPaths(t *testing.T) model.Paths {
	t.Helper()
	tmp := t.TempDir()
	paths := testValidationPaths(tmp)
	ensureValidationDirs(t, paths)
	return paths
}

func testValidationPaths(root string) model.Paths {
	return model.Paths{
		ToolsDir:                 filepath.Join(root, "extensions", "tools"),
		FeaturesDir:              filepath.Join(root, "extensions", "features"),
		UserToolsDir:             filepath.Join(root, ".enclave", "extensions", "tools"),
		UserFeaturesDir:          filepath.Join(root, ".enclave", "extensions", "features"),
		UserCommandExtensionsDir: filepath.Join(root, ".enclave", "extensions", "commands"),
		AllowlistsDir:            filepath.Join(root, "runtime-assets", "gateway-allowlists"),
		ExtensionsDir:            filepath.Join(root, "extensions"),
		UserExtensionsDir:        filepath.Join(root, ".enclave", "extensions"),
	}
}

func ensureValidationDirs(t *testing.T, paths model.Paths) {
	t.Helper()
	dirs := []string{
		paths.ToolsDir,
		paths.FeaturesDir,
		paths.UserToolsDir,
		paths.UserFeaturesDir,
		paths.AllowlistsDir,
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
}

func toolSpecYAML(name string) string {
	return "schemaVersion: \"1\"\nkind: sandbox\nname: " + name + "\n"
}

func createValidToolExtension(t *testing.T, toolsDir string, name string) {
	t.Helper()
	writeValidationFile(t, filepath.Join(toolsDir, name, SpecFilename), toolSpecYAML(name))
	writeValidationFile(t, filepath.Join(toolsDir, name, model.InstallScriptFilename), "#!/usr/bin/env bash\n")
	writeValidationFile(t, filepath.Join(toolsDir, name, model.AllowlistFilename), "server=/example.com/8.8.8.8\n")
}

func writeValidationFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	mode := os.FileMode(0o644)
	if strings.HasSuffix(path, ".sh") {
		mode = 0o755
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func containsText(items []string, want string) bool {
	for _, item := range items {
		if strings.Contains(item, want) {
			return true
		}
	}
	return false
}

// A directory whose name has a non-printable character is not an extension: it
// is neither listed nor loaded nor validated, so its name and the paths below
// it never reach a message. usercmd discovery reports it.
func TestExtensionDirWithControlCharactersIsSkipped(t *testing.T) {
	paths := newValidationPaths(t)
	name := "demo\n  next row"
	writeValidationFile(t, filepath.Join(paths.UserFeaturesDir, name, SpecFilename),
		"schemaVersion: \"2\"\nkind: mixin\nname: demo\n")
	writeValidationFile(t, filepath.Join(paths.UserFeaturesDir, "sound", SpecFilename),
		"schemaVersion: \"1\"\nkind: mixin\nname: sound\n")

	validation, err := ValidateExtensions(paths)
	if err != nil {
		t.Fatalf("ValidateExtensions: %v", err)
	}
	if len(validation.Errors) != 0 || len(validation.Warnings) != 0 {
		t.Fatalf("expected no findings, got %+v", validation)
	}
	names, err := ListExtensionDirNames(paths, model.KindFeature)
	if err != nil {
		t.Fatalf("ListExtensionDirNames: %v", err)
	}
	if strings.Join(names, ",") != "sound" {
		t.Errorf("ListExtensionDirNames = %q, want only sound", names)
	}
	if _, userDir := ResolveExtensionDirs(paths, model.KindFeature, name); userDir != "" {
		t.Errorf("ResolveExtensionDirs found %q", userDir)
	}
	if _, err := LoadExtension(paths, model.KindFeature, name); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("LoadExtension error = %v, want not exist", err)
	}

	entries, err := os.ReadDir(paths.UserFeaturesDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var warnings []string
	for _, entry := range entries {
		if warning := ExtensionDirNameWarning(paths.UserFeaturesDir, entry); warning != "" {
			warnings = append(warnings, warning)
		}
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], `demo\n  next row`) || strings.Contains(warnings[0], "\n") {
		t.Errorf("warnings = %q, want one naming the directory on one line", warnings)
	}
}

func TestValidateExtensionsResolvesDefaultSessions(t *testing.T) {
	paths := newValidationPaths(t)
	tool := strings.Replace(strings.Replace(llmToolSpec, "%s", "requires: [llm]\n", 1), "%s", "", 1)
	writeSpec(t, paths.ToolsDir, "demo", tool)
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "demo", model.InstallScriptFilename), "")
	writeValidationFile(t, filepath.Join(paths.ToolsDir, "demo", model.AllowlistFilename), "")
	check := func(want string) {
		t.Helper()
		validation, err := ValidateExtensions(paths)
		if err != nil {
			t.Fatal(err)
		}
		if want == "" && len(validation.Errors) != 0 || want != "" && !containsText(validation.Errors, want) {
			t.Fatalf("want %q, got %v", want, validation.Errors)
		}
	}
	check(`tool "demo": default session: tool "demo" requires "llm", which no installed feature provides`)
	writeSpec(t, paths.FeaturesDir, "llm", llmFeatureSpec)
	check("")
	writeSpec(t, paths.UserFeaturesDir, "same-key", "schemaVersion: \"1\"\nkind: mixin\nname: same-key\ncredentials:\n  sources:\n    llm-key: { env: [LLM_KEY] }\n")
	check(`secret "llm-key" is declared by both`)
}
