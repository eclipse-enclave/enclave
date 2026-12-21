// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

// Package usercmd discovers user-defined subcommands dropped into
// ~/.config/enclave/commands/{host,session}/, plus the host commands installed
// extensions contribute from their own commands/host/ directory. Discovery is
// intentionally side-effect free: it returns warnings as plain strings so
// callers can log them via their own logging facility, keeping this package
// dependency-light.
package usercmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"enclave/internal/config"
	"enclave/internal/model"
	"enclave/internal/util"
)

// source identifies who controls a command directory. It decides how the
// directory's problems are reported: a file the user put in their own tree is
// theirs to fix, while an extension's tree is replaced wholesale on the next
// update.
type source int

const (
	// sourceUser is a directory under ~/.config/enclave/commands/.
	sourceUser source = iota
	// sourceExtension is an installed extension's commands/host/.
	sourceExtension
)

// noun names what a stray entry in the directory is, so a warning about an
// extension's file does not call it a user command.
func (s source) noun() string {
	if s == sourceExtension {
		return "extension command"
	}
	return "user command"
}

// Target identifies where a user command executes.
type Target string

const (
	// TargetHost commands exec directly on the host.
	TargetHost Target = "host"
	// TargetSession commands run inside a sandboxed session container.
	TargetSession Target = "session"
)

// Command is a discovered user-defined subcommand.
type Command struct {
	Name   string
	Path   string
	Target Target
	// Extension names the installed extension that contributed the command,
	// and is empty for a command the user dropped into their own commands
	// tree. Two extension commands differ by nothing else a user can see, so
	// warnings and --help both need it to say which one they mean.
	Extension string
	// ExtensionKind is the kind of that extension. Names are only unique per
	// kind, and the kind decides which verb removes it.
	ExtensionKind model.ExtensionKind
}

// Discover scans ~/.config/enclave/commands/{host,session}/ and the
// commands/host/ directory of every installed extension, and returns the
// discovered commands together with human-readable warnings. Missing
// directories are not an error. Regular files with any executable bit become
// commands. A non-executable regular file in the user's own tree produces a
// warning, while one in an extension's tree is a data file shipped beside the
// scripts and is ignored silently. Subdirectories and other non-regular files
// are skipped silently. Symlinks are followed to their
// target: a link to an executable regular file becomes a command, a link to a
// non-executable file warns, a link to a directory is skipped silently, and a
// broken link warns. Session symlinks are additionally required to be relative
// and to stay inside the session command directory across every hop of the
// link chain. The session directory is bind-mounted at a neutral container path
// (model.UserCommandsContainerDir), so absolute link text does not survive the
// mount and only relative, in-tree chains resolve inside the container; a
// session symlink with an absolute hop, a hop that escapes the directory, or a
// loop warns and is skipped. Host symlinks may point anywhere.
//
// Names are resolved in precedence order: the user's own host/ tree, then
// their session/ tree, then installed extensions in model.ExtensionKinds
// order. Every loser is reported rather than dropped silently, so installing
// an extension can never quietly take a name the user is already using. A
// name listed in the global disabled_commands resolves to nothing at all and
// takes no part in that resolution, so it raises no collision warnings.
// Results are returned in deterministic (name-sorted) order.
func Discover(home string) ([]Command, []string) {
	hostCmds, warnings := scanDir(config.HostCommandsHostDir(home), TargetHost, sourceUser)
	sessionCmds, sessionWarnings := scanDir(config.HostCommandsSessionDir(home), TargetSession, sourceUser)
	warnings = append(warnings, sessionWarnings...)
	extensionCmds, extensionWarnings := scanExtensions(home)
	warnings = append(warnings, extensionWarnings...)

	disabledNames, _ := config.DisabledCommands(home)
	disabled := make(map[string]bool, len(disabledNames))
	for _, name := range disabledNames {
		disabled[name] = true
	}

	byName := make(map[string]Command, len(hostCmds)+len(sessionCmds)+len(extensionCmds))
	for _, c := range hostCmds {
		if disabled[c.Name] {
			continue
		}
		byName[c.Name] = c
	}
	for _, c := range sessionCmds {
		if disabled[c.Name] {
			continue
		}
		if existing, ok := byName[c.Name]; ok {
			warnings = append(warnings, fmt.Sprintf(
				"user command %q defined in both host (%s) and session (%s); using host, ignoring session",
				c.Name, existing.Path, c.Path))
			continue
		}
		byName[c.Name] = c
	}
	for _, c := range extensionCmds {
		if disabled[c.Name] {
			continue
		}
		if existing, ok := byName[c.Name]; ok {
			warnings = append(warnings, shadowedExtensionWarning(c, existing))
			continue
		}
		byName[c.Name] = c
	}

	cmds := make([]Command, 0, len(byName))
	for _, c := range byName {
		cmds = append(cmds, c)
	}
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].Name < cmds[j].Name })
	return cmds, warnings
}

