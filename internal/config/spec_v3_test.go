// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"enclave/internal/model"
)

// builtinSpecKinds pairs each built-in root with its frozen v1 twin under
// testdata/legacy-spec, which records the built-ins as they were before the
// move to v3.
var builtinSpecKinds = []struct {
	kind         string
	root, legacy string
}{
	{KindSandbox, "../../extensions/tools", "testdata/legacy-spec/tools"},
	{KindMixin, "../../extensions/features", "testdata/legacy-spec/features"},
}

// providerFeatures are the declaration-only features that hold a provider's
// API key and its hosts. They are new in v3 and have no v1 original.
var providerFeatures = map[string]string{
	"anthropic-api": "anthropic-api-key",
	"openai-api":    "openai-api-key",
	"gemini-api":    "gemini-api-key",
}

// requireProviders are the tools whose provider declarations moved into
// providerFeatures, with the features each of them requires. They no longer
// equal their v1 originals on their own;
// TestRequiredProviderFeaturesRestoreTheV1Declarations compares them together
// with their features.
var requireProviders = map[string][]string{
	"claude":     {"anthropic-api"},
	"theia":      {"anthropic-api", "gemini-api", "openai-api"},
	"theia-next": {"anthropic-api", "gemini-api", "openai-api"},
	"opencode":   {"anthropic-api", "gemini-api", "openai-api"},
	"pi":         {"anthropic-api", "gemini-api", "openai-api"},
}

// builtinProvides are the names that built-ins with a v1 original provide. v1
// cannot state them.
var builtinProvides = map[string][]string{
	"github-cli": {"gh"},
	"gitlab-cli": {"glab"},
}

// builtinSpecNames lists the built-ins under root that have a v1 original and
// still load like it.
func builtinSpecNames(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && requireProviders[entry.Name()] == nil && providerFeatures[entry.Name()] == "" {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		t.Fatalf("no extensions under %s", root)
	}
	return names
}

func TestV3BuiltinsLoadLikeTheirV1Originals(t *testing.T) {
	builtin := model.Paths{ToolsDir: builtinSpecKinds[0].root, FeaturesDir: builtinSpecKinds[1].root}
	legacy := model.Paths{ToolsDir: builtinSpecKinds[0].legacy, FeaturesDir: builtinSpecKinds[1].legacy}
	for _, k := range builtinSpecKinds {
		for _, name := range builtinSpecNames(t, k.root) {
			t.Run(name, func(t *testing.T) {
				current, err := LoadSpec(builtin, name, k.kind)
				if err != nil {
					t.Fatal(err)
				}
				previous, err := LoadSpec(legacy, name, k.kind)
				if err != nil {
					t.Fatal(err)
				}
				if current.SchemaVersion != SpecSchemaVersionV3 || previous.SchemaVersion != SpecSchemaVersion {
					t.Fatalf("want a v3 built-in and a v1 original, got %q and %q", current.SchemaVersion, previous.SchemaVersion)
				}
				current.SchemaVersion = previous.SchemaVersion
				previous.Provides = builtinProvides[name]
				// v3 lists release hosts per service, where the v1 originals may
				// map a host to its service.
				listHostsPerService(&current)
				listHostsPerService(&previous)
				if !reflect.DeepEqual(current, previous) {
					t.Fatalf("spec document differs:\n got %+v\nwant %+v", current, previous)
				}

				gotExt, err := loadSpecExtension(builtin, name, k.kind)
				if err != nil {
					t.Fatal(err)
				}
				wantExt, err := loadSpecExtension(legacy, name, k.kind)
				if err != nil {
					t.Fatal(err)
				}
				wantExt.Provides = builtinProvides[name]
				if !reflect.DeepEqual(gotExt, wantExt) {
					t.Fatalf("extension differs:\n got %+v\nwant %+v", gotExt, wantExt)
				}

				gotSummary, err := SummarizeSpecDir(filepath.Join(k.root, name))
				if err != nil {
					t.Fatal(err)
				}
				wantSummary, err := SummarizeSpecDir(filepath.Join(k.legacy, name))
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(gotSummary, wantSummary) {
					t.Fatalf("installer summary differs:\n got %+v\nwant %+v", gotSummary, wantSummary)
				}
			})
		}
	}
}

