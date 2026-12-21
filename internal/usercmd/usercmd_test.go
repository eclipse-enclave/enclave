// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package usercmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"enclave/internal/config"
	"enclave/internal/model"
)

func writeExec(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write exec %s: %v", path, err)
	}
}

func writeNonExec(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("write non-exec %s: %v", path, err)
	}
}

func mkdirs(t *testing.T, home string) (string, string) {
	t.Helper()
	hostDir := config.HostCommandsHostDir(home)
	sessionDir := config.HostCommandsSessionDir(home)
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		t.Fatalf("mkdir host: %v", err)
	}
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatalf("mkdir session: %v", err)
	}
	return hostDir, sessionDir
}

func TestDiscoverExecBitFiltering(t *testing.T) {
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	writeExec(t, filepath.Join(hostDir, "deploy"))
	writeNonExec(t, filepath.Join(hostDir, "notexec"))

	cmds, warnings := Discover(home)

	if len(cmds) != 1 {
		t.Fatalf("expected 1 command, got %d: %v", len(cmds), cmds)
	}
	if cmds[0].Name != "deploy" || cmds[0].Target != TargetHost {
		t.Fatalf("unexpected command: %+v", cmds[0])
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "notexec") || !strings.Contains(warnings[0], "not executable") {
		t.Fatalf("expected non-exec warning, got %v", warnings)
	}
}

func TestDiscoverExtensionKeptInName(t *testing.T) {
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	writeExec(t, filepath.Join(hostDir, "deploy.sh"))

	cmds, _ := Discover(home)
	if len(cmds) != 1 || cmds[0].Name != "deploy.sh" {
		t.Fatalf("expected command name deploy.sh, got %v", cmds)
	}
}

func TestDiscoverHostSessionDuplicateHostWins(t *testing.T) {
	home := t.TempDir()
	hostDir, sessionDir := mkdirs(t, home)
	writeExec(t, filepath.Join(hostDir, "triage"))
	writeExec(t, filepath.Join(sessionDir, "triage"))

	cmds, warnings := Discover(home)

	if len(cmds) != 1 {
		t.Fatalf("expected 1 command, got %d: %v", len(cmds), cmds)
	}
	if cmds[0].Target != TargetHost {
		t.Fatalf("expected host to win, got %+v", cmds[0])
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "triage") || !strings.Contains(warnings[0], "using host") {
		t.Fatalf("expected duplicate warning, got %v", warnings)
	}
}

func TestDiscoverSessionCommand(t *testing.T) {
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	writeExec(t, filepath.Join(sessionDir, "review"))

	cmds, warnings := Discover(home)
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	if len(cmds) != 1 || cmds[0].Name != "review" || cmds[0].Target != TargetSession {
		t.Fatalf("unexpected session command: %v", cmds)
	}
}

