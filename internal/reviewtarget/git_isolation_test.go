// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package reviewtarget

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"enclave/internal/config"
)

// isolateGitTestEnv keeps the user's own Git configuration out of the test
// repositories.
func isolateGitTestEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// privateGitParentT returns where Resolve creates private git directories.
func privateGitParentT() string {
	return filepath.Join(config.HostStateRootDir(os.Getenv("HOME")), privateGitParentName)
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeT(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newChangedRepo creates a repository whose f.txt is committed as "one" and
// changed to "two" in the working tree.
func newChangedRepo(t *testing.T) string {
	t.Helper()
	return newChangedRepoAt(t, "repo")
}

// newChangedRepoAt is newChangedRepo with the repository directory named name.
func newChangedRepoAt(t *testing.T, name string) string {
	t.Helper()
	if strings.Contains(name, "\n") && runtime.GOOS == "windows" {
		t.Skip("file names cannot contain a newline on Windows")
	}
	repo := filepath.Join(t.TempDir(), name)
	gitT(t, "", "init", "-q", repo)
	writeT(t, filepath.Join(repo, "f.txt"), "one\n")
	gitT(t, repo, "add", "f.txt")
	gitT(t, repo, "commit", "-qm", "one")
	writeT(t, filepath.Join(repo, "f.txt"), "two\n")
	return repo
}

// markerCommand returns a command that records each run in a marker file.
func markerCommand(t *testing.T) (command, marker string) {
	t.Helper()
	dir := t.TempDir()
	marker = filepath.Join(dir, "ran")
	command = filepath.Join(dir, "helper")
	writeT(t, command, "#!/bin/sh\necho \"$0 $*\" >> '"+marker+"'\nexit 0\n")
	if err := os.Chmod(command, 0o755); err != nil {
		t.Fatal(err)
	}
	return command, marker
}

var (
	uncommittedTarget = Target{Kind: KindUncommitted, Raw: "uncommitted"}
	rangeTarget       = Target{Kind: KindRange, Raw: "HEAD~1..HEAD", BaseRef: "HEAD~1", HeadRef: "HEAD"}
	branchTarget      = Target{Kind: KindRef, Raw: "side", Ref: "side"}
)

func TestResolveDoesNotRunRepositoryGitCommands(t *testing.T) {
	cases := []struct {
		name   string
		target Target
		// setup prepares the repository and returns the directory to resolve.
		setup func(t *testing.T, repo, helper string) string
		// mayFail marks setups whose repository Git cannot read without
		// running the configured command.
		mayFail bool
		// filtered marks setups that give f.txt a filter attribute, so it is
		// listed as filtered without a diff.
		filtered bool
	}{
		{
			name:   "external diff for uncommitted changes",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "config", "diff.external", helper)
				return repo
			},
		},
		{
			name:   "external diff for a range",
			target: rangeTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "commit", "-qam", "two")
				gitT(t, repo, "config", "diff.external", helper)
				return repo
			},
		},
		{
			name:   "external diff for a branch",
			target: branchTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "checkout", "-q", "-b", "side")
				gitT(t, repo, "commit", "-qam", "two")
				gitT(t, repo, "checkout", "-q", "-")
				gitT(t, repo, "config", "diff.external", helper)
				return repo
			},
		},
		{
			name:   "diff driver command from info attributes",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "config", "diff.custom.command", helper)
				writeT(t, filepath.Join(repo, ".git", "info", "attributes"), "* diff=custom\n")
				return repo
			},
		},
		{
			name:   "textconv for a range",
			target: rangeTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "commit", "-qam", "two")
				gitT(t, repo, "config", "diff.custom.textconv", helper)
				writeT(t, filepath.Join(repo, ".gitattributes"), "*.txt diff=custom\n")
				return repo
			},
		},
		{
			name:   "fsmonitor hook",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "config", "core.fsmonitor", helper)
				return repo
			},
		},
		{
			name:     "clean filter",
			target:   uncommittedTarget,
			filtered: true,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "config", "filter.custom.clean", helper)
				writeT(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=custom\n")
				return repo
			},
		},
		{
			name:     "required process filter",
			target:   uncommittedTarget,
			filtered: true,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "config", "filter.custom.process", helper)
				gitT(t, repo, "config", "filter.custom.required", "true")
				writeT(t, filepath.Join(repo, ".git", "info", "attributes"), "* filter=custom\n")
				return repo
			},
		},
		{
			name:   "included config file",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "config", "include.path", "extra.config")
				writeT(t, filepath.Join(repo, ".git", "extra.config"), "[diff]\n\texternal = "+helper+"\n")
				return repo
			},
		},
		{
			name:   "per-worktree config",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "config", "extensions.worktreeConfig", "true")
				gitT(t, repo, "config", "--worktree", "core.fsmonitor", helper)
				return repo
			},
		},
		{
			name:   "common directory created next to read-only config",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitDir := filepath.Join(repo, ".git")
				config, err := os.ReadFile(filepath.Join(gitDir, "config"))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(filepath.Join(gitDir, "config"), 0o444); err != nil {
					t.Fatal(err)
				}
				alt := filepath.Join(gitDir, "alt")
				writeT(t, filepath.Join(alt, "config"), string(config)+"[diff]\n\texternal = "+helper+"\n")
				for _, name := range []string{"objects", "refs"} {
					if err := os.Symlink(filepath.Join("..", name), filepath.Join(alt, name)); err != nil {
						t.Fatal(err)
					}
				}
				writeT(t, filepath.Join(gitDir, "commondir"), "alt\n")
				return repo
			},
		},
		{
			name:   "linked worktree with a redirected common directory",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				gitT(t, repo, "checkout", "-q", "--", "f.txt")
				worktree := filepath.Join(t.TempDir(), "worktree")
				gitT(t, repo, "worktree", "add", "-q", "-b", "side", worktree)
				writeT(t, filepath.Join(worktree, "f.txt"), "two\n")
				writeT(t, filepath.Join(worktree, ".gitattributes"), "*.txt diff=custom\n")
				redirected := filepath.Join(t.TempDir(), "common")
				if out, err := exec.Command("cp", "-a", filepath.Join(repo, ".git"), redirected).CombinedOutput(); err != nil {
					t.Fatalf("copy git dir: %v: %s", err, out)
				}
				gitT(t, "", "config", "--file", filepath.Join(redirected, "config"), "diff.custom.command", helper)
				gitDir := gitT(t, worktree, "rev-parse", "--absolute-git-dir")
				writeT(t, filepath.Join(gitDir, "commondir"), redirected+"\n")
				return worktree
			},
		},
		{
			name:   "dirty submodule with its own config",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				source := filepath.Join(t.TempDir(), "source")
				gitT(t, "", "init", "-q", source)
				writeT(t, filepath.Join(source, "s.txt"), "one\n")
				gitT(t, source, "add", "s.txt")
				gitT(t, source, "commit", "-qm", "one")
				gitT(t, repo, "submodule", "add", "-q", source, "module")
				gitT(t, repo, "commit", "-qm", "add module")
				module := filepath.Join(repo, "module")
				gitT(t, module, "config", "core.fsmonitor", helper)
				gitT(t, module, "config", "filter.custom.clean", helper)
				writeT(t, filepath.Join(module, ".git"), "gitdir: ../.git/modules/module\n")
				writeT(t, filepath.Join(repo, ".git", "modules", "module", "info", "attributes"), "* filter=custom\n")
				writeT(t, filepath.Join(module, "s.txt"), "two\n")
				gitT(t, repo, "config", "diff.submodule", "diff")
				return repo
			},
		},
		{
			name:    "lazy fetch from a promisor remote",
			target:  uncommittedTarget,
			mayFail: true,
			setup: func(t *testing.T, repo, helper string) string {
				blob := gitT(t, repo, "rev-parse", "HEAD:f.txt")
				if err := os.Remove(filepath.Join(repo, ".git", "objects", blob[:2], blob[2:])); err != nil {
					t.Fatal(err)
				}
				gitT(t, repo, "config", "core.repositoryformatversion", "1")
				gitT(t, repo, "config", "extensions.partialClone", "origin")
				gitT(t, repo, "config", "remote.origin.url", repo)
				gitT(t, repo, "config", "remote.origin.promisor", "true")
				gitT(t, repo, "config", "remote.origin.uploadpack", helper)
				return repo
			},
		},
		{
			name:   "diff and fsmonitor commands in the user's global config",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				writeT(t, filepath.Join(os.Getenv("HOME"), ".gitconfig"), "[diff]\n\texternal = "+helper+"\n[core]\n\tfsmonitor = "+helper+"\n")
				return repo
			},
		},
		{
			name:     "filter from the user's global config selected by repository attributes",
			target:   uncommittedTarget,
			filtered: true,
			setup: func(t *testing.T, repo, helper string) string {
				if err := os.Rename(helper, filepath.Join(repo, "helper")); err != nil {
					t.Fatal(err)
				}
				writeT(t, filepath.Join(os.Getenv("HOME"), ".gitconfig"), "[filter \"custom\"]\n\tclean = ./helper\n")
				writeT(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=custom\n")
				return repo
			},
		},
		{
			name:   "process filter and attributes file from the user's global config",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				xdg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "git")
				writeT(t, filepath.Join(xdg, "config"), "[filter \"custom\"]\n\tprocess = "+helper+"\n\trequired = true\n")
				writeT(t, filepath.Join(xdg, "attributes"), "* filter=custom\n")
				return repo
			},
		},
		{
			name:   "diff driver commands from the user's global config",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				writeT(t, filepath.Join(os.Getenv("HOME"), ".gitconfig"), "[diff \"custom\"]\n\tcommand = "+helper+"\n\ttextconv = "+helper+"\n")
				writeT(t, filepath.Join(repo, ".gitattributes"), "*.txt diff=custom\n")
				return repo
			},
		},
		{
			name:   "program named false first on PATH",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				data, err := os.ReadFile(helper)
				if err != nil {
					t.Fatal(err)
				}
				bin := t.TempDir()
				writeT(t, filepath.Join(bin, "false"), string(data))
				if err := os.Chmod(filepath.Join(bin, "false"), 0o755); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
				return repo
			},
		},
		{
			name:   "inherited Git environment",
			target: uncommittedTarget,
			setup: func(t *testing.T, repo, helper string) string {
				other := newChangedRepo(t)
				t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
				t.Setenv("GIT_WORK_TREE", other)
				t.Setenv("GIT_EXTERNAL_DIFF", helper)
				t.Setenv("GIT_CONFIG_COUNT", "1")
				t.Setenv("GIT_CONFIG_KEY_0", "core.fsmonitor")
				t.Setenv("GIT_CONFIG_VALUE_0", helper)
				if err := os.WriteFile(filepath.Join(repo, "g.txt"), []byte("added\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				return repo
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitTestEnv(t)
			repo := newChangedRepo(t)
			helper, marker := markerCommand(t)
			dir := tc.setup(t, repo, helper)

			res, err := Resolve(context.Background(), dir, tc.target)

			if data, statErr := os.ReadFile(marker); statErr == nil {
				t.Fatalf("Resolve ran a repository-configured command: %s", data)
			}
			if tc.mayFail && err != nil {
				return
			}
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if tc.filtered {
				if !hasFileWithStatus(res.Files, "f.txt", "filtered") || strings.Contains(res.Diff, "f.txt") {
					t.Fatalf("files = %+v, diff:\n%s\nwant f.txt filtered without a diff", res.Files, res.Diff)
				}
				return
			}
			if !strings.Contains(res.Diff, "\n+two\n") {
				t.Fatalf("diff lacks the change:\n%s", res.Diff)
			}
			if !hasFile(res.Files, "f.txt") {
				t.Fatalf("files = %+v, want f.txt", res.Files)
			}
		})
	}
}

