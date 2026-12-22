// Copyright (C) 2026 TypeFox GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

//go:build !windows

package app

import "syscall"

// execHostCommand replaces the enclave process with the command, as a script
// does with `exec`. The command then is the process the caller started: a
// signal sent to that process reaches the command, once, and the caller sees
// the command's own exit status, death by a signal included. It returns only
// when the command could not be started.
func execHostCommand(path string, args, env []string) (int, error) {
	argv := append([]string{path}, args...)
	// #nosec G204 -- runUserHostCommand says why running path is the user's call.
	return 0, syscall.Exec(path, argv, env)
}
