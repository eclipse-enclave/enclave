// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package reviewtarget

import (
	"context"
	"errors"
	"fmt"
	"io"

	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"enclave/internal/config"
	"enclave/internal/util"
)

// maxSmallFileBytes bounds HEAD and .git files, which hold one ref name,
// object ID or path.
const maxSmallFileBytes = 4096

// maxIndexBytes bounds the copied index, far above the index of any real
// checkout.
const maxIndexBytes = 1 << 30

// copiedConfigKeys selects the repository settings a private git directory
// keeps: the repository format and how the checkout's filesystem behaves.
// Nothing in this set names a command.
const copiedConfigKeys = `^(core\.(repositoryformatversion|filemode|symlinks|ignorecase|precomposeunicode|autocrlf|eol)|extensions\.[a-z0-9-]+)$`

// checkoutConfigKeys selects the checkout settings a private git directory
// also takes from the user's system and global config.
const checkoutConfigKeys = `^core\.(filemode|symlinks|ignorecase|precomposeunicode|autocrlf|eol)$`

// keptExtensions describe how the repository stores objects and refs.
var keptExtensions = map[string]bool{
	"extensions.objectformat":       true,
	"extensions.compatobjectformat": true,
	"extensions.refstorage":         true,
	"extensions.preciousobjects":    true,
	"extensions.relativeworktrees":  true,
	"extensions.noop":               true,
	"extensions.noop-v1":            true,
}

// droppedExtensions would make git read per-worktree config files or fetch
// missing objects from a remote. Any extension in neither set is refused in a
// repository of format version 1 or later. The checkout settings of an enabled
// per-worktree config are copied like those of the repository's config.
var droppedExtensions = map[string]bool{
	"extensions.worktreeconfig": true,
	"extensions.partialclone":   true,
}

// privateGitDir is a temporary git directory that git uses in place of the
// repository's own. It links the repository's refs and other state and copies
// HEAD and the index, while its config holds only copiedConfigKeys, the
// checkoutConfigKeys of the user's system and global config and of an enabled
// per-worktree config, and a hooks path with no hooks. Git commands run
// through it read no other config: HOME and XDG_CONFIG_HOME point at an empty
// directory and system config is off. They therefore read the repository's
// history and working tree without repository config, includes, hooks, or the
// drivers and attributes files of the user's config, so no configured command
// runs. The work tree is the directory holding the repository's .git entry,
// whatever core.worktree says. When git refreshes the index it writes the
// private copy, not the repository's index.
//
// It lives in a directory of Enclave's state root, which sessions do not mount
// unless sensitive mounts are allowed.
type privateGitDir struct {
	root string
	env  []string
	// workTree is the top of the repository's work tree, empty for a bare
	// repository.
	workTree string
}

// privateGitParentName is the directory under Enclave's state root that holds
// private git directories.
const privateGitParentName = "review-target"

// privateGitParent returns the directory to create private git directories in.
// It is inside Enclave's state root, which sessions do not mount unless
// sensitive mounts are allowed, rather than the temporary directory, which may
// be shared with sessions.
func privateGitParent() (string, error) {
	// The read-only variant judges the home directory without creating a probe
	// file in it, since it has not been checked against the repository yet.
	home, err := config.ResolveHostHomeReadOnly()
	if err != nil {
		return "", fmt.Errorf("no private directory for git: %w", err)
	}
	return filepath.Join(config.HostStateRootDir(home), privateGitParentName), nil
}

// makePrivateDir creates parent, if needed, with access for the current user
// only.
func makePrivateDir(parent string) error {
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("no private directory for git: %w", err)
	}
	info, err := os.Lstat(parent)
	if err != nil {
		return fmt.Errorf("no private directory for git: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("no private directory for git: %s is not a directory", parent)
	}
	// Windows reports no Unix permissions; its state root is in the user's
	// profile.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		if err := os.Chmod(parent, 0o700); err != nil { // #nosec G302 -- a directory needs its execute bit; owner only.
			return fmt.Errorf("no private directory for git: %w", err)
		}
	}
	return nil
}

