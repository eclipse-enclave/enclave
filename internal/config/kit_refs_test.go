// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"enclave/internal/model"
)

func TestDecodeV3SpecReadsKitReferences(t *testing.T) {
	mixin, err := decodeSpecDocument([]byte("schemaVersion: \"3\"\nkind: mixin\nprovides: [llm, \"llm-api@2.1\"]\n"+
		"capabilities:\n"+v3RuntimeEntry), "spec.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if ext, _ := specToExtension(mixin); !reflect.DeepEqual(ext.Provides, []string{"llm", "llm-api@2.1"}) {
		t.Fatalf("provides = %v", ext.Provides)
	}
	workload, err := decodeSpecDocument([]byte("schemaVersion: \"3\"\nkind: workload\nrequires: [llm]\n"+
		"capabilities:\n"+v3RuntimeEntry), "spec.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if profile := specToProfile(workload); !reflect.DeepEqual(profile.Requires, []string{"llm"}) {
		t.Fatalf("requires = %v", profile.Requires)
	}
}

func TestResolveRequiredFeatures(t *testing.T) {
	features := []model.Extension{
		{Name: "one", Provides: []string{"llm", "llm-api@2.1"}},
		{Name: "two", Provides: []string{"other", "shared"}},
		{Name: "three", Provides: []string{"shared"}},
		{Name: "plain"},
	}
	for name, tc := range map[string]struct {
		requires []string
		want     []string
		err      string
	}{
		"none":                          {nil, nil, ""},
		"by name":                       {[]string{"other", "llm"}, []string{"two", "one"}, ""},
		"one feature twice":             {[]string{"llm", "llm-api"}, []string{"one"}, ""},
		"constraint met":                {[]string{"llm-api >= 2.0"}, []string{"one"}, ""},
		"constraint unmet":              {[]string{"llm-api >= 3"}, nil, "do not satisfy: one (llm-api@2.1)"},
		"unversioned provider":          {[]string{"llm >= 1"}, nil, "do not satisfy"},
		"no provider":                   {[]string{"missing"}, nil, "no installed feature provides"},
		"feature name is not a provide": {[]string{"plain"}, nil, "no installed feature provides"},
		"two providers":                 {[]string{"shared"}, nil, "more than one feature provides: two, three"},
		"malformed":                     {[]string{"llm >="}, nil, "requires entry"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ResolveRequiredFeatures(model.Profile{Name: "demo", Requires: tc.requires}, features)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("want error containing %q, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, feature := range got {
				names = append(names, feature.Name)
			}
			if !reflect.DeepEqual(names, tc.want) {
				t.Fatalf("got %v, want %v", names, tc.want)
			}
		})
	}
}

func writeSpec(t *testing.T, root string, name string, spec string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name, SpecFilename), []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}
}

const (
	llmFeatureSpec = "schemaVersion: \"3\"\nkind: mixin\nprovides: [llm]\ncapabilities:\n" +
		"  - type: org.eclipse.enclave/runtime@1\n    config:\n      name: llm\n" +
		"      credentials:\n        sources:\n          llm-key: { env: [LLM_KEY] }\n"
	llmToolSpec = "schemaVersion: \"3\"\nkind: workload\n%scapabilities:\n" +
		"  - type: org.eclipse.enclave/runtime@1\n    config:\n      name: demo\n%s" +
		"      providers:\n        - name: llm\n          credentials: [llm-key]\n"
)

func TestProviderValidationSeesRequiredFeatureCredentials(t *testing.T) {
	ownKey := "      credentials:\n        sources:\n          llm-key: { env: [OTHER_KEY] }\n"
	for name, tc := range map[string]struct {
		requires, credentials string
		feature               bool
		err                   string
	}{
		"required feature declares it": {"requires: [llm]\n", "", true, ""},
		"not required":                 {"", "", true, `credential secret "llm-key" is not declared`},
		"provider missing":             {"requires: [llm]\n", "", false, "no installed feature provides"},
		"declared twice":               {"requires: [llm]\n", ownKey, true, `declared by the tool and by required feature "llm"`},
	} {
		t.Run(name, func(t *testing.T) {
			paths := model.Paths{ToolsDir: t.TempDir(), FeaturesDir: t.TempDir()}
			writeSpec(t, paths.ToolsDir, "demo", strings.Replace(strings.Replace(llmToolSpec, "%s", tc.requires, 1), "%s", tc.credentials, 1))
			if tc.feature {
				writeSpec(t, paths.FeaturesDir, "llm", llmFeatureSpec)
			}
			profile, err := LoadProfile(paths, "demo")
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("want error containing %q, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(profile.Secrets) != 0 || !reflect.DeepEqual(profile.Providers[0].CredentialSecrets, []string{"llm-key"}) {
				t.Fatalf("unexpected profile: %+v", profile)
			}
		})
	}
}

// The tools gave their provider API keys and hosts to the provider features.
// Together with the features they require they must declare what their v1
// originals did.
func TestRequiredProviderFeaturesRestoreTheV1Declarations(t *testing.T) {
	builtin := model.Paths{ToolsDir: builtinSpecKinds[0].root, FeaturesDir: builtinSpecKinds[1].root}
	legacy := model.Paths{ToolsDir: builtinSpecKinds[0].legacy, FeaturesDir: builtinSpecKinds[1].legacy}
	for name, want := range requireProviders {
		t.Run(name, func(t *testing.T) {
			current, err := LoadProfile(builtin, name)
			if err != nil {
				t.Fatal(err)
			}
			previous, err := LoadProfile(legacy, name)
			if err != nil {
				t.Fatal(err)
			}
			required, err := RequiredFeatures(builtin, current)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			merged := maps.Clone(current.Secrets)
			if merged == nil {
				merged = map[string]model.SecretConfig{}
			}
			for _, feature := range required {
				names = append(names, feature.Name)
				secret := providerFeatures[feature.Name]
				if feature.DefaultEnabled {
					t.Fatalf("feature %s is enabled by default", feature.Name)
				}
				if _, ok := current.Secrets[secret]; ok {
					t.Fatalf("the tool still declares %s", secret)
				}
				if _, ok := feature.Secrets[secret]; !ok || len(feature.Secrets) != 1 {
					t.Fatalf("feature %s should declare %s alone: %+v", feature.Name, secret, feature.Secrets)
				}
				if len(feature.AllowedDomains) != 0 || len(feature.EnvVariables) != 0 || len(feature.AptPackages) != 0 {
					t.Fatalf("the feature declares more than the credential: %+v", feature)
				}
				maps.Copy(merged, feature.Secrets)
			}
			if !reflect.DeepEqual(names, want) {
				t.Fatalf("required features = %v, want %v", names, want)
			}
			if !reflect.DeepEqual(merged, previous.Secrets) {
				t.Fatalf("session secrets differ:\n got %+v\nwant %+v", merged, previous.Secrets)
			}
			current.Secrets, previous.Secrets, current.Requires = nil, nil, nil
			if !reflect.DeepEqual(current, previous) {
				t.Fatalf("profile differs beyond its secrets:\n got %+v\nwant %+v", current, previous)
			}
		})
	}
}
