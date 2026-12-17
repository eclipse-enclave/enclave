// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"enclave/internal/auth"
	"enclave/internal/backend"
	dockerbackend "enclave/internal/backend/docker"
	"enclave/internal/backend/hoststore"
	qemubackend "enclave/internal/backend/qemu"
	"enclave/internal/model"
)

type hookStore struct {
	backend.StoreManager
	files    map[backend.StoreRef]map[string][]byte
	writeErr error
}

func (s *hookStore) ReadFile(_ context.Context, key backend.StoreKey, kind backend.StoreKind, rel string) ([]byte, error) {
	data, ok := s.files[backend.StoreRef{Key: key, Kind: kind}][rel]
	if !ok {
		return nil, os.ErrNotExist
	}
	return data, nil
}

func (s *hookStore) WriteFile(_ context.Context, key backend.StoreKey, kind backend.StoreKind, rel string, data []byte, _ fs.FileMode) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	ref := backend.StoreRef{Key: key, Kind: kind}
	if s.files[ref] == nil {
		s.files[ref] = map[string][]byte{}
	}
	s.files[ref][rel] = append([]byte(nil), data...)
	return nil
}

func (*hookStore) RemovePath(context.Context, backend.StoreKey, backend.StoreKind, string) error {
	return nil
}

func TestAfterEnvInjectedDoesNotPersistAPIKey(t *testing.T) {
	store := &backend.StoreRef{Kind: backend.StoreKindAuth, Key: backend.StoreKey{Owner: "claude"}}
	storage := &hookStore{files: map[backend.StoreRef]map[string][]byte{}}
	ctx := auth.Context{Storage: storage, AuthStorage: store}
	if err := (claudeHooks{}).AfterEnvInjected(ctx, map[string]string{"ANTHROPIC_API_KEY": "synthetic-secret"}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range claudeConfigFiles {
		var got map[string]any
		if err := json.Unmarshal(storage.files[*store][rel], &got); err != nil {
			t.Fatal(err)
		}
		if got[onboardingMarker] != true {
			t.Fatalf("%s: onboarding missing", rel)
		}
		for _, key := range []string{"anthropicApiKey", "primaryApiKey"} {
			if _, ok := got[key]; ok {
				t.Fatalf("%s: persisted %s", rel, key)
			}
		}
	}
}

func TestOnAuthReadyScrubsExistingStoresWithoutKeyFromEnv(t *testing.T) {
	for _, authKind := range []string{"config only", "project", "shared"} {
		t.Run(authKind, func(t *testing.T) {
			config := backend.StoreRef{Kind: backend.StoreKindConfig, Key: backend.StoreKey{Owner: "claude", ProjectHash: "project"}}
			authStore := config
			if authKind == "shared" {
				authStore = backend.StoreRef{Kind: backend.StoreKindAuth, Key: backend.StoreKey{Owner: "claude", Suffix: "named"}}
			}
			storage := &hookStore{files: map[backend.StoreRef]map[string][]byte{}}
			original := []byte(`{"hasCompletedOnboarding":true,"anthropicApiKey":"old-key","primaryApiKey":"old-key","oauthAccount":{"id":"keep"},"large":9007199254740993}`)
			for _, store := range []backend.StoreRef{config, authStore} {
				storage.files[store] = map[string][]byte{}
				for _, rel := range claudeConfigFiles {
					storage.files[store][rel] = original
				}
			}
			ctx := auth.Context{Storage: storage, ConfigStore: &config, AuthStorage: &authStore}
			if authKind == "config only" {
				ctx.AuthStorage = nil
			}
			// No provider session or key from the environment: cleanup must precede
			// either shortcut.
			var err error
			stderr := captureStderr(t, func() { _, err = (claudeHooks{}).OnAuthReady(ctx) })
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(stderr, "ANTHROPIC_API_KEY") != 1 || !strings.Contains(stderr, "secrets file") {
				t.Fatalf("want one message naming ANTHROPIC_API_KEY and secrets files, got %q", stderr)
			}
			if stderr := captureStderr(t, func() { _, err = (claudeHooks{}).OnAuthReady(ctx) }); err != nil || strings.Contains(stderr, "ANTHROPIC_API_KEY") {
				t.Fatalf("second start: err=%v, message repeated without a key to remove: %q", err, stderr)
			}
			for _, store := range []backend.StoreRef{config, authStore} {
				for _, rel := range claudeConfigFiles {
					var got map[string]json.RawMessage
					if err := json.Unmarshal(storage.files[store][rel], &got); err != nil {
						t.Fatal(err)
					}
					if _, ok := got["anthropicApiKey"]; ok {
						t.Fatal("legacy anthropicApiKey survived cleanup")
					}
					if _, ok := got["primaryApiKey"]; ok {
						t.Fatal("legacy primaryApiKey survived cleanup")
					}
					if string(got["oauthAccount"]) != `{"id":"keep"}` || string(got["large"]) != "9007199254740993" || string(got[onboardingMarker]) != "true" {
						t.Fatalf("unrelated state changed: %s", storage.files[store][rel])
					}
				}
			}
		})
	}
}

func TestOnAuthReadyWarnsWhenKeyRemovalFails(t *testing.T) {
	store := backend.StoreRef{Kind: backend.StoreKindAuth, Key: backend.StoreKey{Owner: "claude"}}
	storage := &hookStore{
		files:    map[backend.StoreRef]map[string][]byte{store: {"config.json": []byte(`{"hasCompletedOnboarding":true,"primaryApiKey":"synthetic-old-key"}`)}},
		writeErr: errors.New("write refused"),
	}
	var err error
	stderr := captureStderr(t, func() { _, err = (claudeHooks{}).OnAuthReady(auth.Context{Storage: storage, AuthStorage: &store}) })
	if err != nil {
		t.Fatalf("a store file that cannot be rewritten stopped the session: %v", err)
	}
	if !strings.Contains(stderr, "write refused") {
		t.Fatalf("warning does not give the cause: %q", stderr)
	}
}

func hostStores(t *testing.T, engine string) (backend.StoreManager, string, backend.StoreRef, backend.StoreRef) {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, filepath.Join(home, key))
	}
	host := model.Host{Home: home}
	storage := dockerbackend.New(dockerbackend.Options{Host: host}).Storage()
	if engine == "qemu" {
		storage = qemubackend.New(qemubackend.Options{Host: host}).Storage()
	}
	config := backend.StoreRef{Kind: backend.StoreKindConfig, Key: backend.StoreKey{Owner: "claude", ProjectHash: "project"}}
	authStore := backend.StoreRef{Kind: backend.StoreKindAuth, Key: backend.StoreKey{Owner: "claude"}}
	for _, store := range []backend.StoreRef{config, authStore} {
		if err := storage.Ensure(context.Background(), store.Key, store.Kind, ""); err != nil {
			t.Fatal(err)
		}
	}
	return storage, home, config, authStore
}

