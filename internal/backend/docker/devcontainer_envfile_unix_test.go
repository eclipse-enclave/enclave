// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

//go:build !windows

package docker

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDevcontainerEnvFileIgnoresFIFOWithoutBlocking(t *testing.T) {
	tree := newEnvFileTree(t)
	if err := syscall.Mkfifo(filepath.Join(tree.project, "env.fifo"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	mustSymlink(t, "env.fifo", filepath.Join(tree.project, "fifo-link.env"))
	for _, path := range []string{"env.fifo", "fifo-link.env"} {
		type result struct {
			env      []string
			warnings string
		}
		done := make(chan result, 1)
		go func() {
			env, warnings := applyEnvFileRunArgs(t, tree.project, "--env-file", path)
			done <- result{env, warnings}
		}()
		select {
		case got := <-done:
			if len(got.env) != 0 || !strings.Contains(got.warnings, "not a regular file") {
				t.Fatalf("%s: environment = %v, warnings = %q, want it ignored as not a regular file", path, got.env, got.warnings)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: reading a FIFO env file blocked", path)
		}
	}
}
