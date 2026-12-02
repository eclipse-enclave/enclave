// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"enclave/internal/model"
	"enclave/internal/util"
)

// LoadProfile loads the sandbox profile for name from its spec.yaml/spec.json
// document. It returns os.ErrNotExist (via LoadSpec) if no spec is present.
func LoadProfile(paths model.Paths, name string) (model.Profile, error) {
	return loadSpecProfile(paths, name)
}

func ListProfiles(paths model.Paths) ([]string, error) {
	// ListTools already returns only tool extensions that have a
	// spec.yaml/spec.json, and every sandbox spec synthesizes a profile via
	// specToProfile, so no additional filtering is required.
	tools, err := ListTools(paths)
	if err != nil {
		return nil, err
	}

	var names []string
	for _, tool := range tools {
		if hasSpecFile(paths, tool, KindSandbox) {
			names = append(names, tool)
		}
	}

	sort.Strings(names)
	return names, nil
}

func validateAndNormalizeProfile(profile *model.Profile) error {
	if profile == nil {
		return fmt.Errorf("profile is nil")
	}
	normalizedSecrets, err := validateAndNormalizeSecretConfigs(profile.Secrets)
	if err != nil {
		return err
	}
	profile.Secrets = normalizedSecrets

	secretIDs := map[string]struct{}{}
	for id := range profile.Secrets {
		secretIDs[id] = struct{}{}
	}
	if err := validateAndNormalizeProviderCredentialSecrets(profile.Providers, secretIDs); err != nil {
		return err
	}
	if err := validateProfileQEMUMemory(profile); err != nil {
		return err
	}
	if err := validateProfileSkillsPath(profile); err != nil {
		return err
	}
	if err := validateAndNormalizeSettingsFile(profile); err != nil {
		return err
	}
	if err := validateAndNormalizePorts(profile); err != nil {
		return err
	}
	if err := validateAndNormalizeCallbackPorts(profile); err != nil {
		return err
	}
	if err := validateAndNormalizeMemoryPolicy(profile); err != nil {
		return err
	}
	if err := validateAndNormalizeStatePaths(profile); err != nil {
		return err
	}
	if err := validateAndNormalizeSharedAuthDirs(profile); err != nil {
		return err
	}
	profile.ContinueArgs = compactSpecArgs(profile.ContinueArgs)
	profile.ResumeArgs = compactSpecArgs(profile.ResumeArgs)
	caches, err := validateAndNormalizeCaches(profile.Caches)
	if err != nil {
		return err
	}
	profile.Caches = caches
	return validateAndNormalizeProviderSecurestorage(profile.Providers)
}

// validateAndNormalizeMemoryPolicy checks the memory scope, the disable
// arguments, and the container-home-relative memory mount target they apply to.
// Session scope keys memory by config-store key, so it needs both a memory dir
// to mount and a config dir to derive the key from. The path must be relative,
// free of traversal, and resolve to a concrete location (not "."). The cleaned
// values are written back to the profile, including the resolved scope, so no
// consumer has to treat an undeclared scope as the default itself. A tool
// without a memory dir keeps its scope undeclared. Scope only decides how the
// memory mount is keyed, so resolving it there would put a meaningless field
// into the serialized profile.
func validateAndNormalizeMemoryPolicy(profile *model.Profile) error {
	switch profile.MemoryScope {
	case "":
	case model.MemoryScopeProject:
		if profile.MemoryDir == "" {
			return fmt.Errorf("memory_scope requires memory_dir")
		}
	case model.MemoryScopeSession:
		if profile.MemoryDir == "" || profile.ConfigDir == "" {
			return fmt.Errorf("memory_scope session requires memory_dir and config_dir")
		}
	default:
		return fmt.Errorf("memory_scope must be project or session")
	}
	if profile.MemoryDir != "" {
		profile.MemoryScope = model.ResolveMemoryScope(profile.MemoryScope)
	}
	profile.NoMemoryArgs = compactSpecArgs(profile.NoMemoryArgs)
	if profile.MemoryDir != "" {
		cleaned, err := cleanRelativeConfigPath(profile.MemoryDir)
		if err != nil {
			return fmt.Errorf("memory_dir: %w", err)
		}
		profile.MemoryDir = cleaned
	}
	return nil
}

