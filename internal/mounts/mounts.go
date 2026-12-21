// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package mounts

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"enclave/internal/backend"
	"enclave/internal/logx"
	"enclave/internal/model"
	"enclave/internal/util"
)

const maxWorktreeMetadataBytes = 4 * 1024

// ResolveExtraDir resolves an additional directory, as given on the command
// line or in config, to the symlink-resolved path it would be mounted from. It
// refuses directories that must never be mounted.
func ResolveExtraDir(dir string, home string) (string, error) {
	_, realPath, err := resolveDirPath(dir, home)
	return realPath, err
}

// resolveDirPath returns dir made absolute, for messages, and its resolved
// path.
func resolveDirPath(dir string, home string) (absPath string, realPath string, err error) {
	if home != "" {
		dir = util.ExpandTilde(dir, home)
	}

	written := dir
	// Convert relative paths to absolute
	if !filepath.IsAbs(dir) {
		dir, err = filepath.Abs(dir)
		if err != nil {
			err = fmt.Errorf("cannot resolve path: %s", dir)
			return
		}
	}
	info, statErr := os.Stat(dir)
	if statErr != nil || !info.IsDir() {
		err = fmt.Errorf("directory not found: %s%s", dir, prefixedDirHint(written))
		return
	}

	realPath, err = filepath.EvalSymlinks(dir)
	if err != nil {
		err = fmt.Errorf("cannot resolve path: %s", dir)
		return
	}

	if util.IsCriticalSystemDir(realPath) {
		err = fmt.Errorf("mounting critical system directory not allowed: %s", realPath)
		return
	}
	if isDisallowedHomeMount(realPath, home) {
		err = fmt.Errorf("mounting other users' home directories not allowed: %s", realPath)
		return
	}
	return dir, realPath, nil
}

func validateDirPath(dir string, validated *[]string, projectReal string, home string) (realPath string, skip bool, err error) {
	dir, realPath, err = resolveDirPath(dir, home)
	if err != nil {
		return
	}
	if realPath == projectReal {
		logx.Warnf("Skipping duplicate: %s (already mounted as project directory)", dir)
		skip = true
		return
	}
	if containsDir(*validated, realPath) {
		logx.Warnf("Skipping duplicate directory: %s", dir)
		skip = true
		return
	}
	if util.IsSystemDir(realPath) {
		logx.Warnf("Mounting system directory: %s (proceed with caution)", realPath)
	}

	*validated = append(*validated, realPath)
	return
}

// prefixedDirHint suggests the escaped form when a relative entry only
// exists with the leading + that the list merge stripped as an add directive.
func prefixedDirHint(written string) string {
	if filepath.IsAbs(written) {
		return ""
	}
	// #nosec G703 -- written is the user's own add_dirs entry; Stat only probes for the hint and nothing is mounted.
	if info, err := os.Stat("+" + written); err == nil && info.IsDir() {
		return " (did you mean ./+" + written + "?)"
	}
	return ""
}

func isDisallowedHomeMount(realPath string, home string) bool {
	if home == "" {
		return false
	}
	if !util.HasPathPrefix(realPath, "/home") {
		return false
	}
	return !util.HasPathPrefix(realPath, home)
}

func ValidateExtraDirsWithExisting(extraDirs []string, existing []string, projectReal string, home string) ([]string, error) {
	validated := append([]string{}, existing...)
	return validateExtraDirs(extraDirs, &validated, projectReal, home)
}

func validateExtraDirs(extraDirs []string, seen *[]string, projectReal string, home string) ([]string, error) {
	if seen == nil {
		seen = &[]string{}
	}

	var validated []string
	var errorsFound []string

	for _, dir := range extraDirs {
		realPath, skip, err := validateDirPath(dir, seen, projectReal, home)
		if err != nil {
			errorsFound = append(errorsFound, err.Error())
			continue
		}
		if skip {
			continue
		}
		validated = append(validated, realPath)
	}

	if len(errorsFound) > 0 {
		return nil, errors.New(strings.Join(errorsFound, "\n"))
	}

	return validated, nil
}

func containsDir(dirs []string, target string) bool {
	for _, dir := range dirs {
		if dir == target {
			return true
		}
	}
	return false
}

func AddAdditional(mounts *[]backend.Mount, dirs []string, readOnly bool) {
	for _, dir := range dirs {
		*mounts = append(*mounts, backend.Mount{
			Type:          backend.MountTypeBind,
			Source:        dir,
			ContainerPath: dir,
			ReadOnly:      readOnly,
		})
		if readOnly {
			logx.Infof("Mounting additional read-only directory: %s", dir)
			continue
		}
		logx.Infof("Mounting additional directory: %s", dir)
	}
}

