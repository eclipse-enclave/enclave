// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"

	"enclave/internal/config"
	"enclave/internal/extinstall"
	"enclave/internal/model"
)

// extensionControlText is extension-supplied text carrying an ANSI
// control sequence, a carriage return, a line feed and a bidi override.
const extensionControlText = "x\x1b[2K\ry\nz\u202e"

// extensionControlSamples are non-printable runes and sequences that text
// from an extension, or a path naming one, can carry.
var extensionControlSamples = []string{"\x1b[2K", "\x1b]8;;x\x07", "\r", "\t", "\x7f", "\u009b2K", "\u0085", "\u202e", "\u200b", "\u2028"}

// assertPrintableLines fails when out holds a rune that is neither printable
// nor in kept, or other than lines line breaks.
func assertPrintableLines(t *testing.T, out string, kept string, lines int) {
	t.Helper()
	for _, r := range out {
		if !strings.ContainsRune(kept, r) && !unicode.IsPrint(r) {
			t.Fatalf("output contains non-printable rune %U:\n%q", r, out)
		}
	}
	if got := strings.Count(out, "\n"); got != lines {
		t.Errorf("output has %d lines, want %d:\n%q", got, lines, out)
	}
}

// A host command file whose name is not printable is not a verb, so neither
// the listing nor `list --json` reports it.
func TestCommandExtensionListingSkipsHostCommandsWithControlCharacters(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "user", "extensions", "commands")
	dir := filepath.Join(root, "usage")
	writeAppFile(t, filepath.Join(dir, "spec.yaml"), "schemaVersion: \"1\"\nkind: command\nname: usage\n", 0o644)
	writeAppFile(t, filepath.Join(dir, "commands", "host", "usage"), "#!/bin/sh\n", 0o755)
	writeAppFile(t, filepath.Join(dir, "commands", "host", "use\x1b[2K\rage\u202e"), "#!/bin/sh\n", 0o755)
	ctx := NewAppContext(model.Paths{UserCommandExtensionsDir: root}, tmp)

	text := captureStdout(t, func() {
		if code := runCommandExtensions(ctx, nil); code != 0 {
			t.Errorf("exit code = %d", code)
		}
	})
	if text != "✓ usage [host: usage]\n" {
		t.Errorf("listing = %q", text)
	}

	out := captureStdout(t, func() {
		if code := runCommandExtensions(ctx, &extinstall.Request{Kind: model.KindCommand, JSON: true}); code != 0 {
			t.Errorf("exit code = %d", code)
		}
	})
	var decoded struct {
		Extensions []struct {
			HostCommands []string `json:"hostCommands"`
		} `json:"extensions"`
	}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if len(decoded.Extensions) != 1 || !slices.Equal(decoded.Extensions[0].HostCommands, []string{"usage"}) {
		t.Errorf("JSON host commands = %+v, want [usage]", decoded.Extensions)
	}
}

// The tools, features and commands listings append listingSuffix to each
// extension's name.
func TestListingSuffixNeutralizesControlCharacters(t *testing.T) {
	entry := extinstall.Managed{
		Name:         "vnc",
		Origin:       &extinstall.Origin{Source: "acme/kits" + extensionControlText, Commit: "a1b2c3d4e5f6"},
		HostCommands: []string{"vnc" + extensionControlText},
	}
	got := listingSuffix(entry)
	if want := " [acme/kitsx?[2K?y?z?@a1b2c3d] [host: vncx?[2K?y?z?]"; got != want {
		t.Errorf("listingSuffix = %q, want %q", got, want)
	}
	for _, sample := range append(extensionControlSamples, "\n") {
		origin := &extinstall.Origin{Source: "acme" + sample, Commit: "a1b2c3d4e5f6"}
		assertPrintableLines(t, "demo"+listingSuffix(extinstall.Managed{Origin: origin})+"\n", "\n", 1)
	}
}

func TestPrintExtensionLineNeutralizesControlCharacters(t *testing.T) {
	text := captureStdout(t, func() {
		printExtensionLine("foo"+extensionControlText, "user", "A feature"+extensionControlText)
	})
	assertPrintableLines(t, text, "\n", 1)
}

