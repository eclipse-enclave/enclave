// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"os"
	"path"
	"path/filepath"

	"enclave/internal/config"
	"enclave/internal/logx"
	"enclave/internal/model"
)

// sharedAuthDirsActive reports whether the tool's sandbox.sharedAuthDirs are
// mounted from the shared auth store. Like the shared auth store itself, they
// are skipped for ephemeral sessions and the project auth scope; the
// directories then stay in the per-project config store.
func (r *Runtime) sharedAuthDirsActive() bool {
	return r.profile.ConfigDir != "" && len(r.profile.SharedAuthDirs) > 0 &&
		r.run.Persist && r.auth.AuthScope == model.AuthScopeShared
}

// addSharedAuthDirMounts bind-mounts each sandbox.sharedAuthDirs entry from the
// tool's shared auth store over the same path in the config directory, so a
// login written there is available to every project. Unlike the auth files the
// entrypoint symlinks, the tool sees a real directory, which suits tools that
// refuse symlinked credentials or replace files with an atomic rename. The
// directories are created owner-only because such tools check that, too.
func (r *Runtime) addSharedAuthDirMounts(mounts *mountAccumulator) {
	if !r.sharedAuthDirsActive() {
		return
	}
	storeDir := config.HostStoreAuthDir(r.host.Home, r.profile.Name, r.auth.AuthName)
	containerConfigDir := resolveContainerProfilePath(r.containerHome, r.profile.ConfigDir)
	for _, dir := range r.profile.SharedAuthDirs {
		hostDir := filepath.Join(storeDir, filepath.FromSlash(dir))
		if err := os.MkdirAll(hostDir, 0o700); err != nil {
			logx.Warnf("Failed to create shared auth directory %s: %v", hostDir, err)
			continue
		}
		mounts.AddMount(bindMount(hostDir, path.Join(containerConfigDir, dir), false))
	}
}