func TestResolveReadsRepositoryLayouts(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{
			name:  "subdirectory",
			setup: func(t *testing.T) string { return subdirOf(t, newChangedRepo(t)) },
		},
		{
			name: "linked worktree",
			setup: func(t *testing.T) string {
				repo := newChangedRepo(t)
				gitT(t, repo, "checkout", "-q", "--", "f.txt")
				worktree := filepath.Join(t.TempDir(), "worktree")
				gitT(t, repo, "worktree", "add", "-q", "-b", "side", worktree)
				writeT(t, filepath.Join(worktree, "f.txt"), "two\n")
				return subdirOf(t, worktree)
			},
		},
		{
			name: "subdirectory through a symbolic link",
			setup: func(t *testing.T) string {
				repo := newChangedRepo(t)
				writeT(t, filepath.Join(repo, "a", "b", "keep"), "")
				link := filepath.Join(repo, "link")
				if err := os.Symlink(filepath.Join("a", "b"), link); err != nil {
					t.Skipf("symbolic links unsupported: %v", err)
				}
				return link
			},
		},
		{
			name:  "path with a space and a newline",
			setup: func(t *testing.T) string { return newChangedRepoAt(t, "my repo\nnext line") },
		},
		{
			name: "subdirectory of a path with a space and a newline",
			setup: func(t *testing.T) string {
				return subdirOf(t, newChangedRepoAt(t, "my repo\nnext line"))
			},
		},
		{
			name: "split index",
			setup: func(t *testing.T) string {
				repo := newChangedRepo(t)
				gitT(t, repo, "update-index", "--split-index")
				return repo
			},
		},
		{
			name: "submodule",
			setup: func(t *testing.T) string {
				source := newChangedRepo(t)
				gitT(t, source, "checkout", "-q", "--", "f.txt")
				super := filepath.Join(t.TempDir(), "super")
				gitT(t, "", "init", "-q", super)
				gitT(t, super, "submodule", "add", "-q", source, "module")
				gitT(t, super, "commit", "-qm", "add module")
				module := filepath.Join(super, "module")
				writeT(t, filepath.Join(module, "f.txt"), "two\n")
				return subdirOf(t, module)
			},
		},
		{
			name: "sha256 object format",
			setup: func(t *testing.T) string {
				repo := filepath.Join(t.TempDir(), "repo")
				cmd := exec.Command("git", "init", "-q", "--object-format=sha256", repo)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Skipf("sha256 repositories unsupported: %v: %s", err, out)
				}
				writeT(t, filepath.Join(repo, "f.txt"), "one\n")
				gitT(t, repo, "add", "f.txt")
				gitT(t, repo, "commit", "-qm", "one")
				writeT(t, filepath.Join(repo, "f.txt"), "two\n")
				return repo
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitTestEnv(t)
			dir := tc.setup(t)
			res, err := Resolve(context.Background(), dir, uncommittedTarget)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if !strings.Contains(res.Diff, "\n+two\n") || !hasFile(res.Files, "f.txt") {
				t.Fatalf("unexpected result: %+v", res)
			}
			if left, _ := os.ReadDir(privateGitParentT()); len(left) != 0 {
				t.Fatalf("Resolve left %d temporary entries behind", len(left))
			}
		})
	}
}