// ApplyProjectMountMode enforces project_mount=readonly on bind mounts.
func ApplyProjectMountMode(mount *backend.Mount, projectMount string) {
	if mount == nil || mount.Type != backend.MountTypeBind || !model.ProjectMountIsReadonly(projectMount) {
		return
	}
	mount.ReadOnly = true
}

// ProtectFiles overlays existing files and directories read-only at every
// exposed bind-mount alias. It never mounts an otherwise inaccessible host path
// or creates anything.
func ProtectFiles(existing []backend.Mount, paths []string) ([]backend.Mount, error) {
	var dirs, files []string
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			dirs = append(dirs, path)
		} else {
			files = append(files, path)
		}
	}
	// A parent anchor is a writable bind, so it must never land inside a
	// protected directory: apply directories first, outermost first, and let
	// each later pass see them as read-only mounts.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) < len(dirs[j]) })
	for _, dir := range dirs {
		var err error
		if existing, err = protectPaths(existing, []string{dir}); err != nil {
			return nil, err
		}
	}
	return protectPaths(existing, files)
}

func protectPaths(existing []backend.Mount, paths []string) ([]backend.Mount, error) {
	result := append([]backend.Mount(nil), existing...)
	sources := make([]string, len(existing))
	for i, mount := range existing {
		if mount.Type == backend.MountTypeBind {
			sources[i], _ = filepath.EvalSymlinks(mount.Source)
		}
	}
	seen := make(map[string]bool)
	anchored := make(map[string]bool)
	for _, mount := range existing {
		anchored[filepath.Clean(mount.ContainerPath)] = true
	}
	for _, path := range paths {
		realPath, err := filepath.EvalSymlinks(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("protect config file %s: %w", path, err)
		}
		if seen[realPath] {
			continue
		}
		seen[realPath] = true
		exposed := false
		for _, source := range sources {
			exposed = exposed || (source != "" && util.PathWithin(source, realPath))
		}
		if !exposed {
			continue
		}
		info, err := os.Stat(realPath)
		if err != nil {
			return nil, fmt.Errorf("protect config file %s: %w", path, err)
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			return nil, fmt.Errorf("protect config file %s: not a regular file or directory", path)
		}
		for i, source := range sources {
			if source == "" || !util.PathWithin(source, realPath) {
				continue
			}
			rel, err := filepath.Rel(source, realPath)
			if err != nil {
				return nil, err
			}
			target := filepath.Join(existing[i].ContainerPath, rel)
			// A more specific mount can hide this source. Do not expose a
			// hidden file through the overlay or override an unrelated mount.
			owner := i
			for j, mount := range existing {
				if util.PathWithin(mount.ContainerPath, target) && len(mount.ContainerPath) > len(existing[owner].ContainerPath) {
					owner = j
				}
			}
			if !existing[i].ReadOnly {
				// A file mount alone can be bypassed by renaming its parent
				// directory. Anchor each parent with a writable directory bind.
				var parents []string
				for parent := filepath.Dir(rel); parent != "."; parent = filepath.Dir(parent) {
					parents = append(parents, parent)
				}
				for p := len(parents) - 1; p >= 0; p-- {
					dirTarget := filepath.Join(existing[i].ContainerPath, parents[p])
					if owner != i && util.PathWithin(existing[owner].ContainerPath, dirTarget) {
						break
					}
					if !anchored[dirTarget] {
						result = append(result, backend.Mount{Type: backend.MountTypeBind, Source: filepath.Join(source, parents[p]), ContainerPath: dirTarget})
						anchored[dirTarget] = true
					}
				}
			}
			if owner != i {
				continue
			}
			if rel == "." {
				result[i].ReadOnly = true
			} else if !existing[i].ReadOnly {
				result = append(result, backend.Mount{Type: backend.MountTypeBind, Source: realPath, ContainerPath: target, ReadOnly: true})
			}
		}
	}
	return result, nil
}

// Creatable reports whether a writable bind mount lets the session decide what
// the host path resolves to: the path, or a directory on the way to it, is
// missing or is a symlink inside such a mount. No mount can pin either.
// Symlinks the session cannot replace, such as those above every mount, are
// followed.
func Creatable(existing []backend.Mount, path string) bool {
	path = filepath.Clean(path)
	for end := 1; end <= len(path); end++ {
		if end < len(path) && path[end] != filepath.Separator {
			continue
		}
		prefix := path[:end]
		info, err := os.Lstat(prefix)
		if err == nil && info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		parent, resolveErr := filepath.EvalSymlinks(filepath.Dir(prefix))
		if resolveErr == nil && writableAlias(existing, filepath.Join(parent, filepath.Base(prefix))) {
			return true
		}
		if err != nil {
			return false
		}
	}
	return false
}

