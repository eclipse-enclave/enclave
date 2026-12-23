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

func TestParseProvide(t *testing.T) {
	for entry, want := range map[string]Provide{
		"gh":                 {Name: "com.docker.kit/gh"},
		"com.docker.kit/gh":  {Name: "com.docker.kit/gh"},
		"com.example/gh@2.1": {Name: "com.example/gh", Version: "2.1"},
		"libstdc++6@1.x-2":   {Name: "com.docker.kit/libstdc++6", Version: "1.x-2"},
	} {
		if got, err := ParseProvide(entry); err != nil || got != want {
			t.Errorf("%q: got %+v, %v", entry, got, err)
		}
	}
	for _, entry := range []string{
		"", "GH", "gh-", "gh.", "-gh", "g_h", "gh@", "gh@v1", "gh@1@2", "gh@ 1", "gh >= 1", "deb/bash", "apk/bash",
		"rpm/bash", "com..example/gh", "com.example/a/b", "/gh", "-a.example/gh", strings.Repeat("a", 64) + ".example/gh",
	} {
		if got, err := ParseProvide(entry); err == nil {
			t.Errorf("%q: accepted as %+v", entry, got)
		}
	}
}

func TestParseRequire(t *testing.T) {
	for entry, want := range map[string]Require{
		"gh":       {Name: "com.docker.kit/gh"},
		"deb/bash": {Name: "deb/bash"},
		"com.example/gh>=1.2 , <2": {Name: "com.example/gh",
			Constraints: []Constraint{{">=", "1.2"}, {"<", "2"}}},
		"gh >= 1, <= 1": {Name: "com.docker.kit/gh", Constraints: []Constraint{{">=", "1"}, {"<=", "1"}}},
		"gh > 1, = 1.5": {Name: "com.docker.kit/gh", Constraints: []Constraint{{">", "1"}, {"=", "1.5"}}},
	} {
		if got, err := ParseRequire(entry); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %+v, %v", entry, got, err)
		}
	}
	for _, entry := range []string{
		"", ">= 1", "gh@1", "gh 1", "gh >=", "gh >= 1,", "gh >= v1", "gh == 1", "gh != 1", "gh >= 1 < 2", "rpm/bash",
		"gh = 1, = 2", "gh = 1, > 1", "gh >= 2, < 1", "gh > 1, < 1", "gh >= 1, < 1", "gh > 1.10, < 1.9",
	} {
		if got, err := ParseRequire(entry); err == nil {
			t.Errorf("%q: accepted as %+v", entry, got)
		}
	}
}

func TestSatisfies(t *testing.T) {
	for _, tc := range []struct {
		provide, require string
		want             bool
	}{
		{"gh", "gh", true},
		{"gh", "com.docker.kit/gh", true},
		{"gh", "com.example/gh", false},
		{"gh@1", "gh", true},
		{"gh", "gh >= 1", false},
		{"gh@1.10", "gh > 1.9", true},
		{"gh@1.9", "gh >= 1.2, < 1.10", true},
		{"gh@1.10", "gh >= 1.2, < 1.10", false},
		{"gh@1.10", "gh <= 1.10", true},
		{"gh@01.2", "gh = 1.2", true},
		{"gh@1", "gh < 1.0", true},
		{"gh@1.beta", "gh > 1.alpha", true},
		{"gh@1.2", "gh < 1.alpha", true},
		{"gh@1.99999999999999999999999", "gh > 1.9", true},
	} {
		provide, err := ParseProvide(tc.provide)
		if err != nil {
			t.Fatal(err)
		}
		require, err := ParseRequire(tc.require)
		if err != nil {
			t.Fatal(err)
		}
		if got := Satisfies(provide, require); got != tc.want {
			t.Errorf("%q against %q: got %v", tc.provide, tc.require, got)
		}
	}
}
