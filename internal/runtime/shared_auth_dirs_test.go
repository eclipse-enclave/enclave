// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"enclave/internal/config"
	"enclave/internal/model"
)

func sharedAuthDirRuntime(home string, run model.RunOptions, auth model.AuthOptions) *Runtime {
	return &Runtime{
		host:          model.Host{Home: home},
		project:       model.Project{Hash: "abc123abc123"},
		run:           run,
		auth:          auth,
		profile:       model.Profile{Name: "theia", ConfigDir: ".theia-ide", SharedAuthDirs: []string{"oauth-credentials"}},
		containerHome: "/home/agent",
	}
}

func TestAddSharedAuthDirMountsBindsOwnerOnlyStoreDir(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		authName string
		identity string
	}{
		{name: "default identity", identity: "default"},
		{name: "named identity", authName: "work", identity: "work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			r := sharedAuthDirRuntime(home, model.RunOptions{Persist: true},
				model.AuthOptions{AuthScope: model.AuthScopeShared, AuthName: tc.authName})
			acc := newMountAccumulator(nil, nil)
			r.addSharedAuthDirMounts(acc)

			want := filepath.Join(config.HostStoreAuthDir(home, "theia", tc.identity), "oauth-credentials")
			got, ok := lookupMountSource(acc.Mounts(), "/home/agent/.theia-ide/oauth-credentials")
			if !ok || got != want {
				t.Fatalf("shared auth dir mount = %q, want %q", got, want)
			}
			info, err := os.Stat(want)
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0o700 {
				t.Errorf("shared auth dir mode = %o, want 700", mode)
			}
		})
	}
}

// Without a persistent shared auth store the directory stays in the config
// store, so nothing is mounted over it and no shared directory is created.
func TestAddSharedAuthDirMountsSkipsWithoutSharedStore(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		run  model.RunOptions
		auth model.AuthOptions
	}{
		{name: "ephemeral", auth: model.AuthOptions{AuthScope: model.AuthScopeShared}},
		{name: "project scope", run: model.RunOptions{Persist: true}, auth: model.AuthOptions{AuthScope: model.AuthScopeProject}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			r := sharedAuthDirRuntime(home, tc.run, tc.auth)
			acc := newMountAccumulator(nil, nil)
			r.addSharedAuthDirMounts(acc)
			if len(acc.Mounts()) != 0 {
				t.Fatalf("mounts = %+v, want none", acc.Mounts())
			}
			if _, err := os.Stat(config.HostStoreAuthTreeDir(home, "theia")); !os.IsNotExist(err) {
				t.Fatalf("shared auth store created without a shared scope: %v", err)
			}
		})
	}
}

func TestConfigVolumeRelativeDirsIncludesSharedAuthDirs(t *testing.T) {
	t.Parallel()

	m := volumeManager{Runtime: sharedAuthDirRuntime(t.TempDir(), model.RunOptions{}, model.AuthOptions{})}
	if got := m.configVolumeRelativeDirs(); !slices.Contains(got, "oauth-credentials") {
		t.Fatalf("configVolumeRelativeDirs() = %v, want it to include oauth-credentials", got)
	}
}