func TestResolveAcceptsRelativeDirectory(t *testing.T) {
	cases := []struct {
		name string
		// chdir returns the working directory to use, given the repository.
		chdir func(repo string) string
		dir   string
	}{
		{name: "repository from its parent", chdir: filepath.Dir, dir: "repo"},
		{name: "current directory", chdir: func(repo string) string { return repo }, dir: "."},
		{name: "parent of a subdirectory", chdir: func(repo string) string { return filepath.Join(repo, "sub") }, dir: ".."},
		{name: "subdirectory from its parent", chdir: filepath.Dir, dir: filepath.Join("repo", "sub")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitTestEnv(t)
			repo := newChangedRepo(t)
			subdirOf(t, repo)
			t.Chdir(tc.chdir(repo))
			res, err := Resolve(context.Background(), tc.dir, uncommittedTarget)
			if err != nil {
				t.Fatalf("Resolve(%q): %v", tc.dir, err)
			}
			if !strings.Contains(res.Diff, "\n+two\n") || !hasFile(res.Files, "f.txt") {
				t.Fatalf("unexpected result: %+v", res)
			}
		})
	}
}

func TestResolveIgnoresConfiguredWorkTree(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, repo, other string)
	}{
		{
			name: "repository config",
			setup: func(t *testing.T, repo, other string) {
				gitT(t, repo, "config", "core.worktree", other)
			},
		},
		{
			name: "per-worktree config",
			setup: func(t *testing.T, repo, other string) {
				gitT(t, repo, "config", "core.repositoryformatversion", "1")
				gitT(t, repo, "config", "extensions.worktreeConfig", "true")
				gitT(t, repo, "config", "--worktree", "core.worktree", other)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitTestEnv(t)
			repo := newChangedRepo(t)
			other := t.TempDir()
			writeT(t, filepath.Join(other, "f.txt"), "elsewhere\n")
			writeT(t, filepath.Join(other, "g.txt"), "elsewhere\n")
			tc.setup(t, repo, other)

			res, err := Resolve(context.Background(), subdirOf(t, repo), uncommittedTarget)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if strings.Contains(res.Diff, "elsewhere") || !strings.Contains(res.Diff, "\n+two\n") {
				t.Fatalf("diff is not of the repository's own work tree:\n%s", res.Diff)
			}
		})
	}
}

