// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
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

const mixinRuntime = `schemaVersion: "3"
kind: mixin
capabilities:
  - type: org.eclipse.enclave/runtime@1
    config:
      name: quillriver
`

const apiKeyCredential = `  - type: com.docker.sandbox/credential@1
    optional: true
    config:
      service: quillriver-key
      phase: [runtime]
      apiKey:
        name: QUILLRIVER_TOKEN
        proxyManaged: true
`

const apiKeyInject = `        inject:
          - {domain: api.example.com, header: x-quill, format: "Bearer %s"}
          - {domain: upload.example.com, header: x-quill, format: "Bearer %s"}
`

const apiKeyPolicy = `  - type: com.docker.sandbox/network-policy@1
    config:
      runtime:
        allow: [upload.example.com, api.example.com]
`

const apiKeyMixin = mixinRuntime + apiKeyCredential + apiKeyInject + apiKeyPolicy

func TestAPIKeyCredentialBindsFromSpec(t *testing.T) {
	paths := model.Paths{FeaturesDir: t.TempDir()}
	writeSpec(t, paths.FeaturesDir, "quillriver", apiKeyMixin)
	ext, err := loadSpecExtension(paths, "quillriver", KindMixin)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]model.SecretConfig{
		"quillriver-key": {
			EnvVars: []string{"QUILLRIVER_TOKEN"},
			Release: &model.SecretReleaseConfig{HTTP: &model.HTTPSecretReleaseConfig{
				Hosts:  []string{"api.example.com", "upload.example.com"},
				Header: "x-quill",
				Format: "Bearer %s",
			}},
		},
	}
	if !reflect.DeepEqual(ext.Secrets, want) || len(ext.AllowedDomains) != 0 {
		t.Fatalf("got secrets %+v and allowed domains %v, want %+v and no extra domains", ext.Secrets, ext.AllowedDomains, want)
	}
}

func TestAPIKeyCredentialRejectsUnmappedFields(t *testing.T) {
	const second = `  - type: com.docker.sandbox/credential@1
    optional: true
    config:
      service: other-key
      phase: runtime
      apiKey: {name: OTHER_TOKEN, proxyManaged: true}
`
	for _, tc := range []struct{ name, from, to, want string }{
		{"two credentials", apiKeyPolicy, second + apiKeyPolicy, "only one credential@1"},
		{"workload", "kind: mixin", "kind: workload", "credential@1 on a mixin"},
		{"required", "optional: true", "optional: false", "credential@1 requires optional: true"},
		{"oauth", "phase: [runtime]", "phase: runtime\n      oauth: {}", "credential@1 oauth"},
		{"unknown", "phase: [runtime]", "phase: runtime\n      unexpected: true", "unexpected"},
		{"inject only", "name: QUILLRIVER_TOKEN", "", "requires apiKey.name"},
		{"unmanaged", "proxyManaged: true", "proxyManaged: false", "requires apiKey.proxyManaged true"},
		{"no inject", apiKeyInject, "", "at least one apiKey.inject rule"},
		{"install", apiKeyCredential + apiKeyInject, strings.Replace(apiKeyCredential, "[runtime]", "install", 1), "only supports phase runtime"},
		{"both phases", "phase: [runtime]", "phase: [install, runtime]", "missing from network-policy@1 install.allow"},
		{"header", "header: x-quill", "header: other", "same non-empty header"},
		{"format", "Bearer %s", "Token %s", "same format"},
		{"scheme", "header: x-quill", "scheme: basic", "scheme and username"},
		{"username", "header: x-quill", "username: user", "scheme and username"},
		{"extra host", "allow: [", "allow: [example.org, ", "runtime.allow must match"},
		{"duplicate host", "allow: [", "allow: [api.example.com, ", "runtime.allow must match"},
		{"missing host", "allow: [upload.example.com, ", "allow: [", "missing from network-policy@1 runtime.allow"},
		{"deny", "allow: [", "deny: [example.org]\n        allow: [", "runtime.deny"},
		{"runtime credentials", "name: quillriver", "name: quillriver\n      credentials: {}", "runtime credentials"},
		{"runtime network", "name: quillriver", "name: quillriver\n      network: {}", "runtime credentials or network"},
		{"no policy", apiKeyPolicy, "", "missing from network-policy@1 runtime.allow"},
		{"no credential", apiKeyCredential + apiKeyInject, "", "must be declared together"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := strings.Replace(apiKeyMixin, tc.from, tc.to, 1)
			if _, err := decodeSpecDocument([]byte(spec), SpecFilename); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestAPIKeyCredentialRefusesWiderWildcard(t *testing.T) {
	// kitspec accepts the same literal in both lists. Enclave would
	// also release to a.b.example.com, beyond v3's single-label grant.
	spec := strings.ReplaceAll(apiKeyMixin, "upload.example.com", `"*.example.com"`)
	if _, err := decodeSpecDocument([]byte(spec), SpecFilename); err == nil || !strings.Contains(err.Error(), "apiKey.inject domain wildcard") {
		t.Fatalf("want wildcard rejection from the binding, got %v", err)
	}
}

func TestConfigHasNoProviderLiterals(t *testing.T) {
	provider := regexp.MustCompile(`(?i)anthropic|openai|gemini|googleapis`)
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if provider.MatchString(line) {
				t.Errorf("%s:%d: provider literal: %s", path, i+1, line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
