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
	"strings"
	"testing"

	"enclave/internal/model"
)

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
		"requires":             {head + "requires: [git]\ncapabilities:\n" + v3RuntimeEntry, "not supported yet"},
		"provides":             {head + "provides: [git]\ncapabilities:\n" + v3RuntimeEntry, "not supported yet"},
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
