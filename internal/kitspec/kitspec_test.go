// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package kitspec

import (
	"reflect"
	"strings"
	"testing"
)

const head = "schemaVersion: \"3\"\nkind: mixin\n"

func TestParseReadsEveryRootField(t *testing.T) {
	got, err := Parse([]byte(`schemaVersion: "3"
kind: workload
displayName: Demo
author: "Someone <a@example.com>"
description: A demo
sourceUrl: https://example.com/src
iconUrl: https://example.com/icon.png
version: "1.4.2"
licenses: [MIT]
provides: ["gh@2.98.0"]
requires: ["node >= 20, < 21"]
integrates: ["docker-engine >= 25"]
conflicts: [podman]
capabilities:
  - type: com.example/extra@1
    name: Extra
    optional: true
    description: More
    config: {a: 1}
    source: {kit: other, path: x}
`))
	if err != nil {
		t.Fatal(err)
	}
	want := &Descriptor{
		SchemaVersion: "3", Kind: KindWorkload, DisplayName: "Demo", Author: "Someone <a@example.com>",
		Description: "A demo", SourceURL: "https://example.com/src", IconURL: "https://example.com/icon.png",
		Version: "1.4.2", Licenses: []string{"MIT"}, Provides: []string{"gh@2.98.0"},
		Requires: []string{"node >= 20, < 21"}, Integrates: []string{"docker-engine >= 25"}, Conflicts: []string{"podman"},
		Capabilities: []Capability{{
			Type: "com.example/extra@1", Name: "Extra", Optional: true, Description: "More", Config: map[string]any{"a": 1},
		}},
	}
	want.Capabilities[0].Source.Kit, want.Capabilities[0].Source.Path = "other", "x"
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseRefuses(t *testing.T) {
	extra := "  - type: com.example/extra@1\n"
	for name, tc := range map[string]struct{ spec, want string }{
		"empty":                     {"# nothing\n", "empty"},
		"second document":           {head + "---\nname: other\n", "single YAML document"},
		"schema version":            {"schemaVersion: \"4\"\nkind: mixin\n", "schemaVersion must be"},
		"no kind":                   {"schemaVersion: \"3\"\n", "kind must be"},
		"former kind":               {"schemaVersion: \"3\"\nkind: sandbox\n", "kind must be"},
		"unknown field":             {head + "displayname: x\n", "displayname not found"},
		"duplicate field":           {head + "kind: mixin\n", "already defined"},
		"version":                   {head + "version: v1\n", "invalid version"},
		"icon scheme":               {head + "iconUrl: http://example.com/i.png\n", "https"},
		"icon relative":             {head + "iconUrl: icon.png\n", "https"},
		"kind set":                  {"schemaVersion: \"3\"\nkind: set\nkits: [a]\n", "kit sets are not supported"},
		"kits":                      {head + "kits: [a]\n", "kit sets are not supported"},
		"build":                     {head + "build: |\n  FROM x\n", "build, dockerfile and args are not supported"},
		"dockerfile":                {head + "dockerfile: x\n", "build, dockerfile and args are not supported"},
		"args":                      {head + "args: {v: {default: a}}\n", "build, dockerfile and args are not supported"},
		"providesFrom":              {head + "providesFrom: {a: /b}\n", "providesFrom and providesCommands are not supported"},
		"providesCommands":          {head + "providesCommands: true\n", "providesFrom and providesCommands are not supported"},
		"arg reference in a value":  {head + "description: \"x ${{ kit.args.v }}\"\n", "line 3: ${{ kit.args }} references"},
		"arg reference in a config": {head + "capabilities:\n" + extra + "    config: {a: [{\"${{kit.args.v}}\": 1}]}\n", "line 5: ${{ kit.args }} references"},
		"NUL":                       {head + "capabilities:\n" + extra + "    config: {a: \"x\\0\"}\n", "line 5: a string must not contain NUL"},
		"NUL in binary":             {head + "description: !!binary AAA=\n", "must not contain NUL"},
		"provides":                  {head + "provides: [\"a@v1\"]\n", `provides entry "a@v1"`},
		"requires":                  {head + "requires: [\"a >=\"]\n", `requires entry "a >="`},
		"integrates":                {head + "integrates: [\"a >=\"]\n", `integrates entry "a >="`},
		"conflicts":                 {head + "conflicts: [\"a >= 1\"]\n", `conflicts entry "a >= 1"`},
		"type without version":      {head + "capabilities: [{type: com.example/extra}]\n", "<namespace>/<name>@<version>"},
		"type version zero":         {head + "capabilities: [{type: com.example/extra@0}]\n", "<namespace>/<name>@<version>"},
		"type in upper case":        {head + "capabilities: [{type: com.example/Extra@1}]\n", "<namespace>/<name>@<version>"},
		"no type":                   {head + "capabilities: [{optional: true}]\n", "<namespace>/<name>@<version>"},
		"unknown entry field":       {head + "capabilities:\n" + extra + "    optinal: true\n", "optinal not found"},
		"group":                     {head + "capabilities:\n  - group: {capabilities: [{type: com.example/extra@1}]}\n", "capability groups"},
		"declaration blocks":        {head + "capabilities:\n" + extra + "    declarationBlocks: [a]\n", "capability groups"},
		"repeated entry":            {head + "capabilities:\n" + extra + "    name: a\n" + extra + "    name: b\n", "capabilities[1] repeats capabilities[0]"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.spec)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestDecodeConfigIsStrict(t *testing.T) {
	type item struct {
		Name string `json:"name"`
	}
	type target struct {
		Items  []item          `json:"items"`
		ByName map[string]item `json:"byName"`
		Hidden string          `json:"-"`
	}
	for name, tc := range map[string]struct {
		config map[string]any
		want   string
	}{
		"known":         {map[string]any{"items": []any{map[string]any{"name": "a"}}, "byName": map[string]any{"Any": map[string]any{"name": "b"}}}, ""},
		"unknown":       {map[string]any{"nope": 1}, `"config.nope"`},
		"case":          {map[string]any{"Items": []any{}}, `"config.Items"`},
		"in a list":     {map[string]any{"items": []any{map[string]any{"Name": "a"}}}, `"config.items[0].Name"`},
		"in a map":      {map[string]any{"byName": map[string]any{"x": map[string]any{"nope": 1}}}, `"config.byName.x.nope"`},
		"without a tag": {map[string]any{"Hidden": "x"}, `"config.Hidden"`},
		"wrong type":    {map[string]any{"items": "a"}, "cannot unmarshal"},
	} {
		t.Run(name, func(t *testing.T) {
			var out target
			err := Capability{Type: "com.example/x@1", Config: tc.config}.DecodeConfig(&out)
			if tc.want == "" {
				if err != nil || !reflect.DeepEqual(out, target{Items: []item{{"a"}}, ByName: map[string]item{"Any": {"b"}}}) {
					t.Fatalf("got %+v, %v", out, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}
