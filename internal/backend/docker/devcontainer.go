// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package docker

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"enclave/internal/backend"
	"enclave/internal/devcontainer"
	dockercmd "enclave/internal/docker"
	"enclave/internal/logx"
	"enclave/internal/model"
	"enclave/internal/mounts"
	"enclave/internal/util"
)

var blockedCapabilities = map[string]struct{}{
	"SYS_ADMIN":    {},
	"SYS_PTRACE":   {},
	"NET_ADMIN":    {},
	"DAC_OVERRIDE": {},
	"SYS_RAWIO":    {},
	"SYS_MODULE":   {},
	"ALL":          {},
}

type devcontainerMountParser func(string, string, string) (backend.Mount, error)

type devcontainerRunArgHandler struct {
	long  string
	short string
	apply func(b *Backend, arg string, value string, config *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig)
}

func (b *Backend) applyDevcontainerRunArgs(config *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig) {
	args := b.opts.DevcontainerRunArgs
	skipNext := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if skipNext {
			skipNext = false
			continue
		}
		switch {
		case arg == "--user" || arg == "-u":
			logx.Warnf("devcontainer runArgs user override ignored")
			skipNext = true
			continue
		case strings.HasPrefix(arg, "--user="):
			logx.Warnf("devcontainer runArgs user override ignored")
			continue
		case strings.HasPrefix(arg, "--net="):
			logx.Warnf("devcontainer runArgs --net %q is blocked: network mode is managed by enclave and cannot be overridden by devcontainer", strings.TrimPrefix(arg, "--net="))
			continue
		case arg == "--privileged" || strings.HasPrefix(arg, "--privileged="):
			logx.Warnf("devcontainer runArgs flag %q is blocked for security; ignoring", arg)
			continue
		case arg == "--init":
			init := true
			hostConfig.Init = &init
			continue
		}
		if b.applyDevcontainerValueArg(arg, args, &i, &skipNext, config, hostConfig) {
			continue
		}
		logx.Warnf("devcontainer runArgs flag %q is not supported; ignoring", arg)
	}
}

func (b *Backend) applyDevcontainerValueArg(arg string, args []string, i *int, skipNext *bool, config *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig) bool {
	for _, h := range devcontainerRunArgHandlers {
		if value, ok := consumeValue(arg, h.long, h.short, args, i, skipNext); ok {
			h.apply(b, arg, value, config, hostConfig)
			return true
		}
	}
	return false
}

