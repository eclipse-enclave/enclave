// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package mounts

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"enclave/internal/backend"
	"enclave/internal/model"
)

func TestProtectFilesMountAliases(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitdir := filepath.Join(root, ".git")
	if err := os.Mkdir(gitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(gitdir, "config")
	if err := os.WriteFile(config, []byte("[core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "config-link")
	if err := os.Symlink(config, link); err != nil {
		t.Fatal(err)
	}
	existing := []backend.Mount{
		{Type: backend.MountTypeBind, Source: root, ContainerPath: "/workspace"},
		{Type: backend.MountTypeBind, Source: gitdir, ContainerPath: "/metadata"},
		{Type: backend.MountTypeBind, Source: config, ContainerPath: "/direct"},
		{Type: backend.MountTypeBind, Source: root, ContainerPath: "/readonly", ReadOnly: true},
		{Type: backend.MountTypeBind, Source: gitdir, ContainerPath: "/readonly/.git"},
		{Type: backend.MountTypeBind, Source: root, ContainerPath: "/hidden"},
		{Type: backend.MountTypeVolume, Source: "unrelated", ContainerPath: "/hidden/.git"},
	}
	got, err := ProtectFiles(existing, []string{config, link, config, filepath.Join(root, "missing"), filepath.Join(t.TempDir(), "unexposed")})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"/workspace/.git/config": true, "/metadata/config": true, "/direct": true, "/readonly/.git/config": true}
	for _, mount := range got {
		if mount.Source == config {
			if !want[mount.ContainerPath] || !mount.ReadOnly {
				t.Fatalf("unexpected config mount: %+v", mount)
			}
			delete(want, mount.ContainerPath)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing protected aliases: %v", want)
	}
	if existing[2].ReadOnly {
		t.Error("mutated caller's input mounts")
	}
	again, err := ProtectFiles(got, []string{config})
	if err != nil || !reflect.DeepEqual(again, got) {
		t.Fatalf("protection must be idempotent: %v\n%+v", err, again)
	}
}

func TestProtectFilesDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(root, ".git", "hooks")
	nested := filepath.Join(hooks, "lib", "config")
	if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	existing := []backend.Mount{
		{Type: backend.MountTypeBind, Source: root, ContainerPath: "/workspace"},
		{Type: backend.MountTypeBind, Source: hooks, ContainerPath: "/direct"},
		{Type: backend.MountTypeBind, Source: root, ContainerPath: "/hidden"},
		{Type: backend.MountTypeVolume, Source: "unrelated", ContainerPath: "/hidden/.git"},
	}
	// The file inside the directory comes first: its parent anchors are
	// writable binds and must not reopen the protected directory.
	got, err := ProtectFiles(existing, []string{nested, hooks, filepath.Join(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"/workspace/.git/hooks": true, "/direct": true}
	for _, mount := range got {
		for target := range map[string]bool{"/workspace/.git/hooks": true, "/direct": true, "/hidden/.git/hooks": true} {
			if !mount.ReadOnly && mount.Type == backend.MountTypeBind && (mount.ContainerPath == target || strings.HasPrefix(mount.ContainerPath, target+"/")) {
				t.Errorf("writable mount inside a protected directory: %+v", mount)
			}
		}
		if mount.Source == hooks {
			if !want[mount.ContainerPath] || !mount.ReadOnly {
				t.Fatalf("unexpected hooks mount: %+v", mount)
			}
			delete(want, mount.ContainerPath)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing protected aliases %v in %+v", want, got)
	}
	if existing[1].ReadOnly {
		t.Error("mutated caller's input mounts")
	}
	again, err := ProtectFiles(got, []string{nested, hooks})
	if err != nil || !reflect.DeepEqual(again, got) {
		t.Fatalf("protection must be idempotent: %v\n%+v", err, again)
	}
}

func TestRefuseCreatable(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	// A symlink above every mount, like /tmp on macOS, is not the session's.
	outer := t.TempDir()
	if err := os.Symlink(root, filepath.Join(outer, "host-link")); err != nil {
		t.Fatal(err)
	}
	viaHostLink := filepath.Join(outer, "host-link")
	bind := func(source, target string, readOnly bool) backend.Mount {
		return backend.Mount{Type: backend.MountTypeBind, Source: source, ContainerPath: target, ReadOnly: readOnly}
	}
	missing := filepath.Join(root, ".git", "new", "include")
	for name, tc := range map[string]struct {
		mounts    []backend.Mount
		path      string
		creatable bool
	}{
		"writable project":        {[]backend.Mount{bind(root, "/workspace", false)}, missing, true},
		"through a symlink":       {[]backend.Mount{bind(root, "/workspace", false)}, filepath.Join(root, "link", ".git", "new", "include"), true},
		"existing behind a link":  {[]backend.Mount{bind(root, "/workspace", false)}, filepath.Join(root, "link", ".git"), true},
		"link in read-only mount": {[]backend.Mount{bind(root, "/workspace", true)}, filepath.Join(root, "link", ".git"), false},
		"existing via host link":  {[]backend.Mount{bind(root, "/workspace", false)}, filepath.Join(viaHostLink, ".git"), false},
		"missing via host link":   {[]backend.Mount{bind(viaHostLink, "/workspace", false)}, filepath.Join(viaHostLink, ".git", "new", "include"), true},
		"read-only project":       {[]backend.Mount{bind(root, "/workspace", true)}, missing, false},
		"not mounted":             {[]backend.Mount{bind(filepath.Join(root, "link"), "/workspace", true)}, filepath.Join(t.TempDir(), "include"), false},
		"existing path":           {[]backend.Mount{bind(root, "/workspace", false)}, filepath.Join(root, ".git"), false},
		"replaceable symlink":     {[]backend.Mount{bind(root, "/workspace", false)}, filepath.Join(root, "link"), true},
		"read-only symlink":       {[]backend.Mount{bind(root, "/workspace", true)}, filepath.Join(root, "link"), false},
		"hidden by read-only git": {[]backend.Mount{bind(root, "/workspace", false), bind(filepath.Join(root, ".git"), "/workspace/.git", true)}, missing, false},
		"writable alias of git":   {[]backend.Mount{bind(root, "/workspace", true), bind(filepath.Join(root, ".git"), "/metadata", false)}, missing, true},
		"hidden by a volume":      {[]backend.Mount{bind(root, "/workspace", false), {Type: backend.MountTypeVolume, Source: "v", ContainerPath: "/workspace/.git"}}, missing, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Creatable(tc.mounts, tc.path); got != tc.creatable {
				t.Fatalf("Creatable = %v, want %v", got, tc.creatable)
			}
			err := RefuseCreatable(tc.mounts, map[string]string{tc.path: "include.path in /origin"})
			if (err != nil) != tc.creatable {
				t.Fatalf("RefuseCreatable = %v, want refusal %v", err, tc.creatable)
			}
			if err != nil && (!strings.Contains(err.Error(), tc.path) || !strings.Contains(err.Error(), "include.path in /origin")) {
				t.Fatalf("refusal %q must name the path and what refers to it", err)
			}
		})
	}
}

func TestValidateExtraDirsWithExistingSkipsDuplicate(t *testing.T) {
	dir := t.TempDir()

	got, err := ValidateExtraDirsWithExisting([]string{dir}, []string{dir}, "/project", "")
	if err != nil {
		t.Fatalf("ValidateExtraDirsWithExisting returned error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected duplicate directory to be skipped, got %v", got)
	}
}

func TestAddAdditionalSetsReadOnlyFlag(t *testing.T) {
	var mountArgs []backend.Mount
	AddAdditional(&mountArgs, []string{"/tmp/rw"}, false)
	AddAdditional(&mountArgs, []string{"/tmp/ro"}, true)

	if len(mountArgs) != 2 {
		t.Fatalf("expected 2 mounts, got %d", len(mountArgs))
	}
	if mountArgs[0].ReadOnly {
		t.Fatalf("expected first mount to be read-write")
	}
	if !mountArgs[1].ReadOnly {
		t.Fatalf("expected second mount to be read-only")
	}
}

func TestApplyProjectMountMode(t *testing.T) {
	t.Run("readonly forces bind mount read-only", func(t *testing.T) {
		mount := backend.Mount{Type: backend.MountTypeBind}
		ApplyProjectMountMode(&mount, model.ProjectMountReadonly)
		if !mount.ReadOnly {
			t.Fatalf("expected bind mount to be read-only")
		}
	})

	t.Run("writable mode does not downgrade read-only", func(t *testing.T) {
		mount := backend.Mount{Type: backend.MountTypeBind, ReadOnly: true}
		ApplyProjectMountMode(&mount, model.ProjectMountWritable)
		if !mount.ReadOnly {
			t.Fatalf("expected existing read-only flag to be preserved")
		}
	})

	t.Run("volume mount is unchanged", func(t *testing.T) {
		mount := backend.Mount{Type: backend.MountTypeVolume}
		ApplyProjectMountMode(&mount, model.ProjectMountReadonly)
		if mount.ReadOnly {
			t.Fatalf("expected non-bind mount to remain writable")
		}
	})

	t.Run("nil mount is ignored", func(t *testing.T) {
		ApplyProjectMountMode(nil, model.ProjectMountReadonly)
	})
}

// makeProject prepares a project dir at <root>/project with a `.git` regular
// file containing the given pointer body. Returns the model.Project that
// AddWorktree expects (Dir == RealDir, both canonicalized).
func makeProject(t *testing.T, gitFileContent string) (model.Project, string) {
	t.Helper()
	root := t.TempDir()
	// Resolve symlinks so RealDir matches what AddWorktree compares against.
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	projectDir := filepath.Join(resolvedRoot, "project")
	if err := os.Mkdir(projectDir, 0o755); err != nil {
		t.Fatalf("create project dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".git"), []byte(gitFileContent), 0o644); err != nil {
		t.Fatalf("write .git pointer: %v", err)
	}
	return model.Project{Dir: projectDir, RealDir: projectDir, Name: "project"}, resolvedRoot
}

func TestAddWorktree_RejectsGitdirOutsideProject_HomeSSH(t *testing.T) {
	// Simulate `gitdir: <somewhere outside project>` — use a sibling tmp dir
	// to stand in for `/home/<user>/.ssh` (we can't actually point at the user's
	// real .ssh in tests).
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	outside := filepath.Join(resolvedRoot, "fake-ssh")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatalf("create outside dir: %v", err)
	}
	projectDir := filepath.Join(resolvedRoot, "project")
	if err := os.Mkdir(projectDir, 0o755); err != nil {
		t.Fatalf("create project dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".git"), []byte("gitdir: "+outside+"\n"), 0o644); err != nil {
		t.Fatalf("write .git: %v", err)
	}

	project := model.Project{Dir: projectDir, RealDir: projectDir, Name: "project"}
	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, false, SensitivePaths{})

	if len(mountArgs) != 0 {
		t.Fatalf("expected no mounts for outside-project gitdir, got %v", mountArgs)
	}
}

func TestAddWorktree_RejectsGitdirInSystemDir(t *testing.T) {
	// `gitdir: /etc` — should be rejected even before the within-project check
	// because /etc is a system dir; but the within-project check fires first.
	// Either way, the mount must not be added.
	project, _ := makeProject(t, "gitdir: /etc\n")
	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, false, SensitivePaths{})
	if len(mountArgs) != 0 {
		t.Fatalf("expected no mounts for /etc gitdir, got %v", mountArgs)
	}
}

func TestAddWorktree_AllowsVerifiedExternalLinkedWorktree(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	projectDir := filepath.Join(resolvedRoot, "project")
	commonDir := filepath.Join(resolvedRoot, "main", ".git")
	gitdir := filepath.Join(commonDir, "worktrees", "project")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("create project dir: %v", err)
	}
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatalf("create gitdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatalf("write project .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "gitdir"), []byte(filepath.Join(projectDir, ".git")+"\n"), 0o644); err != nil {
		t.Fatalf("write gitdir back pointer: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}

	project := model.Project{Dir: projectDir, RealDir: projectDir, Name: "project"}
	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, false, NewSensitivePaths(resolvedRoot, nil, nil))

	if len(mountArgs) != 2 {
		t.Fatalf("expected gitdir + commondir mounts, got %d: %v", len(mountArgs), mountArgs)
	}
	for i, m := range mountArgs {
		if m.ReadOnly {
			t.Fatalf("expected mount %d to be writable: %v", i, m)
		}
	}
	if mountArgs[0].Source != gitdir {
		t.Fatalf("gitdir mount source: got %q want %q", mountArgs[0].Source, gitdir)
	}
	if mountArgs[1].Source != commonDir {
		t.Fatalf("commondir mount source: got %q want %q", mountArgs[1].Source, commonDir)
	}
}

func TestAddWorktree_RejectsSensitiveExternalWorktree(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	projectDir := filepath.Join(home, "code", "dots")
	commonDir := filepath.Join(home, ".dotfiles")
	gitdir := filepath.Join(commonDir, "worktrees", "dots")
	for _, dir := range []string{projectDir, gitdir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatalf("write project .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "gitdir"), []byte(filepath.Join(projectDir, ".git")+"\n"), 0o644); err != nil {
		t.Fatalf("write gitdir back pointer: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}

	project := model.Project{Dir: projectDir, RealDir: projectDir, Name: "dots"}
	// The zero SensitivePaths protects nothing, so the fixture mounts both paths:
	// the refusal below comes from the sensitive-path check.
	var control []backend.Mount
	AddWorktree(&control, project, &[]string{}, false, SensitivePaths{})
	if len(control) != 2 {
		t.Fatalf("fixture is not a verified external worktree, got %v", control)
	}

	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, false, NewSensitivePaths(home, nil, nil))

	if len(mountArgs) != 0 {
		t.Fatalf("expected no mounts for a worktree whose repository is in ~/.dotfiles, got %v", mountArgs)
	}
}

func TestAddWorktree_RejectsForgedExternalWorktreeForDifferentProject(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	attackerDir := filepath.Join(resolvedRoot, "attacker")
	victimDir := filepath.Join(resolvedRoot, "victim")
	commonDir := filepath.Join(resolvedRoot, "main", ".git")
	victimGitdir := filepath.Join(commonDir, "worktrees", "victim")
	if err := os.MkdirAll(attackerDir, 0o755); err != nil {
		t.Fatalf("create attacker dir: %v", err)
	}
	if err := os.MkdirAll(victimDir, 0o755); err != nil {
		t.Fatalf("create victim dir: %v", err)
	}
	if err := os.MkdirAll(victimGitdir, 0o755); err != nil {
		t.Fatalf("create victim gitdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(attackerDir, ".git"), []byte("gitdir: "+victimGitdir+"\n"), 0o644); err != nil {
		t.Fatalf("write attacker .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(victimDir, ".git"), []byte("gitdir: "+victimGitdir+"\n"), 0o644); err != nil {
		t.Fatalf("write victim .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(victimGitdir, "gitdir"), []byte(filepath.Join(victimDir, ".git")+"\n"), 0o644); err != nil {
		t.Fatalf("write victim gitdir back pointer: %v", err)
	}
	if err := os.WriteFile(filepath.Join(victimGitdir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}

	project := model.Project{Dir: attackerDir, RealDir: attackerDir, Name: "attacker"}
	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, false, SensitivePaths{})

	if len(mountArgs) != 0 {
		t.Fatalf("expected no mounts for forged external worktree pointer, got %v", mountArgs)
	}
}

func TestAddWorktree_RejectsSymlinkedGitFile(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	victimDir := filepath.Join(resolvedRoot, "victim")
	attackerDir := filepath.Join(resolvedRoot, "attacker")
	commonDir := filepath.Join(resolvedRoot, "main", ".git")
	victimGitdir := filepath.Join(commonDir, "worktrees", "victim")
	if err := os.MkdirAll(victimDir, 0o755); err != nil {
		t.Fatalf("create victim dir: %v", err)
	}
	if err := os.MkdirAll(attackerDir, 0o755); err != nil {
		t.Fatalf("create attacker dir: %v", err)
	}
	if err := os.MkdirAll(victimGitdir, 0o755); err != nil {
		t.Fatalf("create victim gitdir: %v", err)
	}
	victimGitFile := filepath.Join(victimDir, ".git")
	if err := os.WriteFile(victimGitFile, []byte("gitdir: "+victimGitdir+"\n"), 0o644); err != nil {
		t.Fatalf("write victim .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(victimGitdir, "gitdir"), []byte(victimGitFile+"\n"), 0o644); err != nil {
		t.Fatalf("write victim gitdir back pointer: %v", err)
	}
	if err := os.WriteFile(filepath.Join(victimGitdir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}
	if err := os.Symlink(victimGitFile, filepath.Join(attackerDir, ".git")); err != nil {
		t.Fatalf("symlink attacker .git: %v", err)
	}

	project := model.Project{Dir: attackerDir, RealDir: attackerDir, Name: "attacker"}
	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, false, SensitivePaths{})

	if len(mountArgs) != 0 {
		t.Fatalf("expected no mounts for symlinked .git file, got %v", mountArgs)
	}
}

func TestReadRegularFileInDirRejectsOversizedFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte(strings.Repeat("x", maxWorktreeMetadataBytes+1)), 0o644); err != nil {
		t.Fatalf("write oversized .git: %v", err)
	}

	if _, err := readRegularFileInDir(dir, ".git"); err == nil {
		t.Fatalf("expected oversized metadata file to be rejected")
	}
}

func TestAddWorktree_AllowsLegitimateGitdirInsideProject(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	projectDir := filepath.Join(resolvedRoot, "project")
	gitdir := filepath.Join(projectDir, ".gitwt", "wt-foo")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatalf("create gitdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".git"), []byte("gitdir: ./.gitwt/wt-foo\n"), 0o644); err != nil {
		t.Fatalf("write .git: %v", err)
	}

	project := model.Project{Dir: projectDir, RealDir: projectDir, Name: "project"}
	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, false, SensitivePaths{})

	if len(mountArgs) != 1 {
		t.Fatalf("expected exactly one gitdir mount, got %d: %v", len(mountArgs), mountArgs)
	}
	if mountArgs[0].Source != gitdir {
		t.Fatalf("unexpected mount source: got %q want %q", mountArgs[0].Source, gitdir)
	}
	if mountArgs[0].ReadOnly {
		t.Fatalf("expected gitdir mount to be writable")
	}
}

func TestAddWorktree_SkipsPathsThatCannotBeMounted(t *testing.T) {
	for _, tc := range []struct {
		name, gitdir, commondir string
		linked                  bool
	}{
		{name: "gitdir with a comma", gitdir: "wt,source=other"},
		{name: "gitdir with a quote", gitdir: "wt\"quoted"},
		{name: "gitdir with a colon", gitdir: "wt:other"},
		{name: "link to a gitdir with a comma", gitdir: "wt,source=other", linked: true},
		{name: "commondir with a comma", gitdir: "wt", commondir: "common,source=other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projectDir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{tc.gitdir, tc.commondir} {
				if err := os.MkdirAll(filepath.Join(projectDir, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.commondir != "" {
				if err := os.WriteFile(filepath.Join(projectDir, tc.gitdir, "commondir"), []byte("../"+tc.commondir+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			pointer := tc.gitdir
			if tc.linked {
				pointer = "wt-link"
				if err := os.Symlink(tc.gitdir, filepath.Join(projectDir, pointer)); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(projectDir, ".git"), []byte("gitdir: ./"+pointer+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			project := model.Project{Dir: projectDir, RealDir: projectDir, Name: "project"}
			var mountArgs []backend.Mount
			AddWorktree(&mountArgs, project, &[]string{}, false, SensitivePaths{})
			want := 0
			if tc.commondir != "" {
				want = 1 // the gitdir
			}
			if len(mountArgs) != want || (want == 1 && strings.ContainsAny(mountArgs[0].Source, mountPathDelimiters)) {
				t.Fatalf("mounts = %v, want %d without a delimiter", mountArgs, want)
			}
		})
	}
}

func TestAddWorktree_ReadOnlyMountsMetadata(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	projectDir := filepath.Join(resolvedRoot, "project")
	gitdir := filepath.Join(projectDir, ".gitwt", "wt-foo")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatalf("create gitdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".git"), []byte("gitdir: ./.gitwt/wt-foo\n"), 0o644); err != nil {
		t.Fatalf("write .git: %v", err)
	}

	project := model.Project{Dir: projectDir, RealDir: projectDir, Name: "project"}
	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, true, SensitivePaths{})

	if len(mountArgs) != 1 {
		t.Fatalf("expected exactly one gitdir mount, got %d: %v", len(mountArgs), mountArgs)
	}
	if mountArgs[0].Source != gitdir {
		t.Fatalf("unexpected mount source: got %q want %q", mountArgs[0].Source, gitdir)
	}
	if !mountArgs[0].ReadOnly {
		t.Fatalf("expected gitdir mount to be read-only")
	}
}

func TestAddWorktree_RejectsCommondirOutsideProject(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	projectDir := filepath.Join(resolvedRoot, "project")
	gitdir := filepath.Join(projectDir, ".evil", "gitdir")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatalf("create gitdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".git"), []byte("gitdir: ./.evil/gitdir\n"), 0o644); err != nil {
		t.Fatalf("write .git: %v", err)
	}
	// commondir points to /etc — outside project AND a system dir.
	if err := os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("/etc\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}

	project := model.Project{Dir: projectDir, RealDir: projectDir, Name: "project"}
	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, false, SensitivePaths{})

	// The benign in-project gitdir should still be mounted, but commondir must not.
	if len(mountArgs) != 1 {
		t.Fatalf("expected exactly one mount (gitdir only), got %d: %v", len(mountArgs), mountArgs)
	}
	if mountArgs[0].Source != gitdir {
		t.Fatalf("unexpected mount source: got %q want %q", mountArgs[0].Source, gitdir)
	}
	if mountArgs[0].ReadOnly {
		t.Fatalf("expected gitdir mount to be writable")
	}
}

func TestAddWorktree_AllowsCommondirInsideProject(t *testing.T) {
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve tempdir: %v", err)
	}
	projectDir := filepath.Join(resolvedRoot, "project")
	gitdir := filepath.Join(projectDir, ".gitwt", "wt-foo")
	commondir := filepath.Join(projectDir, ".gitwt", "common")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatalf("create gitdir: %v", err)
	}
	if err := os.MkdirAll(commondir, 0o755); err != nil {
		t.Fatalf("create commondir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".git"), []byte("gitdir: ./.gitwt/wt-foo\n"), 0o644); err != nil {
		t.Fatalf("write .git: %v", err)
	}
	// commondir contents: a relative path resolved against gitdir.
	if err := os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../common\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}

	project := model.Project{Dir: projectDir, RealDir: projectDir, Name: "project"}
	var mountArgs []backend.Mount
	validated := []string{}
	AddWorktree(&mountArgs, project, &validated, false, SensitivePaths{})

	if len(mountArgs) != 2 {
		t.Fatalf("expected gitdir + commondir mounts, got %d: %v", len(mountArgs), mountArgs)
	}
	for i, m := range mountArgs {
		if m.ReadOnly {
			t.Fatalf("expected mount %d to be writable: %v", i, m)
		}
	}
	if mountArgs[0].Source != gitdir {
		t.Fatalf("gitdir mount source: got %q want %q", mountArgs[0].Source, gitdir)
	}
	if mountArgs[1].Source != commondir {
		t.Fatalf("commondir mount source: got %q want %q", mountArgs[1].Source, commondir)
	}
}

func TestValidateExtraDirsHintsAtEscapedPrefix(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "+cache"), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	_, err := ValidateExtraDirsWithExisting([]string{"cache"}, nil, "", "")
	if err == nil || !strings.Contains(err.Error(), "did you mean ./+cache?") {
		t.Fatalf("err = %v, want a hint at ./+cache", err)
	}
}
