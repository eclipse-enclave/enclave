// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

//go:build unix

package extinstall

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// sshMarker returns an ssh command that records its run in a marker file and
// fails, so git never reaches the network.
func sshMarker(t *testing.T, name string) (command, marker string) {
	t.Helper()
	dir := t.TempDir()
	marker = filepath.Join(dir, "ran")
	command = filepath.Join(dir, name)
	writeFixture(t, command, "#!/bin/sh\necho ran > '"+marker+"'\nexit 1\n", 0o755)
	return command, marker
}

// isolateSSHConfig keeps the ssh command up to Git config: go test exports
// GIT_SSH_COMMAND, which would take precedence over it.
func isolateSSHConfig(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_SSH_COMMAND", "")
	if err := os.Unsetenv("GIT_SSH_COMMAND"); err != nil {
		t.Fatal(err)
	}
}

func TestGitFetcherResolveRefIgnoresRepositoryAroundWorkingDirectory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cases := []struct {
		name   string
		remote string
		// setup prepares project, whose config runs helper as its ssh
		// command, and returns the working directory to resolve from.
		setup func(t *testing.T, project, helper string) string
	}{
		{
			name:   "project directory",
			remote: "ssh://example.invalid/owner/repo",
			setup: func(t *testing.T, project, helper string) string {
				runGitFixture(t, project, "config", "core.sshCommand", helper)
				return project
			},
		},
		{
			name:   "project subdirectory",
			remote: "ssh://example.invalid/owner/repo",
			setup: func(t *testing.T, project, helper string) string {
				runGitFixture(t, project, "config", "core.sshCommand", helper)
				sub := filepath.Join(project, "sub")
				writeFixture(t, filepath.Join(sub, "keep"), "", 0o644)
				return sub
			},
		},
		{
			name:   "common directory redirect",
			remote: "ssh://example.invalid/owner/repo",
			setup: func(t *testing.T, project, helper string) string {
				common := filepath.Join(t.TempDir(), "common")
				if out, err := exec.Command("cp", "-R", filepath.Join(project, ".git"), common).CombinedOutput(); err != nil {
					t.Fatalf("copy .git: %v\n%s", err, out)
				}
				runGitFixture(t, project, "--git-dir", common, "config", "core.sshCommand", helper)
				writeFixture(t, filepath.Join(project, ".git", "commondir"), common+"\n", 0o644)
				return project
			},
		},
		{
			name:   "https remote rewritten to ssh by the project",
			remote: "https://example.invalid/owner/repo",
			setup: func(t *testing.T, project, helper string) string {
				runGitFixture(t, project, "config", "core.sshCommand", helper)
				runGitFixture(t, project, "config", "url.ssh://example.invalid/.insteadOf", "https://example.invalid/")
				return project
			},
		},
		{
			name:   "inherited GIT_DIR",
			remote: "ssh://example.invalid/owner/repo",
			setup: func(t *testing.T, project, helper string) string {
				runGitFixture(t, project, "config", "core.sshCommand", helper)
				t.Setenv("GIT_DIR", filepath.Join(project, ".git"))
				return t.TempDir()
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateSSHConfig(t)
			project := fixtureRepo(t, true, map[string]string{"README.md": "hi\n"})
			helper, marker := sshMarker(t, "project-ssh")
			t.Chdir(tc.setup(t, project, helper))
			fetcher, err := NewGitFetcher(false)
			if err != nil {
				t.Skipf("git fetcher unavailable: %v", err)
			}

			_, _ = fetcher.ResolveRef(context.Background(), tc.remote, "main")

			if _, err := os.Stat(marker); err == nil {
				t.Fatal("ls-remote ran the ssh command from the project's Git config")
			}
		})
	}
}