// scanExtensions reads the host command directory of every installed
// extension, in model.ExtensionKinds order and alphabetically within each kind,
// so two extensions claiming one name resolve the same way on every host.
//
// Only the user extension root is read, matching where the installer writes. A
// built-in extension's own tree ships inside the binary and is unpacked into a
// content-addressed cache, which is not a place a host-executed script should
// be found, so a built-in that wants a verb adds a real command instead. A
// directory the user creates there by hand is read like any other, including
// one that overrides a built-in: it sits under the user's own config root, so
// it carries the same trust as their commands/ tree. A directory whose name
// has a non-printable character is no extension anywhere, and this scan,
// which runs on every invocation, is where it is reported.
func scanExtensions(home string) ([]Command, []string) {
	root := config.HostExtensionsDir(home)
	var (
		cmds     []Command
		warnings []string
	)
	for _, kind := range model.ExtensionKinds {
		kindDir := filepath.Join(root, kind.DirName())
		entries, err := os.ReadDir(kindDir)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				warnings = append(warnings, fmt.Sprintf(
					"cannot read extension directory %q: %v", kindDir, err))
			}
			continue
		}
		for _, entry := range entries {
			if warning := config.ExtensionDirNameWarning(kindDir, entry); warning != "" {
				warnings = append(warnings, warning)
			}
			if !config.IsExtensionDir(entry) {
				continue
			}
			dir := ExtensionHostDir(filepath.Join(kindDir, entry.Name()))
			found, dirWarnings := scanDir(dir, TargetHost, sourceExtension)
			warnings = append(warnings, dirWarnings...)
			for _, c := range found {
				c.Extension = entry.Name()
				c.ExtensionKind = kind
				cmds = append(cmds, c)
			}
		}
	}
	return cmds, warnings
}

// shadowedExtensionWarning explains why an extension's command did not become a
// verb: either the user defines that name themselves, or another extension
// claimed it first.
func shadowedExtensionWarning(dropped Command, kept Command) string {
	if kept.Extension != "" {
		return fmt.Sprintf(
			"extensions %s and %s both define command %q, using %s and ignoring %s",
			kept.ExtensionLabel(), dropped.ExtensionLabel(), dropped.Name, kept.Path, dropped.Path)
	}
	return fmt.Sprintf(
		"command %q from extension %s is shadowed by your own user command (%s), ignoring %s",
		dropped.Name, dropped.ExtensionLabel(), kept.Path, dropped.Path)
}

// ExtensionLabel names the contributing extension with its kind, e.g.
// "vnc (feature)", or is empty for the user's own command.
func (c Command) ExtensionLabel() string {
	if c.Extension == "" {
		return ""
	}
	if c.ExtensionKind == "" {
		return c.Extension
	}
	return fmt.Sprintf("%s (%s)", c.Extension, c.ExtensionKind.Label())
}

// ExtensionHostDir is the directory whose executables extDir contributes as
// host commands.
func ExtensionHostDir(extDir string) string {
	return filepath.Join(extDir, model.CommandsDirName, model.CommandsHostDirName)
}

// ExtensionCommandNames lists the verbs extDir contributes, in sorted order,
// using the same filter Discover applies. A missing commands/host/ yields
// nothing. Whether a name actually registers also depends on what else claims
// it, see Shadowed.
func ExtensionCommandNames(extDir string) ([]string, error) {
	cmds, _, err := readDir(ExtensionHostDir(extDir), TargetHost, sourceExtension)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cmds))
	for _, c := range cmds {
		names = append(names, c.Name)
	}
	return names, nil
}

// scanDir reads a single command directory and reports an unreadable one as a
// warning. src decides how the directory's problems are described and whether
// a non-executable file is worth a warning at all.
func scanDir(dir string, target Target, src source) ([]Command, []string) {
	cmds, warnings, err := readDir(dir, target, src)
	if err != nil {
		return nil, []string{fmt.Sprintf(
			"cannot read %s directory %q: %v", src.noun(), dir, err)}
	}
	return cmds, warnings
}