// openPrivateGitDir prepares a private git directory for the repository that
// holds dir, which must be absolute, inside parent, which is created if needed
// and must not be inside the repository.
func openPrivateGitDir(ctx context.Context, dir, parent string) (*privateGitDir, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%q is not an absolute path", dir)
	}
	// Git prints relative paths against the working directory with symbolic
	// links resolved, so they are joined to that form of dir.
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	env := environWithoutGit()
	gitDir, err := revParsePath(ctx, dir, env, "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	commonDir, err := revParsePath(ctx, dir, env, "--git-common-dir")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(dir, commonDir)
	}
	workTree := workTreeFor(dir, gitDir)
	// Checked before parent is created, so that nothing is created inside the
	// repository, and again once its symbolic links can all be resolved.
	if err := checkOutside(parent, workTree, gitDir, commonDir); err != nil {
		return nil, err
	}
	if err := makePrivateDir(parent); err != nil {
		return nil, err
	}
	if err := checkOutside(parent, workTree, gitDir, commonDir); err != nil {
		return nil, err
	}
	userConfig, err := userCheckoutConfig(ctx, parent, env)
	if err != nil {
		return nil, err
	}
	repoConfig, worktreeConfig, err := repositoryConfig(ctx, dir, env, commonDir)
	if err != nil {
		return nil, err
	}
	// Later entries win, so per-worktree settings override the repository's,
	// which override the user's.
	cfg := userConfig + repoConfig
	if worktreeConfig {
		wtConfig, err := worktreeCheckoutConfig(ctx, dir, env, gitDir)
		if err != nil {
			return nil, err
		}
		cfg += wtConfig
	}
	if workTree == "" {
		cfg += "[core]\n\tbare = true\n"
	}

	root, err := os.MkdirTemp(parent, "git-")
	if err != nil {
		return nil, fmt.Errorf("no private directory for git: %w", err)
	}
	p := &privateGitDir{root: root, workTree: workTree}
	privateDir, err := p.populate(gitDir, commonDir, cfg)
	if err != nil {
		p.remove()
		return nil, err
	}
	// HOME and XDG_CONFIG_HOME point at an empty directory.
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		p.remove()
		return nil, err
	}
	p.env = append(env,
		"HOME="+home,
		"XDG_CONFIG_HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_DIR="+privateDir,
		"GIT_COMMON_DIR="+filepath.Join(root, "common"),
		"GIT_OBJECT_DIRECTORY="+filepath.Join(commonDir, "objects"),
	)
	if workTree != "" {
		p.env = append(p.env, "GIT_WORK_TREE="+workTree)
	}
	return p, nil
}

// populate fills root with the private common directory and, for a linked
// worktree, its private per-worktree directory. It returns the one to use as
// GIT_DIR.
func (p *privateGitDir) populate(gitDir, commonDir, cfg string) (string, error) {
	common := filepath.Join(p.root, "common")
	if err := os.Mkdir(common, 0o700); err != nil {
		return "", err
	}
	// The hooks path does not exist, so no hooks run, including hooks from
	// the user's global config that an index write would trigger.
	hooksPath, err := quoteConfigValue(filepath.Join(p.root, "hooks"))
	if err != nil {
		return "", err
	}
	cfg += "[core]\n\thooksPath = " + hooksPath + "\n"
	if err := os.WriteFile(filepath.Join(common, "config"), []byte(cfg), 0o600); err != nil {
		return "", err
	}
	if err := linkGitEntries(commonDir, common); err != nil {
		return "", err
	}
	if sameDir(gitDir, commonDir) {
		return common, nil
	}
	worktree := filepath.Join(p.root, "worktree")
	if err := os.Mkdir(worktree, 0o700); err != nil {
		return "", err
	}
	// The ref store finds shared refs through this file, not GIT_COMMON_DIR.
	if err := os.WriteFile(filepath.Join(worktree, "commondir"), []byte(common+"\n"), 0o600); err != nil {
		return "", err
	}
	return worktree, linkGitEntries(gitDir, worktree)
}

// resolveExisting resolves the symbolic links of the longest existing leading
// part of the absolute path and appends the rest unchanged.
func resolveExisting(path string) string {
	rest := ""
	for {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return filepath.Join(path, rest)
		}
		rest = filepath.Join(filepath.Base(path), rest)
		path = parent
	}
}

func (p *privateGitDir) remove() {
	_ = os.RemoveAll(p.root)
}

// checkOutside returns an error if parent is inside, or is, one of the
// repository's directories, which the reviewed checkout can write. Symbolic
// links are resolved; the part of parent that does not exist yet is taken as
// it is.
func checkOutside(parent string, repoDirs ...string) error {
	resolved := resolveExisting(parent)
	for _, d := range repoDirs {
		if d == "" {
			continue
		}
		if resolvedDir, err := filepath.EvalSymlinks(d); err == nil {
			d = resolvedDir
		}
		if util.PathWithin(d, resolved) {
			return fmt.Errorf("no private directory for git: %s is inside %s; move Enclave's state directory out of the repository", parent, d)
		}
	}
	return nil
}

