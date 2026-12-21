// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"enclave/internal/backend"
	"enclave/internal/model"
)

func gitRunner(t *testing.T, home string) func(dir string, args ...string) string {
	return func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "protocol.file.allow=always"}, args...)...)
		cmd.Env = append(os.Environ(), "HOME="+home, "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSuffix(string(out), "\n")
	}
}

func initTestRepo(t *testing.T, git func(string, ...string) string, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git(dir, "init", "-q")
	git(dir, "config", "user.name", "Test User")
	git(dir, "config", "user.email", "test@example.org")
	git(dir, "commit", "-q", "--allow-empty", "-m", "initial")
}

func protectedGitMounts(t *testing.T, home, project string, extra ...backend.Mount) []backend.Mount {
	t.Helper()
	r := &Runtime{host: model.Host{Home: home}, project: model.Project{Dir: project, RealDir: project}}
	acc := newMountAccumulator(append([]backend.Mount{bindMount(project, project, false)}, extra...), nil)
	if err := r.protectGitConfigFiles(acc); err != nil {
		t.Fatal(err)
	}
	return acc.Mounts()
}

func requireReadOnlyMount(t *testing.T, mounts []backend.Mount, source string) {
	t.Helper()
	for _, mount := range mounts {
		if mount.Source == source && mount.ContainerPath == source && mount.ReadOnly {
			return
		}
	}
	t.Errorf("missing read-only mount for %s: %+v", source, mounts)
}

// runWithMounts applies identity bind mounts parent-first in a private mount
// namespace, as both backends do, and runs script in the project directory.
func runWithMounts(t *testing.T, home, project string, mounts []backend.Mount, script string, args ...string) {
	t.Helper()
	if out, err := exec.Command("unshare", "--user", "--map-root-user", "--mount", "true").CombinedOutput(); err != nil {
		t.Skipf("mount integration check unavailable: %v: %s", err, out)
	}
	mounts = append([]backend.Mount(nil), mounts...)
	sort.SliceStable(mounts, func(i, j int) bool {
		return strings.Count(mounts[i].ContainerPath, "/") < strings.Count(mounts[j].ContainerPath, "/")
	})
	var setup strings.Builder
	setup.WriteString("set -eu\n")
	for _, mount := range mounts {
		if mount.Source != mount.ContainerPath {
			continue
		}
		quoted := "'" + strings.ReplaceAll(mount.Source, "'", `'\''`) + "'"
		setup.WriteString("mount --bind " + quoted + " " + quoted + "\n")
		if mount.ReadOnly {
			setup.WriteString("mount -o remount,bind,ro " + quoted + "\n")
		}
	}
	// Re-resolve the working directory through the new mounts.
	setup.WriteString("cd \"$PWD\"\n")
	setup.WriteString("fails() { if \"$@\" 2>/dev/null; then echo \"unexpected success: $*\" >&2; exit 1; fi; }\n")
	setup.WriteString("write() { printf x > \"$1\"; }\n")
	cmd := exec.Command("unshare", append([]string{"--user", "--map-root-user", "--mount", "sh", "-c", setup.String() + script, "git-protection-test"}, args...)...)
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "HOME="+home, "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mount integration: %v\n%s", err, out)
	}
}

const hooksWriteScript = `
hooks=$1
fails write "$hooks/post-checkout"
fails write "$hooks/pre-commit"
fails rm "$hooks/pre-commit"
write replacement
fails mv replacement "$hooks/pre-commit"
fails mv "$hooks/pre-commit" "$hooks/pre-push"
fails mv "$hooks" "$hooks.moved"
write tracked.txt
git add tracked.txt
git commit -q -m test
`

func TestProtectGitHooksDirectory(t *testing.T) {
	for _, location := range []string{"default", "hooksPath outside the worktree", "hooksPath inside the worktree"} {
		t.Run(location, func(t *testing.T) {
			home, root := resolvedTempDir(t), resolvedTempDir(t)
			git := gitRunner(t, home)
			project := filepath.Join(root, "project")
			initTestRepo(t, git, project)
			hooks := filepath.Join(project, ".git", "hooks")
			var extra []backend.Mount
			switch location {
			case "hooksPath outside the worktree":
				shared := filepath.Join(root, "shared")
				hooks = filepath.Join(shared, "hooks")
				writeFile(t, filepath.Join(home, ".gitconfig"), "[core]\n hooksPath = "+hooks+"\n")
				extra = append(extra, bindMount(shared, shared, false))
			case "hooksPath inside the worktree":
				hooks = filepath.Join(project, ".githooks")
				git(project, "config", "core.hooksPath", ".githooks")
			}
			writeFile(t, filepath.Join(hooks, "pre-commit"), "#!/bin/sh\nexit 0\n")
			if err := os.Chmod(filepath.Join(hooks, "pre-commit"), 0o755); err != nil {
				t.Fatal(err)
			}
			// Git falls back to the default hooks directory once core.hooksPath
			// is removed, so it is created if missing and protected as well.
			defaultHooks := filepath.Join(project, ".git", "hooks")
			if hooks != defaultHooks {
				if err := os.RemoveAll(defaultHooks); err != nil {
					t.Fatal(err)
				}
			}
			mounts := protectedGitMounts(t, home, project, extra...)
			requireReadOnlyMount(t, mounts, hooks)
			requireReadOnlyMount(t, mounts, defaultHooks)
			if mounts[0].ReadOnly {
				t.Fatal("project must remain writable")
			}
			runWithMounts(t, home, project, mounts, hooksWriteScript+`fails write "$2/pre-commit"`, hooks, defaultHooks)
		})
	}
}

