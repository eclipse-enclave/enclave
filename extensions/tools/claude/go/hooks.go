// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"

	"enclave/internal/auth"
	"enclave/internal/backend"
	"enclave/internal/config"
	"enclave/internal/logx"
	"enclave/internal/model"
	"enclave/internal/util"
)

func init() {
	auth.RegisterHooks("claude", claudeHooks{})
}

const onboardingMarker = "hasCompletedOnboarding"

var claudeConfigFiles = []string{"config.json", ".claude.json"}

// storeFileContains reports whether a store file exists and contains marker.
func storeFileContains(ctx auth.Context, store *backend.StoreRef, rel string, marker string) bool {
	data, err := ctx.Storage.ReadFile(context.Background(), store.Key, store.Kind, rel)
	if err != nil {
		return false
	}
	return bytes.Contains(data, []byte(marker))
}

// writeClaudeConfig writes payload to both Claude config files in the store
// and restores agent ownership so the in-container user can read them.
func writeClaudeConfig(ctx auth.Context, store *backend.StoreRef, payload map[string]any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	c := context.Background()
	for _, rel := range claudeConfigFiles {
		if err := ctx.Storage.WriteFile(c, store.Key, store.Kind, rel, data, 0o600); err != nil {
			return err
		}
	}
	if owner := util.ChownSpec(ctx.Host.UID, ctx.Host.GID); owner != "" {
		return ctx.Storage.Ensure(c, store.Key, store.Kind, owner)
	}
	return nil
}

// ensureOnboardingComplete ensures the config store has hasCompletedOnboarding: true.
// This is needed when credentials exist in the auth store (e.g., from in-container OAuth)
// but no host OAuth JSON exists to export settings from.
func ensureOnboardingComplete(ctx auth.Context, store *backend.StoreRef) error {
	for _, rel := range claudeConfigFiles {
		if storeFileContains(ctx, store, rel, onboardingMarker) {
			return nil // Already has onboarding flag
		}
	}

	logx.Infof("Marking Claude onboarding complete (credentials found in auth store)")
	return writeClaudeConfig(ctx, store, map[string]any{
		"hasCompletedOnboarding": true,
		"lastOnboardingVersion":  "999.999.999",
	})
}

func readOAuthAccount(hostHome string, profile model.Profile) any {
	path := config.HostProfileOAuthJSONPath(hostHome, profile)
	if path == "" {
		return nil
	}
	// #nosec G304 -- path is derived from trusted host profile OAuth locations.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil
	}

	if value, ok := payload["oauthAccount"]; ok {
		return value
	}
	return nil
}

type claudeHooks struct{}

var storedAPIKeyFields = []string{"anthropicApiKey", "primaryApiKey"}

// backupsRemovedMarker records that backups/ was removed once from a store.
const backupsRemovedMarker = ".enclave-backups-removed"

// isSharedAuthLink reports whether target is where the entrypoint links rel
// to: <home>/.enclave-auth/<rel>. The home is not checked, because it
// changes with the container user; the host never follows the link.
func isSharedAuthLink(target string, rel string) bool {
	return path.IsAbs(target) && path.Clean(target) == target &&
		path.Base(target) == rel && path.Base(path.Dir(target)) == model.ContainerAuthDir
}

// removeBackupsOnce removes Claude's backups/ directory from store the first
// time it runs there and leaves a marker, so later backups are kept. A
// backups/ that is a symlink is removed without following it. A store that
// does not exist yet is left alone rather than created for the marker.
func removeBackupsOnce(ctx auth.Context, store *backend.StoreRef) {
	c := context.Background()
	if inspector, ok := ctx.Storage.(backend.StoreInspector); ok {
		if exists, err := inspector.StoreExists(c, store.Key, store.Kind); err != nil || !exists {
			return
		}
	}
	_, err := ctx.Storage.ReadFile(c, store.Key, store.Kind, backupsRemovedMarker)
	if !errors.Is(err, os.ErrNotExist) {
		return
	}
	if err := ctx.Storage.RemovePath(c, store.Key, store.Kind, "backups"); err != nil {
		logx.Warnf("Failed to remove Claude config backups: %v", err)
		return
	}
	if err := ctx.Storage.WriteFile(c, store.Key, store.Kind, backupsRemovedMarker, nil, 0o600); err != nil {
		logx.Warnf("Failed to record removal of Claude config backups: %v", err)
	}
}

