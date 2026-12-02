// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"path/filepath"
	"testing"

	"enclave/internal/backend"
	"enclave/internal/config"
	"enclave/internal/model"
)

func TestConfigSourceChownSpec(t *testing.T) {
	t.Parallel()

	if got := configSourceChownSpec("1000", "1001"); got != "1000:1001" {
		t.Fatalf("configSourceChownSpec() = %q, want %q", got, "1000:1001")
	}
	if got := configSourceChownSpec("", "1001"); got != "" {
		t.Fatalf("configSourceChownSpec() = %q, want empty result for invalid uid", got)
	}
	if got := configSourceChownSpec("1000", "-1"); got != "" {
		t.Fatalf("configSourceChownSpec() = %q, want empty result for invalid gid", got)
	}
}

func TestCurrentConfigVolumeSuffixUsesContainerSuffixForConcurrentUnnamedSession(t *testing.T) {
	r := &Runtime{
		project: model.Project{
			Dir:     "/tmp/repo",
			RealDir: "/tmp/repo",
			Hash:    "abc123abc123",
		},
		profile: model.Profile{Name: "claude", ConfigDir: ".claude"},
		run:     model.RunOptions{Persist: true},
	}

	r.backend = &fakeBackend{configKeyInUse: func(meta backend.SessionMeta, key string) (bool, error) {
		return meta.Tool == "claude" && meta.ProjectHash == "abc123abc123" && key == defaultConfigKey, nil
	}}

	got := r.currentConfigVolumeSuffix("enclave-claude-abc123abc123-2", "enclave-claude-abc123abc123")
	if got != "2" {
		t.Fatalf("currentConfigVolumeSuffix() = %q, want %q", got, "2")
	}
}

func TestGeneratedConfigSourceDirDefaultsToDefaultKey(t *testing.T) {
	t.Parallel()

	r := &Runtime{
		host:    model.Host{Home: "/tmp/home"},
		project: model.Project{Hash: "abc123abc123"},
		profile: model.Profile{Name: "claude"},
	}

	got := r.generatedConfigSourceDir()
	want := filepath.Join(config.HostProjectGeneratedConfigDir("/tmp/home", "abc123abc123", "claude"), "default")
	if got != want {
		t.Fatalf("generatedConfigSourceDir() = %q, want %q", got, want)
	}
}

func TestGeneratedConfigSourceDirUsesConfigVolumeSuffix(t *testing.T) {
	t.Parallel()

	r := &Runtime{
		host:            model.Host{Home: "/tmp/home"},
		project:         model.Project{Hash: "abc123abc123"},
		profile:         model.Profile{Name: "claude"},
		configVolSuffix: "review",
		configVolReady:  true,
	}

	got := r.generatedConfigSourceDir()
	want := filepath.Join(config.HostProjectGeneratedConfigDir("/tmp/home", "abc123abc123", "claude"), "review")
	if got != want {
		t.Fatalf("generatedConfigSourceDir() = %q, want %q", got, want)
	}
}

func TestDeriveConfigVolumeSuffixIDESession(t *testing.T) {
	t.Parallel()

	const base = "enclave-theia-abc123abc123"
	ide := &model.PostStartActions{OpenIDE: "theia"}
	tests := []struct {
		name         string
		run          model.RunOptions
		postStart    *model.PostStartActions
		defaultInUse bool
		want         string
	}{
		{name: "detached IDE uses default store", run: model.RunOptions{Background: true}, postStart: ide, want: ""},
		{name: "detached IDE falls back when default is held", run: model.RunOptions{Background: true}, postStart: ide, defaultInUse: true, want: "3"},
		{name: "named IDE session keeps its name", run: model.RunOptions{Background: true, SessionName: "review"}, postStart: ide, want: "review"},
		{name: "ephemeral IDE session stays unique", run: model.RunOptions{Background: true, Ephemeral: true}, postStart: ide, want: "ephemeral"},
		{name: "detached agent uses session store", run: model.RunOptions{Background: true}, want: "3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := &Runtime{
				project:     model.Project{Hash: "abc123abc123"},
				profile:     model.Profile{Name: "theia", ConfigDir: ".theia-ide", PostStart: tt.postStart},
				run:         tt.run,
				sessionName: "3",
			}
			if tt.run.SessionName != "" {
				r.sessionName = ""
			}
			r.backend = &fakeBackend{configKeyInUse: func(meta backend.SessionMeta, key string) (bool, error) {
				return tt.defaultInUse && meta.Tool == "theia" && key == defaultConfigKey, nil
			}}

			got := r.deriveConfigVolumeSuffix(base+"-3", base)
			if tt.want == "ephemeral" {
				if got == "" || got == "3" {
					t.Fatalf("deriveConfigVolumeSuffix() = %q, want a unique ephemeral key", got)
				}
				return
			}
			if got != tt.want {
				t.Fatalf("deriveConfigVolumeSuffix() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestForegroundSessionAvoidsDefaultStoreHeldByIDESession(t *testing.T) {
	t.Parallel()

	const base = "enclave-theia-abc123abc123"
	tests := []struct {
		name          string
		baseExists    bool
		defaultInUse  bool
		wantContainer string
		wantSuffix    string
	}{
		{name: "no sessions uses base container and default store", wantContainer: base, wantSuffix: ""},
		{name: "detached IDE holds default", defaultInUse: true, wantContainer: base + "-4", wantSuffix: "4"},
		{name: "base container exists and holds default", baseExists: true, defaultInUse: true, wantContainer: base + "-4", wantSuffix: "4"},
		{name: "stopped base container leaves default free", baseExists: true, wantContainer: base + "-4", wantSuffix: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := &Runtime{
				project:     model.Project{Hash: "abc123abc123"},
				profile:     model.Profile{Name: "theia", ConfigDir: ".theia-ide", PostStart: &model.PostStartActions{OpenIDE: "theia"}},
				run:         model.RunOptions{Shell: true},
				sessionName: "4",
			}
			r.backend = &fakeBackend{
				listFn: func(filter backend.SessionFilter) ([]backend.Session, error) {
					if tt.baseExists && filter.ExactName == base {
						return []backend.Session{{Name: base}}, nil
					}
					return nil, nil
				},
				configKeyInUse: func(_ backend.SessionMeta, key string) (bool, error) {
					return tt.defaultInUse && key == defaultConfigKey, nil
				},
			}

			container := r.foregroundContainerName(base)
			if container != tt.wantContainer {
				t.Fatalf("foregroundContainerName() = %q, want %q", container, tt.wantContainer)
			}
			if got := r.deriveConfigVolumeSuffix(container, base); got != tt.wantSuffix {
				t.Fatalf("deriveConfigVolumeSuffix(%q) = %q, want %q", container, got, tt.wantSuffix)
			}
		})
	}
}