var devcontainerRunArgHandlers = []devcontainerRunArgHandler{
	{long: "--env", short: "-e", apply: func(_ *Backend, arg, value string, config *dockercmd.ContainerConfig, _ *dockercmd.HostConfig) {
		if !requireRunArgValue(arg, value) || len(filterDevcontainerEnv("--env", []string{value})) == 0 {
			return
		}
		if !strings.Contains(value, "=") {
			logx.Warnf("Ignoring devcontainer runArgs --env %q: only KEY=VALUE entries are applied; pass host variables with --pass-env", value)
			return
		}
		config.Env = append(config.Env, value)
	}},
	{long: "--env-file", apply: func(b *Backend, arg, value string, config *dockercmd.ContainerConfig, _ *dockercmd.HostConfig) {
		if !requireRunArgValue(arg, value) {
			return
		}
		envValues, err := readProjectEnvFile(b.opts.ProjectDir, value)
		if err != nil {
			logx.Warnf("Ignoring devcontainer runArgs --env-file %q: %v", value, err)
			return
		}
		config.Env = append(config.Env, filterDevcontainerEnv("--env-file", envValues)...)
	}},
	{long: "--volume", short: "-v", apply: func(b *Backend, arg, value string, _ *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig) {
		b.applyDevcontainerRunMount(hostConfig, arg, "--volume", value, parseVolumeSpec)
	}},
	{long: "--mount", apply: func(b *Backend, arg, value string, _ *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig) {
		b.applyDevcontainerRunMount(hostConfig, arg, "--mount", value, devcontainer.ParseMountSpec)
	}},
	{long: "--tmpfs", apply: func(_ *Backend, arg, value string, _ *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig) {
		if !requireRunArgValue(arg, value) {
			return
		}
		if hostConfig.Tmpfs == nil {
			hostConfig.Tmpfs = map[string]string{}
		}
		path, opts := splitTmpfs(value)
		if path == "" {
			logx.Warnf("Invalid devcontainer tmpfs spec %q", value)
			return
		}
		hostConfig.Tmpfs[path] = opts
	}},
	{long: "--security-opt", apply: func(_ *Backend, arg, value string, _ *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig) {
		if !requireRunArgValue(arg, value) {
			return
		}
		if !isAllowedSecurityOpt(strings.ToLower(strings.TrimSpace(value))) {
			logx.Warnf("devcontainer runArgs --security-opt %q is blocked for security; ignoring", value)
			return
		}
		hostConfig.SecurityOpt = append(hostConfig.SecurityOpt, value)
	}},
	{long: "--cap-add", apply: func(_ *Backend, arg, value string, _ *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig) {
		if !requireRunArgValue(arg, value) {
			return
		}
		normalized := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(value)), "CAP_")
		if _, blocked := blockedCapabilities[normalized]; blocked {
			logx.Warnf("devcontainer runArgs --cap-add %q is blocked for security; ignoring", value)
			return
		}
		hostConfig.CapAdd = append(hostConfig.CapAdd, value)
	}},
	{long: "--cap-drop", apply: func(_ *Backend, arg, value string, _ *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig) {
		if requireRunArgValue(arg, value) {
			hostConfig.CapDrop = append(hostConfig.CapDrop, value)
		}
	}},
	{long: "--network", short: "--net", apply: func(_ *Backend, arg, value string, _ *dockercmd.ContainerConfig, _ *dockercmd.HostConfig) {
		if !requireRunArgValue(arg, value) {
			return
		}
		flag := "--network"
		if arg == "--net" {
			flag = "--net"
		}
		logx.Warnf("devcontainer runArgs %s %q is blocked: network mode is managed by enclave and cannot be overridden by devcontainer", flag, value)
	}},
	{long: "--add-host", apply: func(_ *Backend, arg, value string, _ *dockercmd.ContainerConfig, hostConfig *dockercmd.HostConfig) {
		if requireRunArgValue(arg, value) {
			hostConfig.ExtraHosts = append(hostConfig.ExtraHosts, value)
		}
	}},
	{long: "--hostname", apply: func(_ *Backend, arg, value string, config *dockercmd.ContainerConfig, _ *dockercmd.HostConfig) {
		if requireRunArgValue(arg, value) {
			config.Hostname = value
		}
	}},
	{long: "--workdir", short: "-w", apply: func(_ *Backend, arg, value string, config *dockercmd.ContainerConfig, _ *dockercmd.HostConfig) {
		if requireRunArgValue(arg, value) {
			config.WorkingDir = value
		}
	}},
	{long: "--entrypoint", apply: func(_ *Backend, _ string, _ string, _ *dockercmd.ContainerConfig, _ *dockercmd.HostConfig) {
		logx.Warnf(`devcontainer runArgs flag "--entrypoint" is blocked for security; ignoring`)
	}},
}

func (b *Backend) applyDevcontainerRunMount(hostConfig *dockercmd.HostConfig, arg string, label string, value string, parse devcontainerMountParser) {
	if !requireRunArgValue(arg, value) {
		return
	}
	parsed, err := parse(value, b.opts.ProjectDir, b.opts.Host.Home)
	if err != nil {
		logx.Warnf("Invalid devcontainer %s spec %q: %v", strings.TrimPrefix(label, "--"), value, err)
		return
	}
	if devcontainer.IsBlockedMount(parsed, b.opts.ProjectDir) {
		logx.Warnf("devcontainer runArgs %s source %q is blocked for security; ignoring (only paths inside the project directory may be bind-mounted via devcontainer config)", label, parsed.Source)
		return
	}
	mounts.ApplyProjectMountMode(&parsed, b.opts.ProjectMount)
	hostConfig.Mounts = append(hostConfig.Mounts, dockerMount(parsed))
}

// readProjectEnvFile reads an env file named in devcontainer runArgs. A
// relative path is resolved against the project directory, and the file has to
// resolve to a regular file inside it, as the project .env does.
func readProjectEnvFile(projectDir string, path string) ([]string, error) {
	name := path
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(projectDir, name)
		if err != nil {
			return nil, err
		}
		name = rel
	}
	if !filepath.IsLocal(name) {
		return nil, errors.New("not inside the project directory")
	}
	file, err := util.OpenRegularFile(projectDir, name, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return util.ParseEnvAssignments(file)
}

func requireRunArgValue(arg, value string) bool {
	if value == "" {
		logx.Warnf("devcontainer runArgs missing value for %s", arg)
		return false
	}
	return true
}