// readDir is scanDir with the directory read error returned rather than
// folded into the warnings. A missing directory is not an error. Entries are
// returned by os.ReadDir in sorted order, so warnings and commands are already
// deterministic.
func readDir(dir string, target Target, src source) ([]Command, []string, error) {
	noun := src.noun()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}

	var (
		cmds     []Command
		warnings []string
	)
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("skipping %s %q: %v", noun, path, err))
			continue
		}
		isSymlink := info.Mode()&fs.ModeSymlink != 0
		if isSymlink {
			// entry.Info() is lstat-based, so a symlink's own mode (and perm
			// bits) are meaningless. Follow the link and evaluate the target.
			info, err = os.Stat(path)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf(
					"skipping %s %q: broken symlink: %v", noun, path, err))
				continue
			}
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.Mode().Perm()&0o111 == 0 {
			// An extension ships its commands/host/ as it sees fit: a README or
			// a data file beside the scripts is deliberate, the user cannot
			// chmod it without the next update undoing that, and the installer
			// already refused to report it as a command. Only the user's own
			// tree is nagged about, where the file is theirs to fix.
			if src == sourceUser {
				warnings = append(warnings, fmt.Sprintf(
					"%s %q is not executable; chmod +x or remove it", noun, path))
			}
			continue
		}
		// Session commands run inside a container where only the session
		// command directory is bind-mounted, at a neutral path
		// (model.UserCommandsContainerDir). Host-side containment is not enough:
		// the bind mount carries link text verbatim, so only relative, in-tree
		// link chains resolve inside the container. Validate the chain with
		// container semantics and skip anything that would break at exec time.
		// Host symlinks may point anywhere the host can execute.
		if isSymlink && target == TargetSession {
			if warning := validateSessionSymlink(dir, entry.Name()); warning != "" {
				warnings = append(warnings, warning)
				continue
			}
		}
		// A verb has to be typeable and read the same in --help.
		if !util.IsCommandName(entry.Name()) {
			warnings = append(warnings, fmt.Sprintf(
				"skipping %s %q: its name contains non-printable or blank characters", noun, path))
			continue
		}
		cmds = append(cmds, Command{Name: entry.Name(), Path: path, Target: target})
	}
	return cmds, warnings, nil
}

// maxSymlinkHops caps symlink chain traversal, mirroring the Linux ELOOP
// behaviour so loops and pathologically long chains terminate.
const maxSymlinkHops = 40

// validateSessionSymlink resolves the entry dir/name one path component at a
// time using the same semantics the container sees: the session directory is
// bind-mounted at a neutral path, so link text is carried verbatim and only
// relative, in-tree chains resolve inside the container. Resolution is rooted
// at dir, so a symlink in any component (final or intermediate) is validated:
// absolute link text is rejected (it does not exist under the container mount),
// and ".." that would climb above the root is rejected as an escape. It returns
// an empty string when the entry is acceptable, or a human-readable warning
// explaining why it was skipped. Broken/unreadable hops return "" here because
// the os.Stat branch in scanDir already reports final-target breakage.
func validateSessionSymlink(dir, name string) string {
	full := filepath.Join(dir, name)
	// pending holds components still to resolve; resolved holds the in-tree
	// components already resolved, relative to dir.
	pending := splitPathComponents(name)
	var resolved []string
	hops := 0
	for len(pending) > 0 {
		comp := pending[0]
		pending = pending[1:]
		switch comp {
		case "", ".":
			continue
		case "..":
			if len(resolved) == 0 {
				return fmt.Sprintf(
					"user session command %q is a symlink whose target escapes the mounted session command directory; use a relative symlink that stays within %q",
					full, dir)
			}
			resolved = resolved[:len(resolved)-1]
			continue
		}
		candidate := append(append([]string{}, resolved...), comp)
		candidatePath := filepath.Join(dir, filepath.Join(candidate...))
		info, err := os.Lstat(candidatePath)
		if err != nil {
			return ""
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			resolved = candidate
			continue
		}
		hops++
		if hops >= maxSymlinkHops {
			return fmt.Sprintf(
				"user session command %q is a symlink with too many levels of indirection (possible loop); use a direct relative symlink within %q",
				full, dir)
		}
		linkValue, err := os.Readlink(candidatePath)
		if err != nil {
			return ""
		}
		if filepath.IsAbs(linkValue) {
			return fmt.Sprintf(
				"user session command %q is a symlink with an absolute target %q; absolute link targets do not resolve inside the container mount at %q — use a relative symlink within %q",
				full, linkValue, model.UserCommandsContainerDir, dir)
		}
		// The symlink lives at candidate; its relative target resolves from the
		// symlink's parent (resolved), so splice the link components ahead of the
		// remaining pending components without adding comp to resolved.
		pending = append(splitPathComponents(linkValue), pending...)
	}
	return ""
}

// splitPathComponents splits a relative path into its components on the OS path
// separator, preserving ".." and "." so the caller can resolve them against the
// virtual root.
func splitPathComponents(p string) []string {
	return strings.Split(p, string(os.PathSeparator))
}
