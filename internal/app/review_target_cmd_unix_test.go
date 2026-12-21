// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

//go:build unix

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"enclave/internal/config"
)

func TestReviewTargetRemovesPrivateGitDirOnInterrupt(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(t.TempDir(), "repo")
	for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "one"}} {
		if out, err := exec.Command(realGit, args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// git diff waits until it is killed; other git commands run as usual.
	bin := t.TempDir()
	script := "#!/bin/sh\nfor a; do [ \"$a\" = diff ] && exec sleep 60; done\nexec '" + realGit + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	parent := filepath.Join(config.HostStateRootDir(home), "review-target")
	done := make(chan int, 1)
	go func() { done <- runReviewTarget(repo, "uncommitted") }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if entries, _ := os.ReadDir(parent); len(entries) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no private git directory appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code == 0 {
			t.Fatal("review-target succeeded after an interrupt")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("review-target did not stop after an interrupt")
	}
	if entries, _ := os.ReadDir(parent); len(entries) != 0 {
		t.Fatalf("%s still holds %d entries", parent, len(entries))
	}
}