func TestResolveKeepsUserCheckoutSettings(t *testing.T) {
	isolateGitTestEnv(t)
	repo := newChangedRepo(t)
	writeT(t, filepath.Join(repo, "g.txt"), "same\n")
	gitT(t, repo, "add", "g.txt")
	gitT(t, repo, "commit", "-qm", "g")
	// With core.autocrlf, a CRLF copy of the committed text is unchanged.
	writeT(t, filepath.Join(repo, "g.txt"), "same\r\n")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(repo, "g.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	writeT(t, filepath.Join(os.Getenv("HOME"), ".gitconfig"), "[core]\n\tautocrlf = true\n")

	res, err := Resolve(context.Background(), repo, uncommittedTarget)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if hasFile(res.Files, "g.txt") || !hasFile(res.Files, "f.txt") {
		t.Fatalf("files = %+v, want only f.txt", res.Files)
	}
}

func TestResolveReadsUserCheckoutSettingsFromConfiguredFiles(t *testing.T) {
	cases := []struct {
		name string
		// setup makes the user's Git read file, which sets autocrlf, or include it.
		setup      func(t *testing.T, file string)
		wantListed bool
	}{
		{
			name: "global file named by GIT_CONFIG_GLOBAL",
			setup: func(t *testing.T, file string) {
				t.Setenv("GIT_CONFIG_GLOBAL", file)
			},
		},
		{
			name: "system file named by GIT_CONFIG_SYSTEM",
			setup: func(t *testing.T, file string) {
				t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
				t.Setenv("GIT_CONFIG_SYSTEM", file)
			},
		},
		{
			name: "relative GIT_CONFIG_SYSTEM",
			setup: func(t *testing.T, file string) {
				t.Chdir(filepath.Dir(file))
				t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
				t.Setenv("GIT_CONFIG_SYSTEM", filepath.Base(file))
			},
		},
		{
			name: "relative GIT_CONFIG_SYSTEM with .. from a working directory reached through a symbolic link",
			setup: func(t *testing.T, file string) {
				// The file is beside the link's target; a decoy that keeps
				// autocrlf off is beside the link.
				deep := filepath.Join(filepath.Dir(file), "deep")
				if err := os.Mkdir(deep, 0o755); err != nil {
					t.Fatal(err)
				}
				wd := t.TempDir()
				writeT(t, filepath.Join(wd, filepath.Base(file)), "[core]\n\tautocrlf = false\n")
				link := filepath.Join(wd, "out")
				if err := os.Symlink(deep, link); err != nil {
					t.Skipf("symlink: %v", err)
				}
				t.Chdir(link)
				t.Setenv("PWD", link)
				t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
				t.Setenv("GIT_CONFIG_SYSTEM", ".."+string(os.PathSeparator)+filepath.Base(file))
			},
		},
		{
			name: "system file turned off by GIT_CONFIG_NOSYSTEM",
			setup: func(t *testing.T, file string) {
				t.Setenv("GIT_CONFIG_SYSTEM", file)
			},
			wantListed: true,
		},
		{
			name: "relative GIT_CONFIG_GLOBAL with .. after a symbolic link",
			setup: func(t *testing.T, file string) {
				deep := filepath.Join(filepath.Dir(file), "deep")
				if err := os.Mkdir(deep, 0o755); err != nil {
					t.Fatal(err)
				}
				wd := t.TempDir()
				if err := os.Symlink(deep, filepath.Join(wd, "out")); err != nil {
					t.Skipf("symlink: %v", err)
				}
				t.Chdir(wd)
				// Not joined with filepath.Join, which would drop "out/..".
				sep := string(os.PathSeparator)
				t.Setenv("GIT_CONFIG_GLOBAL", "out"+sep+".."+sep+filepath.Base(file))
			},
		},
		{
			name: "GIT_CONFIG_GLOBAL with .. after a file",
			setup: func(t *testing.T, file string) {
				sep := string(os.PathSeparator)
				t.Setenv("GIT_CONFIG_GLOBAL", file+sep+".."+sep+filepath.Base(file))
			},
			wantListed: true,
		},
		{
			name: "config of a repository around the state directory",
			setup: func(t *testing.T, _ string) {
				home := os.Getenv("HOME")
				gitT(t, "", "init", "-q", home)
				gitT(t, home, "config", "core.autocrlf", "true")
			},
			wantListed: true,
		},
		{
			name: "file included by the global file",
			setup: func(t *testing.T, file string) {
				global := filepath.Join(t.TempDir(), "gitconfig")
				writeT(t, global, "[include]\n\tpath = "+filepath.ToSlash(file)+"\n")
				t.Setenv("GIT_CONFIG_GLOBAL", global)
			},
			wantListed: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitTestEnv(t)
			repo := newChangedRepo(t)
			writeT(t, filepath.Join(repo, "g.txt"), "same\n")
			gitT(t, repo, "add", "g.txt")
			gitT(t, repo, "commit", "-qm", "g")
			writeT(t, filepath.Join(repo, "g.txt"), "same\r\n")
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(filepath.Join(repo, "g.txt"), later, later); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "gitconfig")
			writeT(t, file, "[core]\n\tautocrlf = true\n")
			tc.setup(t, file)

			res, err := Resolve(context.Background(), repo, uncommittedTarget)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if hasFile(res.Files, "g.txt") != tc.wantListed || !hasFile(res.Files, "f.txt") {
				t.Fatalf("files = %+v, want g.txt listed = %v and f.txt listed", res.Files, tc.wantListed)
			}
		})
	}
}

