// Copyright (C) 2026 TypeFox GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

//go:build !windows

package runtime

import (
	"os"
	"slices"
	"syscall"
	"testing"
	"time"
)

// Ctrl-\ at a terminal sends SIGQUIT to a session without a TTY. The run has
// to survive it like the other interrupt signals: unhandled, it ends the
// process with a goroutine dump before the gateway is removed.
func TestInterruptContextSurvivesSIGQUIT(t *testing.T) {
	if !slices.Contains(interruptSignals, os.Signal(syscall.SIGQUIT)) {
		t.Fatal("SIGQUIT is not an interrupt signal; sending it would end the test binary")
	}
	ctx, stop := interruptContext()
	defer stop()

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGQUIT); err != nil {
		t.Fatalf("send SIGQUIT: %v", err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("SIGQUIT did not cancel the start")
	}
}