// writableAlias reports whether a writable bind mount exposes the resolved
// host path without a more specific mount hiding it.
func writableAlias(existing []backend.Mount, path string) bool {
	for _, mount := range existing {
		source, err := filepath.EvalSymlinks(mount.Source)
		if mount.Type != backend.MountTypeBind || mount.ReadOnly || err != nil || !util.PathWithin(source, path) {
			continue
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			continue
		}
		target := filepath.Join(mount.ContainerPath, rel)
		hidden := false
		for _, other := range existing {
			hidden = hidden || (len(other.ContainerPath) > len(mount.ContainerPath) && util.PathWithin(other.ContainerPath, target))
		}
		if !hidden {
			return true
		}
	}
	return false
}

// RefuseCreatable fails when the session could create one of the host paths.
// Each path maps to a description of what refers to it.
func RefuseCreatable(existing []backend.Mount, referrers map[string]string) error {
	paths := make([]string, 0, len(referrers))
	for path := range referrers {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if Creatable(existing, path) {
			return fmt.Errorf("%s is missing or reached through a symlink, but %s names it and the session could put its own content there; make it a regular file or directory on the host, or remove the reference", path, referrers[path])
		}
	}
	return nil
}

// AddWorktree mounts the gitdir and commondir a linked worktree's .git file
// points to. A verified external worktree's paths must not be sensitive.
func AddWorktree(mounts *[]backend.Mount, project model.Project, validatedDirs *[]string, readOnly bool, sensitive SensitivePaths) {
	gitFile := filepath.Join(project.Dir, ".git")
	data, err := readRegularFileInDir(project.Dir, ".git")
	if errors.Is(err, util.ErrSymlinkFile) {
		logx.Warnf("Ignoring .git symlink: %s", gitFile)
		return
	}
	if err != nil {
		return
	}

	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 {
		return
	}
	line := strings.TrimSpace(lines[0])
	if !strings.HasPrefix(line, "gitdir:") {
		return
	}

	gitdirPath := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if gitdirPath == "" {
		return
	}
	if !filepath.IsAbs(gitdirPath) {
		gitdirPath = filepath.Join(project.Dir, gitdirPath)
	}
	gitdirPath, err = resolveExistingPath(gitdirPath)
	if err != nil {
		return
	}

	commondirPath, hasCommondir := resolveWorktreeCommondir(gitdirPath)
	allowExternal := hasCommondir && isVerifiedExternalWorktree(project, gitdirPath, commondirPath)

	if realPath, ok := validateWorktreeMountPath(gitdirPath, validatedDirs, project.RealDir, "gitdir", allowExternal, sensitive); ok {
		*mounts = append(*mounts, backend.Mount{
			Type:          backend.MountTypeBind,
			Source:        realPath,
			ContainerPath: realPath,
			ReadOnly:      readOnly,
		})
		logx.Infof("Mounted worktree gitdir: %s", realPath)
	}

	if !hasCommondir {
		return
	}

	if realPath, ok := validateWorktreeMountPath(commondirPath, validatedDirs, project.RealDir, "commondir", allowExternal, sensitive); ok {
		*mounts = append(*mounts, backend.Mount{
			Type:          backend.MountTypeBind,
			Source:        realPath,
			ContainerPath: realPath,
			ReadOnly:      readOnly,
		})
		logx.Infof("Mounted worktree commondir: %s", realPath)
	}
}

func resolveWorktreeCommondir(gitdirPath string) (string, bool) {
	commondirData, err := readRegularFileInDir(gitdirPath, "commondir")
	if err != nil {
		return "", false
	}
	commondirPath := strings.TrimSpace(string(commondirData))
	if commondirPath == "" {
		return "", false
	}
	if !filepath.IsAbs(commondirPath) {
		commondirPath = filepath.Join(gitdirPath, commondirPath)
	}
	commondirPath, err = resolveExistingPath(commondirPath)
	if err != nil {
		return "", false
	}
	return commondirPath, true
}