// cleanStore removes Claude's backups once, then removes API keys from the
// Claude config files in store without discarding onboarding, OAuth account
// metadata, or unrelated settings. It reports whether it removed a key. Files
// it cannot read or parse are skipped with a warning, so their content cannot
// stop a session; invalid JSON that names an API key field is the exception.
// The caller holds the store lock.
func cleanStore(ctx auth.Context, store *backend.StoreRef) (bool, error) {
	removeBackupsOnce(ctx, store)
	removed := false
	for _, rel := range claudeConfigFiles {
		data, err := ctx.Storage.ReadFile(context.Background(), store.Key, store.Kind, rel)
		var link *backend.StoreSymlinkError
		if errors.As(err, &link) {
			// The entrypoint links config.json to the shared auth mount, and
			// the link stays when the project later uses its own auth. The
			// shared store is scrubbed on its own.
			if !isSharedAuthLink(link.Target, rel) {
				logx.Warnf("Skipping Claude config %s: it is a symlink", rel)
			}
			continue
		}
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			logx.Warnf("Skipping Claude config %s: %v", rel, err)
			continue
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(data, &payload); err != nil {
			for _, field := range storedAPIKeyFields {
				if bytes.Contains(data, []byte(field)) {
					return removed, fmt.Errorf("parse Claude config %s, which names an API key field: %w", rel, err)
				}
			}
			logx.Warnf("Skipping Claude config %s: %v", rel, err)
			continue
		}
		fields := len(payload)
		for _, field := range storedAPIKeyFields {
			delete(payload, field)
		}
		if len(payload) == fields {
			continue
		}
		data, err = json.Marshal(payload)
		if err != nil {
			return removed, err
		}
		if err := ctx.Storage.WriteFile(context.Background(), store.Key, store.Kind, rel, data, 0o600); err != nil {
			logx.Warnf("Failed to remove the stored API key from Claude config %s: %v", rel, err)
			continue
		}
		removed = true
	}
	return removed, nil
}

func (claudeHooks) OnAuthReady(ctx auth.Context) (bool, error) {
	if ctx.Storage == nil {
		return false, nil
	}
	// A key removed before a later file stops the start is gone on the next
	// start, so the warning comes now or never.
	removedKey := false
	defer func() {
		if removedKey {
			logx.Warnf("Removed an Anthropic API key saved in Claude's config files. Set ANTHROPIC_API_KEY in the host environment or a secrets file instead; enclave info lists the secrets files.")
		}
	}()
	// The runtime holds the config-store lock while invoking this hook.
	if ctx.ConfigStore != nil {
		removed, err := cleanStore(ctx, ctx.ConfigStore)
		removedKey = removed
		if err != nil {
			return false, err
		}
	}
	if ctx.AuthStorage != nil && (ctx.ConfigStore == nil || *ctx.AuthStorage != *ctx.ConfigStore) {
		clean := func() error {
			removed, err := cleanStore(ctx, ctx.AuthStorage)
			removedKey = removedKey || removed
			return err
		}
		var err error
		if locker, ok := ctx.Storage.(backend.StoreLocker); ok {
			err = locker.WithStoreLock(context.Background(), ctx.AuthStorage.Key, ctx.AuthStorage.Kind, clean)
		} else {
			err = clean()
		}
		if err != nil {
			return false, err
		}
	}
	if ctx.AuthStorage == nil || ctx.ConfigStore == nil {
		return false, nil
	}

	if !ctx.StorageHasSession {
		return false, nil
	}
	if err := ensureOnboardingComplete(ctx, ctx.ConfigStore); err != nil {
		logx.Warnf("Failed to ensure onboarding complete: %v", err)
	}
	return true, nil
}

func (claudeHooks) AfterEnvInjected(ctx auth.Context, injected map[string]string) error {
	value := injected["ANTHROPIC_API_KEY"]
	if value == "" {
		return nil
	}
	if ctx.Storage == nil || ctx.AuthStorage == nil {
		return nil
	}
	if storeFileContains(ctx, ctx.AuthStorage, "config.json", onboardingMarker) {
		return nil
	}
	logx.Infof("Initializing Claude config files to bypass browser login")
	if err := ctx.Storage.RemovePath(context.Background(), ctx.AuthStorage.Key, ctx.AuthStorage.Kind, "statsig"); err != nil {
		logx.Debugf("Failed to clear statsig state: %v", err)
	}
	if err := writeClaudeConfig(ctx, ctx.AuthStorage, map[string]any{
		"allowTelemetry":         false,
		"forceLoginMethod":       "console",
		"hasCompletedOnboarding": true,
		"lastOnboardingVersion":  "999.999.999",
		"oauthAccount":           readOAuthAccount(ctx.Host.Home, ctx.Profile),
	}); err != nil {
		return fmt.Errorf("failed to initialize Claude config: %w", err)
	}
	return nil
}

func (claudeHooks) FinalizeAuth(ctx auth.Context, _ model.AuthState) error {
	if ctx.Storage == nil || ctx.ConfigStore == nil {
		return nil
	}
	// The runtime ~/.claude.json symlink is created by the main entrypoint;
	// this hook only restores agent ownership of the config store contents.
	owner := util.ChownSpec(ctx.Host.UID, ctx.Host.GID)
	if owner == "" {
		return errors.New("invalid host uid/gid for claude config ownership")
	}
	return ctx.Storage.Ensure(context.Background(), ctx.ConfigStore.Key, ctx.ConfigStore.Kind, owner)
}
