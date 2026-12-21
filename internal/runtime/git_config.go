// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"enclave/internal/mounts"
	"enclave/internal/util"
)

func (r *Runtime) protectGitConfigFiles(acc *mountAccumulator) error {
	paths, mustNotCreate, err := hostGitConfigPaths(r.host.Home, r.project.Dir)
	if err != nil {
		return err
	}
	for path, referrer := range mustNotCreate {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) || !mounts.Creatable(acc.mounts, path) {
			continue
		}
		// An empty hooks directory or config file does not change what Git
		// does, and once it exists it can be mounted read-only.
		var err error
		switch referrer {
		case defaultHooksDir:
			err = os.Mkdir(path, 0o755) // #nosec G301 -- matches the directory git init creates.
		case worktreeConfigFile:
			err = os.WriteFile(path, nil, 0o644) // #nosec G306 -- matches the config files Git creates.
		}
		if err != nil {
			return fmt.Errorf("create empty Git metadata: %w", err)
		}
	}
	if err := mounts.RefuseCreatable(acc.mounts, mustNotCreate); err != nil {
		return err
	}
	acc.protectedFiles, acc.mustNotCreate = paths, mustNotCreate
	acc.mounts, err = mounts.ProtectFiles(acc.mounts, paths)
	return err
}

const (
	defaultHooksDir    = "Git's default hooks location"
	worktreeConfigFile = "extensions.worktreeConfig"
)

func worktreeConfigEnabled(home, dir string) bool {
	output, _ := hostGitOutput(home, dir, "config", "--type=bool", "--get", "extensions.worktreeConfig")
	return strings.TrimSpace(string(output)) == "true"
}

// gitPath resolves a path inside the repository metadata of dir. Query one
// name per call: rev-parse emits literal newlines in paths, so batched output
// cannot be split unambiguously into individual paths.
func gitPath(home, dir, name string) (string, error) {
	output, err := hostGitOutput(home, dir, "rev-parse", "--git-path", name)
	if err != nil {
		return "", err
	}
	path := strings.TrimSuffix(string(output), "\n")
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return path, nil
}

// hooksReferrer describes what makes Git use the hooks directory of the
// repository at gitDir, as seen from dir.
func hooksReferrer(home, dir, gitDir, hooks string) string {
	if hooks == filepath.Join(gitDir, "hooks") {
		return defaultHooksDir
	}
	output, _ := hostGitOutput(home, dir, "config", "--show-origin", "--get", "core.hooksPath")
	origin, _, _ := strings.Cut(string(output), "\t")
	return "core.hooksPath in " + strings.TrimPrefix(origin, "file:")
}

// addDefaultHooks also protects the default hooks directory of the repository
// at gitDir when core.hooksPath names another directory: Git falls back to the
// default as soon as the setting is removed.
func addDefaultHooks(paths []string, mustNotCreate map[string]string, gitDir, hooks string) []string {
	defaultHooks := filepath.Join(gitDir, "hooks")
	if hooks == defaultHooks {
		return paths
	}
	mustNotCreate[defaultHooks] = defaultHooksDir
	return append(paths, defaultHooks)
}

// gitModuleDirs lists the submodule repositories below a modules directory.
// Submodule names may contain slashes, and submodules nest under modules/.
func gitModuleDirs(modules string) ([]string, error) {
	entries, err := os.ReadDir(modules)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("discover submodule repositories: %w", err)
	}
	var dirs []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(modules, entry.Name())
		if _, err := os.Stat(filepath.Join(dir, "HEAD")); err == nil {
			dirs = append(dirs, dir)
			dir = filepath.Join(dir, "modules")
		}
		nested, err := gitModuleDirs(dir)
		if err != nil {
			return nil, err
		}
		dirs = append(dirs, nested...)
	}
	return dirs, nil
}

// gitConfigFiles lists the config files Git reads in dir, with the include
// targets they name, and records what refers to each target.
func gitConfigFiles(home, dir string, mustNotCreate map[string]string) ([]string, error) {
	output, err := hostGitOutput(home, dir, "config", "--includes", "--show-origin", "--null", "--list")
	if err != nil {
		return nil, fmt.Errorf("discover Git config files in %s: %w", dir, err)
	}
	parts := strings.Split(string(output), "\x00")
	if len(parts)%2 != 1 || parts[len(parts)-1] != "" {
		return nil, fmt.Errorf("discover Git config files in %s: invalid origin output", dir)
	}
	var paths []string
	for i := 0; i < len(parts)-1; i += 2 {
		origin, ok := strings.CutPrefix(parts[i], "file:")
		if !ok {
			continue
		}
		if !filepath.IsAbs(origin) {
			origin = filepath.Join(dir, origin)
		}
		paths = append(paths, origin)
		key, value, _ := strings.Cut(parts[i+1], "\n")
		// Empty included files produce no origin records of their own.
		if value != "" && (key == "include.path" || (strings.HasPrefix(key, "includeif.") && strings.HasSuffix(key, ".path"))) {
			include := util.ExpandTilde(value, home)
			if !filepath.IsAbs(include) {
				include = filepath.Join(filepath.Dir(origin), include)
			}
			paths = append(paths, include)
			mustNotCreate[include] = key + " in " + origin
		}
	}
	return paths, nil
}

