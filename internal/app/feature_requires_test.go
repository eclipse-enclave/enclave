// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"enclave/internal/config"
	"enclave/internal/model"
)

func writeRequiresSpec(t *testing.T, root string, name string, spec string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name, "spec.yaml"), []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}
}

func requiresFeatureSpec(name string, extra string) string {
	return "schemaVersion: \"3\"\nkind: mixin\nprovides: [" + name + "-api]\ncapabilities:\n" +
		"  - type: org.eclipse.enclave/runtime@1\n    config:\n      name: " + name + "\n" + extra
}

func TestResolveSessionAddsRequiredFeatures(t *testing.T) {
	paths := model.Paths{FeaturesDir: t.TempDir()}
	writeRequiresSpec(t, paths.FeaturesDir, "llm", requiresFeatureSpec("llm", "      selectable: false\n"))
	writeRequiresSpec(t, paths.FeaturesDir, "heavy", requiresFeatureSpec("heavy", "      defaultEnabled: false\n      aptPackages: [jq]\n"))
	writeRequiresSpec(t, paths.FeaturesDir, "hidden", requiresFeatureSpec("hidden", "      selectable: false\n      aptPackages: [jq]\n"))
	writeRequiresSpec(t, paths.FeaturesDir, "other", requiresFeatureSpec("other", "      selectable: false\n"))

	for name, tc := range map[string]struct {
		build    model.BuildOptions
		requires []string
		want     []string
		err      string
	}{
		"nothing required":        {model.BuildOptions{}, nil, nil, ""},
		"added to an empty set":   {model.BuildOptions{}, []string{"llm-api"}, []string{"llm"}, ""},
		"holds under slim":        {model.BuildOptions{Slim: true}, []string{"llm-api"}, []string{"llm"}, ""},
		"two, in feature order":   {model.BuildOptions{Slim: true}, []string{"other-api", "llm-api"}, []string{"llm", "other"}, ""},
		"holds against removal":   {model.BuildOptions{Features: []string{"heavy", "-llm"}}, []string{"llm-api"}, []string{"heavy", "llm"}, ""},
		"all skips providers":     {model.BuildOptions{Features: []string{"all"}}, nil, []string{"heavy"}, ""},
		"all plus requirement":    {model.BuildOptions{Features: []string{"all"}}, []string{"llm-api"}, []string{"heavy", "llm"}, ""},
		"build steps, unselected": {model.BuildOptions{}, []string{"heavy-api"}, []string{"heavy"}, ""},
		"build steps, selected":   {model.BuildOptions{Features: []string{"heavy"}}, []string{"heavy-api"}, []string{"heavy"}, ""},
		"build steps, hidden":     {model.BuildOptions{}, []string{"hidden-api"}, []string{"hidden"}, ""},
		"no provider":             {model.BuildOptions{}, []string{"missing"}, nil, "no installed feature provides"},
	} {
		t.Run(name, func(t *testing.T) {
			selection, err := resolveFeatureSelection(paths, tc.build)
			if err != nil {
				t.Fatal(err)
			}
			session, err := selection.resolveSession(paths, model.Profile{Name: "demo", Requires: tc.requires})
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("want error containing %q, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := featureNameList(session.Features); !reflect.DeepEqual(got, append([]string{}, tc.want...)) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			// The selection itself, and so the recorded provenance, is the user's.
			for _, feature := range selection.enabled {
				if !slices.Contains(tc.build.Features, feature.Name) && !slices.Contains(tc.build.Features, "all") {
					t.Fatalf("required feature leaked into the selection: %v", selection.enabledNames())
				}
			}
		})
	}
}

func TestProviderFeatureSelection(t *testing.T) {
	paths := model.Paths{FeaturesDir: t.TempDir()}
	writeRequiresSpec(t, paths.FeaturesDir, "llm", requiresFeatureSpec("llm", "      selectable: false\n"))
	for _, request := range []string{"llm", "+llm", "-llm", "all"} {
		t.Run(request, func(t *testing.T) {
			opts := model.Options{BuildOptions: model.BuildOptions{Features: []string{request}}}
			build, warnings, err := normalizeConfiguredBuildOptions(paths, opts, model.SourceCLI)
			if request == "llm" || request == "+llm" {
				if err == nil || !strings.Contains(err.Error(), `feature "llm" cannot be selected`) || !strings.Contains(err.Error(), "requires") {
					t.Fatalf("expected selection error explaining requires, got %v", err)
				}
				return
			}
			if err != nil || len(warnings) != 0 || len(build.Features) != 0 {
				t.Fatalf("features = %v, warnings = %v, error = %v", build.Features, warnings, err)
			}
		})
	}
}

func TestRunFeaturesMarksProviderFeatures(t *testing.T) {
	paths := model.Paths{FeaturesDir: t.TempDir()}
	writeRequiresSpec(t, paths.FeaturesDir, "llm", requiresFeatureSpec("llm", "      selectable: false\n"))
	writeRequiresSpec(t, paths.FeaturesDir, "heavy", requiresFeatureSpec("heavy", "      defaultEnabled: false\n      aptPackages: [jq]\n"))
	for _, selection := range [][]string{nil, {"all"}, {"+llm"}} {
		opts := config.DefaultOptions()
		opts.Features = selection
		opts.Sources = model.DefaultOptionSources()
		text := captureStdout(t, func() { runFeatures(NewAppContext(paths, t.TempDir()), nil, opts, opts.Sources) })
		if want := "- llm (added by tools that require it)"; !strings.Contains(text, want) {
			t.Fatalf("%v: listing lacks %q:\n%s", selection, want, text)
		}
		if strings.Contains(text, "- heavy") {
			t.Fatalf("%v: a selectable feature is listed as required only:\n%s", selection, text)
		}
	}
}