// A relative GIT_CONFIG_GLOBAL or GIT_CONFIG_SYSTEM is taken from the caller's
// directory, also in a subdirectory of the work tree, where Git itself would
// take it from the top of the work tree.
func TestResolveTakesRelativeUserConfigFromCallerDirectory(t *testing.T) {
	for _, name := range []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM"} {
		t.Run(name, func(t *testing.T) {
			isolateGitTestEnv(t)
			repo := newChangedRepo(t)
			writeT(t, filepath.Join(repo, "g.txt"), "same\n")
			gitT(t, repo, "add", "g.txt")
			gitT(t, repo, "commit", "-qm", "g")
			writeT(t, filepath.Join(repo, "g.txt"), "same\r\n")
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(filepath.Join(repo, "g.txt"), later, later); err != nil {
				t.Fatal(err)
			}
			writeT(t, filepath.Join(repo, "sub", "gitconfig"), "[core]\n\tautocrlf = true\n")
			writeT(t, filepath.Join(repo, "gitconfig"), "[core]\n\tautocrlf = false\n")
			t.Chdir(filepath.Join(repo, "sub"))
			t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
			t.Setenv(name, "gitconfig")

			res, err := Resolve(context.Background(), repo, uncommittedTarget)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if hasFile(res.Files, "g.txt") || !hasFile(res.Files, "f.txt") {
				t.Fatalf("files = %+v, want f.txt only: autocrlf from sub/gitconfig", res.Files)
			}
		})
	}
}

func TestResolveKeepsPerWorktreeCheckoutSettings(t *testing.T) {
	cases := []struct {
		name string
		// setup configures the checkout holding g.txt in dir.
		setup func(t *testing.T, repo, dir string)
		// wantListed is whether git itself lists the CRLF copy of g.txt.
		wantListed bool
	}{
		{
			name: "main worktree",
			setup: func(t *testing.T, repo, dir string) {
				gitT(t, repo, "config", "extensions.worktreeConfig", "true")
				gitT(t, repo, "config", "--worktree", "core.autocrlf", "true")
			},
		},
		{
			name: "main worktree over repository config",
			setup: func(t *testing.T, repo, dir string) {
				gitT(t, repo, "config", "core.autocrlf", "false")
				gitT(t, repo, "config", "core.repositoryformatversion", "1")
				gitT(t, repo, "config", "extensions.worktreeConfig", "true")
				gitT(t, repo, "config", "--worktree", "core.autocrlf", "true")
			},
		},
		{
			name: "linked worktree",
			setup: func(t *testing.T, repo, dir string) {
				gitT(t, repo, "config", "extensions.worktreeConfig", "true")
				gitT(t, dir, "config", "--worktree", "core.autocrlf", "true")
			},
		},
		{
			name: "per-worktree config not enabled",
			setup: func(t *testing.T, repo, dir string) {
				gitT(t, repo, "config", "extensions.worktreeConfig", "true")
				gitT(t, repo, "config", "--worktree", "core.autocrlf", "true")
				gitT(t, repo, "config", "extensions.worktreeConfig", "false")
			},
			wantListed: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitTestEnv(t)
			repo := newChangedRepo(t)
			writeT(t, filepath.Join(repo, "g.txt"), "same\n")
			gitT(t, repo, "add", "g.txt")
			gitT(t, repo, "commit", "-qm", "g")
			dir := repo
			if strings.HasPrefix(tc.name, "linked") {
				dir = filepath.Join(t.TempDir(), "worktree")
				gitT(t, repo, "worktree", "add", "-q", "-b", "side", dir)
			}
			writeT(t, filepath.Join(dir, "f.txt"), "two\n")
			tc.setup(t, repo, dir)
			// With core.autocrlf, a CRLF copy of the committed text is
			// unchanged.
			writeT(t, filepath.Join(dir, "g.txt"), "same\r\n")
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(filepath.Join(dir, "g.txt"), later, later); err != nil {
				t.Fatal(err)
			}
			gitListed := strings.Contains(gitT(t, dir, "diff", "--name-only", "HEAD", "--"), "g.txt")
			if gitListed != tc.wantListed {
				t.Fatalf("git lists g.txt: %v, want %v", gitListed, tc.wantListed)
			}

			res, err := Resolve(context.Background(), dir, uncommittedTarget)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if hasFile(res.Files, "g.txt") != tc.wantListed || !hasFile(res.Files, "f.txt") {
				t.Fatalf("files = %+v, want g.txt listed: %v", res.Files, tc.wantListed)
			}
		})
	}
}

func TestResolveKeepsPrivateGitDirOutOfTemporaryDirectory(t *testing.T) {
	isolateGitTestEnv(t)
	repo := newChangedRepo(t)
	// A temporary directory that cannot hold directories.
	tmp := filepath.Join(t.TempDir(), "file")
	writeT(t, tmp, "")
	t.Setenv("TMPDIR", tmp)

	res, err := Resolve(context.Background(), repo, uncommittedTarget)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !hasFile(res.Files, "f.txt") {
		t.Fatalf("files = %+v, want f.txt", res.Files)
	}
	info, err := os.Stat(privateGitParentT())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("%s has mode %v, want 0700", privateGitParentT(), info.Mode().Perm())
	}
}

