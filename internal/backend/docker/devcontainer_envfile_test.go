// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package docker

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"enclave/internal/config"
	"enclave/internal/devcontainer"
	dockercmd "enclave/internal/docker"
)

// envFileTree is a project directory next to a directory outside it, each with
// an env file, plus absolute and relative symlinks from the project to both.
type envFileTree struct {
	project   string
	outside   string
	inside    string
	other     string
	insideEnv []string
}

func newEnvFileTree(t *testing.T) envFileTree {
	t.Helper()
	parent := t.TempDir()
	tree := envFileTree{
		project: filepath.Join(parent, "project"),
		outside: filepath.Join(parent, "outside"),
	}
	tree.inside = filepath.Join(tree.project, ".devcontainer", "devcontainer.env")
	tree.other = filepath.Join(tree.outside, "other.env")
	long := strings.Repeat("a", 128*1024)
	tree.insideEnv = []string{"A=one", "A=two", "LONG=" + long}
	mustMkdir(t, filepath.Dir(tree.inside))
	mustMkdir(t, filepath.Join(tree.project, "sub"))
	mustMkdir(t, tree.outside)
	mustWrite(t, tree.inside, "export A='one'\nA=\"two\"\nLONG="+long+"\n")
	mustWrite(t, tree.other, "OUTSIDE=outside-value\n")
	mustSymlink(t, tree.other, filepath.Join(tree.project, "outside-file.env"))
	mustSymlink(t, tree.outside, filepath.Join(tree.project, "outside-dir"))
	mustSymlink(t, tree.inside, filepath.Join(tree.project, "inside-file.env"))
	mustSymlink(t, ".devcontainer", filepath.Join(tree.project, "inside-dir"))
	mustSymlink(t, filepath.Dir(tree.inside), filepath.Join(tree.project, "absolute-dir"))
	mustSymlink(t, ".devcontainer/devcontainer.env", filepath.Join(tree.project, "inside-relative.env"))
	mustSymlink(t, "../outside/other.env", filepath.Join(tree.project, "outside-relative.env"))
	return tree
}

func applyEnvFileRunArgs(t *testing.T, project string, args ...string) ([]string, string) {
	t.Helper()
	config := &dockercmd.ContainerConfig{}
	b := newDevcontainerBackend(project, args...)
	warnings := captureStderr(t, func() { b.applyDevcontainerRunArgs(config, &dockercmd.HostConfig{}) })
	return config.Env, warnings
}

func envFileSpellings(path string) [][]string {
	return [][]string{{"--env-file", path}, {"--env-file=" + path}}
}

func TestDevcontainerEnvFileReadsProjectFiles(t *testing.T) {
	tree := newEnvFileTree(t)
	for _, path := range []string{
		tree.inside,
		tree.project + "/sub/../.devcontainer/devcontainer.env",
		".devcontainer/devcontainer.env",
		"./.devcontainer/devcontainer.env",
		"sub/../.devcontainer/devcontainer.env",
		"inside-dir/devcontainer.env",
		filepath.Join(tree.project, "inside-dir", "devcontainer.env"),
		"inside-relative.env",
	} {
		for _, args := range envFileSpellings(path) {
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				env, warnings := applyEnvFileRunArgs(t, tree.project, args...)
				if !reflect.DeepEqual(env, tree.insideEnv) {
					t.Fatalf("environment has %d values, want %d", len(env), len(tree.insideEnv))
				}
				if warnings != "" {
					t.Fatalf("unexpected warnings: %q", warnings)
				}
			})
		}
	}
}

func TestDevcontainerEnvFileIgnoresFilesOutsideProject(t *testing.T) {
	tree := newEnvFileTree(t)
	for _, path := range []string{
		tree.other,
		tree.project + "/../outside/other.env",
		"../outside/other.env",
		"sub/../../outside/other.env",
		"outside-file.env",
		filepath.Join(tree.project, "outside-file.env"),
		"outside-dir/other.env",
		filepath.Join(tree.project, "outside-dir", "other.env"),
		"inside-file.env",
		"outside-relative.env",
		"absolute-dir/devcontainer.env",
		filepath.Join(tree.project, "absolute-dir", "devcontainer.env"),
		".devcontainer",
		"missing.env",
		tree.project,
	} {
		for _, args := range envFileSpellings(path) {
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				env, warnings := applyEnvFileRunArgs(t, tree.project, args...)
				if len(env) != 0 {
					t.Fatalf("environment = %v, want none", env)
				}
				if !strings.Contains(warnings, "Ignoring devcontainer runArgs --env-file") {
					t.Fatalf("warnings = %q, want one for the env file", warnings)
				}
				if strings.Contains(warnings, "outside-value") {
					t.Fatalf("warning must not include file contents: %q", warnings)
				}
			})
		}
	}
}

func TestDevcontainerEnvFileRefusesPathsLeavingProject(t *testing.T) {
	tree := newEnvFileTree(t)
	for _, path := range []string{"..", "../other.env", "sub/../../outside/other.env", tree.other} {
		if _, err := readProjectEnvFile(tree.project, path); err == nil || err.Error() != "not inside the project directory" {
			t.Fatalf("readProjectEnvFile(%q) error = %v, want not inside the project directory", path, err)
		}
	}
}

func TestDevcontainerEnvFileReadsEachEntry(t *testing.T) {
	tree := newEnvFileTree(t)
	env, warnings := applyEnvFileRunArgs(t, tree.project, "--env-file", tree.other, "--env-file", ".devcontainer/devcontainer.env")
	if !reflect.DeepEqual(env, tree.insideEnv) {
		t.Fatalf("environment has %d values, want %d", len(env), len(tree.insideEnv))
	}
	if want := "Ignoring devcontainer runArgs --env-file \"" + tree.other + "\""; !strings.Contains(warnings, want) {
		t.Fatalf("warnings = %q, want %q", warnings, want)
	}
}

