// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"context"
	"strings"
	"testing"

	"enclave/internal/backend"
	"enclave/internal/model"
)

func TestResolveExecTargetReturnsDefaultForegroundContainer(t *testing.T) {
	r := &Runtime{
		project: model.Project{Name: "demo", Hash: "abc123"},
		profile: model.Profile{Name: "claude"},
		backend: &fakeBackend{sessions: []backend.Session{
			{Ref: backend.SessionRef{Name: "enclave-claude-abc123"}, Tool: "claude"},
		}},
	}

	got, err := r.resolveExecTarget()
	if err != nil {
		t.Fatalf("resolveExecTarget() returned error: %v", err)
	}
	if want := "enclave-claude-abc123"; got != want {
		t.Fatalf("resolveExecTarget() = %q, want %q", got, want)
	}
}

func TestResolveExecTargetPrefersDefaultForegroundContainer(t *testing.T) {
	r := &Runtime{
		project: model.Project{Name: "demo", Hash: "abc123"},
		profile: model.Profile{Name: "claude"},
		backend: &fakeBackend{sessions: []backend.Session{
			{Ref: backend.SessionRef{Name: "enclave-claude-abc123"}, Tool: "claude"},
			{Ref: backend.SessionRef{Name: "enclave-claude-abc123-2"}, Tool: "claude"},
		}},
	}

	got, err := r.resolveExecTarget()
	if err != nil {
		t.Fatalf("resolveExecTarget() returned error: %v", err)
	}
	if want := "enclave-claude-abc123"; got != want {
		t.Fatalf("resolveExecTarget() = %q, want %q", got, want)
	}
}

func TestResolveExecTargetPrefersCurrentWorktreeContainer(t *testing.T) {
	r := &Runtime{
		project: model.Project{Name: "demo", Hash: "abc123", Dir: "/tmp/repo-feature"},
		profile: model.Profile{Name: "claude"},
		backend: &fakeBackend{sessions: []backend.Session{
			{Ref: backend.SessionRef{Name: "enclave-claude-abc123"}, Tool: "claude", Worktree: "/tmp/repo"},
			{Ref: backend.SessionRef{Name: "enclave-claude-abc123-feature"}, Tool: "claude", Worktree: "/tmp/repo-feature", Name: "feature"},
		}},
	}

	got, err := r.resolveExecTarget()
	if err != nil {
		t.Fatalf("resolveExecTarget() returned error: %v", err)
	}
	if want := "enclave-claude-abc123-feature"; got != want {
		t.Fatalf("resolveExecTarget() = %q, want %q", got, want)
	}
}

func TestResolveExecTargetErrorsOnMultipleNamedSessions(t *testing.T) {
	r := &Runtime{
		project: model.Project{Name: "demo", Hash: "abc123"},
		profile: model.Profile{Name: "claude"},
		backend: &fakeBackend{sessions: []backend.Session{
			{Ref: backend.SessionRef{Name: "enclave-claude-abc123-2"}, Tool: "claude"},
			{Ref: backend.SessionRef{Name: "enclave-claude-abc123-3"}, Tool: "claude"},
		}},
	}

	_, err := r.resolveExecTarget()
	if err == nil {
		t.Fatal("resolveExecTarget() succeeded, want error")
	}
	if !strings.Contains(err.Error(), "multiple sessions running") {
		t.Fatalf("resolveExecTarget() error = %q, want multiple sessions error", err)
	}
}

func TestResolveExecTargetSkipsGatewaySidecars(t *testing.T) {
	r := &Runtime{
		project: model.Project{Name: "demo", Hash: "abc123"},
		profile: model.Profile{Name: "claude"},
		backend: &fakeBackend{sessions: []backend.Session{
			{Ref: backend.SessionRef{Name: "enclave-claude-abc123-2"}, Tool: "claude"},
			{Ref: backend.SessionRef{Name: "enclave-claude-abc123-2-gateway"}, Tool: "claude"},
		}},
	}

	got, err := r.resolveExecTarget()
	if err != nil {
		t.Fatalf("resolveExecTarget() returned error: %v", err)
	}
	if want := "enclave-claude-abc123-2"; got != want {
		t.Fatalf("resolveExecTarget() = %q, want %q", got, want)
	}
}

// execRecordingBackend records the session an exec was sent to.
type execRecordingBackend struct {
	*fakeBackend
	execRef  backend.SessionRef
	execArgv []string
	execTTY  bool
}

func (b *execRecordingBackend) Exec(_ context.Context, ref backend.SessionRef, req backend.ExecRequest, _ backend.AttachIO) error {
	b.execRef = ref
	b.execArgv = req.Argv
	b.execTTY = req.TTY
	return nil
}

// Without a terminal the engine refuses a TTY, so a script's exec gets none.
func TestExecAllocatesTTYOnlyWithTerminal(t *testing.T) {
	target := "enclave-claude-abc123"
	for _, terminal := range []bool{false, true} {
		original := stdioIsTerminal
		stdioIsTerminal = func() bool { return terminal }
		be := &execRecordingBackend{fakeBackend: &fakeBackend{sessions: []backend.Session{
			{Ref: backend.SessionRef{Name: target}, Tool: "claude"},
		}}}
		r := &Runtime{
			project: model.Project{Name: "demo", Hash: "abc123"},
			profile: model.Profile{Name: "claude"},
			run:     model.RunOptions{CmdArgs: []string{"true"}},
			backend: be,
		}
		err := r.Exec(ExecTarget{Name: target})
		stdioIsTerminal = original
		if err != nil {
			t.Fatalf("Exec() returned error: %v", err)
		}
		if be.execTTY != terminal {
			t.Errorf("terminal %v: exec TTY = %v", terminal, be.execTTY)
		}
	}
}

func TestExecUsesResolvedTargetVerbatim(t *testing.T) {
	target := "enclave-codex-def456-review"
	be := &execRecordingBackend{fakeBackend: &fakeBackend{sessions: []backend.Session{
		{Ref: backend.SessionRef{Name: target}, Tool: "codex"},
	}}}
	r := &Runtime{
		project: model.Project{Name: "home", Hash: "abc123"},
		profile: model.Profile{Name: "claude"},
		// SessionName holds the raw --name value; the resolved target wins.
		run:     model.RunOptions{SessionName: "review", CmdArgs: []string{"true"}},
		backend: be,
	}

	if err := r.Exec(ExecTarget{Name: target}); err != nil {
		t.Fatalf("Exec() returned error: %v", err)
	}
	if be.execRef.Name != target {
		t.Fatalf("exec sent to %q, want %q", be.execRef.Name, target)
	}
	if len(be.execArgv) != 1 || be.execArgv[0] != "true" {
		t.Fatalf("exec argv = %v, want [true]", be.execArgv)
	}
}