func TestReportExtensionResultsNeutralizesControlCharacters(t *testing.T) {
	results := []extinstall.ActionResult{{
		Name:   "foo" + extensionControlText,
		Action: extinstall.ActionFailed,
		Error:  "invalid value" + extensionControlText,
	}}
	runErr := errors.New("git fetch: fatal: first line\nremote: second\x1b[2K line\r")
	_, stderr := captureOutput(t, func() {
		if code := reportExtensionResults(extinstall.Request{Kind: model.KindFeature}, results, runErr); code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
	})
	assertPrintableLines(t, stderr, "\n", 4)
	// The name stays on the line it labels; a multi-line message keeps its
	// lines.
	if !strings.Contains(stderr, "foox?[2K?y?z?: invalid valuex?[2K?y\nz?") {
		t.Errorf("failed result is not reported with its name:\n%q", stderr)
	}
	if !strings.Contains(stderr, "fatal: first line\nremote: second?[2K line") {
		t.Errorf("multi-line error lost its line structure:\n%q", stderr)
	}
}

func TestValidateExtensionsPrintsFileNamesOnOneLine(t *testing.T) {
	tmp := t.TempDir()
	user := filepath.Join(tmp, "user", "extensions")
	paths := model.Paths{
		ToolsDir:                 filepath.Join(tmp, "app", "extensions", "tools"),
		FeaturesDir:              filepath.Join(tmp, "app", "extensions", "features"),
		ExtensionsDir:            filepath.Join(tmp, "app", "extensions"),
		UserExtensionsDir:        user,
		UserToolsDir:             filepath.Join(user, "tools"),
		UserFeaturesDir:          filepath.Join(user, "features"),
		UserCommandExtensionsDir: filepath.Join(user, "commands"),
	}
	for _, builtin := range []string{paths.ToolsDir, paths.FeaturesDir} {
		if err := os.MkdirAll(builtin, 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	dir := filepath.Join(paths.UserFeaturesDir, "demo")
	writeAppFile(t, filepath.Join(dir, "spec.yaml"), "schemaVersion: \"1\"\nkind: mixin\nname: demo\n", 0o644)
	writeAppFile(t, filepath.Join(dir, "install.sh"), "#!/bin/sh\n", 0o755)
	writeAppFile(t, filepath.Join(dir, "commands", "unused\x1b[2K\rrow", "x"), "#!/bin/sh\n", 0o755)
	writeAppFile(t, filepath.Join(dir, "files", "stray\n  next row"), "x\n", 0o644)
	ctx := NewAppContext(paths, tmp)

	stdout, stderr := captureOutput(t, func() {
		if code := runValidateExtensions(ctx); code != 0 {
			t.Errorf("exit code = %d", code)
		}
	})
	out := stdout + stderr
	// One ok line and two warnings: no file name starts a line of its own.
	assertPrintableLines(t, out, "\n", 3)
	for _, want := range []string{"ignoring commands/unused?[2K?row (", "files/stray?  next row is not a recognized"} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
}

func TestWarningsPrintAsOnePrintableLineEach(t *testing.T) {
	for _, sample := range append(extensionControlSamples, "\n") {
		t.Run(fmt.Sprintf("%q", sample), func(t *testing.T) {
			_, stderr := captureOutput(t, func() {
				printWarnings([]string{"user command " + sample + "x is shadowed", "second"})
			})
			assertPrintableLines(t, stderr, "\n", 2)
		})
	}
}

func TestReportExtensionValidationPrintsMessagesAsPrintableText(t *testing.T) {
	for _, sample := range extensionControlSamples {
		t.Run(fmt.Sprintf("%q", sample), func(t *testing.T) {
			validation := config.ExtensionValidation{
				Warnings: []string{"feature \"demo\": ignoring files/x" + sample + "y"},
				Errors:   []string{"feature \"demo\": invalid spec.yaml: line 3:" + sample + "\n  in mapping"},
			}
			stdout, stderr := captureOutput(t, func() {
				if code := reportExtensionValidation(validation); code != 1 {
					t.Errorf("exit code = %d, want 1", code)
				}
			})
			// The error keeps its own line break, and tabs stay.
			assertPrintableLines(t, stdout+stderr, "\n\t", 3)
		})
	}
}