func TestDevcontainerEnvFileResolvesRelativePathsInProject(t *testing.T) {
	tree := newEnvFileTree(t)
	t.Chdir(tree.outside)
	for _, args := range envFileSpellings("other.env") {
		env, _ := applyEnvFileRunArgs(t, tree.project, args...)
		if len(env) != 0 {
			t.Fatalf("%v read the working directory: %v", args, env)
		}
	}
}

// newSpacedProject creates a project directory whose name ends in a space next
// to a directory with the same name without the space. Each holds an env file
// and a data directory.
func newSpacedProject(t *testing.T) (project string, sibling string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows drops trailing spaces from file names")
	}
	parent := t.TempDir()
	project = filepath.Join(parent, "project ")
	sibling = filepath.Join(parent, "project")
	for _, dir := range []string{project, sibling} {
		mustMkdir(t, filepath.Join(dir, "data"))
	}
	mustWrite(t, filepath.Join(project, "devcontainer.env"), "SOURCE=project\n")
	mustWrite(t, filepath.Join(sibling, "devcontainer.env"), "SOURCE=sibling\n")
	return project, sibling
}

func TestDevcontainerEnvFileUsesExactProjectDirectory(t *testing.T) {
	project, sibling := newSpacedProject(t)
	for _, path := range []string{"devcontainer.env", filepath.Join(project, "devcontainer.env")} {
		env, warnings := applyEnvFileRunArgs(t, project, "--env-file", path)
		if !reflect.DeepEqual(env, []string{"SOURCE=project"}) || warnings != "" {
			t.Fatalf("%q: environment = %v, warnings = %q, want the project's file", path, env, warnings)
		}
	}
	env, warnings := applyEnvFileRunArgs(t, project, "--env-file", filepath.Join(sibling, "devcontainer.env"))
	if len(env) != 0 {
		t.Fatalf("file in the neighbouring directory: environment = %v, want none", env)
	}
	if !strings.Contains(warnings, "Ignoring devcontainer runArgs --env-file") {
		t.Fatalf("warnings = %q, want one for the env file", warnings)
	}
}

func TestDevcontainerEnvFileFromResolvedSpecUsesExactProjectDirectory(t *testing.T) {
	project, _ := newSpacedProject(t)
	mustMkdir(t, filepath.Join(project, ".devcontainer"))
	mustWrite(t, filepath.Join(project, ".devcontainer", "devcontainer.json"),
		`{"image":"debian:bookworm","runArgs":["--env-file","devcontainer.env"]}`)
	resolved, err := config.ResolveProjectFromDir(project)
	if err != nil {
		t.Fatal(err)
	}
	spec, found, err := devcontainer.ResolveSpec(resolved, devcontainer.ResolveOptions{})
	if err != nil || !found {
		t.Fatalf("ResolveSpec found=%t err=%v", found, err)
	}
	env, _ := applyEnvFileRunArgs(t, resolved.Dir, spec.RuntimeConfig.RunArgs...)
	if !reflect.DeepEqual(env, []string{"SOURCE=project"}) {
		t.Fatalf("environment = %v, want the project's file", env)
	}
}

func TestDevcontainerEnvFileFromResolvedSpecStaysInProject(t *testing.T) {
	tree := newEnvFileTree(t)
	mustWrite(t, filepath.Join(tree.project, ".devcontainer", "devcontainer.json"),
		`{"image":"debian:bookworm","runArgs":["--env-file","${localWorkspaceFolder}/../outside/other.env"]}`)
	resolved, err := config.ResolveProjectFromDir(tree.project)
	if err != nil {
		t.Fatal(err)
	}
	spec, found, err := devcontainer.ResolveSpec(resolved, devcontainer.ResolveOptions{})
	if err != nil || !found {
		t.Fatalf("ResolveSpec found=%t err=%v", found, err)
	}
	env, warnings := applyEnvFileRunArgs(t, resolved.Dir, spec.RuntimeConfig.RunArgs...)
	if len(env) != 0 {
		t.Fatalf("environment = %v, want none", env)
	}
	if !strings.Contains(warnings, "Ignoring devcontainer runArgs --env-file") {
		t.Fatalf("warnings = %q, want one for the env file", warnings)
	}
}

func TestDevcontainerRunArgsVolumeUsesExactProjectDirectory(t *testing.T) {
	project, sibling := newSpacedProject(t)
	hostConfig := &dockercmd.HostConfig{}
	b := newDevcontainerBackend(project, "--volume", "./data:/relative", "--volume", filepath.Join(sibling, "data")+":/absolute")
	captureStderr(t, func() { b.applyDevcontainerRunArgs(&dockercmd.ContainerConfig{}, hostConfig) })
	sources := map[string]string{}
	for _, m := range hostConfig.Mounts {
		sources[m.Target] = m.Source
	}
	if got, want := sources["/relative"], filepath.Join(project, "data"); got != want {
		t.Fatalf("relative volume source = %q, want %q", got, want)
	}
	if source, ok := sources["/absolute"]; ok {
		t.Fatalf("volume from the neighbouring directory was mounted from %q", source)
	}
	if slices.ContainsFunc(hostConfig.Mounts, func(m dockercmd.Mount) bool { return strings.HasPrefix(m.Source, sibling+string(filepath.Separator)) }) {
		t.Fatalf("mounts include the neighbouring directory: %+v", hostConfig.Mounts)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target string, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}