func TestDiscoverMissingDirs(t *testing.T) {
	home := t.TempDir()

	cmds, warnings := Discover(home)
	if len(cmds) != 0 {
		t.Fatalf("expected no commands, got %v", cmds)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
}

func TestDiscoverSkipsSubdirectories(t *testing.T) {
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	if err := os.MkdirAll(filepath.Join(hostDir, "nested"), 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	writeExec(t, filepath.Join(hostDir, "deploy"))

	cmds, warnings := Discover(home)
	if len(cmds) != 1 || cmds[0].Name != "deploy" {
		t.Fatalf("expected only deploy, got %v", cmds)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings for subdirectory, got %v", warnings)
	}
}

func TestDiscoverUnreadableDirWarns(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root bypasses directory permission bits")
	}
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	writeExec(t, filepath.Join(hostDir, "deploy"))
	if err := os.Chmod(hostDir, 0o000); err != nil {
		t.Fatalf("chmod host dir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(hostDir, 0o755) })

	cmds, warnings := Discover(home)
	if len(cmds) != 0 {
		t.Fatalf("expected no commands from unreadable dir, got %v", cmds)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "cannot read user command directory") {
		t.Fatalf("expected unreadable-dir warning, got %v", warnings)
	}
}

func TestDiscoverSymlinkToExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	target := filepath.Join(t.TempDir(), "real-deploy")
	writeExec(t, target)
	if err := os.Symlink(target, filepath.Join(hostDir, "deploy")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	if len(cmds) != 1 || cmds[0].Name != "deploy" || cmds[0].Target != TargetHost {
		t.Fatalf("expected deploy command from symlink, got %v", cmds)
	}
}

func TestDiscoverSessionSymlinkOutsideWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	target := filepath.Join(t.TempDir(), "real-deploy")
	writeExec(t, target)
	if err := os.Symlink(target, filepath.Join(sessionDir, "deploy")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(cmds) != 0 {
		t.Fatalf("expected no commands from external session symlink, got %v", cmds)
	}
	if len(warnings) != 1 {
		t.Fatalf("expected one warning, got %v", warnings)
	}
	w := warnings[0]
	if !strings.Contains(w, "deploy") || !strings.Contains(w, "symlink") ||
		!strings.Contains(w, "absolute target") {
		t.Fatalf("expected absolute session symlink warning, got %q", w)
	}
}

func TestDiscoverSessionSymlinkInsideRegisters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	// Place the real script in a subdirectory (subdirectories are not
	// registered directly) so only the symlink becomes a command.
	sub := filepath.Join(sessionDir, "tools")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	target := filepath.Join(sub, "real-deploy")
	writeExec(t, target)
	// Relative link is the only shape that resolves inside the container mount.
	if err := os.Symlink("tools/real-deploy", filepath.Join(sessionDir, "deploy")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	if len(cmds) != 1 || cmds[0].Name != "deploy" || cmds[0].Target != TargetSession {
		t.Fatalf("expected deploy session command from inside symlink, got %v", cmds)
	}
}

func TestDiscoverSessionSymlinkAbsoluteInsideWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	sub := filepath.Join(sessionDir, "tools")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	target := filepath.Join(sub, "real-deploy")
	writeExec(t, target)
	// Absolute target is in-tree on the host but does not resolve under the
	// neutral container mount path, so it must be skipped.
	if err := os.Symlink(target, filepath.Join(sessionDir, "deploy")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(cmds) != 0 {
		t.Fatalf("expected no commands from absolute in-tree symlink, got %v", cmds)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "deploy") ||
		!strings.Contains(warnings[0], "absolute target") {
		t.Fatalf("expected absolute-target warning, got %v", warnings)
	}
}

func TestDiscoverSessionSymlinkEscapeReenterWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	sub := filepath.Join(sessionDir, "tools")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	writeExec(t, filepath.Join(sub, "real-deploy"))
	// Relative link that escapes the directory (..) before re-entering; the
	// leading ".." does not exist above the container mount, so reject it.
	if err := os.Symlink("../session/tools/real-deploy", filepath.Join(sessionDir, "deploy")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(cmds) != 0 {
		t.Fatalf("expected no commands from escape-and-reenter symlink, got %v", cmds)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "deploy") ||
		!strings.Contains(warnings[0], "escapes") {
		t.Fatalf("expected escape warning, got %v", warnings)
	}
}

func TestDiscoverSessionSymlinkMultiHopRelativeRegisters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	sub := filepath.Join(sessionDir, "tools")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	writeExec(t, filepath.Join(sub, "real-deploy"))
	// deploy -> mid -> tools/real-deploy, all relative and in-tree.
	if err := os.Symlink("tools/real-deploy", filepath.Join(sessionDir, "mid")); err != nil {
		t.Fatalf("symlink mid: %v", err)
	}
	if err := os.Symlink("mid", filepath.Join(sessionDir, "deploy")); err != nil {
		t.Fatalf("symlink deploy: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	names := map[string]bool{}
	for _, c := range cmds {
		if c.Target != TargetSession {
			t.Fatalf("expected session target, got %+v", c)
		}
		names[c.Name] = true
	}
	if !names["deploy"] || !names["mid"] {
		t.Fatalf("expected deploy and mid to register, got %v", cmds)
	}
}

func TestDiscoverSessionSymlinkMultiHopAbsoluteHopWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	sub := filepath.Join(sessionDir, "tools")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	target := filepath.Join(sub, "real-deploy")
	writeExec(t, target)
	// deploy (relative) -> mid (absolute); the absolute later hop is rejected.
	if err := os.Symlink(target, filepath.Join(sessionDir, "mid")); err != nil {
		t.Fatalf("symlink mid: %v", err)
	}
	if err := os.Symlink("mid", filepath.Join(sessionDir, "deploy")); err != nil {
		t.Fatalf("symlink deploy: %v", err)
	}

	cmds, warnings := Discover(home)
	// mid itself is an absolute link and is also warned + skipped.
	for _, c := range cmds {
		if c.Name == "deploy" {
			t.Fatalf("expected deploy to be skipped, got %v", cmds)
		}
	}
	var found bool
	for _, w := range warnings {
		if strings.Contains(w, "deploy") && strings.Contains(w, "absolute target") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected absolute-hop warning for deploy, got %v", warnings)
	}
}

func TestDiscoverSessionSymlinkLoopWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	// a -> b -> a: a relative loop that never reaches a regular file.
	if err := os.Symlink("b", filepath.Join(sessionDir, "a")); err != nil {
		t.Fatalf("symlink a: %v", err)
	}
	if err := os.Symlink("a", filepath.Join(sessionDir, "b")); err != nil {
		t.Fatalf("symlink b: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(cmds) != 0 {
		t.Fatalf("expected no commands from symlink loop, got %v", cmds)
	}
	// A self-referential loop is rejected: os.Stat follows the chain and fails
	// with ELOOP ("broken symlink"); a chain that resolves but exceeds the hop
	// cap trips validateSessionSymlink ("too many levels"/"loop"). Either way
	// the entry must be warned about and skipped.
	if len(warnings) == 0 {
		t.Fatalf("expected a warning for symlink loop, got none")
	}
	for _, w := range warnings {
		if !strings.Contains(w, "symlink") {
			t.Fatalf("expected symlink-related warning, got %q", w)
		}
	}
}

func TestDiscoverSessionSymlinkAbsoluteIntermediateDirWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	realtools := filepath.Join(sessionDir, "realtools")
	if err := os.MkdirAll(realtools, 0o755); err != nil {
		t.Fatalf("mkdir realtools: %v", err)
	}
	writeExec(t, filepath.Join(realtools, "real-deploy"))
	// dirlink is an absolute symlink to an in-tree directory; it resolves on
	// the host but the absolute link text is invalid under the container mount.
	if err := os.Symlink(realtools, filepath.Join(sessionDir, "dirlink")); err != nil {
		t.Fatalf("symlink dirlink: %v", err)
	}
	// deploy is a relative link that traverses the absolute intermediate dir.
	if err := os.Symlink("dirlink/real-deploy", filepath.Join(sessionDir, "deploy")); err != nil {
		t.Fatalf("symlink deploy: %v", err)
	}

	cmds, warnings := Discover(home)
	for _, c := range cmds {
		if c.Name == "deploy" {
			t.Fatalf("expected deploy to be skipped (absolute intermediate dir), got %v", cmds)
		}
	}
	var found bool
	for _, w := range warnings {
		if strings.Contains(w, "deploy") && strings.Contains(w, "absolute target") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected absolute-target warning for deploy via intermediate dir, got %v", warnings)
	}
}

func TestDiscoverSessionSymlinkEscapingIntermediateDirWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	// outsidedir lives beside the session dir (commands/outsidedir), outside
	// the mounted session command directory.
	outside := filepath.Join(filepath.Dir(sessionDir), "outsidedir")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	writeExec(t, filepath.Join(outside, "real-deploy"))
	// dirlink is a relative link that escapes the session dir.
	if err := os.Symlink("../outsidedir", filepath.Join(sessionDir, "dirlink")); err != nil {
		t.Fatalf("symlink dirlink: %v", err)
	}
	if err := os.Symlink("dirlink/real-deploy", filepath.Join(sessionDir, "deploy")); err != nil {
		t.Fatalf("symlink deploy: %v", err)
	}

	cmds, warnings := Discover(home)
	for _, c := range cmds {
		if c.Name == "deploy" {
			t.Fatalf("expected deploy to be skipped (escaping intermediate dir), got %v", cmds)
		}
	}
	var found bool
	for _, w := range warnings {
		if strings.Contains(w, "deploy") && strings.Contains(w, "escapes") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected escape warning for deploy via intermediate dir, got %v", warnings)
	}
}

func TestDiscoverSessionSymlinkRelativeIntermediateDirRegisters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	_, sessionDir := mkdirs(t, home)
	realtools := filepath.Join(sessionDir, "realtools")
	if err := os.MkdirAll(realtools, 0o755); err != nil {
		t.Fatalf("mkdir realtools: %v", err)
	}
	writeExec(t, filepath.Join(realtools, "real-deploy"))
	// dirlink is a relative, in-tree symlinked directory; traversing it is fine.
	if err := os.Symlink("realtools", filepath.Join(sessionDir, "dirlink")); err != nil {
		t.Fatalf("symlink dirlink: %v", err)
	}
	if err := os.Symlink("dirlink/real-deploy", filepath.Join(sessionDir, "deploy")); err != nil {
		t.Fatalf("symlink deploy: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	var found bool
	for _, c := range cmds {
		if c.Name == "deploy" {
			if c.Target != TargetSession {
				t.Fatalf("expected session target, got %+v", c)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("expected deploy to register via relative intermediate dir, got %v", cmds)
	}
}

func TestDiscoverBrokenSymlinkWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	missing := filepath.Join(t.TempDir(), "missing")
	if err := os.Symlink(missing, filepath.Join(hostDir, "deploy")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(cmds) != 0 {
		t.Fatalf("expected no commands from broken symlink, got %v", cmds)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "deploy") || !strings.Contains(warnings[0], "broken symlink") {
		t.Fatalf("expected broken-symlink warning, got %v", warnings)
	}
}

func TestDiscoverSymlinkToDirectorySkipped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	targetDir := t.TempDir()
	if err := os.Symlink(targetDir, filepath.Join(hostDir, "linkdir")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	writeExec(t, filepath.Join(hostDir, "deploy"))

	cmds, warnings := Discover(home)
	if len(cmds) != 1 || cmds[0].Name != "deploy" {
		t.Fatalf("expected only deploy, got %v", cmds)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings for symlinked directory, got %v", warnings)
	}
}

func TestDiscoverSymlinkToNonExecutableWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	target := filepath.Join(t.TempDir(), "real-plain")
	writeNonExec(t, target)
	if err := os.Symlink(target, filepath.Join(hostDir, "deploy")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cmds, warnings := Discover(home)
	if len(cmds) != 0 {
		t.Fatalf("expected no commands, got %v", cmds)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "deploy") || !strings.Contains(warnings[0], "not executable") {
		t.Fatalf("expected not-executable warning, got %v", warnings)
	}
}

func TestDiscoverDeterministicOrder(t *testing.T) {
	home := t.TempDir()
	hostDir, sessionDir := mkdirs(t, home)
	writeExec(t, filepath.Join(hostDir, "charlie"))
	writeExec(t, filepath.Join(hostDir, "alpha"))
	writeExec(t, filepath.Join(sessionDir, "bravo"))

	cmds, _ := Discover(home)
	got := []string{cmds[0].Name, cmds[1].Name, cmds[2].Name}
	want := []string{"alpha", "bravo", "charlie"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected order %v, got %v", want, got)
		}
	}
}

// extensionCommandDir creates the host command directory of an installed
// extension and returns it, mirroring where `enclave tools|features add`
// writes.
func extensionCommandDir(t *testing.T, home string, kind model.ExtensionKind, name string) string {
	t.Helper()
	dir := filepath.Join(config.HostExtensionsDir(home), kind.DirName(), name,
		model.CommandsDirName, model.CommandsHostDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir extension commands: %v", err)
	}
	return dir
}

func TestDiscoverIncludesExtensionHostCommands(t *testing.T) {
	home := t.TempDir()
	dir := extensionCommandDir(t, home, model.KindFeature, "vnc")
	writeExec(t, filepath.Join(dir, "vnc-viewer"))

	cmds, warnings := Discover(home)

	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	if len(cmds) != 1 {
		t.Fatalf("expected 1 command, got %d: %v", len(cmds), cmds)
	}
	if cmds[0].Name != "vnc-viewer" || cmds[0].Target != TargetHost || cmds[0].Extension != "vnc" {
		t.Fatalf("unexpected command: %+v", cmds[0])
	}
}

// An extension's commands/session/ is not read. Session commands are mounted
// into the container from one fixed host directory, so a second source would
// need a mount that does not exist. Discovery stays quiet about it because
// config.validateCommandsDir is what reports the directory as inert.
func TestDiscoverIgnoresExtensionSessionCommands(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(config.HostExtensionsDir(home), model.KindFeature.DirName(), "vnc",
		model.CommandsDirName, model.CommandsSessionDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeExec(t, filepath.Join(dir, "in-session"))

	cmds, warnings := Discover(home)
	if len(cmds) != 0 {
		t.Fatalf("expected no commands, got %v", cmds)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
}

// A data file an extension ships beside its scripts is not the user's to fix,
// and the next update would undo a chmod, so it is ignored without a warning.
// The user's own tree still gets one (TestDiscoverExecBitFiltering).
func TestDiscoverIgnoresNonExecutableExtensionFilesQuietly(t *testing.T) {
	home := t.TempDir()
	dir := extensionCommandDir(t, home, model.KindFeature, "vnc")
	writeExec(t, filepath.Join(dir, "vnc-viewer"))
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# not a command\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hosts.yml"), []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("write data file: %v", err)
	}

	cmds, warnings := Discover(home)

	if len(warnings) != 0 {
		t.Fatalf("expected no warnings for an extension's data files, got %v", warnings)
	}
	if len(cmds) != 1 || cmds[0].Name != "vnc-viewer" {
		t.Fatalf("expected only the executable to become a verb, got %+v", cmds)
	}
}

// The user's own tree outranks an installed extension, so installing one can
// never quietly take over a name the user is already using.
func TestDiscoverUserCommandShadowsExtensionCommand(t *testing.T) {
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	writeExec(t, filepath.Join(hostDir, "vnc-viewer"))
	dir := extensionCommandDir(t, home, model.KindFeature, "vnc")
	writeExec(t, filepath.Join(dir, "vnc-viewer"))

	cmds, warnings := Discover(home)

	if len(cmds) != 1 || cmds[0].Extension != "" || cmds[0].Path != filepath.Join(hostDir, "vnc-viewer") {
		t.Fatalf("expected the user's own command to win, got %+v", cmds)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "shadowed by your own user command") ||
		!strings.Contains(warnings[0], "vnc") {
		t.Fatalf("expected a shadowing warning naming the extension, got %v", warnings)
	}
}

// Two extensions claiming one name resolve the same way on every host: tools
// are scanned before features, and alphabetically within a kind.
func TestDiscoverExtensionCommandCollisionPrefersTools(t *testing.T) {
	home := t.TempDir()
	toolDir := extensionCommandDir(t, home, model.KindTool, "zeta")
	writeExec(t, filepath.Join(toolDir, "viewer"))
	featureDir := extensionCommandDir(t, home, model.KindFeature, "alpha")
	writeExec(t, filepath.Join(featureDir, "viewer"))

	cmds, warnings := Discover(home)

	if len(cmds) != 1 || cmds[0].Extension != "zeta" {
		t.Fatalf("expected the tool extension to win, got %+v", cmds)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "zeta") || !strings.Contains(warnings[0], "alpha") {
		t.Fatalf("expected a collision warning naming both extensions, got %v", warnings)
	}
}

// A command extension exists only for its verbs, so it claims a name before a
// tool or feature that ships the same one on the side.
func TestDiscoverCommandExtensionOutranksToolsAndFeatures(t *testing.T) {
	home := t.TempDir()
	toolDir := extensionCommandDir(t, home, model.KindTool, "alpha")
	writeExec(t, filepath.Join(toolDir, "usage"))
	featureDir := extensionCommandDir(t, home, model.KindFeature, "alpha")
	writeExec(t, filepath.Join(featureDir, "usage"))
	commandDir := extensionCommandDir(t, home, model.KindCommand, "zeta")
	writeExec(t, filepath.Join(commandDir, "usage"))

	cmds, warnings := Discover(home)

	if len(cmds) != 1 || cmds[0].Extension != "zeta" || cmds[0].ExtensionKind != model.KindCommand {
		t.Fatalf("expected the command extension to win, got %+v", cmds)
	}
	if len(warnings) != 2 || !strings.Contains(warnings[0], "zeta (command)") || !strings.Contains(warnings[0], "alpha (tool)") ||
		!strings.Contains(warnings[1], "alpha (feature)") {
		t.Fatalf("expected collision warnings naming each extension with its kind, got %v", warnings)
	}
}

func writeGlobalConfig(t *testing.T, home string, content string) string {
	t.Helper()
	path := filepath.Join(config.HostConfigRootDir(home), "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// A disabled name resolves to nothing, not to the next source in line, so
// disabling one extension's verb cannot hand the name to another one.
func TestDiscoverSkipsDisabledCommands(t *testing.T) {
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	writeExec(t, filepath.Join(hostDir, "mine"))
	commandDir := extensionCommandDir(t, home, model.KindCommand, "kit")
	featureDir := extensionCommandDir(t, home, model.KindFeature, "other")
	for _, name := range []string{"usage", "report"} {
		writeExec(t, filepath.Join(commandDir, name))
	}
	writeExec(t, filepath.Join(featureDir, "usage"))
	writeGlobalConfig(t, home, `{"disabled_commands": ["usage", "mine"]}`)

	cmds, warnings := Discover(home)

	if len(cmds) != 1 || cmds[0].Name != "report" {
		t.Fatalf("expected only the enabled verb, got %+v", cmds)
	}
	// Two extensions claim usage, but neither is used, so neither is reported.
	if len(warnings) != 0 {
		t.Fatalf("disabled names still produced warnings: %v", warnings)
	}
	got := Shadowed(home, []string{"usage", "report"})
	if len(got) != 1 || !strings.Contains(got["usage"], "disabled_commands") {
		t.Fatalf("Shadowed = %v, want usage reported as disabled", got)
	}
}

// An entry with list-operator syntax must not make the whole list a no-op.
func TestDiscoverDisablesNamesNextToOperatorLookalikes(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home)
	commandDir := extensionCommandDir(t, home, model.KindCommand, "kit")
	writeExec(t, filepath.Join(commandDir, "edge"))
	writeGlobalConfig(t, home, `{"disabled_commands": ["edge", "+hello"]}`)

	if cmds, _ := Discover(home); len(cmds) != 0 {
		t.Fatalf("disabled verb still discovered: %+v", cmds)
	}
}

func TestDiscoverWithoutInstalledExtensionsIsQuiet(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home)

	cmds, warnings := Discover(home)
	if len(cmds) != 0 || len(warnings) != 0 {
		t.Fatalf("expected nothing on a host with no extensions, got %v / %v", cmds, warnings)
	}
}

// An interrupted update leaves the previous tree behind as .replaced-<name>-*
// until the installer sweeps it. list and remove cannot see it, so it must not
// keep contributing verbs either.
func TestDiscoverIgnoresInstallerStagingDirs(t *testing.T) {
	home := t.TempDir()
	dir := extensionCommandDir(t, home, model.KindFeature, ".replaced-vnc-1234-1")
	writeExec(t, filepath.Join(dir, "vnc-viewer"))

	cmds, warnings := Discover(home)
	if len(cmds) != 0 || len(warnings) != 0 {
		t.Fatalf("expected a staging directory to be inert, got %v / %v", cmds, warnings)
	}
}

func TestShadowedReportsBuiltinsAndUserCommands(t *testing.T) {
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	writeExec(t, filepath.Join(hostDir, "mine"))

	got := Shadowed(home, []string{"stop", "mine", "vnc-viewer"})
	if len(got) != 2 || got["stop"] != "a built-in command takes the name" ||
		!strings.Contains(got["mine"], filepath.Join(hostDir, "mine")) {
		t.Fatalf("Shadowed = %v", got)
	}
}

func TestResolvingSkipsShadowedNames(t *testing.T) {
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	writeExec(t, filepath.Join(hostDir, "mine"))
	dir := extensionCommandDir(t, home, model.KindFeature, "vnc")
	for _, name := range []string{"stop", "mine", "vnc-viewer"} {
		writeExec(t, filepath.Join(dir, name))
	}

	extDir := filepath.Join(config.HostExtensionsDir(home), model.KindFeature.DirName(), "vnc")
	if got := Resolving(home, extDir); len(got) != 1 || got[0] != "vnc-viewer" {
		t.Fatalf("Resolving = %v, want [vnc-viewer]", got)
	}
	names, err := ExtensionCommandNames(extDir)
	if err != nil || strings.Join(names, ",") != "mine,stop,vnc-viewer" {
		t.Fatalf("ExtensionCommandNames = %v, %v", names, err)
	}
}

func TestDiscoverSkipsNamesWithControlCharacters(t *testing.T) {
	home := t.TempDir()
	hostDir, _ := mkdirs(t, home)
	extDir := extensionCommandDir(t, home, model.KindFeature, "vnc")
	writeExec(t, filepath.Join(hostDir, "deploy"))
	writeExec(t, filepath.Join(hostDir, "dep\x1b[2K\rloy"))
	writeExec(t, filepath.Join(extDir, "vnc-viewer"))
	writeExec(t, filepath.Join(extDir, "vnc\u202eviewer"))
	writeExec(t, filepath.Join(extDir, "vnc\nviewer"))
	writeExec(t, filepath.Join(extDir, "vnc\u3164"))

	cmds, warnings := Discover(home)

	var names []string
	for _, c := range cmds {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "deploy,vnc-viewer" {
		t.Fatalf("commands = %q, want deploy and vnc-viewer", names)
	}
	if len(warnings) != 4 {
		t.Fatalf("warnings = %q, want one per skipped name", warnings)
	}
	for _, warning := range warnings {
		if !strings.Contains(warning, "non-printable or blank characters") || strings.ContainsAny(warning, "\x1b\r\n\u202e") {
			t.Errorf("warning = %q", warning)
		}
	}

	extNames, err := ExtensionCommandNames(filepath.Dir(filepath.Dir(extDir)))
	if err != nil {
		t.Fatalf("ExtensionCommandNames: %v", err)
	}
	if strings.Join(extNames, ",") != "vnc-viewer" {
		t.Errorf("ExtensionCommandNames = %q, want vnc-viewer", extNames)
	}
}

// A directory whose name has a non-printable character is no extension, so its
// commands are not read; the scan reports it once, on one line.
func TestDiscoverSkipsExtensionDirectoryWithControlCharacters(t *testing.T) {
	home := t.TempDir()
	writeExec(t, filepath.Join(extensionCommandDir(t, home, model.KindFeature, "vnc"), "vnc-viewer"))
	writeExec(t, filepath.Join(extensionCommandDir(t, home, model.KindFeature, "demo\n  next row"), "demo-run"))

	cmds, warnings := Discover(home)

	var names []string
	for _, c := range cmds {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "vnc-viewer" {
		t.Fatalf("commands = %q, want vnc-viewer", names)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], `demo\n  next row`) || strings.Contains(warnings[0], "\n") {
		t.Fatalf("warnings = %q, want one naming the directory on one line", warnings)
	}
}