// linkGitEntries links the entries of src that git reads for history and
// working-tree state into dst.
func linkGitEntries(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		switch e.Name() {
		case "HEAD":
			// Git accepts HEAD only as a file or a link into refs/.
			if err := copyGitFile(filepath.Join(src, "HEAD"), filepath.Join(dst, "HEAD"), maxSmallFileBytes); err != nil {
				return err
			}
			continue
		case "index":
			// Git writes a refreshed index through a link to the original.
			if err := copyGitFile(filepath.Join(src, "index"), filepath.Join(dst, "index"), maxIndexBytes); err != nil {
				return err
			}
			continue
		}
		if !linkedGitEntry(e.Name()) {
			continue
		}
		if err := os.Symlink(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// copyGitFile copies src to dst with src's modification time. Git compares an
// index entry's content when the entry is as new as the index file, so the copy
// must not look newer than the original.
func copyGitFile(src, dst string, limit int64) error {
	data, info, err := readGitFileInfo(src, limit)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil { // #nosec G703 -- dst is inside the private git directory this package created.
		return err
	}
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

// readGitFileInfo reads a regular file of at most limit bytes and returns it
// with its file info.
func readGitFileInfo(path string, limit int64) ([]byte, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- git metadata of the repository being reviewed.
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > limit {
		return nil, nil, fmt.Errorf("%s is too large", path)
	}
	return data, info, nil
}

// revParsePath returns the one path that git rev-parse prints for option.
// Only the final newline is removed, as the path itself may contain newlines.
func revParsePath(ctx context.Context, dir string, env []string, option string) (string, error) {
	out, err := runCommand(ctx, dir, env, "git rev-parse", "git", []string{"rev-parse", option})
	if err != nil {
		return "", err
	}
	path, ok := strings.CutSuffix(out, "\n")
	if !ok || path == "" {
		return "", fmt.Errorf("git rev-parse %s: unexpected output %q", option, out)
	}
	return path, nil
}

// workTreeFor returns the nearest of dir and its parents that holds a .git
// entry leading to gitDir, as git's own discovery finds it, or "" when there is
// none, as for a bare repository. core.worktree is not consulted. dir is
// absolute with symbolic links resolved.
func workTreeFor(dir, gitDir string) string {
	for {
		if gitEntryLeadsTo(dir, gitDir) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// gitEntryLeadsTo reports whether dir/.git is gitDir itself or a file that
// points to it.
func gitEntryLeadsTo(dir, gitDir string) bool {
	entry := filepath.Join(dir, ".git")
	info, err := os.Stat(entry)
	if err != nil {
		return false
	}
	if info.IsDir() {
		return sameDir(entry, gitDir)
	}
	data, _, err := readGitFileInfo(entry, maxSmallFileBytes)
	if err != nil {
		return false
	}
	target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "gitdir: ")
	if !ok {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	return sameDir(target, gitDir)
}

func linkedGitEntry(name string) bool {
	switch name {
	case "refs", "packed-refs", "reftable", "logs", "shallow", "info":
		return true
	}
	if strings.HasPrefix(name, "sharedindex.") {
		return true
	}
	// Pseudo-refs such as ORIG_HEAD and FETCH_HEAD. The fold check keeps names
	// like CONFIG out on case-insensitive filesystems.
	for _, reserved := range []string{"config", "commondir", "hooks"} {
		if strings.EqualFold(name, reserved) {
			return false
		}
	}
	return name != "" && strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_") == ""
}

// configSetting is one entry of a config file.
type configSetting struct {
	key, value string
	hasValue   bool
}

// fileConfig returns the entries of the config file at path whose keys match
// pattern, in file order. Includes are not followed. A missing file has none.
func fileConfig(ctx context.Context, dir string, env []string, path, pattern string) ([]configSetting, error) {
	return configEntries(ctx, dir, env, pattern, "--file", path)
}

// configEntries returns the entries whose keys match pattern that git config
// finds with the options in where, in the order git reads them.
func configEntries(ctx context.Context, dir string, env []string, pattern string, where ...string) ([]configSetting, error) {
	args := append(append([]string{"config"}, where...), "--null", "--get-regexp", pattern)
	out, err := runCommand(ctx, dir, env, "git config", "git", args)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil, nil // no matching keys, or no config file
	}
	if err != nil {
		return nil, err
	}
	var settings []configSetting
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		key, value, hasValue := strings.Cut(entry, "\n")
		settings = append(settings, configSetting{key, value, hasValue})
	}
	return settings, nil
}

// repositoryConfig returns the copiedConfigKeys entries of the repository's
// config file as config file text, and whether the file enables per-worktree
// config. Includes are not followed.
func repositoryConfig(ctx context.Context, dir string, env []string, commonDir string) (string, bool, error) {
	settings, err := fileConfig(ctx, dir, env, filepath.Join(commonDir, "config"), copiedConfigKeys)
	if err != nil {
		return "", false, err
	}
	formatVersion := "0"
	for _, s := range settings {
		if s.key == "core.repositoryformatversion" {
			formatVersion = s.value
		}
	}
	// Git reads this extension in every format version.
	worktree, err := configEntries(ctx, dir, env, `^extensions\.worktreeconfig$`, "--file", filepath.Join(commonDir, "config"), "--type=bool")
	if err != nil {
		return "", false, err
	}
	worktreeConfig := len(worktree) > 0 && worktree[len(worktree)-1].value == "true"
	var b strings.Builder
	for _, s := range settings {
		if strings.HasPrefix(s.key, "extensions.") && !keptExtensions[s.key] {
			// Format version 0 ignores unknown extensions; later versions
			// require git to understand each one.
			if droppedExtensions[s.key] || formatVersion == "0" {
				continue
			}
			return "", false, fmt.Errorf("repository extension %s is not supported", s.key)
		}
		if err := writeConfigEntry(&b, s.key, s.value, s.hasValue); err != nil {
			return "", false, err
		}
	}
	return b.String(), worktreeConfig, nil
}

// worktreeCheckoutConfig returns the checkoutConfigKeys entries of the
// per-worktree config file in gitDir as config file text. Includes are not
// followed.
func worktreeCheckoutConfig(ctx context.Context, dir string, env []string, gitDir string) (string, error) {
	settings, err := fileConfig(ctx, dir, env, filepath.Join(gitDir, "config.worktree"), checkoutConfigKeys)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, s := range settings {
		if err := writeConfigEntry(&b, s.key, s.value, s.hasValue); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// userCheckoutConfig returns the checkoutConfigKeys entries of the user's
// system and global config, without includes, as config file text in the
// order git reads them. Git runs in dir, outside any repository, and finds the
// files honoring GIT_CONFIG_SYSTEM, GIT_CONFIG_NOSYSTEM and GIT_CONFIG_GLOBAL.
// A relative file is taken from the current working directory, also in a
// subdirectory of a work tree, where Git would take it from the top.
func userCheckoutConfig(ctx context.Context, dir string, env []string) (string, error) {
	// dir is not inside a repository: git looks for none above it.
	env = append(append([]string(nil), env...), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	for _, name := range []string{"GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_GLOBAL"} {
		value, ok := os.LookupEnv(name)
		if !ok {
			continue
		}
		if name != "GIT_CONFIG_NOSYSTEM" && value != "" && !filepath.IsAbs(value) {
			// The physical directory, not $PWD: git takes ".." in a system
			// path textually, so after a symbolic link it would otherwise
			// differ from the relative value's meaning.
			wd, err := syscall.Getwd()
			if err != nil {
				return "", err
			}
			value = wd + string(os.PathSeparator) + value
		}
		env = append(env, name+"="+value)
	}
	settings, err := configEntries(ctx, dir, env, checkoutConfigKeys, "--no-includes")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, s := range settings {
		if err := writeConfigEntry(&b, s.key, s.value, s.hasValue); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// writeConfigEntry writes one setting as config file text.
func writeConfigEntry(b *strings.Builder, key, value string, hasValue bool) error {
	section, name, ok := strings.Cut(key, ".")
	if !ok {
		return fmt.Errorf("unexpected git config key %q", key)
	}
	fmt.Fprintf(b, "[%s]\n\t%s", section, name)
	if hasValue {
		quoted, err := quoteConfigValue(value)
		if err != nil {
			return fmt.Errorf("git config %s: %w", key, err)
		}
		b.WriteString(" = " + quoted)
	}
	b.WriteString("\n")
	return nil
}

func quoteConfigValue(v string) (string, error) {
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("value contains a control character")
		}
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`, nil
}

// environWithoutGit returns the process environment without GIT_* variables,
// which could point git at another repository, index or config.
func environWithoutGit() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}

func sameDir(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

// readOnlyGitArgs adds options that keep a git command from running external
// diff, textconv and fsmonitor commands or entering submodules. They back up
// the private git directory, whose config sets none of these. An empty
// core.fsmonitor turns it off in every Git version; before Git 2.36 the value
// is a command, so "false" would run a program of that name.
func readOnlyGitArgs(args []string) []string {
	out := []string{"-c", "core.fsmonitor="}
	if len(args) > 0 && (args[0] == "diff" || args[0] == "diff-tree") {
		out = append(out, args[0], "--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty", "--submodule=short")
		return append(out, args[1:]...)
	}
	return append(out, args...)
}