// validateAndNormalizeStatePaths checks the config-relative runtime-state
// patterns a tool pins against the config overlay and host config passthrough.
// Both consumers match them with HostConfigPathMatches, so the accepted shapes
// are that matcher's: an exact path, a directory prefix (trailing "/"), or a
// glob. Selection directives are rejected because these are a fixed policy, not
// a user-tunable allow-list that "+"/"-" could amend.
func validateAndNormalizeStatePaths(profile *model.Profile) error {
	if len(profile.StatePaths) > 0 && profile.ConfigDir == "" {
		return fmt.Errorf("state_paths requires config_dir")
	}
	for i, raw := range profile.StatePaths {
		value := strings.TrimSpace(filepathToSlash(raw))
		if strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-") {
			return fmt.Errorf("state_paths[%d]: selection directives are not supported", i)
		}
		if _, err := cleanRelativeConfigPath(value); err != nil {
			return fmt.Errorf("state_paths[%d]: %w", i, err)
		}
		if _, err := path.Match(value, ""); err != nil {
			return fmt.Errorf("state_paths[%d]: invalid glob: %w", i, err)
		}
		profile.StatePaths[i] = normalizeHostConfigPath(value)
	}
	return nil
}

// validateAndNormalizeSharedAuthDirs checks the config-relative directories
// mounted from the shared auth store. Each one is a real mount target, so it
// must be a concrete directory: no glob, no selection directive, and no entry
// nested in another, which would stack two mounts of the same store.
func validateAndNormalizeSharedAuthDirs(profile *model.Profile) error {
	if len(profile.SharedAuthDirs) > 0 && profile.ConfigDir == "" {
		return fmt.Errorf("shared_auth_dirs requires config_dir")
	}
	for i, raw := range profile.SharedAuthDirs {
		value := strings.TrimSuffix(strings.TrimSpace(filepathToSlash(raw)), "/")
		if strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-") {
			return fmt.Errorf("shared_auth_dirs[%d]: selection directives are not supported", i)
		}
		if strings.ContainsAny(value, "*?[") {
			return fmt.Errorf("shared_auth_dirs[%d]: globs are not supported", i)
		}
		cleaned, err := cleanRelativeConfigPath(value)
		if err != nil {
			return fmt.Errorf("shared_auth_dirs[%d]: %w", i, err)
		}
		profile.SharedAuthDirs[i] = filepathToSlash(cleaned)
	}
	for i, a := range profile.SharedAuthDirs {
		for _, b := range profile.SharedAuthDirs[i+1:] {
			if a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
				return fmt.Errorf("shared_auth_dirs: %q and %q overlap", a, b)
			}
		}
	}
	return nil
}

// validateAndNormalizeSettingsFile enforces the settings_file naming contract
// at load, so every consumer can join the raw value onto a templates directory:
// the config-source composition on the host and the container-side template
// path handed to the entrypoint.
func validateAndNormalizeSettingsFile(profile *model.Profile) error {
	settingsFile := strings.TrimSpace(profile.SettingsFile)
	profile.SettingsFile = settingsFile
	if settingsFile == "" {
		return nil
	}
	_, err := toolSettingsTemplateName(profile.Name, settingsFile)
	return err
}

func validateProfileQEMUMemory(profile *model.Profile) error {
	if profile.QEMUMinMemoryMiB < 0 {
		return fmt.Errorf("qemu_min_memory_mib must be non-negative")
	}
	return nil
}

func validateProfileSkillsPath(profile *model.Profile) error {
	skillsDir := strings.TrimSpace(profile.SkillsDir)
	if skillsDir == "" {
		return nil
	}
	configDir := strings.TrimSpace(profile.ConfigDir)
	if configDir == "" {
		return fmt.Errorf("skills_dir requires config_dir")
	}
	configPath := containerProfilePath(configDir)
	skillsPath := containerProfilePath(skillsDir)
	if skillsPath == configPath || !strings.HasPrefix(skillsPath, configPath+"/") {
		return fmt.Errorf("skills_dir %q must be below config_dir %q", profile.SkillsDir, profile.ConfigDir)
	}
	return nil
}

func containerProfilePath(value string) string {
	if path.IsAbs(value) {
		return path.Clean(value)
	}
	return path.Join(model.ContainerHome, value)
}

