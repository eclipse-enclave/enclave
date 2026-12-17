// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package extinstall

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"enclave/internal/config"
)

// controlSamples are the kinds of non-printable text an extension's files can
// carry: ANSI control sequences, line and column movement, and the Unicode
// format characters that reorder or hide what follows them.
var controlSamples = []string{
	"\x1b[2K",            // CSI erase line
	"\x1b[1A",            // CSI cursor up
	"\x1b]8;;x\x07",      // OSC hyperlink ended by BEL
	"\x1b]0;title\x1b\\", // OSC ended by ST
	"\r",
	"\n",
	"\t",
	"\x7f",
	"\u009b2K", // C1 CSI
	"\u0085",   // C1 NEL
	"\u202e",   // right-to-left override
	"\u2066",   // left-to-right isolate
	"\u200f",   // right-to-left mark
	"\u200b",   // zero-width space
	"\u2028",   // line separator
}

// assertTerminalText fails when plain narration (Style{} adds no color) holds
// anything but printable runes and the line breaks the narration itself
// writes.
func assertTerminalText(t *testing.T, out string) {
	t.Helper()
	for _, r := range out {
		if r != '\n' && !unicode.IsPrint(r) {
			t.Fatalf("narration contains non-printable rune %U:\n%q", r, out)
		}
	}
}

func forEachSample(t *testing.T, fn func(t *testing.T, sample string)) {
	t.Helper()
	for _, sample := range controlSamples {
		t.Run(fmt.Sprintf("%q", sample), func(t *testing.T) { fn(t, sample) })
	}
}

func TestRenderNeutralizesControlCharactersInValues(t *testing.T) {
	forEachSample(t, func(t *testing.T, sample string) {
		caps := capabilities{
			Spec: config.SpecSummary{
				EnvironmentVars:    []string{"FOO=a" + sample + "b"},
				EntrypointOverride: "run" + sample + "me",
				ContinueArgs:       "--continue" + sample,
			},
			HostCommands:        []string{"vnc" + sample + "viewer"},
			AllowlistDirectives: []string{"conf-file=/etc/x" + sample},
			AllowDomains:        []string{"api" + sample + ".example.com"},
			Skills:              []string{"review" + sample},
		}
		var out bytes.Buffer
		caps.render(&out, Style{}, "acme/kits"+sample)
		rendered := out.String()
		assertTerminalText(t, rendered)

		// The host-commands row stays the first row after the source and the
		// name stays on it, whatever the name carries.
		lines := strings.Split(rendered, "\n")
		if len(lines) < 2 || !strings.HasPrefix(lines[1], bodyIndent+"host commands") || !strings.Contains(lines[1], "vnc") {
			t.Errorf("host commands row moved or lost its name:\n%s", rendered)
		}
	})
}

func TestNarrationNeutralizesControlCharacters(t *testing.T) {
	forEachSample(t, func(t *testing.T, sample string) {
		var out bytes.Buffer
		env := Env{Narration: &out}
		env.section("foo"+sample, "feature @ a1b2c3d"+sample)
		env.outcome(markWarn, "", "%s", "warning"+sample)
		env.outcome(markOK, "", "installed at %s", "/home/x/foo"+sample)
		env.note("host command(s) no longer resolve: %s", "verb"+sample)
		env.unchanged("bar"+sample, "up to date at %s", "a1b2c3d")
		assertTerminalText(t, out.String())
		if got := strings.Count(out.String(), "\n"); got != 7 {
			t.Errorf("narration has %d lines, want 7:\n%s", got, out.String())
		}
	})
}

func TestRenderUpdateNeutralizesControlCharacters(t *testing.T) {
	forEachSample(t, func(t *testing.T, sample string) {
		var out bytes.Buffer
		env := Env{Narration: &out}
		changes := []changedFile{
			{Path: "commands/host/vnc" + sample + "viewer", Status: "added"},
			{Path: "install.sh" + sample, Status: "modified"},
		}
		before := capabilities{}
		after := capabilities{
			Spec:                config.SpecSummary{EnvironmentVars: []string{"FOO=a" + sample}},
			HostCommands:        []string{"vnc" + sample + "viewer"},
			AllowlistDirectives: []string{"conf-file=/etc/x" + sample},
		}
		renderUpdate(env, changes, before, after)
		rendered := out.String()
		assertTerminalText(t, rendered)
		if !strings.Contains(rendered, "added    commands/host/vnc") {
			t.Errorf("changed-file row lost its path:\n%s", rendered)
		}
		for _, line := range strings.Split(rendered, "\n") {
			if strings.Contains(line, "adds host command vnc") && !strings.Contains(line, "runs on your host outside the sandbox") {
				t.Errorf("host command and its note are split across lines:\n%s", rendered)
			}
		}
	})
}