func storeDir(t *testing.T, home string, store backend.StoreRef) string {
	t.Helper()
	dir, err := hoststore.DirFor(home, store.Key, store.Kind)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOnAuthReadySkipsConfigStoreLinks(t *testing.T) {
	for _, engine := range []string{"docker", "qemu"} {
		for _, name := range []string{"shared-auth", "unmanaged"} {
			t.Run(engine+"/"+name, func(t *testing.T) {
				storage, home, config, authStore := hostStores(t, engine)
				old := []byte(`{"hasCompletedOnboarding":true,"primaryApiKey":"synthetic-old-key","keep":true}`)
				if err := storage.WriteFile(context.Background(), authStore.Key, authStore.Kind, "config.json", old, 0o600); err != nil {
					t.Fatal(err)
				}
				// The entrypoint links config.json to the shared auth mount of the
				// container user of the session that created the link; the home
				// is not checked.
				target := map[string]string{
					"shared-auth": "/home/vscode/" + model.ContainerAuthDir + "/config.json",
					"unmanaged":   filepath.Join(t.TempDir(), "other-config.json"),
				}[name]
				if name == "unmanaged" {
					if err := os.WriteFile(target, old, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				configDir := storeDir(t, home, config)
				if err := os.Symlink(target, filepath.Join(configDir, "config.json")); err != nil {
					t.Fatal(err)
				}
				ctx := auth.Context{Storage: storage, ConfigStore: &config, AuthStorage: &authStore}
				var err error
				stderr := captureStderr(t, func() { _, err = (claudeHooks{}).OnAuthReady(ctx) })
				if err != nil {
					t.Fatalf("session with a linked config.json failed: %v", err)
				}
				if warned := strings.Contains(stderr, "Skipping Claude config config.json: it is a symlink"); warned != (name == "unmanaged") {
					t.Fatalf("symlink warning = %v for %s link: %q", warned, name, stderr)
				}
				data, err := storage.ReadFile(context.Background(), authStore.Key, authStore.Kind, "config.json")
				if err != nil || strings.Contains(string(data), "synthetic-old-key") {
					t.Fatalf("shared auth was not scrubbed: %v", err)
				}
				// The same project then uses project auth: the config store is
				// the auth store and still holds the link.
				ctx.AuthStorage = &config
				if _, err := (claudeHooks{}).OnAuthReady(ctx); err != nil {
					t.Fatalf("session with project auth after shared auth failed: %v", err)
				}
				if link, err := os.Readlink(filepath.Join(configDir, "config.json")); err != nil || link != target {
					t.Fatalf("config.json link changed: %v", err)
				}
				if name == "unmanaged" {
					if data, err := os.ReadFile(target); err != nil || string(data) != string(old) {
						t.Fatalf("link target changed: %v", err)
					}
				}
			})
		}
	}
}

func TestOnAuthReadyRemovesBackupsOnce(t *testing.T) {
	for _, engine := range []string{"docker", "qemu"} {
		t.Run(engine, func(t *testing.T) {
			storage, home, config, authStore := hostStores(t, engine)
			ctx := auth.Context{Storage: storage, ConfigStore: &config, AuthStorage: &authStore}
			backup := []byte(`{"primaryApiKey":"synthetic-old-key","anthropicApiKey":"synthetic-old-key"}`)
			writeBackup := func(store backend.StoreRef) {
				t.Helper()
				if err := storage.WriteFile(context.Background(), store.Key, store.Kind, "backups/.claude.json.backup.1", backup, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, store := range []backend.StoreRef{config, authStore} {
				writeBackup(store)
			}
			if _, err := (claudeHooks{}).OnAuthReady(ctx); err != nil {
				t.Fatal(err)
			}
			for _, store := range []backend.StoreRef{config, authStore} {
				dir := storeDir(t, home, store)
				if _, err := os.Lstat(filepath.Join(dir, "backups")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("%s backups kept on first start: %v", store.Kind, err)
				}
				if _, err := os.Stat(filepath.Join(dir, backupsRemovedMarker)); err != nil {
					t.Fatalf("%s marker missing: %v", store.Kind, err)
				}
				writeBackup(store)
			}
			if _, err := (claudeHooks{}).OnAuthReady(ctx); err != nil {
				t.Fatal(err)
			}
			for _, store := range []backend.StoreRef{config, authStore} {
				if _, err := storage.ReadFile(context.Background(), store.Key, store.Kind, "backups/.claude.json.backup.1"); err != nil {
					t.Fatalf("%s backups removed again on a later start: %v", store.Kind, err)
				}
			}
		})
	}
}

func TestOnAuthReadyRemovesLinkedBackupsWithoutFollowing(t *testing.T) {
	for _, engine := range []string{"docker", "qemu"} {
		t.Run(engine, func(t *testing.T) {
			storage, home, config, _ := hostStores(t, engine)
			other := t.TempDir()
			kept := filepath.Join(other, "kept")
			if err := os.WriteFile(kept, []byte("kept"), 0o600); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(storeDir(t, home, config), "backups")
			if err := os.Symlink(other, link); err != nil {
				t.Fatal(err)
			}
			if _, err := (claudeHooks{}).OnAuthReady(auth.Context{Storage: storage, ConfigStore: &config}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("backups link kept: %v", err)
			}
			if _, err := os.Stat(kept); err != nil {
				t.Fatalf("link target changed: %v", err)
			}
		})
	}
}

func TestOnAuthReadyLeavesMissingStoreUncreated(t *testing.T) {
	storage, home, config, _ := hostStores(t, "docker")
	missing := backend.StoreRef{Kind: backend.StoreKindAuth, Key: backend.StoreKey{Owner: "claude", Suffix: "unused"}}
	if _, err := (claudeHooks{}).OnAuthReady(auth.Context{Storage: storage, ConfigStore: &config, AuthStorage: &missing}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(storeDir(t, home, missing)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created the auth store: %v", err)
	}
}

func TestOnAuthReadySkipsInvalidConfigWithoutKeyField(t *testing.T) {
	store := backend.StoreRef{Kind: backend.StoreKindConfig, Key: backend.StoreKey{Owner: "claude", ProjectHash: "project"}}
	truncated := []byte(`{"hasCompletedOnboarding":true,"oauthAccount":{`)
	storage := &hookStore{files: map[backend.StoreRef]map[string][]byte{store: {".claude.json": truncated}}}
	if _, err := (claudeHooks{}).OnAuthReady(auth.Context{Storage: storage, ConfigStore: &store}); err != nil {
		t.Fatalf("invalid config without a key field stopped the session: %v", err)
	}
	if string(storage.files[store][".claude.json"]) != string(truncated) {
		t.Fatal("invalid config was rewritten")
	}
}

func TestOnAuthReadyRefusesInvalidConfigWithKeyField(t *testing.T) {
	for _, field := range storedAPIKeyFields {
		t.Run(field, func(t *testing.T) {
			store := backend.StoreRef{Kind: backend.StoreKindConfig, Key: backend.StoreKey{Owner: "claude", ProjectHash: "project"}}
			truncated := []byte(`{"hasCompletedOnboarding":true,"` + field + `":"synthetic-old-key`)
			storage := &hookStore{files: map[backend.StoreRef]map[string][]byte{store: {".claude.json": truncated}}}
			_, err := (claudeHooks{}).OnAuthReady(auth.Context{Storage: storage, ConfigStore: &store})
			if err == nil || !strings.Contains(err.Error(), ".claude.json") {
				t.Fatalf("OnAuthReady error = %v, want a refusal naming .claude.json", err)
			}
		})
	}
}

func TestOnAuthReadyTellsWhereToPassKeyRemovedBeforeRefusal(t *testing.T) {
	store := backend.StoreRef{Kind: backend.StoreKindConfig, Key: backend.StoreKey{Owner: "claude", ProjectHash: "project"}}
	storage := &hookStore{files: map[backend.StoreRef]map[string][]byte{store: {
		"config.json":  []byte(`{"primaryApiKey":"synthetic-old-key"}`),
		".claude.json": []byte(`{"anthropicApiKey":"synthetic-old-key`),
	}}}
	var err error
	stderr := captureStderr(t, func() { _, err = (claudeHooks{}).OnAuthReady(auth.Context{Storage: storage, ConfigStore: &store}) })
	if err == nil {
		t.Fatal("invalid config naming a key field did not stop the start")
	}
	if strings.Contains(string(storage.files[store]["config.json"]), "synthetic-old-key") {
		t.Fatal("key in the valid file was not removed")
	}
	if !strings.Contains(stderr, "ANTHROPIC_API_KEY") {
		t.Fatalf("no message for the removed key: %q", stderr)
	}
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stderr
	os.Stderr = writer
	defer func() { os.Stderr = original }()
	fn()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	return string(data)
}
