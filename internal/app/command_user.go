// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"os"
	"strings"

	"enclave/internal/cli"
	"enclave/internal/config"
	"enclave/internal/logx"
	"enclave/internal/model"
	"enclave/internal/usercmd"
)

// runUserHostCommand runs a host user command with this process's streams and
// the given arguments. The inherited environment is augmented with enclave
// context so scripts can re-invoke the binary and locate the project and
// config directories. On Unix the command replaces the enclave process, so
// this returns only when the command could not be started.
func runUserHostCommand(cmd usercmd.Command, args []string, projectDir, home string, allowRoot bool) int {
	bin, err := os.Executable()
	if err != nil {
		logx.Warnf("could not resolve enclave binary path; ENCLAVE_BIN will be empty: %v", err)
	}
	env := hostCommandEnv(os.Environ(), bin, projectDir, home, allowRoot)
	// cmd.Path is an executable under the user's own config root: either one
	// they dropped into ~/.config/enclave/commands/host, which is the same
	// trust level as a shell alias, or one an extension they chose to install
	// contributed from its commands/host/. The second case is third-party
	// code, which is why `add` and `update` report host commands as their own
	// capability before writing anything (internal/extinstall) and why an
	// extension can never take a name the user already uses (internal/usercmd).
	// Running it is the user's decision either way. The OS resolves the
	// interpreter via execve.
	code, err := execHostCommand(cmd.Path, args, env)
	if err != nil {
		logx.Errorf("failed to run user command %q (%s): %v", cmd.Name, cmd.Path, err)
		return 1
	}
	return code
}

// hostCommandEnv returns base plus the enclave context variables. It drops
// the entries of base that it sets itself: execve passes a list on as it is,
// and programs disagree on which of two entries with one name they read.
func hostCommandEnv(base []string, bin, projectDir, home string, allowRoot bool) []string {
	added := []string{
		model.EnvBin + "=" + bin,
		model.EnvProjectRoot + "=" + projectDir,
		model.EnvConfigDir + "=" + config.HostConfigRootDir(home),
	}
	// A script re-invoking $ENCLAVE_BIN inherits the root opt-in, which may
	// have come from --allow-root rather than the environment.
	if allowRoot {
		added = append(added, model.EnvAllowRoot+"=1")
	}
	replaced := make(map[string]bool, len(added))
	for _, entry := range added {
		name, _, _ := strings.Cut(entry, "=")
		replaced[name] = true
	}
	env := make([]string, 0, len(base)+len(added))
	for _, entry := range base {
		if name, _, _ := strings.Cut(entry, "="); !replaced[name] {
			env = append(env, entry)
		}
	}
	return append(env, added...)
}

// prepareUserSessionCommand rewrites a parsed session user command into a
// shell-style container run: the script is executed inside a sandboxed session
// container at the fixed neutral path model.UserCommandsContainerDir, with the
// discovered arguments passed verbatim. It returns the read-only mount that
// exposes the host session command tree in-container.
//
// The script is exec'd directly (via `bash -c 'exec "$@"'`) rather than
// interpreted by bash, so its shebang is honored via execve — matching the
// opaque-executable contract used for host commands. enclave's own session
// flags (parsed before the command name) already live in parsed.Options and
// flow through the normal run pipeline unchanged.
func prepareUserSessionCommand(parsed *cli.Result, home string) *model.UserCommandMount {
	containerPath := model.UserCommandsContainerDir + "/" + parsed.UserCommand.Name

	parsed.Action = "shell"
	parsed.Options.Shell = true
	// bash -c uses the argument after the script as $0; the rest become $1..
	// for `exec "$@"`, which execve-replaces the shell with the user script so
	// the script's shebang (any interpreter) is honored.
	cmdArgs := []string{"-c", `exec "$@"`, parsed.UserCommand.Name, containerPath}
	cmdArgs = append(cmdArgs, parsed.UserCommandArgs...)
	parsed.Options.CmdArgs = cmdArgs

	return &model.UserCommandMount{
		HostDir:       config.HostCommandsSessionDir(home),
		ContainerPath: model.UserCommandsContainerDir,
	}
}
