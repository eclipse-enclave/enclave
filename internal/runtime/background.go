// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"fmt"

	"enclave/internal/logx"
	"enclave/internal/theia"
)

// ExecuteBackground starts a detached container that runs the tool command as
// PID 1; it can be reattached later via `docker attach`.
func (r *Runtime) ExecuteBackground() (string, error) {
	releaseStartLock, err := r.acquireSessionStartLock()
	if err != nil {
		return "", err
	}
	defer releaseStartLock()

	ctx, err := r.prepareExecution()
	if err != nil {
		return "", err
	}
	// Do NOT defer ctx.Cleanup — the gateway must persist alongside the container.

	be := r.backend
	if be == nil {
		if ctx.Cleanup != nil {
			ctx.Cleanup()
		}
		return "", fmt.Errorf("runtime backend is not configured")
	}
	runCtx, stop := interruptContext()
	defer stop()
	if _, err := be.Start(runCtx, r.backendRequest(ctx, true, true)); err != nil {
		if ctx.Cleanup != nil {
			ctx.Cleanup()
		}
		return "", err
	}
	releaseStartLock()

	// Announce only after the container is confirmed started: auto-assigned
	// host ports do not exist until then, and a failed bind (e.g. a host-port
	// conflict) never prints a forwarding or URL that did not happen.
	r.announcePublishedPorts(ctx.ContainerName)

	r.runPostStart(ctx.ContainerName)

	return ctx.ContainerName, nil
}

// warnPostStartInteractive warns when a profile with a post_start IDE hook runs
// a foreground session (e.g. an explicit `shell` or `exec`), where the IDE hook
// is skipped. A plain `run` never reaches here: it is auto-backgrounded so the
// IDE launches. The warning only points at the reattach command; suggesting
// --background would be wrong for an interactive shell the user asked for.
func (r *Runtime) warnPostStartInteractive() {
	if r.run.Background {
		return
	}
	if !r.profile.OpensIDE() {
		return
	}
	logx.Warnf("tool %q normally opens the %q IDE on start; this foreground session skips it, so attach the IDE to the container with `enclave %s <container>`",
		r.profile.Name, r.profile.PostStart.OpenIDE, r.profile.PostStart.OpenIDE)
}

// runPostStart performs profile-declared side effects after the container is
// running. Failures here are logged but do not fail the session start: the
// container is up either way and the user can retry the side effect manually
// (e.g. via `enclave theia <name>`).
func (r *Runtime) runPostStart(containerName string) {
	if r.profile.PostStart == nil {
		return
	}
	ide := r.profile.PostStart.OpenIDE
	if ide == "" {
		return
	}
	variant := theia.Variant(ide)
	if !variant.Valid() {
		logx.Warnf("post_start.open_ide %q is not a supported IDE; skipping", ide)
		return
	}
	// Use the resolved per-session yolo value (r.yoloEnabled), not the
	// profile default, so toggling yolo off for this session also withholds
	// the always_allow defaults. The user's own preferences are sent either way.
	for _, warning := range theia.LegacyFileWarnings(r.host.Home, r.projectDir, variant) {
		logx.Warnf("%s", warning.Message)
	}
	prefs, err := theia.LoadPreferences(theia.Inputs{
		Home:       r.host.Home,
		ProjectDir: r.projectDir,
		Variant:    variant,
		Configured: r.run.Preferences,
		Yolo:       r.yoloEnabled,
	})
	if err != nil {
		logx.Warnf("load %s preferences: %v", variant, err)
		return
	}
	logPath := theia.LogPath(r.host.Home, containerName)
	if err := theia.Launch(variant, containerName, prefs, logPath); err != nil {
		logx.Warnf("launch %s: %v (you can retry via `enclave %s %s`)", variant, err, variant, containerName)
		return
	}
	logx.Infof("launched %s attached to %s (logs: %s)", variant, containerName, logPath)
}