func TestResolveRefusesUnsafePrivateGitParent(t *testing.T) {
	cases := []struct {
		name string
		// setup arranges the user's state directory for repo.
		setup func(t *testing.T, repo string)
	}{
		{
			name: "state directory inside the repository",
			setup: func(t *testing.T, repo string) {
				home := filepath.Join(repo, "home")
				if err := os.Mkdir(home, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("HOME", home)
				t.Setenv("XDG_STATE_HOME", "")
			},
		},
		{
			name: "state directory that cannot be created",
			setup: func(t *testing.T, repo string) {
				writeT(t, config.HostStateRootDir(os.Getenv("HOME")), "")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitTestEnv(t)
			repo := newChangedRepo(t)
			tc.setup(t, repo)

			if res, err := Resolve(context.Background(), repo, uncommittedTarget); err == nil {
				t.Fatalf("Resolve = %+v, want an error", res)
			} else if !strings.Contains(err.Error(), "no private directory for git") {
				t.Fatalf("Resolve error = %v, want one about the private directory", err)
			}
			if _, err := os.Stat(privateGitParentT()); err == nil {
				t.Fatalf("Resolve created %s", privateGitParentT())
			}
		})
	}
}

func TestResolveIgnoresInheritedGitEnvironment(t *testing.T) {
	isolateGitTestEnv(t)
	repo := newChangedRepo(t)
	other := filepath.Join(t.TempDir(), "other")
	gitT(t, "", "init", "-q", other)
	writeT(t, filepath.Join(other, "other.txt"), "other\n")
	gitT(t, other, "add", "other.txt")
	gitT(t, other, "commit", "-qm", "other")
	writeT(t, filepath.Join(other, "other.txt"), "changed\n")
	otherGit := filepath.Join(other, ".git")
	t.Setenv("GIT_DIR", otherGit)
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(otherGit, "index"))
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(otherGit, "objects"))
	t.Setenv("GIT_ALTERNATE_OBJECT_DIRECTORIES", filepath.Join(otherGit, "objects"))

	res, err := Resolve(context.Background(), repo, uncommittedTarget)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(res.Files) != 1 || !hasFileWithStatus(res.Files, "f.txt", "modified") {
		t.Fatalf("files = %+v, want f.txt only", res.Files)
	}
	if !strings.Contains(res.Diff, "\n+two\n") || strings.Contains(res.Diff, "other.txt") {
		t.Fatalf("diff:\n%s\nwant the reviewed repository's change only", res.Diff)
	}
}

// The changed paths add up to 8 MiB, more than a Linux command line holds: its
// limit is a quarter of the stack size limit, 2 MiB with the usual 8 MiB.
func TestResolveListsManyChangedFilesWithLongPaths(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("checks the Linux command line limit")
	}
	isolateGitTestEnv(t)
	repo := newChangedRepo(t)
	writeT(t, filepath.Join(repo, ".gitattributes"), "*.dat filter=custom\n")
	dir := repo
	for range 15 {
		dir = filepath.Join(dir, strings.Repeat("d", 250))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const files = 2200 // of about 3,800 bytes each, 8 MiB in all
	for i := range files {
		writeT(t, filepath.Join(dir, fmt.Sprintf("%04d.dat", i)), "one\n")
	}
	gitT(t, repo, "add", ".")
	gitT(t, repo, "commit", "-qm", "many")
	for i := range files {
		writeT(t, filepath.Join(dir, fmt.Sprintf("%04d.dat", i)), "two\n")
	}
	writeT(t, filepath.Join(repo, "f.txt"), "three\n")

	res, err := Resolve(context.Background(), repo, uncommittedTarget)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	filtered := 0
	for _, f := range res.Files {
		if f.Status == "filtered" {
			filtered++
		}
	}
	if filtered != files || !hasFileWithStatus(res.Files, "f.txt", "modified") {
		t.Fatalf("%d of %d files filtered, want %d and f.txt modified", filtered, len(res.Files), files)
	}
	if strings.Contains(res.Diff, ".dat") || !strings.Contains(res.Diff, "\n+three\n") {
		t.Fatalf("diff:\n%s\nwant f.txt only", res.Diff)
	}
}

// Every change to a path with a filter attribute is listed as filtered and
// left out of the diff. A rename between a path with the attribute and one
// without shows in the diff as only the side without it. A filter attribute
// that is unset or unspecified is no filter, while filter drivers named
// "unset" and "unspecified" are.
func TestResolveListsEveryChangeToFilteredFilesWithoutContent(t *testing.T) {
	isolateGitTestEnv(t)
	repo := newChangedRepo(t)
	writeT(t, filepath.Join(repo, ".gitattributes"), "*.dat filter=custom\n*.txt -filter\nreset.dat !filter\n"+
		"named-unset.bin filter=unset\nnamed-unspecified.bin filter=unspecified\n")
	content := func(name string) string {
		return strings.Repeat(strings.ReplaceAll(name, ".", " ")+" content\n", 10)
	}
	committed := []string{"modified.dat", "deleted.dat", "to-plain.dat", "to-filtered.txt", "reset.dat", "named-unset.bin", "named-unspecified.bin"}
	for _, name := range committed {
		writeT(t, filepath.Join(repo, name), content(name))
	}
	gitT(t, repo, append([]string{"add", ".gitattributes"}, committed...)...)
	gitT(t, repo, "commit", "-qm", "files")
	for _, name := range []string{"modified.dat", "reset.dat", "named-unset.bin", "named-unspecified.bin"} {
		writeT(t, filepath.Join(repo, name), "changed\n")
	}
	gitT(t, repo, "rm", "-q", "deleted.dat")
	writeT(t, filepath.Join(repo, "added.dat"), content("added.dat"))
	gitT(t, repo, "add", "added.dat")
	gitT(t, repo, "mv", "to-plain.dat", "renamed.txt")
	gitT(t, repo, "mv", "to-filtered.txt", "renamed.dat")

	res, err := Resolve(context.Background(), repo, uncommittedTarget)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := map[string]string{
		"modified.dat":          "filtered",
		"deleted.dat":           "filtered",
		"added.dat":             "filtered",
		"renamed.dat":           "filtered",
		"named-unset.bin":       "filtered",
		"named-unspecified.bin": "filtered",
		"renamed.txt":           "renamed",
		"reset.dat":             "modified",
		"f.txt":                 "modified",
	}
	for name, status := range want {
		if !hasFileWithStatus(res.Files, name, status) {
			t.Errorf("files = %+v, want %s %s", res.Files, name, status)
		}
	}
	// The diff names each compared path in a header line; renamed.txt and
	// to-filtered.txt are the sides of the renames without the attribute.
	compared := []string{"f.txt", "reset.dat", "renamed.txt", "to-filtered.txt"}
	for _, name := range append(slices.Clone(compared), "modified.dat", "deleted.dat", "added.dat", "renamed.dat",
		"to-plain.dat", "named-unset.bin", "named-unspecified.bin") {
		if got := strings.Contains(res.Diff, "/"+name+"\n"); got != slices.Contains(compared, name) {
			t.Errorf("diff:\n%s\nwant a header for %s: %v", res.Diff, name, !got)
		}
	}
}