// Discover config files and hooks directories without granting access to any
// new host paths. The mount layer only protects what an existing bind mount
// already exposes. The second result maps paths that Git would read once they
// exist to what refers to them.
func hostGitConfigPaths(home, projectDir string) ([]string, map[string]string, error) {
	var paths []string
	mustNotCreate := make(map[string]string)
	// Empty config files have no --show-origin records.
	if global, ok := os.LookupEnv("GIT_CONFIG_GLOBAL"); ok {
		if global != "" {
			paths = append(paths, global)
		}
	} else {
		xdg := os.Getenv("XDG_CONFIG_HOME")
		if xdg == "" {
			xdg = filepath.Join(home, ".config")
		}
		paths = append(paths, filepath.Join(home, ".gitconfig"), filepath.Join(xdg, "git", "config"))
	}
	switch strings.ToLower(os.Getenv("GIT_CONFIG_NOSYSTEM")) {
	case "", "0", "false", "no", "off":
		if system := os.Getenv("GIT_CONFIG_SYSTEM"); system != "" {
			paths = append(paths, system)
		}
	}
	// Environment overrides can be relative to Git's working directory.
	for i, path := range paths {
		if !filepath.IsAbs(path) {
			paths[i] = filepath.Join(projectDir, path)
		}
	}
	gitPointer := filepath.Join(projectDir, ".git")
	if info, err := os.Lstat(gitPointer); err == nil && info.Mode().IsRegular() {
		paths = append(paths, gitPointer)
	}
	files, err := gitConfigFiles(home, projectDir, mustNotCreate)
	if err != nil {
		return nil, nil, err
	}
	paths = append(paths, files...)
	// These may be empty, and config.worktree may exist before worktreeConfig
	// is enabled, so neither is necessarily present in --show-origin output.
	// Pointer files must also stay fixed to prevent redirecting Git elsewhere.
	var hooks string
	repository := len(paths)
	for _, name := range []string{"config", "config.worktree", "commondir", "gitdir", "hooks"} {
		path, err := gitPath(home, projectDir, name)
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 {
				// Sessions outside a repository still protect exposed global config.
				return paths, mustNotCreate, nil
			}
			return nil, nil, fmt.Errorf("locate Git %s: %w", name, err)
		}
		paths = append(paths, path)
		hooks = path
	}
	output, err := hostGitOutput(home, projectDir, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, nil, fmt.Errorf("locate Git common directory: %w", err)
	}
	common := strings.TrimSuffix(string(output), "\n")
	if !filepath.IsAbs(common) {
		common = filepath.Join(projectDir, common)
	}
	paths = append(paths, filepath.Join(common, "config.worktree"))
	mustNotCreate[hooks] = hooksReferrer(home, projectDir, common, hooks)
	paths = addDefaultHooks(paths, mustNotCreate, common, hooks)
	entries, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("discover sibling worktree config: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			for _, name := range []string{"config.worktree", "commondir", "gitdir"} {
				paths = append(paths, filepath.Join(common, "worktrees", entry.Name(), name))
			}
		}
	}
	if worktreeConfigEnabled(home, projectDir) {
		for _, path := range paths[repository:] {
			if filepath.Base(path) == "config.worktree" {
				mustNotCreate[path] = worktreeConfigFile
			}
		}
	}
	modules, err := gitModuleDirs(filepath.Join(common, "modules"))
	if err != nil {
		return nil, nil, err
	}
	for _, module := range modules {
		for _, name := range []string{"config", "config.worktree", "commondir", "gitdir"} {
			paths = append(paths, filepath.Join(module, name))
		}
		if worktreeConfigEnabled(home, module) {
			mustNotCreate[filepath.Join(module, "config.worktree")] = worktreeConfigFile
		}
		files, err := gitConfigFiles(home, module, mustNotCreate)
		if err != nil {
			return nil, nil, err
		}
		paths = append(paths, files...)
		// A relative core.hooksPath is relative to the submodule's worktree,
		// which may be gone while its repository is kept.
		hooks := filepath.Join(module, "hooks")
		if worktree, err := hostGitOutput(home, module, "rev-parse", "--show-toplevel"); err == nil {
			dir := strings.TrimSuffix(string(worktree), "\n")
			// The worktree's pointer file selects this repository.
			if info, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && info.Mode().IsRegular() {
				paths = append(paths, filepath.Join(dir, ".git"))
			}
			if hooks, err = gitPath(home, dir, "hooks"); err != nil {
				return nil, nil, fmt.Errorf("locate submodule hooks: %w", err)
			}
			mustNotCreate[hooks] = hooksReferrer(home, dir, module, hooks)
		} else {
			mustNotCreate[hooks] = defaultHooksDir
		}
		paths = addDefaultHooks(append(paths, hooks), mustNotCreate, module, hooks)
	}
	return paths, mustNotCreate, nil
}