func TestProtectGitHooksDirectoryDoesNotExposeUnmountedPath(t *testing.T) {
	home, project := resolvedTempDir(t), filepath.Join(resolvedTempDir(t), "project")
	git := gitRunner(t, home)
	initTestRepo(t, git, project)
	hooks := filepath.Join(home, "hooks")
	writeFile(t, filepath.Join(hooks, "pre-commit"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(home, ".gitconfig"), "[core]\n hooksPath = "+hooks+"\n")
	for _, mount := range protectedGitMounts(t, home, project) {
		if !strings.HasPrefix(mount.Source, project) {
			t.Errorf("protection exposed an unmounted host path: %+v", mount)
		}
	}
}

func TestProtectSubmoduleGitMetadata(t *testing.T) {
	home, root := resolvedTempDir(t), resolvedTempDir(t)
	git := gitRunner(t, home)
	nested, sub, project := filepath.Join(root, "nested"), filepath.Join(root, "sub"), filepath.Join(root, "project")
	for _, dir := range []string{nested, sub, project} {
		initTestRepo(t, git, dir)
	}
	git(sub, "submodule", "--quiet", "add", nested, "nested")
	git(sub, "commit", "-q", "-m", "add nested")
	git(project, "submodule", "--quiet", "add", sub, "sub")
	git(project, "submodule", "--quiet", "update", "--init", "--recursive")
	module := filepath.Join(project, ".git", "modules", "sub")
	nestedModule := filepath.Join(module, "modules", "nested")
	for _, dir := range []string{module, nestedModule} {
		writeFile(t, filepath.Join(dir, "hooks", "pre-commit"), "#!/bin/sh\nexit 0\n")
	}
	included := filepath.Join(module, "extra.inc")
	writeFile(t, included, "")
	git(module, "config", "include.path", "extra.inc")
	// The default hooks directory stays protected while core.hooksPath moves
	// the hooks elsewhere.
	subHooks := filepath.Join(project, "sub", ".githooks")
	if err := os.Mkdir(subHooks, 0o755); err != nil {
		t.Fatal(err)
	}
	git(filepath.Join(project, "sub"), "config", "core.hooksPath", ".githooks")
	mounts := protectedGitMounts(t, home, project)
	requireReadOnlyMount(t, mounts, included)
	requireReadOnlyMount(t, mounts, subHooks)
	for _, dir := range []string{module, nestedModule} {
		requireReadOnlyMount(t, mounts, filepath.Join(dir, "config"))
		requireReadOnlyMount(t, mounts, filepath.Join(dir, "hooks"))
	}
	requireReadOnlyMount(t, mounts, filepath.Join(project, "sub", ".git"))
	requireReadOnlyMount(t, mounts, filepath.Join(project, "sub", "nested", ".git"))
	runWithMounts(t, home, project, mounts, `
for module in "$@"; do
  fails write "$module/config"
  fails rm "$module/config"
  fails write "$module/hooks/post-checkout"
  fails write "$module/hooks/pre-commit"
  fails rm "$module/hooks/pre-commit"
  fails mv "$module/hooks" "$module/hooks.moved"
done
fails git -C sub config core.hooksPath /untrusted
fails write sub/.githooks/pre-commit
fails write sub/.git
fails rm sub/.git
fails mv sub sub.moved
write sub/tracked.txt
git -C sub add tracked.txt
git -C sub -c user.name=Tester -c user.email=test@example.org commit -q -m test
`, module, nestedModule)

	git(nestedModule, "config", "include.path", "missing.inc")
	r := &Runtime{host: model.Host{Home: home}, project: model.Project{Dir: project, RealDir: project}}
	err := r.protectGitConfigFiles(newMountAccumulator([]backend.Mount{bindMount(project, project, false)}, nil))
	if err == nil || !strings.Contains(err.Error(), filepath.Join(nestedModule, "missing.inc")) || !strings.Contains(err.Error(), "include.path in "+filepath.Join(nestedModule, "config")) {
		t.Fatalf("a missing include of a submodule config must refuse the start: %v", err)
	}
}

func TestMissingGitConfigIncludeRefusesStart(t *testing.T) {
	home, project := resolvedTempDir(t), filepath.Join(resolvedTempDir(t), "project")
	git := gitRunner(t, home)
	initTestRepo(t, git, project)
	// The session cannot create this one: nothing mounts the home directory.
	writeFile(t, filepath.Join(home, ".gitconfig"), "[include]\n path = ~/.gitconfig.local\n")
	protectedGitMounts(t, home, project)

	missing := filepath.Join(project, "tools", "missing.inc")
	git(project, "config", "include.path", "../tools/missing.inc")
	r := &Runtime{host: model.Host{Home: home}, project: model.Project{Dir: project, RealDir: project}}
	err := r.protectGitConfigFiles(newMountAccumulator([]backend.Mount{bindMount(project, project, false)}, nil))
	if err == nil {
		t.Fatal("a missing include the session could create must refuse the start")
	}
	for _, want := range []string{missing, filepath.Join(project, ".git", "config"), "include.path"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	if _, statErr := os.Lstat(filepath.Dir(missing)); !os.IsNotExist(statErr) {
		t.Errorf("refusal created something on the host: %v", statErr)
	}
	readOnly := newMountAccumulator([]backend.Mount{bindMount(project, project, true)}, nil)
	if err := r.protectGitConfigFiles(readOnly); err != nil {
		t.Errorf("a read-only project cannot create the include: %v", err)
	}
}

func TestMissingGitHooksDirectory(t *testing.T) {
	home, project := resolvedTempDir(t), filepath.Join(resolvedTempDir(t), "project")
	git := gitRunner(t, home)
	initTestRepo(t, git, project)
	hooks := filepath.Join(project, ".git", "hooks")
	if err := os.RemoveAll(hooks); err != nil {
		t.Fatal(err)
	}
	r := &Runtime{host: model.Host{Home: home}, project: model.Project{Dir: project, RealDir: project}}
	readOnly := newMountAccumulator([]backend.Mount{bindMount(project, project, true)}, nil)
	if err := r.protectGitConfigFiles(readOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(hooks); !os.IsNotExist(err) {
		t.Fatalf("created a hooks directory the session could not have created: %v", err)
	}
	// Git ignores an empty default hooks directory, so it is created and frozen.
	mounts := protectedGitMounts(t, home, project)
	requireReadOnlyMount(t, mounts, hooks)
	runWithMounts(t, home, project, mounts, `fails write "$1/pre-commit"; fails mv "$1" "$1.moved"`, hooks)
	if entries, err := os.ReadDir(hooks); err != nil || len(entries) != 0 {
		t.Fatalf("default hooks directory must exist and be empty: %v %v", entries, err)
	}
	git(project, "status")

	// A symlink cannot be pinned by a mount: the session could replace it.
	if err := os.Rename(hooks, filepath.Join(project, "shared-hooks")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(project, "shared-hooks"), hooks); err != nil {
		t.Fatal(err)
	}
	err := r.protectGitConfigFiles(newMountAccumulator([]backend.Mount{bindMount(project, project, false)}, nil))
	if err == nil || !strings.Contains(err.Error(), hooks) {
		t.Fatalf("a symlinked hooks directory the session could replace must refuse the start: %v", err)
	}
	if err := os.Remove(hooks); err != nil {
		t.Fatal(err)
	}

	// The same holds for a symlink on the way to the directory.
	if err := os.Symlink(filepath.Join(project, ".git"), filepath.Join(project, "link")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(project, ".git", "linked-hooks", "pre-commit"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(project, ".git", "linked.inc"), "")
	for key, value := range map[string]string{"core.hooksPath": "link/linked-hooks", "include.path": "../link/linked.inc"} {
		git(project, "config", key, value)
		err := r.protectGitConfigFiles(newMountAccumulator([]backend.Mount{bindMount(project, project, false)}, nil))
		if err == nil || !strings.Contains(err.Error(), filepath.Join(project, "link")) || !strings.Contains(err.Error(), key) {
			t.Fatalf("%s through a symlink the session could replace must refuse the start: %v", key, err)
		}
		git(project, "config", "--unset", key)
	}

	git(project, "config", "core.hooksPath", ".githooks")
	err = r.protectGitConfigFiles(newMountAccumulator([]backend.Mount{bindMount(project, project, false)}, nil))
	if err == nil {
		t.Fatal("a missing core.hooksPath directory the session could create must refuse the start")
	}
	for _, want := range []string{filepath.Join(project, ".githooks"), "core.hooksPath", filepath.Join(".git", "config")} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	if _, statErr := os.Lstat(filepath.Join(project, ".githooks")); !os.IsNotExist(statErr) {
		t.Errorf("refusal created something on the host: %v", statErr)
	}
}

func TestMissingWorktreeConfigIsCreatedEmpty(t *testing.T) {
	home, root := resolvedTempDir(t), resolvedTempDir(t)
	git := gitRunner(t, home)
	project, sibling := filepath.Join(root, "project"), filepath.Join(root, "sibling")
	initTestRepo(t, git, project)
	git(project, "worktree", "add", "-q", "-b", "sibling", sibling)
	configs := []string{
		filepath.Join(project, ".git", "config.worktree"),
		filepath.Join(project, ".git", "worktrees", "sibling", "config.worktree"),
	}
	// Git ignores config.worktree until the extension is enabled.
	protectedGitMounts(t, home, project)
	for _, config := range configs {
		if _, err := os.Lstat(config); !os.IsNotExist(err) {
			t.Fatalf("created %s without extensions.worktreeConfig: %v", config, err)
		}
	}
	git(project, "config", "extensions.worktreeConfig", "true")
	// An include target is refused, whatever its name.
	git(project, "config", "include.path", "../tools/config.worktree")
	r := &Runtime{host: model.Host{Home: home}, project: model.Project{Dir: project, RealDir: project}}
	if err := r.protectGitConfigFiles(newMountAccumulator([]backend.Mount{bindMount(project, project, false)}, nil)); err == nil || !strings.Contains(err.Error(), "include.path") {
		t.Fatalf("a missing include named config.worktree must refuse the start: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(project, "tools")); !os.IsNotExist(err) {
		t.Fatalf("created a missing include target: %v", err)
	}
	git(project, "config", "--unset", "include.path")
	mounts := protectedGitMounts(t, home, project)
	for _, config := range configs {
		requireReadOnlyMount(t, mounts, config)
		if content, err := os.ReadFile(config); err != nil || len(content) != 0 {
			t.Fatalf("%s must exist and be empty: %q %v", config, content, err)
		}
	}
	runWithMounts(t, home, project, mounts, `
for config in "$@"; do
  fails write "$config"
  fails rm "$config"
done
fails git config --worktree core.hooksPath /untrusted
`, configs...)
	git(project, "status")
	git(sibling, "status")
}

// Session start reads Git config and paths on the host. None of those reads
// may run a command that repository config names, including config that Git
// reaches through .git/commondir.
func TestGitDiscoveryRunsNoConfiguredCommand(t *testing.T) {
	home, project := resolvedTempDir(t), filepath.Join(resolvedTempDir(t), "project")
	git := gitRunner(t, home)
	initTestRepo(t, git, project)
	writeFile(t, filepath.Join(project, "tracked.txt"), "a\n")
	git(project, "add", "tracked.txt")
	git(project, "commit", "-q", "-m", "tracked")

	ran := filepath.Join(resolvedTempDir(t), "ran")
	command := filepath.Join(resolvedTempDir(t), "command")
	writeFile(t, command, "#!/bin/sh\necho \"$0 $*\" >> '"+ran+"'\ncat\n")
	if err := os.Chmod(command, 0o700); err != nil {
		t.Fatal(err)
	}
	redirected := filepath.Join(project, "redirected")
	if out, err := exec.Command("cp", "-a", filepath.Join(project, ".git"), redirected).CombinedOutput(); err != nil {
		t.Fatalf("copy repository: %v\n%s", err, out)
	}
	hooks := filepath.Join(redirected, "configured-hooks")
	for _, hook := range []string{"post-index-change", "reference-transaction", "post-checkout"} {
		writeFile(t, filepath.Join(hooks, hook), "#!/bin/sh\nexec '"+command+"' "+hook+"\n")
		if err := os.Chmod(filepath.Join(hooks, hook), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	config, err := os.OpenFile(filepath.Join(redirected, "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = config.WriteString("[core]\n\tfsmonitor = " + command + "\n\thooksPath = " + hooks +
		"\n\tpager = " + command + "\n\tsshCommand = " + command +
		"\n[credential]\n\thelper = " + command + "\n[diff]\n\texternal = " + command +
		"\n[gpg]\n\tprogram = " + command + "\n")
	if closeErr := config.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(project, ".git", "commondir"), "../redirected\n")
	writeFile(t, filepath.Join(project, "tracked.txt"), "b\n")

	r := &Runtime{host: model.Host{Home: home}, project: model.Project{Dir: project, RealDir: project}}
	if err := r.protectGitConfigFiles(newMountAccumulator([]backend.Mount{bindMount(project, project, true)}, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveHostGitIdentity(home, project); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(ran); !os.IsNotExist(err) {
		t.Fatalf("session start ran a command from repository config: %q %v", data, err)
	}

	// The command is live: an index refresh runs it.
	git(project, "status", "--short")
	if _, err := os.Stat(ran); err != nil {
		t.Fatalf("git status did not run the configured command, so the check above proves nothing: %v", err)
	}
}