// A deleted file without a filter attribute stays deleted when the diff pairs
// it, as a rename, with the side of a mixed rename that the diff shows.
func TestResolveKeepsDeletedFilePairedWithMixedRename(t *testing.T) {
	isolateGitTestEnv(t)
	repo := newChangedRepo(t)
	writeT(t, filepath.Join(repo, ".gitattributes"), "*.dat filter=custom\n")
	shared := strings.Repeat("shared line\n", 8)
	writeT(t, filepath.Join(repo, "gone.dat"), shared+"gone\n")
	writeT(t, filepath.Join(repo, "plain.txt"), shared+"plain one\nplain two\nplain three\n")
	gitT(t, repo, "add", ".gitattributes", "gone.dat", "plain.txt")
	gitT(t, repo, "commit", "-qm", "files")
	gitT(t, repo, "mv", "gone.dat", "kept.txt")
	gitT(t, repo, "rm", "-q", "plain.txt")

	res, err := Resolve(context.Background(), repo, uncommittedTarget)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !hasFileWithStatus(res.Files, "plain.txt", "deleted") || !hasFileWithStatus(res.Files, "kept.txt", "renamed") {
		t.Fatalf("files = %+v, want plain.txt deleted and kept.txt renamed", res.Files)
	}
	if strings.Contains(res.Diff, ".dat") {
		t.Fatalf("diff:\n%s\nwant no .dat path", res.Diff)
	}
}

// A file name that looks like a quoted path, or holds a backslash, is listed
// and compared under its own name, apart from the unquoted name.
func TestResolveKeepsFileNameWithQuotes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file names cannot contain double quotes on Windows")
	}
	isolateGitTestEnv(t)
	repo := newChangedRepo(t)
	writeT(t, filepath.Join(repo, `"old.txt"`), strings.Repeat("moved\n", 10))
	writeT(t, filepath.Join(repo, "plain.txt"), "unquoted\n")
	gitT(t, repo, "add", "--", `"old.txt"`, "plain.txt")
	gitT(t, repo, "commit", "-qm", "quoted")
	gitT(t, repo, "mv", "--", `"old.txt"`, `"new.txt"`)
	writeT(t, filepath.Join(repo, "plain.txt"), "unquoted changed\n")
	name := `"plain.txt"`
	for _, added := range []string{name, `back\slash.txt`} {
		writeT(t, filepath.Join(repo, added), "staged\n")
		gitT(t, repo, "add", "--", added)
	}

	res, err := Resolve(context.Background(), repo, uncommittedTarget)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := []File{
		{Path: name, Status: "added"},
		{Path: `back\slash.txt`, Status: "added"},
		{Path: `"new.txt"`, Status: "renamed"},
		{Path: "plain.txt", Status: "modified"},
		{Path: "f.txt", Status: "modified"},
	}
	for _, f := range want {
		if !hasFileWithStatus(res.Files, f.Path, f.Status) {
			t.Errorf("files = %+v, want %s %s", res.Files, f.Path, f.Status)
		}
	}
	if len(res.Files) != len(want) {
		t.Errorf("files = %+v, want %d", res.Files, len(want))
	}
	if !strings.Contains(res.Diff, "+staged\n") {
		t.Fatalf("diff:\n%s\nwant the content of %s", res.Diff, name)
	}
}

func TestResolveListsTouchedFilteredFileWithoutComparing(t *testing.T) {
	for _, nested := range []bool{false, true} {
		name := "root"
		if nested {
			name = "subdirectory"
		}
		t.Run(name, func(t *testing.T) {
			isolateGitTestEnv(t)
			repo := newChangedRepo(t)
			// The files are stored as the filter's output, as with a Git LFS
			// pointer. The g.dat rule is anchored at the root; the *.raw rule
			// matches a file of that name in any directory.
			writeT(t, filepath.Join(repo, ".gitattributes"), "/g.dat filter=custom\n*.raw filter=custom\n")
			writeT(t, filepath.Join(repo, "g.dat"), "worktree\n")
			writeT(t, filepath.Join(repo, "h.raw"), "worktree\n")
			gitT(t, repo, "config", "filter.custom.clean", "sed s/worktree/stored/")
			gitT(t, repo, "add", ".gitattributes", "g.dat", "h.raw")
			gitT(t, repo, "commit", "-qm", "filtered file")
			helper, marker := markerCommand(t)
			gitT(t, repo, "config", "filter.custom.clean", helper)
			later := time.Now().Add(time.Hour)
			for _, name := range []string{"g.dat", "h.raw"} {
				if err := os.Chtimes(filepath.Join(repo, name), later, later); err != nil {
					t.Fatal(err)
				}
			}
			dir := repo
			if nested {
				dir = subdirOf(t, repo)
			}

			res, err := Resolve(context.Background(), dir, uncommittedTarget)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if data, err := os.ReadFile(marker); err == nil {
				t.Fatalf("Resolve ran the clean filter: %s", data)
			}
			if !hasFileWithStatus(res.Files, "g.dat", "filtered") || !hasFileWithStatus(res.Files, "h.raw", "filtered") ||
				!hasFileWithStatus(res.Files, "f.txt", "modified") {
				t.Fatalf("files = %+v, want g.dat and h.raw filtered and f.txt modified", res.Files)
			}
			if strings.Contains(res.Diff, "g.dat") || strings.Contains(res.Diff, "h.raw") || !strings.Contains(res.Diff, "\n+two\n") {
				t.Fatalf("diff:\n%s\nwant f.txt only", res.Diff)
			}
		})
	}
}

