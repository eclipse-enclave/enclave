// Copyright (C) 2026 TypeFox GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

//go:build !windows

package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"enclave/internal/usercmd"
)

// A signal sent to `enclave <host command>` must reach the command: whoever
// started enclave has no other handle on it. SIGINT is left out: a test
// binary that a script runs as a background job starts with SIGINT ignored,
// the command inherits that, and a shell cannot trap a signal it inherited as
// ignored.
func TestRunUserHostCommandReceivesSignals(t *testing.T) {
	for _, tc := range []struct {
		name string
		sig  syscall.Signal
	}{
		{"TERM", syscall.SIGTERM},
		{"HUP", syscall.SIGHUP},
		{"QUIT", syscall.SIGQUIT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			started := filepath.Join(dir, "started")
			signalLog := filepath.Join(dir, "signals")
			script := writeUserScript(t, dir, "sleeper", `#!/bin/sh
trap 'printf TERM >> "$STUB_SIGNAL_LOG"; exit 0' TERM
trap 'printf HUP >> "$STUB_SIGNAL_LOG"; exit 0' HUP
trap 'printf QUIT >> "$STUB_SIGNAL_LOG"; exit 0' QUIT
touch "$STUB_STARTED_MARKER"
while :; do sleep 0.05; done
`)
			t.Setenv("STUB_STARTED_MARKER", started)
			t.Setenv("STUB_SIGNAL_LOG", signalLog)
			cmd := usercmd.Command{Name: "sleeper", Path: script, Target: usercmd.TargetHost}
			helper := hostCommandHelper(t, cmd, nil, dir, dir, false)
			// Its own process group, so that a command the signal did not
			// reach is still stopped with the helper.
			helper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := helper.Start(); err != nil {
				t.Fatalf("start host command helper: %v", err)
			}
			done := make(chan error, 1)
			go func() { done <- helper.Wait() }()
			t.Cleanup(func() { _ = syscall.Kill(-helper.Process.Pid, syscall.SIGKILL) })

			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err := os.Stat(started); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("host command did not start")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := helper.Process.Signal(tc.sig); err != nil {
				t.Fatalf("signal host command helper: %v", err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("host command did not exit through its trap: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("host command still running after the signal")
			}
			got, err := os.ReadFile(signalLog)
			if err != nil {
				t.Fatalf("read signal log: %v", err)
			}
			if string(got) != tc.name {
				t.Fatalf("host command saw %q, want %q", got, tc.name)
			}
		})
	}
}

// A command that dies of a signal must not look like one that exited: a shell
// reports 128 plus the signal number for it.
func TestRunUserHostCommandDiesOfSignal(t *testing.T) {
	dir := t.TempDir()
	script := writeUserScript(t, dir, "selfkill", "#!/bin/sh\nkill -TERM $$\nsleep 5\n")
	cmd := usercmd.Command{Name: "selfkill", Path: script, Target: usercmd.TargetHost}

	err := hostCommandHelper(t, cmd, nil, dir, dir, false).Run()

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected the host command to die of SIGTERM, got %v", err)
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Fatalf("expected death by SIGTERM, got %v", exitErr)
	}
}
