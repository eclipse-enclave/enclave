// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"errors"
	"os"
	"os/exec"
)

// execHostCommand runs the command as a child and returns its exit code:
// Windows cannot replace a process. The Windows binary is the WSL launcher,
// so this only keeps the package building there.
func execHostCommand(path string, args, env []string) (int, error) {
	// #nosec G204 -- runUserHostCommand says why running path is the user's call.
	c := exec.Command(path, args...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.Env = env
	if err := c.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 0, err
	}
	return 0, nil
}
