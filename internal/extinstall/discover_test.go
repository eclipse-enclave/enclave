// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package extinstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"enclave/internal/model"
)

func TestCandidateDirsFindsSpecDirectories(t *testing.T) {
	files := []string{
		"README.md",
		"extensions/features/foo/spec.yaml",
		"extensions/features/foo/install.sh",
		"extensions/tools/bar/spec.json",
		"website/index.html",
	}
	got, err := candidateDirs(files, "")
	if err != nil {
		t.Fatalf("candidateDirs: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("candidates = %+v, want two", got)
	}
	if got[0].Dir != "extensions/features/foo" || got[0].Name != "foo" {
		t.Errorf("first candidate = %+v", got[0])
	}
	if got[1].Dir != "extensions/tools/bar" || got[1].Name != "bar" {
		t.Errorf("second candidate = %+v", got[1])
	}
}

func TestCandidateDirsRepositoryRoot(t *testing.T) {
	got, err := candidateDirs([]string{"spec.yaml", "install.sh"}, "")
	if err != nil {
		t.Fatalf("candidateDirs: %v", err)
	}
	if len(got) != 1 || got[0].Dir != "" {
		t.Fatalf("candidates = %+v, want the repository root", got)
	}
}

func TestCandidateDirsHonorsSubpath(t *testing.T) {
	files := []string{
		"extensions/features/foo/spec.yaml",
		"extensions/features/bar/spec.yaml",
	}
	got, err := candidateDirs(files, "extensions/features/bar")
	if err != nil {
		t.Fatalf("candidateDirs: %v", err)
	}
	if len(got) != 1 || got[0].Name != "bar" {
		t.Fatalf("candidates = %+v, want only bar", got)
	}
}

func TestCandidateDirsSubpathWithoutSpec(t *testing.T) {
	files := []string{"extensions/features/foo/spec.yaml"}
	if _, err := candidateDirs(files, "extensions/features/nope"); err == nil {
		t.Fatal("candidateDirs accepted a subpath with no spec document")
	}
}

func TestCandidateDirsDepthBoundExcludesDeeperThanBound(t *testing.T) {
	files := []string{"a/b/c/d/e/f/g/h/i/spec.yaml"} // one segment past maxCandidateDepth
	got, err := candidateDirs(files, "")
	if err != nil {
		t.Fatalf("candidateDirs: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("candidates = %+v, want none for spec deeper than depth bound", got)
	}
}

func TestCandidateDirsDepthBoundRespectedForExplicitSubpath(t *testing.T) {
	files := []string{"a/b/c/d/e/f/g/h/i/spec.yaml"} // one segment past maxCandidateDepth
	got, err := candidateDirs(files, "a/b/c/d/e/f/g/h/i")
	if err != nil {
		t.Fatalf("candidateDirs: %v", err)
	}
	if len(got) != 1 || got[0].Dir != "a/b/c/d/e/f/g/h/i" {
		t.Fatalf("candidates = %+v, want the deep spec when named explicitly", got)
	}
}

func TestCandidateDirsDepthBoundIncludesAtBound(t *testing.T) {
	files := []string{"a/b/c/d/e/f/g/h/spec.yaml"} // exactly maxCandidateDepth
	got, err := candidateDirs(files, "")
	if err != nil {
		t.Fatalf("candidateDirs: %v", err)
	}
	if len(got) != 1 || got[0].Dir != "a/b/c/d/e/f/g/h" {
		t.Fatalf("candidates = %+v, want the spec at the depth boundary", got)
	}
}

// TestClassifySkipsSymlinkedSpec covers discovery reading a fetched
// repository's content before anything has been sanitized: a spec committed as
// a symlink is reported as unusable, not followed out of the checkout.
func TestClassifySkipsSymlinkedSpec(t *testing.T) {
	repo := t.TempDir()
	outside := filepath.Join(t.TempDir(), "elsewhere.yaml")
	writeFixture(t, outside, "schemaVersion: \"1\"\nkind: mixin\nname: foo\n", 0o644)
	dir := filepath.Join(repo, "features", "foo")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "spec.yaml")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	entries := classify(repo, []candidate{{Dir: "features/foo", Name: "foo"}})
	if len(entries) != 1 {
		t.Fatalf("entries = %+v, want one", entries)
	}
	if entries[0].Skip == "" {
		t.Fatalf("entry = %+v, want a skip reason for the symlinked spec", entries[0])
	}
}

// A candidate directory whose path has a non-printable character is skipped
// before its spec is read, and the reason names the path on one line: update
// reports that reason in a message that keeps line breaks.
func TestClassifySkipsPathWithControlCharacters(t *testing.T) {
	repo := t.TempDir()
	dir := "a\n  next row/foo"
	writeFixture(t, filepath.Join(repo, filepath.FromSlash(dir), "spec.yaml"),
		"schemaVersion: \"1\"\nkind: mixin\nname: foo\n", 0o644)

	entries := classify(repo, []candidate{{Dir: dir, Name: "foo"}})
	if len(entries) != 1 {
		t.Fatalf("entries = %+v, want one", entries)
	}
	if skip := entries[0].Skip; !strings.Contains(skip, `"a\n  next row/foo"`) || strings.Contains(skip, "\n") {
		t.Fatalf("skip = %q, want the path quoted on one line", skip)
	}
}

func TestClassifyAndSelectKind(t *testing.T) {
	repo := t.TempDir()
	writeFixture(t, filepath.Join(repo, "extensions", "features", "foo", "spec.yaml"),
		"schemaVersion: \"1\"\nkind: mixin\nname: foo\n", 0o644)
	writeFixture(t, filepath.Join(repo, "extensions", "tools", "bar", "spec.yaml"),
		"schemaVersion: \"1\"\nkind: sandbox\nname: bar\n", 0o644)
	writeFixture(t, filepath.Join(repo, "extensions", "features", "renamed", "spec.yaml"),
		"schemaVersion: \"1\"\nkind: mixin\nname: different\n", 0o644)
	writeFixture(t, filepath.Join(repo, "extensions", "features", "broken", "spec.yaml"),
		"schemaVersion: \"1\"\nkind: mixin\nname: broken\nbogus: 1\n", 0o644)

	candidates := []candidate{
		{Dir: "extensions/features/foo", Name: "foo"},
		{Dir: "extensions/tools/bar", Name: "bar"},
		{Dir: "extensions/features/renamed", Name: "renamed"},
		{Dir: "extensions/features/broken", Name: "broken"},
	}
	classified := classify(repo, candidates)
	match, other, skipped := selectKind(classified, model.KindFeature)

	if len(match) != 1 || match[0].Name != "foo" {
		t.Fatalf("match = %+v, want only foo", match)
	}
	if len(other) != 1 || other[0].Name != "bar" {
		t.Fatalf("other = %+v, want only bar", other)
	}
	if len(skipped) != 2 {
		t.Fatalf("skipped = %+v, want the mismatched and the malformed dirs", skipped)
	}
	for _, entry := range skipped {
		if entry.Skip == "" {
			t.Fatalf("skipped entry %q has no reason", entry.Name)
		}
	}
}