// TestAddAndUpdateNarrateExtensionTextAsPrintableText drives the whole flow
// with a fetched extension whose spec values and allowlist lines carry ANSI
// control sequences, carriage returns and bidi controls.
func TestAddAndUpdateNarrateExtensionTextAsPrintableText(t *testing.T) {
	files := fooRepoFiles()
	files["extensions/features/foo/spec.yaml"] = fooFeatureSpec +
		"environment:\n  variables:\n    FOO: \"a\\x1b[31m\\rb\\u202ec\"\n"
	files["extensions/features/foo/gateway-allowlist.conf"] = "conf-file=/etc/x\x1b[1A\x1b[2K\rhidden\n"
	fetcher := newFakeFetcher(t, "a1b2c3d4", files)
	env, out := testEnv(t, fetcher, "")

	results, err := Add(context.Background(), env, addRequest())
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if len(results) != 1 || results[0].Action != ActionInstalled {
		t.Fatalf("results = %s", fmtResults(results))
	}
	added := out.String()
	assertTerminalText(t, added)
	for _, want := range []string{"FOO=a?[31m?b?c", "conf-file=/etc/x?[1A?[2K?hidden"} {
		if !strings.Contains(added, want) {
			t.Errorf("summary is missing %q:\n%s", want, added)
		}
	}

	next := fooRepoFiles()
	next["extensions/features/foo/spec.yaml"] = fooFeatureSpec +
		"environment:\n  variables:\n    FOO: \"d\\x1b[1A\\x1b[2Ke\"\n"
	env.Fetcher = newFakeFetcher(t, "b2c3d4e5", next)
	updateOut := &bytesBuffer{}
	env.Narration = updateOut

	results, err = Update(context.Background(), env, updateRequest())
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if len(results) != 1 || results[0].Action != ActionUpdated {
		t.Fatalf("results = %s", fmtResults(results))
	}
	updated := updateOut.String()
	assertTerminalText(t, updated)
	if !strings.Contains(updated, "FOO=d?[1A?[2Ke") {
		t.Errorf("update narration does not show the new value with its controls replaced:\n%s", updated)
	}
}

// refused is the first entry the installer refuses: for a file below a
// directory whose name is not printable, the directory.
var fileNamesWithControls = []struct{ path, refused string }{
	{"commands/host/vnc\x1b[2K\rviewer", "commands/host/vnc\x1b[2K\rviewer"},
	{"commands/host/vnc\x9bviewer", "commands/host/vnc\x9bviewer"},
	{"files/stray\n  host commands     none", "files/stray\n  host commands     none"},
	{"docs\u202e/readme", "docs\u202e"},
}

func TestAddRefusesFileNamesWithControlCharacters(t *testing.T) {
	for _, tc := range fileNamesWithControls {
		t.Run(fmt.Sprintf("%q", tc.path), func(t *testing.T) {
			files := fooRepoFiles()
			files["extensions/features/foo/"+tc.path] = "#!/bin/sh\n"
			env, out := testEnv(t, newFakeFetcher(t, "a1b2c3d4", files), "")

			results, err := Add(context.Background(), env, addRequest())
			if err != nil {
				t.Fatalf("Add: %v", err)
			}
			if len(results) != 1 || results[0].Action != ActionFailed {
				t.Fatalf("results = %s", fmtResults(results))
			}
			if want := fmt.Sprintf("refusing %q: file names must be valid UTF-8 and contain only printable Unicode characters", tc.refused); !strings.Contains(results[0].Error, want) {
				t.Errorf("error = %q, want it to contain %q", results[0].Error, want)
			}
			assertTerminalText(t, out.String())
			if _, statErr := os.Stat(filepath.Join(env.Paths.UserFeaturesDir, "foo")); !os.IsNotExist(statErr) {
				t.Errorf("extension was installed: %v", statErr)
			}
		})
	}
}

