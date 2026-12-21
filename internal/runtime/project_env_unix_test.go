// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

//go:build !windows

package runtime

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"enclave/internal/model"
)

func TestProjectEnvIgnoresFIFOWithoutBlocking(t *testing.T) {
	for _, linked := range []bool{false, true} {
		name := "fifo"
		if linked {
			name = "link to fifo"
		}
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			fifo := filepath.Join(project, ".env")
			if linked {
				fifo = filepath.Join(project, "env.fifo")
				if err := os.Symlink("env.fifo", filepath.Join(project, ".env")); err != nil {
					t.Fatal(err)
				}
			}
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Skipf("mkfifo: %v", err)
			}
			r := &Runtime{project: model.Project{Dir: project}}
			done := make(chan []string, 1)
			go func() { done <- r.envFileValues() }()
			select {
			case values := <-done:
				if len(values) != 0 {
					t.Fatalf("loaded a FIFO .env: %v", values)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("reading a FIFO .env blocked")
			}
		})
	}
}