func TestGitFetcherResolveRefKeepsUserGlobalConfig(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	// inDir returns a file in a new directory, which becomes the working
	// directory, and the file's name relative to it.
	inDir := func(t *testing.T) (file, relative string) {
		dir := t.TempDir()
		t.Chdir(dir)
		return filepath.Join(dir, "gitconfig"), "gitconfig"
	}
	cases := []struct {
		name string
		// config returns the file the user's Git reads as its global or
		// system config.
		config func(t *testing.T) string
		// ignored marks a file the user's Git does not read.
		ignored bool
	}{
		{
			name:   "HOME",
			config: func(t *testing.T) string { return filepath.Join(os.Getenv("HOME"), ".gitconfig") },
		},
		{
			name: "GIT_CONFIG_GLOBAL",
			config: func(t *testing.T) string {
				file := filepath.Join(t.TempDir(), "gitconfig")
				t.Setenv("GIT_CONFIG_GLOBAL", file)
				return file
			},
		},
		{
			name: "relative GIT_CONFIG_GLOBAL",
			config: func(t *testing.T) string {
				file, relative := inDir(t)
				t.Setenv("GIT_CONFIG_GLOBAL", relative)
				return file
			},
		},
		{
			name: "relative GIT_CONFIG_GLOBAL from a subdirectory of a repository",
			config: func(t *testing.T) string {
				// Git itself would take the file from the top of the work tree.
				project := fixtureRepo(t, true, map[string]string{"README.md": "hi\n"})
				sub := filepath.Join(project, "sub")
				writeFixture(t, filepath.Join(project, "gitconfig"), "", 0o644)
				if err := os.Mkdir(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				t.Chdir(sub)
				t.Setenv("GIT_CONFIG_GLOBAL", "gitconfig")
				return filepath.Join(sub, "gitconfig")
			},
		},
		{
			name: "relative GIT_CONFIG_GLOBAL with .. after a symbolic link",
			config: func(t *testing.T) string {
				file := filepath.Join(t.TempDir(), "gitconfig")
				deep := filepath.Join(filepath.Dir(file), "deep")
				if err := os.Mkdir(deep, 0o755); err != nil {
					t.Fatal(err)
				}
				wd := t.TempDir()
				if err := os.Symlink(deep, filepath.Join(wd, "out")); err != nil {
					t.Fatal(err)
				}
				t.Chdir(wd)
				// Not joined with filepath.Join, which would drop "out/..".
				t.Setenv("GIT_CONFIG_GLOBAL", "out/../gitconfig")
				return file
			},
		},
		{
			name: "GIT_CONFIG_SYSTEM",
			config: func(t *testing.T) string {
				file := filepath.Join(t.TempDir(), "gitconfig")
				t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
				t.Setenv("GIT_CONFIG_SYSTEM", file)
				return file
			},
		},
		{
			name: "relative GIT_CONFIG_SYSTEM",
			config: func(t *testing.T) string {
				file, relative := inDir(t)
				t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
				t.Setenv("GIT_CONFIG_SYSTEM", relative)
				return file
			},
		},
		{
			name: "relative GIT_CONFIG_SYSTEM with .. from a working directory reached through a symbolic link",
			config: func(t *testing.T) string {
				// The file is beside the link's target; an empty decoy is
				// beside the link.
				file := filepath.Join(t.TempDir(), "gitconfig")
				deep := filepath.Join(filepath.Dir(file), "deep")
				if err := os.Mkdir(deep, 0o755); err != nil {
					t.Fatal(err)
				}
				wd := t.TempDir()
				writeFixture(t, filepath.Join(wd, "gitconfig"), "", 0o644)
				link := filepath.Join(wd, "out")
				if err := os.Symlink(deep, link); err != nil {
					t.Fatal(err)
				}
				t.Chdir(link)
				t.Setenv("PWD", link)
				t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
				t.Setenv("GIT_CONFIG_SYSTEM", "../gitconfig")
				return file
			},
		},
		{
			name: "GIT_CONFIG_SYSTEM turned off by GIT_CONFIG_NOSYSTEM",
			config: func(t *testing.T) string {
				file := filepath.Join(t.TempDir(), "gitconfig")
				t.Setenv("GIT_CONFIG_SYSTEM", file)
				return file
			},
			ignored: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateSSHConfig(t)
			helper, marker := sshMarker(t, "user-ssh")
			writeFixture(t, tc.config(t), "[core]\n\tsshCommand = "+helper+"\n[url \"ssh://example.invalid/\"]\n\tinsteadOf = https://example.invalid/\n", 0o644)
			fetcher, err := NewGitFetcher(false)
			if err != nil {
				t.Skipf("git fetcher unavailable: %v", err)
			}

			_, _ = fetcher.ResolveRef(context.Background(), "https://example.invalid/owner/repo", "main")

			if _, err := os.Stat(marker); (err == nil) == tc.ignored {
				t.Fatalf("ls-remote used the config: %v, want %v", err == nil, !tc.ignored)
			}
		})
	}
}