func TestUpdateRefusesFileNamesWithControlCharacters(t *testing.T) {
	for _, tc := range fileNamesWithControls {
		t.Run(fmt.Sprintf("%q", tc.path), func(t *testing.T) {
			env, _ := testEnv(t, newFakeFetcher(t, "a1b2c3d4", fooRepoFiles()), "")
			installFoo(t, env)

			next := fooRepoFiles()
			next["extensions/features/foo/"+tc.path] = "#!/bin/sh\n"
			env.Fetcher = newFakeFetcher(t, "b2c3d4e5", next)
			updateOut := &bytesBuffer{}
			env.Narration = updateOut

			results, err := Update(context.Background(), env, updateRequest())
			if err != nil {
				t.Fatalf("Update: %v", err)
			}
			if len(results) != 1 || results[0].Action != ActionFailed {
				t.Fatalf("results = %s", fmtResults(results))
			}
			if want := fmt.Sprintf("refusing %q: file names must be valid UTF-8 and contain only printable Unicode characters", tc.refused); !strings.Contains(results[0].Error, want) {
				t.Errorf("error = %q, want it to contain %q", results[0].Error, want)
			}
			assertTerminalText(t, updateOut.String())
			installed := filepath.Join(env.Paths.UserFeaturesDir, "foo")
			if _, statErr := os.Stat(filepath.Join(installed, "install.sh")); statErr != nil {
				t.Errorf("installed extension is gone: %v", statErr)
			}
			if _, statErr := os.Lstat(filepath.Join(installed, tc.refused)); !os.IsNotExist(statErr) {
				t.Errorf("refused update reached the installed extension: %v", statErr)
			}
		})
	}
}

func TestAddListsRepositoryRootNameAsPrintableText(t *testing.T) {
	forEachSample(t, func(t *testing.T, sample string) {
		files := fooRepoFiles()
		files["spec.yaml"] = fmt.Sprintf("schemaVersion: \"1\"\nkind: mixin\nname: %q\n", "root"+sample+"name")
		env, out := testEnv(t, newFakeFetcher(t, "a1b2c3d4", files), "")

		_, err := Add(context.Background(), env, addRequest())
		if err == nil || !strings.Contains(err.Error(), "pass --name or --all") {
			t.Fatalf("Add error = %v, want the several-extensions refusal", err)
		}
		listed := out.String()
		assertTerminalText(t, listed)
		if !strings.Contains(listed, "Found 2 feature extensions") || !strings.Contains(listed, " foo\n") {
			t.Errorf("listing does not show both extensions:\n%s", listed)
		}
		if !hasLineWith(listed, "root", "name") {
			t.Errorf("listing does not show the root extension's name on one line:\n%s", listed)
		}
	})
}

// hasLineWith reports whether one line of out contains first followed by last.
func hasLineWith(out, first, last string) bool {
	for _, line := range strings.Split(out, "\n") {
		if i := strings.Index(line, first); i >= 0 && strings.Contains(line[i:], last) {
			return true
		}
	}
	return false
}

// Host command names become verbs and are listed in the summary, so one that
// prints as blank, though Unicode classes it as printable, is refused too.
func TestAddRefusesHostCommandNamesThatPrintBlank(t *testing.T) {
	for _, blank := range []string{"\u115f", "\u1160", "\u2800", "\u3164", "\uffa0"} {
		t.Run(fmt.Sprintf("%U", []rune(blank)[0]), func(t *testing.T) {
			rel := "commands/host/vnc" + blank
			files := fooRepoFiles()
			files["extensions/features/foo/"+rel] = "#!/bin/sh\n"
			env, out := testEnv(t, newFakeFetcher(t, "a1b2c3d4", files), "")

			results, err := Add(context.Background(), env, addRequest())
			if err != nil {
				t.Fatalf("Add: %v", err)
			}
			if len(results) != 1 || results[0].Action != ActionFailed {
				t.Fatalf("results = %s", fmtResults(results))
			}
			if want := fmt.Sprintf("refusing %+q: host command names may not contain blank characters", rel); !strings.Contains(results[0].Error, want) {
				t.Errorf("error = %q, want it to contain %q", results[0].Error, want)
			}
			if strings.Contains(out.String(), blank) {
				t.Errorf("narration shows the name:\n%s", out.String())
			}
		})
	}
}