func parseVolumeSpec(spec string, projectDir string, home string) (backend.Mount, error) {
	if spec == "" {
		return backend.Mount{}, fmt.Errorf("volume spec is empty")
	}
	parts := strings.Split(spec, ":")
	if len(parts) < 2 {
		return backend.Mount{}, fmt.Errorf("volume spec must include source and target")
	}
	source := strings.TrimSpace(parts[0])
	target := strings.TrimSpace(parts[1])
	if source == "" || target == "" {
		return backend.Mount{}, fmt.Errorf("volume spec missing source or target")
	}
	opts := ""
	if len(parts) > 2 {
		opts = strings.Join(parts[2:], ":")
	}
	readOnly := hasMountFlag(opts, "ro")
	source = util.ExpandTilde(source, home)
	if filepath.IsAbs(source) || strings.HasPrefix(source, ".") || strings.Contains(source, "/") {
		if !filepath.IsAbs(source) {
			source = filepath.Join(projectDir, source)
		}
		return backend.Mount{Type: backend.MountTypeBind, Source: source, ContainerPath: target, ReadOnly: readOnly}, nil
	}
	return backend.Mount{Type: backend.MountTypeVolume, Source: source, ContainerPath: target, ReadOnly: readOnly}, nil
}

// dockerMount converts a neutral backend.Mount into the Docker CLI mount type.
func dockerMount(m backend.Mount) dockercmd.Mount {
	return dockercmd.Mount{Type: dockercmd.MountType(m.Type), Source: m.Source, Target: m.ContainerPath, ReadOnly: m.ReadOnly, CreateSourceDir: m.CreateSourceDir}
}

// runArgs can add writable aliases after runtime config-file protection.
func protectFileAliases(hostConfig *dockercmd.HostConfig, paths []string, mustNotCreate map[string]string) error {
	neutral := make([]backend.Mount, 0, len(hostConfig.Mounts))
	for _, mount := range hostConfig.Mounts {
		neutral = append(neutral, backend.Mount{Type: backend.MountType(mount.Type), Source: mount.Source, ContainerPath: mount.Target, ReadOnly: mount.ReadOnly, CreateSourceDir: mount.CreateSourceDir})
	}
	if err := mounts.RefuseCreatable(neutral, mustNotCreate); err != nil {
		return err
	}
	protected, err := mounts.ProtectFiles(neutral, paths)
	if err != nil {
		return err
	}
	hostConfig.Mounts = nil
	for _, mount := range protected {
		hostConfig.Mounts = append(hostConfig.Mounts, dockerMount(mount))
	}
	return nil
}

func splitTmpfs(value string) (string, string) {
	parts := strings.SplitN(value, ":", 2)
	if len(parts) == 0 {
		return "", ""
	}
	if len(parts) == 1 {
		return strings.TrimSpace(parts[0]), ""
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

func consumeValue(arg string, long string, short string, args []string, index *int, skipNext *bool) (string, bool) {
	if arg == long || (short != "" && arg == short) {
		if *index+1 >= len(args) {
			return "", true
		}
		*skipNext = true
		return args[*index+1], true
	}
	prefix := long + "="
	if strings.HasPrefix(arg, prefix) {
		return strings.TrimPrefix(arg, prefix), true
	}
	return "", false
}

func hasMountFlag(options string, flag string) bool {
	if options == "" {
		return false
	}
	for _, opt := range strings.Split(options, ",") {
		if strings.TrimSpace(opt) == flag {
			return true
		}
	}
	return false
}

// isAllowedSecurityOpt allowlists options that keep or tighten the default
// confinement. A blocklist cannot keep up: any permissive SELinux type, a
// repo-supplied seccomp profile, or a new engine option would slip through.
func isAllowedSecurityOpt(norm string) bool {
	// Both CLIs still accept the legacy "key:value" form.
	if !strings.Contains(norm, "=") {
		norm = strings.Replace(norm, ":", "=", 1)
	}
	switch norm {
	case "no-new-privileges",
		"no-new-privileges=true",
		"no-new-privileges=1",
		"label=type:container_t":
		return true
	}
	// podman's mask hides additional paths.
	return strings.HasPrefix(norm, "mask=")
}

func filterDevcontainerEnv(flag string, values []string) []string {
	kept, dropped := model.FilterReservedEnv(values)
	for _, key := range dropped {
		logx.Warnf("Ignoring devcontainer runArgs %s key %q: reserved for Enclave", flag, key)
	}
	return slices.DeleteFunc(kept, func(value string) bool {
		key, _, _ := strings.Cut(value, "=")
		if model.IsProxyOrTLSTrustEnvKey(key) {
			logx.Warnf("Ignoring devcontainer runArgs %s key %q: proxy and TLS trust settings are not taken from devcontainer configuration", flag, key)
			return true
		}
		return false
	})
}