// compactSpecArgs trims a spec-declared argv and drops its blank entries, so a
// stray list item cannot pass an empty argument through to the agent.
func compactSpecArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	compacted := make([]string, 0, len(args))
	for _, arg := range args {
		if trimmed := strings.TrimSpace(arg); trimmed != "" {
			compacted = append(compacted, trimmed)
		}
	}
	if len(compacted) == 0 {
		return nil
	}
	return compacted
}

// cleanRelativeConfigPath rejects a spec-declared path that does not name a
// concrete location below the directory it is relative to, and returns the
// cleaned form of one that does. The error quotes the path, which comes from
// the spec and may hold any character.
func cleanRelativeConfigPath(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("path is empty")
	}
	if filepath.IsAbs(path) || strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("path must be relative: %q", path)
	}
	if util.HasPathTraversal(path) {
		return "", fmt.Errorf("path contains traversal: %q", path)
	}
	cleaned := filepath.Clean(path)
	if cleaned == "." {
		return "", fmt.Errorf("path resolves to current directory: %q", path)
	}
	return cleaned, nil
}

var callbackPortEnvPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validateAndNormalizeCallbackPorts checks sandbox.callbackPorts and fills in
// the default conflict mode and label.
func validateAndNormalizeCallbackPorts(profile *model.Profile) error {
	seen := map[int]bool{}
	for i := range profile.CallbackPorts {
		p := &profile.CallbackPorts[i]
		if p.Port < 1 || p.Port > 65535 {
			return fmt.Errorf("callback_ports[%d]: port %d out of range (1-65535)", i, p.Port)
		}
		if seen[p.Port] {
			return fmt.Errorf("callback_ports[%d]: port %d declared twice", i, p.Port)
		}
		seen[p.Port] = true
		p.PortEnv = strings.TrimSpace(p.PortEnv)
		if p.PortEnv != "" {
			if !callbackPortEnvPattern.MatchString(p.PortEnv) {
				return fmt.Errorf("callback_ports[%d]: invalid portEnv %q", i, p.PortEnv)
			}
			if strings.HasPrefix(p.PortEnv, model.EnvPrefix) {
				return fmt.Errorf("callback_ports[%d]: portEnv %q uses the reserved %s prefix", i, p.PortEnv, model.EnvPrefix)
			}
		}
		switch p.OnConflict {
		case "":
			p.OnConflict = model.CallbackPortConflictSkip
		case model.CallbackPortConflictSkip:
		case model.CallbackPortConflictNextFree:
			if p.PortEnv == "" {
				return fmt.Errorf("callback_ports[%d]: onConflict %q requires portEnv, so the tool learns the chosen port", i, p.OnConflict)
			}
		default:
			return fmt.Errorf("callback_ports[%d]: invalid onConflict %q (want %q or %q)",
				i, p.OnConflict, model.CallbackPortConflictSkip, model.CallbackPortConflictNextFree)
		}
		if strings.TrimSpace(p.Label) == "" {
			p.Label = profile.Name
		}
	}
	return nil
}

// validateAndNormalizePorts checks declared port entries and fills in defaults
// for the label and open-URL template so downstream code can rely on them.
func validateAndNormalizePorts(profile *model.Profile) error {
	return normalizePortConfigs(profile.Ports, profile.Name)
}

// normalizePortConfigs checks declared port entries (tool or feature) and
// fills in defaults for the label and open-URL template so downstream code
// can rely on them.
func normalizePortConfigs(ports []model.PortConfig, defaultLabel string) error {
	for i := range ports {
		p := &ports[i]
		if p.Container < 1 || p.Container > 65535 {
			return fmt.Errorf("ports[%d]: container port %d out of range (1-65535)", i, p.Container)
		}
		switch p.HostAllocation {
		case "", model.HostAllocationFixed, model.HostAllocationAuto:
		default:
			return fmt.Errorf("ports[%d]: invalid hostAllocation %q (want %q or %q)",
				i, p.HostAllocation, model.HostAllocationFixed, model.HostAllocationAuto)
		}
		if p.Label == "" {
			p.Label = defaultLabel
		}
		if p.OpenURL == "" {
			p.OpenURL = "http://localhost:" + model.PortHostPlaceholder
		}
	}
	return nil
}