func listHostsPerService(doc *specDocument) {
	for id, hosts := range serviceHostsByID(*doc) {
		service := doc.Network.ServiceAuth[id]
		service.Hosts = hosts
		doc.Network.ServiceAuth[id] = service
	}
	if doc.Network != nil {
		doc.Network.ServiceDomains = nil
	}
}

const v3RuntimeEntry = "  - type: org.eclipse.enclave/runtime@1\n    config:\n      name: demo\n"

func TestDecodeV3Spec(t *testing.T) {
	doc, err := decodeSpecDocument([]byte("schemaVersion: \"3\"\nkind: workload\ndisplayName: Demo\n"+
		"author: Someone\nlicenses: [MIT]\ncapabilities:\n"+v3RuntimeEntry+
		"      sandbox:\n        entrypoint: { run: [demo] }\n"+
		"  - type: com.example/extra@1\n    optional: true\n"), "spec.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if doc.SchemaVersion != SpecSchemaVersionV3 || doc.Kind != KindSandbox || doc.Name != "demo" ||
		doc.DisplayName != "Demo" || doc.Sandbox == nil {
		t.Fatalf("unexpected document: %+v", doc)
	}
}

func TestDecodeV3SpecRefuses(t *testing.T) {
	head := "schemaVersion: \"3\"\nkind: mixin\n"
	for name, tc := range map[string]struct{ spec, want string }{
		"v1 kind":              {"schemaVersion: \"3\"\nkind: sandbox\ncapabilities:\n" + v3RuntimeEntry, "kind"},
		"command kind":         {"schemaVersion: \"3\"\nkind: command\ncapabilities:\n" + v3RuntimeEntry, "kind"},
		"unknown root field":   {head + "name: demo\ncapabilities:\n" + v3RuntimeEntry, "name"},
		"unknown config key":   {head + "capabilities:\n" + v3RuntimeEntry + "      nope: 1\n", "nope"},
		"no runtime":           {head, "capability is needed"},
		"optional runtime":     {head + "capabilities:\n" + v3RuntimeEntry + "    optional: true\n", "exactly one required"},
		"two runtimes":         {head + "capabilities:\n" + v3RuntimeEntry + strings.Replace(v3RuntimeEntry, "demo", "other", 1), "exactly one required"},
		"no name":              {head + "capabilities:\n  - type: org.eclipse.enclave/runtime@1\n    config:\n      priority: 1\n", "needs a name"},
		"root field in config": {head + "capabilities:\n" + v3RuntimeEntry + "      displayName: Demo\n", "belong at the descriptor root"},
		"required unknown":     {head + "capabilities:\n" + v3RuntimeEntry + "  - type: com.example/extra@1\n", "unsupported required capability"},
		"malformed integrates": {head + "integrates: [\"git >=\"]\ncapabilities:\n" + v3RuntimeEntry, "integrates entry"},
		"versioned conflicts":  {head + "conflicts: [\"git@1\"]\ncapabilities:\n" + v3RuntimeEntry, "conflicts entry"},
		"malformed provides":   {head + "provides: [\"git >= 1\"]\ncapabilities:\n" + v3RuntimeEntry, "provides"},
		"build":                {head + "build: |\n  RUN true\ncapabilities:\n" + v3RuntimeEntry, "not supported"},
		"second document":      {head + "capabilities:\n" + v3RuntimeEntry + "---\nname: other\n", "single YAML document"},
		"unknown version":      {"schemaVersion: \"2\"\nkind: mixin\nname: demo\n", "schemaVersion must be"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeSpecDocument([]byte(tc.spec), "spec.yaml")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestLoadSpecNamesTheV3KindOnMismatch(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	spec := "schemaVersion: \"3\"\nkind: mixin\ncapabilities:\n" + v3RuntimeEntry
	if err := os.WriteFile(filepath.Join(dir, "demo", SpecFilename), []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadSpec(model.Paths{ToolsDir: dir}, "demo", KindSandbox)
	if err == nil || !strings.Contains(err.Error(), `kind must be "workload"`) {
		t.Fatalf("got %v", err)
	}
}