func isVerifiedExternalWorktree(project model.Project, gitdirPath string, commondirPath string) bool {
	if util.PathWithin(project.RealDir, gitdirPath) {
		return false
	}
	if util.IsSystemDir(gitdirPath) || util.IsSystemDir(commondirPath) {
		return false
	}
	if !util.PathStrictlyWithin(filepath.Join(commondirPath, "worktrees"), gitdirPath) {
		return false
	}

	backPointerPath, err := readWorktreeBackPointer(gitdirPath)
	if err != nil {
		return false
	}
	projectGitFile, err := resolveExistingPath(projectGitFilePath(project))
	if err != nil {
		return false
	}
	return backPointerPath == projectGitFile
}

func projectGitFilePath(project model.Project) string {
	projectDir := strings.TrimSpace(project.RealDir)
	if projectDir == "" {
		projectDir = project.Dir
	}
	return filepath.Join(projectDir, ".git")
}

func readWorktreeBackPointer(gitdirPath string) (string, error) {
	backPointerData, err := readRegularFileInDir(gitdirPath, "gitdir")
	if err != nil {
		return "", err
	}
	backPointerPath := strings.TrimSpace(string(backPointerData))
	if backPointerPath == "" {
		return "", fmt.Errorf("empty gitdir back pointer")
	}
	if !filepath.IsAbs(backPointerPath) {
		backPointerPath = filepath.Join(gitdirPath, backPointerPath)
	}
	return resolveExistingPath(backPointerPath)
}

func readRegularFileInDir(dir string, name string) ([]byte, error) {
	file, err := util.OpenRegularFile(dir, name, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, maxWorktreeMetadataBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxWorktreeMetadataBytes {
		return nil, fmt.Errorf("metadata file too large: %s", name)
	}
	return data, nil
}

func resolveExistingPath(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absPath)
}

// mountPathDelimiters are the characters that --mount or, on SELinux hosts,
// --volume cannot carry in a path; rendering refuses such a mount (see
// docker.MountFlags).
const mountPathDelimiters = ",\"\r\n:"

// validateWorktreeMountPath enforces the policy for paths derived from a
// repo's `.git` pointer. The path must resolve to inside project.RealDir unless
// it belongs to a verified external linked-worktree relationship. System
// directories are hard-blocked (unlike --add-dir, where IsSystemDir is only
// warned), and so are sensitive paths outside the project, even with
// --allow-sensitive-mounts: the pointer comes from the repository. Returns the
// resolved path and true on success. Callers pass a path resolveExistingPath
// returned, so the delimiter check sees the path that is mounted.
func validateWorktreeMountPath(path string, validatedDirs *[]string, projectReal string, label string, allowExternal bool, sensitive SensitivePaths) (string, bool) {
	if strings.ContainsAny(path, mountPathDelimiters) {
		logx.Warnf("Ignoring .git %s pointer with a comma, a double quote, a colon or a line break: %q", label, path)
		return "", false
	}
	if !allowExternal && !util.PathWithin(projectReal, path) {
		logx.Warnf("Ignoring .git %s pointer outside project dir: %s", label, path)
		return "", false
	}
	if util.IsSystemDir(path) {
		logx.Warnf("Refusing to mount worktree %s in system directory: %s", label, path)
		return "", false
	}
	// Paths inside the project are exposed by the project mount anyway.
	if !util.PathWithin(projectReal, path) {
		if reason := sensitive.Reason(path); reason != "" {
			logx.Warnf("Refusing to mount worktree %s %s: it %s", label, path, reason)
			return "", false
		}
	}
	realPath, skip, err := validateDirPath(path, validatedDirs, projectReal, "")
	if err != nil {
		logx.Warnf("Skipping worktree %s: %v", label, err)
		return "", false
	}
	if skip {
		return "", false
	}
	return realPath, true
}

// ResolvePorts converts Docker-style publish specs into neutral port
// mappings. Bindings that omit an explicit host-IP default to loopback
// (127.0.0.1); binding to another interface is an explicit opt-in via the
// "ip:host:container" form (e.g. "0.0.0.0:3000:3000"). A host port of "0"
// (e.g. "0:3000") requests an OS-assigned host port at runtime.
func ResolvePorts(ports []string) []backend.PortMapping {
	var mappings []backend.PortMapping
	for _, port := range ports {
		hostIP, hostPort, containerPort, ok := util.ParsePortSpec(port)
		if !ok {
			if strings.TrimSpace(port) != "" {
				logx.Warnf("Invalid port format: %s (use '3000', '3000:8080', '0:3000' for an auto-assigned host port, or '127.0.0.1:3000:8080')", port)
			}
			continue
		}
		if hostIP == "" {
			hostIP = util.DefaultPortHostIP
		}
		mappings = append(mappings, backend.PortMapping{HostIP: hostIP, HostPort: hostPort, ContainerPort: containerPort, Protocol: "tcp"})
	}
	return mappings
}