func TestResolveLeavesIndexAlone(t *testing.T) {
	isolateGitTestEnv(t)
	repo := newChangedRepo(t)
	writeT(t, filepath.Join(repo, "g.txt"), "same\n")
	gitT(t, repo, "add", "g.txt")
	gitT(t, repo, "commit", "-qm", "g")
	// A newer timestamp on unchanged content makes git refresh the index entry.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(repo, "g.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	hook, marker := markerCommand(t)
	hooks := filepath.Dir(hook)
	if err := os.Rename(hook, filepath.Join(hooks, "post-index-change")); err != nil {
		t.Fatal(err)
	}
	writeT(t, filepath.Join(os.Getenv("HOME"), ".gitconfig"), "[core]\n\thooksPath = "+hooks+"\n")
	index := filepath.Join(repo, ".git", "index")
	before, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := Resolve(context.Background(), repo, uncommittedTarget); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	if data, err := os.ReadFile(marker); err == nil {
		t.Fatalf("Resolve ran a hook: %s", data)
	}
	after, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || before.Size() != after.Size() {
		t.Fatal("Resolve rewrote the repository's index")
	}
}

func TestRepositoryConfigExtensions(t *testing.T) {
	isolateGitTestEnv(t)
	cases := []struct {
		name         string
		config       string
		want         string
		wantWorktree bool
		wantErr      bool
	}{
		{
			name:         "known extensions kept, config and fetch extensions dropped",
			config:       "[core]\n\trepositoryformatversion = 1\n\tfsmonitor = x\n[extensions]\n\tobjectFormat = sha256\n\tworktreeConfig = true\n\tpartialClone = origin\n",
			want:         "[core]\n\trepositoryformatversion = \"1\"\n[extensions]\n\tobjectformat = \"sha256\"\n",
			wantWorktree: true,
		},
		{
			name:         "per-worktree config enabled in version 0",
			config:       "[extensions]\n\tworktreeConfig\n",
			want:         "",
			wantWorktree: true,
		},
		{
			name:   "per-worktree config disabled by its last value",
			config: "[extensions]\n\tworktreeConfig = yes\n\tworktreeConfig = 0\n",
			want:   "",
		},
		{
			name:    "per-worktree config with a value that is not a boolean",
			config:  "[extensions]\n\tworktreeConfig = maybe\n",
			wantErr: true,
		},
		{
			name:    "unknown extension refused from version 1",
			config:  "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tsomethingNew = x\n",
			wantErr: true,
		},
		{
			name:   "unknown extension dropped in version 0",
			config: "[core]\n\trepositoryformatversion = 0\n[extensions]\n\tsomethingNew = x\n",
			want:   "[core]\n\trepositoryformatversion = \"0\"\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeT(t, filepath.Join(dir, "config"), tc.config)
			got, worktree, err := repositoryConfig(context.Background(), dir, environWithoutGit(), dir)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("repositoryConfig = %q, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("repositoryConfig: %v", err)
			}
			if got != tc.want || worktree != tc.wantWorktree {
				t.Fatalf("repositoryConfig = %q, %v, want %q, %v", got, worktree, tc.want, tc.wantWorktree)
			}
		})
	}
}

func TestCopyGitFileKeepsModTime(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "index")
	writeT(t, src, "data")
	mtime := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(src, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "copy")
	if err := copyGitFile(src, dst, maxIndexBytes); err != nil {
		t.Fatalf("copyGitFile: %v", err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(mtime) {
		t.Fatalf("copy modified at %v, want %v", info.ModTime(), mtime)
	}
}

func TestLinkedGitEntry(t *testing.T) {
	for name, want := range map[string]bool{
		"refs":                true,
		"packed-refs":         true,
		"index":               false,
		"sharedindex.0123abc": true,
		"ORIG_HEAD":           true,
		"FETCH_HEAD":          true,
		"config":              false,
		"CONFIG":              false,
		"COMMONDIR":           false,
		"HOOKS":               false,
		"config.worktree":     false,
		"commondir":           false,
		"hooks":               false,
		"modules":             false,
		"objects":             false,
	} {
		if got := linkedGitEntry(name); got != want {
			t.Errorf("linkedGitEntry(%q) = %v, want %v", name, got, want)
		}
	}
}

func subdirOf(t *testing.T, repo string) string {
	t.Helper()
	dir := filepath.Join(repo, "sub")
	writeT(t, filepath.Join(dir, "keep"), "")
	return dir
}

func hasFileWithStatus(files []File, path, status string) bool {
	for _, f := range files {
		if f.Path == path {
			return f.Status == status
		}
	}
	return false
}

func hasFile(files []File, path string) bool {
	for _, f := range files {
		if f.Path == path {
			return true
		}
	}
	return false
}
