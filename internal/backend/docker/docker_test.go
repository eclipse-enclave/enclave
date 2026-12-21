// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package docker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"enclave/internal/backend"
	"enclave/internal/config"
	dockercmd "enclave/internal/docker"
	"enclave/internal/model"
	"enclave/internal/util"
)

// Stub engine discovery and networking so mount tests need no Docker daemon.
func prepareRunSession(t *testing.T) backend.SessionMeta {
	t.Helper()
	restoreNetworkGlobals(t)
	dockerInfo = func(context.Context) (dockercmd.SystemInfo, error) {
		return dockercmd.SystemInfo{}, nil
	}
	networkList = func(context.Context, dockercmd.Filters) ([]dockercmd.NetworkInspectResponse, error) {
		return nil, nil
	}
	meta := backend.SessionMeta{Name: "enclave-claude-abc123abc123-main", ProjectHash: "abc123abc123"}
	networkInspect = func(context.Context, string) (dockercmd.NetworkInspectResponse, error) {
		return dockercmd.NetworkInspectResponse{
			Name:   sessionNetworkName(meta.Name),
			ID:     "network-id",
			Labels: sessionNetworkLabels(meta),
		}, nil
	}
	networkCreate = func(context.Context, dockercmd.NetworkCreateOptions) (string, error) {
		t.Fatal("prepareRun must reuse the stubbed session network")
		return "", nil
	}
	return meta
}

func TestPrepareRunProtectsGitConfigFromRunArgAliases(t *testing.T) {
	project := t.TempDir()
	configPath := filepath.Join(project, ".gitconfig")
	if err := os.WriteFile(configPath, []byte("[user]\n name = Test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := newDevcontainerBackend(project, "--volume", project+":/alias", "--volume", configPath+":/direct")
	spec, err := b.prepareRun(context.Background(), backend.Request{
		Image:          "test",
		Session:        prepareRunSession(t),
		ProtectedFiles: []string{configPath},
		Network:        backend.NetworkPolicy{Mode: backend.NetworkModeUnrestricted},
		Mounts:         []backend.Mount{{Type: backend.MountTypeBind, Source: configPath, ContainerPath: "/workspace/.gitconfig", ReadOnly: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, binds := range bindMountForms(t, spec.hostConfig) {
		for _, target := range []string{"/alias/.gitconfig", "/direct", "/workspace/.gitconfig"} {
			found := false
			for _, mount := range binds {
				if mount.Target == target && mount.ReadOnly && mount.Source == configPath {
					found = true
				}
			}
			if !found {
				t.Errorf("missing protected alias %s: %+v", target, binds)
			}
		}
	}
}

func TestPrepareRunProtectsGitHooksFromRunArgAliases(t *testing.T) {
	project := t.TempDir()
	hooks := filepath.Join(project, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	b := newDevcontainerBackend(project, "--volume", project+":/alias", "--volume", hooks+":/direct")
	req := backend.Request{
		Image:          "test",
		Session:        prepareRunSession(t),
		ProtectedFiles: []string{hooks},
		Network:        backend.NetworkPolicy{Mode: backend.NetworkModeUnrestricted},
		Mounts:         []backend.Mount{{Type: backend.MountTypeBind, Source: hooks, ContainerPath: "/workspace/.git/hooks", ReadOnly: true}},
	}
	spec, err := b.prepareRun(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	for _, binds := range bindMountForms(t, spec.hostConfig) {
		for _, target := range []string{"/alias/.git/hooks", "/direct", "/workspace/.git/hooks"} {
			found := false
			for _, mount := range binds {
				if mount.Target == target && mount.ReadOnly && mount.Source == hooks {
					found = true
				}
			}
			if !found {
				t.Errorf("missing protected alias %s: %+v", target, binds)
			}
		}
	}

	// The runtime saw no writable mount for this path; the runArgs add one.
	missing := filepath.Join(project, ".git", "missing.inc")
	req.MustNotCreate = map[string]string{missing: "include.path in " + filepath.Join(project, ".git", "config")}
	req.Session = prepareRunSession(t)
	if _, err := b.prepareRun(context.Background(), req); err == nil || !strings.Contains(err.Error(), missing) || !strings.Contains(err.Error(), "include.path") {
		t.Fatalf("a runArgs alias that lets the session create a missing include must refuse the start: %v", err)
	}
}

// A session started without a terminal gets the same mounts, read-only Git
// paths and their runArgs aliases included, as one started with a terminal.
func TestRunMountsDoNotDependOnTerminal(t *testing.T) {
	project := t.TempDir()
	hooks := filepath.Join(project, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	b := newDevcontainerBackend(project, "--volume", project+":/alias")
	mountArgs := func(tty bool) []string {
		t.Helper()
		log := stubCLI(t, "docker", "exit 0\n")
		req := backend.Request{
			Image:          "test",
			Session:        prepareRunSession(t),
			ProtectedFiles: []string{hooks},
			Network:        backend.NetworkPolicy{Mode: backend.NetworkModeUnrestricted},
			Mounts:         []backend.Mount{{Type: backend.MountTypeBind, Source: hooks, ContainerPath: "/workspace/.git/hooks", ReadOnly: true}},
		}
		if _, err := b.Run(context.Background(), req, backend.AttachIO{TTY: tty}); err != nil {
			t.Fatalf("Run(tty=%v) = %v", tty, err)
		}
		var run []string
		for _, call := range stubCalls(t, log) {
			if strings.HasPrefix(call, "run ") {
				run = strings.Fields(call)
			}
		}
		if run == nil {
			t.Fatalf("Run(tty=%v) made no run call", tty)
		}
		if slices.Contains(run, "--tty") != tty {
			t.Fatalf("Run(tty=%v) call = %q", tty, run)
		}
		var mounts []string
		for i := 0; i+1 < len(run); i++ {
			if run[i] == "--mount" || run[i] == "--volume" {
				mounts = append(mounts, run[i]+" "+run[i+1])
			}
		}
		return mounts
	}
	withTerminal := mountArgs(true)
	withoutTerminal := mountArgs(false)
	if !slices.Equal(withTerminal, withoutTerminal) {
		t.Fatalf("mounts differ:\nwith terminal    %q\nwithout terminal %q", withTerminal, withoutTerminal)
	}
	// The host decides the form: --mount, or --volume with SELinux enforcing.
	for _, target := range []string{"/workspace/.git/hooks", "/alias/.git/hooks"} {
		mount := "--mount type=bind,source=" + hooks + ",target=" + target + ",readonly"
		volume := "--volume " + hooks + ":" + target + ":ro,z"
		if !slices.Contains(withoutTerminal, mount) && !slices.Contains(withoutTerminal, volume) {
			t.Errorf("missing %q or %q in %q", mount, volume, withoutTerminal)
		}
	}
}

func TestPrepareRunDoesNotProtectUnrelatedReadOnlyFileAliases(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "preferences")
	if err := os.WriteFile(path, []byte("preferences"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := newDevcontainerBackend(project, "--volume", project+":/alias", "--volume", path+":/direct")
	spec, err := b.prepareRun(context.Background(), backend.Request{
		Image:   "test",
		Session: prepareRunSession(t),
		Network: backend.NetworkPolicy{Mode: backend.NetworkModeUnrestricted},
		Mounts:  []backend.Mount{{Type: backend.MountTypeBind, Source: path, ContainerPath: "/preferences", ReadOnly: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, binds := range bindMountForms(t, spec.hostConfig) {
		direct := false
		for _, mount := range binds {
			if mount.Target == "/alias/preferences" || (mount.Target == "/direct" && mount.ReadOnly) {
				t.Errorf("unrelated read-only file propagated to writable alias: %+v", mount)
			}
			direct = direct || mount.Target == "/direct"
		}
		if !direct {
			t.Errorf("the /direct volume is missing: %+v", binds)
		}
	}
}

// bindMountForms returns the bind mounts of hostConfig as this host passes
// them, and as an SELinux-enforcing host passes them, where they become Binds
// strings ("source:target:z" or "source:target:ro,z").
func bindMountForms(t *testing.T, hostConfig *dockercmd.HostConfig) [][]dockercmd.Mount {
	t.Helper()
	selinux := *hostConfig
	selinux.Mounts = slices.Clone(hostConfig.Mounts)
	selinux.Binds = slices.Clone(hostConfig.Binds)
	if err := applySELinuxMounts(&selinux, true); err != nil {
		t.Fatal(err)
	}
	if len(selinux.Binds) == 0 {
		t.Fatal("no Binds with SELinux enforcing")
	}
	return [][]dockercmd.Mount{bindMounts(t, hostConfig), bindMounts(t, &selinux)}
}

func bindMounts(t *testing.T, hostConfig *dockercmd.HostConfig) []dockercmd.Mount {
	t.Helper()
	var mounts []dockercmd.Mount
	for _, mount := range hostConfig.Mounts {
		if mount.Type == dockercmd.MountTypeBind {
			mounts = append(mounts, mount)
		}
	}
	for _, bind := range hostConfig.Binds {
		rest, opts, _ := cutLast(bind, ":")
		source, target, ok := cutLast(rest, ":")
		if !ok {
			t.Fatalf("bind %q has no target", bind)
		}
		mounts = append(mounts, dockercmd.Mount{
			Type:     dockercmd.MountTypeBind,
			Source:   source,
			Target:   target,
			ReadOnly: slices.Contains(strings.Split(opts, ","), "ro"),
		})
	}
	return mounts
}

func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

func TestDockerConfigBindMountsStoresFromExactStoreDirs(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	home := t.TempDir()
	b := New(Options{Host: model.Host{Home: home, UID: "1000", GID: "1000"}})

	hash := "abc123abc123"
	req := backend.Request{
		Session: backend.SessionMeta{Tool: "codex", ProjectHash: hash, Name: "enclave-codex-" + hash},
		Image:   "enclave-test:latest",
		Stores: []backend.PersistentStore{
			{Kind: backend.StoreKindConfig, Key: backend.StoreKey{Owner: "codex", ProjectHash: hash}, ContainerPath: "/config"},
			{Kind: backend.StoreKindAuth, Key: backend.StoreKey{Owner: "codex"}, ContainerPath: "/auth", ReadOnly: true},
			{Kind: backend.StoreKindEnv, Key: backend.StoreKey{Owner: "codex", ProjectHash: hash}, ContainerPath: "/env"},
			{Kind: backend.StoreKindFeatureAuth, Key: backend.StoreKey{Owner: "gitlab-cli"}, ContainerPath: "/feature"},
		},
	}

	spec := b.dockerConfig(req)

	want := map[string]struct {
		source   string
		readOnly bool
	}{
		"/config":  {config.HostStoreConfigDir(home, "codex", hash, "default"), false},
		"/auth":    {config.HostStoreAuthDir(home, "codex", ""), true},
		"/env":     {config.HostStoreEnvDir(home, "codex", hash), false},
		"/feature": {config.HostStoreFeatureAuthDir(home, "gitlab-cli"), false},
	}

	got := map[string]dockercmd.Mount{}
	for _, m := range spec.hostConfig.Mounts {
		got[m.Target] = m
	}
	for target, expect := range want {
		m, ok := got[target]
		if !ok {
			t.Fatalf("no mount for %s; mounts=%v", target, spec.hostConfig.Mounts)
		}
		if m.Type != dockercmd.MountTypeBind {
			t.Fatalf("mount %s type = %q, want bind", target, m.Type)
		}
		if m.Source != expect.source {
			t.Fatalf("mount %s source = %q, want %q", target, m.Source, expect.source)
		}
		if m.ReadOnly != expect.readOnly {
			t.Fatalf("mount %s readOnly = %v, want %v", target, m.ReadOnly, expect.readOnly)
		}
		if _, err := os.Stat(m.Source); err != nil {
			t.Fatalf("mount source %s not created: %v", m.Source, err)
		}
	}
}

func TestDockerConfigSkipsMalformedStoreKey(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := New(Options{Host: model.Host{Home: t.TempDir()}})

	req := backend.Request{
		Session: backend.SessionMeta{Tool: "codex"},
		Image:   "enclave-test:latest",
		Stores: []backend.PersistentStore{
			{Kind: backend.StoreKindConfig, Key: backend.StoreKey{Owner: "../evil", ProjectHash: "abc123abc123"}, ContainerPath: "/config"},
		},
	}

	spec := b.dockerConfig(req)
	for _, m := range spec.hostConfig.Mounts {
		if m.Target == "/config" {
			t.Fatalf("malformed store key produced a mount: %+v", m)
		}
	}
}

func TestLabelsFromRequestPreservesDisplaySessionName(t *testing.T) {
	labels := labelsFromRequest(backend.Request{
		Session: backend.SessionMeta{
			Tool:        "codex",
			ProjectHash: "abc123abc123",
			Worktree:    "/work/project",
			Name:        "enclave-codex-abc123abc123-feature-branch",
			DisplayName: "Feature Branch",
		},
	})

	if labels[model.LabelSession] != "Feature Branch" {
		t.Fatalf("expected raw display session label, got %q", labels[model.LabelSession])
	}
}

func TestLabelsFromRequestFallsBackToParsedSessionName(t *testing.T) {
	labels := labelsFromRequest(backend.Request{
		Session: backend.SessionMeta{
			Tool:        "codex",
			ProjectHash: "abc123abc123",
			Name:        "enclave-codex-abc123abc123-1",
		},
	})

	if labels[model.LabelSession] != "1" {
		t.Fatalf("expected parsed session label, got %q", labels[model.LabelSession])
	}
}

func TestLabelsFromRequestRecordsProjectDir(t *testing.T) {
	labels := labelsFromRequest(backend.Request{
		Session: backend.SessionMeta{
			Tool:         "codex",
			ProjectHash:  "abc123abc123",
			Worktree:     "relative/project",
			RealWorktree: "/resolved/project",
			Name:         "enclave-codex-abc123abc123",
		},
	})

	if labels[model.LabelWorktree] != "relative/project" {
		t.Fatalf("expected worktree label %q, got %q", "relative/project", labels[model.LabelWorktree])
	}
	if labels[model.LabelProjectDir] != "/resolved/project" {
		t.Fatalf("expected project-dir label %q, got %q", "/resolved/project", labels[model.LabelProjectDir])
	}
}

func TestSessionFromSummaryProjectDir(t *testing.T) {
	t.Run("uses project-dir label", func(t *testing.T) {
		session, ok := sessionFromSummary(dockercmd.Summary{
			Names: []string{"/enclave-codex-abc123abc123"},
			Labels: map[string]string{
				model.LabelAgent:      "codex",
				model.LabelWorktree:   "relative/project",
				model.LabelProjectDir: "/resolved/project",
			},
		})
		if !ok {
			t.Fatal("expected managed session")
		}
		if session.ProjectDir != "/resolved/project" {
			t.Fatalf("expected ProjectDir %q, got %q", "/resolved/project", session.ProjectDir)
		}
	})

	t.Run("falls back to worktree when project-dir label absent", func(t *testing.T) {
		session, ok := sessionFromSummary(dockercmd.Summary{
			Names: []string{"/enclave-codex-abc123abc123"},
			Labels: map[string]string{
				model.LabelAgent:    "codex",
				model.LabelWorktree: "/legacy/project",
			},
		})
		if !ok {
			t.Fatal("expected managed session")
		}
		if session.ProjectDir != "/legacy/project" {
			t.Fatalf("expected ProjectDir fallback %q, got %q", "/legacy/project", session.ProjectDir)
		}
	})
}

func TestImageInboxLabelRoundTrip(t *testing.T) {
	for _, inbox := range []bool{true, false} {
		labels := labelsFromRequest(backend.Request{Session: backend.SessionMeta{Tool: "claude", ImageInbox: inbox}})
		session, ok := sessionFromSummary(dockercmd.Summary{Names: []string{"/enclave-claude-abc123abc123"}, Labels: labels})
		if !ok {
			t.Fatal("expected managed session")
		}
		if session.ImageInbox != inbox {
			t.Fatalf("ImageInbox = %v after round trip, want %v", session.ImageInbox, inbox)
		}
		if session.Provenance != nil {
			t.Fatalf("the inbox label must not depend on recorded options, got %v", session.Provenance)
		}
	}
}

func TestProvenanceLabelsRoundTrip(t *testing.T) {
	recorded := map[string]any{"pass_env": []string{"GITHUB_TOKEN"}, "yolo": true, "backend": "auto"}
	labelsFor := func(options map[string]any) map[string]string {
		return labelsFromRequest(backend.Request{Session: backend.SessionMeta{Tool: "claude", Provenance: options}})
	}
	unreadable := labelsFor(recorded)
	unreadable[model.LabelOptions] = `{"yolo":`
	cases := []struct {
		name   string
		labels map[string]string
		want   map[string]any
	}{
		{name: "recorded", labels: labelsFor(recorded), want: recorded},
		{name: "not recorded", labels: labelsFor(nil)},
		{name: "unreadable", labels: unreadable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session, ok := sessionFromSummary(dockercmd.Summary{Names: []string{"/enclave-claude-abc123abc123"}, Labels: tc.labels})
			if !ok {
				t.Fatal("expected managed session")
			}
			got, _ := json.Marshal(session.Provenance)
			want, _ := json.Marshal(tc.want)
			if string(got) != string(want) {
				t.Fatalf("options = %s, want %s", got, want)
			}
		})
	}
}

func TestPrepareRunAppliesRuntimeUIDRemapEnvAfterDevcontainerEnv(t *testing.T) {
	installFakeDocker(t)
	b := newDevcontainerBackend(t.TempDir(),
		"--env", model.EnvRuntimeUID+"=9999",
		"--env", model.EnvRuntimeGID+"=9999",
		"--env", "HOME=/home/devcontainer",
		"--env", "USER=devcontainer",
	)
	req := backend.Request{
		Session: backend.SessionMeta{
			Tool:        "codex",
			ProjectHash: "abc123abc123",
			Name:        "enclave-codex-abc123abc123",
		},
		Image: "enclave-test:latest",
		Env: []backend.EnvVar{
			{Name: model.EnvRuntimeUID, Value: "2000"},
			{Name: model.EnvRuntimeGID, Value: "3000"},
			{Name: "HOME", Value: model.ContainerHome},
			{Name: "USER", Value: model.ContainerUser},
		},
		Network:         backend.NetworkPolicy{Mode: backend.NetworkModeUnrestricted},
		RuntimeUIDRemap: true,
	}

	spec, err := b.prepareRun(context.Background(), req)
	if err != nil {
		t.Fatalf("prepareRun() error = %v", err)
	}
	if got, want := spec.hostConfig.NetworkMode, dockercmd.NetworkMode(sessionNetworkName(req.Session.Name)); got != want {
		t.Fatalf("NetworkMode = %q, want %q", got, want)
	}

	for key, want := range map[string]string{
		model.EnvRuntimeUID: "2000",
		model.EnvRuntimeGID: "3000",
		"HOME":              model.ContainerHome,
		"USER":              model.ContainerUser,
	} {
		if got := lastEnvValue(spec.config.Env, key); got != want {
			t.Fatalf("last %s env = %q, want %q; env=%v", key, got, want, spec.config.Env)
		}
	}
}

func TestPrepareRunSkipsDevcontainerRunArgsForDetachedRequests(t *testing.T) {
	installFakeDocker(t)
	b := newDevcontainerBackend(t.TempDir(), "--env", "DEVCONTAINER_ONLY=1", "--hostname", "devhost")
	req := backend.Request{
		Session: backend.SessionMeta{
			Tool:        "codex",
			ProjectHash: "abc123abc123",
			Name:        "enclave-codex-abc123abc123-bg",
			Background:  true,
		},
		Image:    "enclave-test:latest",
		Network:  backend.NetworkPolicy{Mode: backend.NetworkModeUnrestricted},
		Detached: true,
	}

	spec, err := b.prepareRun(context.Background(), req)
	if err != nil {
		t.Fatalf("prepareRun() error = %v", err)
	}

	if got := lastEnvValue(spec.config.Env, "DEVCONTAINER_ONLY"); got != "" {
		t.Fatalf("detached run should not apply devcontainer env, got %q in %v", got, spec.config.Env)
	}
	if got := spec.config.Hostname; got == "devhost" {
		t.Fatalf("detached run should not apply devcontainer hostname, got %q", got)
	}
}

func TestPrepareRunRefusesMountBeforeCreatingNetworkOrGateway(t *testing.T) {
	// A comma and a colon together are refused whether binds are rendered
	// as --mount or, with SELinux enforcing, as --volume.
	for name, mount := range map[string]backend.Mount{
		"bind":                 {Type: backend.MountTypeBind, Source: "/host/a,b:c", ContainerPath: "/workspace"},
		"source-creating bind": {Type: backend.MountTypeBind, Source: "/host/cache:dir", ContainerPath: "/cache", CreateSourceDir: true},
	} {
		t.Run(name, func(t *testing.T) {
			logPath := installFakeDocker(t)
			// Gateway state belongs under a temporary home, never in the
			// source tree, should the gateway ever be reached.
			home := t.TempDir()
			t.Setenv("XDG_STATE_HOME", home)
			req := backend.Request{
				Session: backend.SessionMeta{
					Tool:        "codex",
					ProjectHash: "abc123abc123",
					Name:        "enclave-codex-abc123abc123-main",
				},
				Image:   "enclave-test:latest",
				Network: backend.NetworkPolicy{Mode: backend.NetworkModeRestricted, Gateway: true},
				Mounts:  []backend.Mount{mount},
			}
			_, err := New(Options{Host: model.Host{Home: home}}).prepareRun(context.Background(), req)
			if err == nil || !strings.Contains(err.Error(), strconv.Quote(mount.Source)) {
				t.Fatalf("prepareRun() error = %v, want one naming %q", err, mount.Source)
			}
			args := readFakeDockerArgs(t, logPath)
			for _, verb := range []string{"create", "run"} {
				if containsArg(args, verb) {
					t.Fatalf("engine was asked to %s before the mount was refused: %v", verb, args)
				}
			}
		})
	}
}

func TestPrepareRunReadsDockerInfoOnce(t *testing.T) {
	logPath := installFakeDocker(t)
	req := backend.Request{
		Session: backend.SessionMeta{
			Tool:        "codex",
			ProjectHash: "abc123abc123",
			Name:        "enclave-codex-abc123abc123-main",
		},
		Image:   "enclave-test:latest",
		Network: backend.NetworkPolicy{Mode: backend.NetworkModeUnrestricted},
	}
	if _, err := New(Options{}).prepareRun(context.Background(), req); err != nil {
		t.Fatalf("prepareRun() error = %v", err)
	}
	infoCalls := 0
	for _, arg := range readFakeDockerArgs(t, logPath) {
		if arg == "info" {
			infoCalls++
		}
	}
	if infoCalls != 1 {
		t.Fatalf("docker info calls = %d, want 1", infoCalls)
	}
}

func TestPrepareRunReportsDockerInfoError(t *testing.T) {
	restoreNetworkGlobals(t)
	previous := dockercmd.Binary()
	dockercmd.SetBinary("podman")
	t.Cleanup(func() { dockercmd.SetBinary(previous) })
	dockerInfo = func(context.Context) (dockercmd.SystemInfo, error) {
		return dockercmd.SystemInfo{}, errors.New("decode podman info: unexpected shape")
	}

	_, err := New(Options{}).prepareRun(context.Background(), backend.Request{
		Session: backend.SessionMeta{Tool: "codex", ProjectHash: "abc123abc123", Name: "session"},
		Image:   "enclave-test:latest",
		Network: backend.NetworkPolicy{Mode: backend.NetworkModeUnrestricted},
	})
	if err == nil || !strings.Contains(err.Error(), "read podman info: decode podman info: unexpected shape") {
		t.Fatalf("prepareRun() error = %v, want podman info failure", err)
	}
}

func TestWarnInsecureDockerFirewall(t *testing.T) {
	t.Run("surfaces relevant daemon warning", func(t *testing.T) {
		out := captureStderr(t, func() {
			warnInsecureDockerFirewall(dockercmd.SystemInfo{Warnings: []string{"WARNING: bridge-nf-call-iptables is disabled"}})
		})
		if !strings.Contains(out, "Docker daemon networking warning") || !strings.Contains(out, "bridge-nf-call-iptables") {
			t.Fatalf("unexpected warning output: %q", out)
		}
	})

	t.Run("surfaces IPv4 forwarding warning", func(t *testing.T) {
		out := captureStderr(t, func() {
			warnInsecureDockerFirewall(dockercmd.SystemInfo{Warnings: []string{"WARNING: IPv4 forwarding is disabled. Networking will not work."}})
		})
		if !strings.Contains(out, "IPv4 forwarding is disabled") {
			t.Fatalf("unexpected warning output: %q", out)
		}
	})

	t.Run("warns when new Linux daemon omits firewall backend", func(t *testing.T) {
		out := captureStderr(t, func() {
			warnInsecureDockerFirewall(dockercmd.SystemInfo{OSType: "linux", ServerVersion: "29.0.0"})
		})
		if !strings.Contains(out, "did not report an active firewall backend") {
			t.Fatalf("unexpected warning output: %q", out)
		}
	})

	t.Run("accepts reported firewall backend", func(t *testing.T) {
		out := captureStderr(t, func() {
			warnInsecureDockerFirewall(dockercmd.SystemInfo{
				OSType:          "linux",
				ServerVersion:   "29.0.0",
				FirewallBackend: &dockercmd.FirewallInfo{},
			})
		})
		if out != "" {
			t.Fatalf("unexpected warning output: %q", out)
		}
	})
}

func TestStartRunsDetachedInteractiveContainer(t *testing.T) {
	logPath := installFakeDocker(t)
	ref, err := New(Options{}).Start(context.Background(), backend.Request{
		Session: backend.SessionMeta{
			Tool:        "codex",
			ProjectHash: "abc123abc123",
			Name:        "enclave-codex-abc123abc123-bg",
			Background:  true,
		},
		Image:    "enclave-test:latest",
		Network:  backend.NetworkPolicy{Mode: backend.NetworkModeUnrestricted},
		Detached: true,
	})
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if ref.ID != "fake-container-id" {
		t.Fatalf("ref.ID = %q, want fake-container-id", ref.ID)
	}

	args := readFakeDockerArgs(t, logPath)
	for _, want := range []string{"--detach", "--interactive", "--tty"} {
		if !containsArg(args, want) {
			t.Fatalf("docker run missing %s; args=%v", want, args)
		}
	}
}

func TestCheckPingsDockerDaemon(t *testing.T) {
	logPath := installFakeDocker(t)

	if err := New(Options{}).Check(context.Background()); err != nil {
		t.Fatalf("Check() error = %v", err)
	}

	args := readFakeDockerArgs(t, logPath)
	for _, want := range []string{"version", "--format", "{{.Server.Version}}"} {
		if !containsArg(args, want) {
			t.Fatalf("docker ping missing %q; args=%v", want, args)
		}
	}
}

func TestSessionListFilterPairsScopeUnfilteredListToManagedContainers(t *testing.T) {
	got := sessionListFilterPairs(backend.SessionFilter{RunningOnly: true})
	want := [][2]string{
		{"label", model.LabelAgent},
		{"status", "running"},
	}
	if !filterPairsEqual(got, want) {
		t.Fatalf("sessionListFilterPairs() = %v, want %v", got, want)
	}
}

func TestSessionListFilterPairsLeaveNamePrefixUnscopedForLegacyNames(t *testing.T) {
	got := sessionListFilterPairs(backend.SessionFilter{All: true, NamePrefix: "enclave-codex-abc123abc123-"})
	for _, pair := range got {
		if pair[0] == "label" && pair[1] == model.LabelAgent {
			t.Fatalf("name-prefix scan must not require labels; got %v", got)
		}
	}
}

func TestSessionFromSummaryKeepsUserSessionNamedGateway(t *testing.T) {
	session, ok := sessionFromSummary(dockercmd.Summary{
		Names:  []string{"/enclave-codex-abc123abc123-gateway"},
		Image:  "enclave-codex:latest",
		Labels: map[string]string{model.LabelAgent: "codex", model.LabelHash: "abc123abc123", model.LabelSession: "gateway"},
	})

	if !ok {
		t.Fatal("expected user session named gateway to remain visible")
	}
	if session.Name != "gateway" {
		t.Fatalf("session name = %q, want gateway", session.Name)
	}
}

func TestSessionFromSummaryDropsGatewaySidecarByLabel(t *testing.T) {
	_, ok := sessionFromSummary(dockercmd.Summary{
		Names:  []string{"/enclave-codex-abc123abc123-gateway"},
		Image:  model.GatewayImagePrefix + "codex:latest",
		Labels: map[string]string{model.LabelAgent: "codex", model.GatewayLabelManaged: "true"},
	})
	if ok {
		t.Fatal("expected gateway sidecar to be hidden")
	}
}

func TestSessionPortMappingsSortsAndDropsUnbound(t *testing.T) {
	mappings := sessionPortMappings(dockercmd.PortMap{
		"8080/tcp": {{HostIP: "127.0.0.1", HostPort: "8080"}},
		"3000/tcp": {{HostIP: "127.0.0.1", HostPort: "3000"}},
		"9229/tcp": nil, // exposed but unpublished
	})

	if len(mappings) != 2 {
		t.Fatalf("expected 2 mappings, got %d: %v", len(mappings), mappings)
	}
	if mappings[0].ContainerPort != "3000" || mappings[1].ContainerPort != "8080" {
		t.Fatalf("expected mappings sorted by container port, got %v", mappings)
	}
	if mappings[0].HostIP != "127.0.0.1" || mappings[0].HostPort != "3000" || mappings[0].Protocol != "tcp" {
		t.Fatalf("unexpected first mapping %+v", mappings[0])
	}
}

// A host port of "0" is Docker's request for an OS-assigned port and must be
// preserved as a binding (so `--publish` lets the daemon pick a free port),
// while a genuinely empty host port stays dropped.
func TestPortMapKeepsAutoAssignedHostPort(t *testing.T) {
	bindings := portMap([]backend.PortMapping{
		{HostIP: "127.0.0.1", HostPort: "0", ContainerPort: "5391", Protocol: "tcp"},
		{HostIP: "127.0.0.1", HostPort: "", ContainerPort: "9229", Protocol: "tcp"},
	})

	auto := bindings["5391/tcp"]
	if len(auto) != 1 || auto[0].HostIP != "127.0.0.1" || auto[0].HostPort != "0" {
		t.Fatalf("auto-assigned binding = %+v, want one 127.0.0.1:0 binding", auto)
	}
	if _, ok := bindings["9229/tcp"]; ok {
		t.Fatalf("empty host port should be dropped, got %+v", bindings["9229/tcp"])
	}
}

func TestFillGatewayPortsReadsBindingFromGatewayContainer(t *testing.T) {
	var inspected []string
	containerInspectMany = func(_ context.Context, ids []string) ([]dockercmd.InspectResponse, error) {
		inspected = ids
		return []dockercmd.InspectResponse{{
			Name: "/enclave-codex-abc123abc123-main" + model.GatewayContainerSuffix,
			NetworkSettings: &dockercmd.NetworkSettings{
				Ports: dockercmd.PortMap{"3000/tcp": {{HostIP: "127.0.0.1", HostPort: "3000"}}},
			},
		}}, nil
	}
	t.Cleanup(func() { containerInspectMany = dockercmd.ContainerInspectMany })

	sessions := []backend.Session{
		{
			Ref:    backend.SessionRef{Name: "enclave-codex-abc123abc123-main"},
			Status: "running",
		},
		{
			Ref:    backend.SessionRef{Name: "enclave-claude-def456def456-main"},
			Status: "running",
			Ports:  []backend.PortMapping{{HostIP: "127.0.0.1", HostPort: "8080", ContainerPort: "8080", Protocol: "tcp"}},
		},
		{
			Ref:    backend.SessionRef{Name: "enclave-pi-def456def456-old"},
			Status: "exited",
		},
	}
	fillGatewayPorts(context.Background(), sessions)

	wantGateway := "enclave-codex-abc123abc123-main" + model.GatewayContainerSuffix
	if len(inspected) != 1 || inspected[0] != wantGateway {
		t.Fatalf("expected single gateway inspect for %q, got %v", wantGateway, inspected)
	}
	if len(sessions[0].Ports) != 1 || sessions[0].Ports[0].HostPort != "3000" {
		t.Fatalf("expected gateway binding on first session, got %v", sessions[0].Ports)
	}
	if sessions[1].Ports[0].HostPort != "8080" {
		t.Fatalf("expected tool-container binding to be kept, got %v", sessions[1].Ports)
	}
	if len(sessions[2].Ports) != 0 {
		t.Fatalf("expected no ports for exited session, got %v", sessions[2].Ports)
	}
}

func TestFillGatewayPortsToleratesInspectFailure(t *testing.T) {
	containerInspectMany = func(context.Context, []string) ([]dockercmd.InspectResponse, error) {
		return nil, errors.New("daemon unavailable")
	}
	t.Cleanup(func() { containerInspectMany = dockercmd.ContainerInspectMany })

	sessions := []backend.Session{{
		Ref:    backend.SessionRef{Name: "enclave-codex-abc123abc123-main"},
		Status: "running",
	}}
	fillGatewayPorts(context.Background(), sessions)

	if len(sessions[0].Ports) != 0 {
		t.Fatalf("expected no ports after inspect failure, got %v", sessions[0].Ports)
	}
}

func TestRemoveReturnsFinalizeErrorBeforeRemovingContainer(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "docker.log")
	fakeDocker := filepath.Join(dir, "docker")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> " + util.ShellQuote(logPath) + "\n" +
		"if [ \"$1\" = \"container\" ] && [ \"$2\" = \"inspect\" ]; then\n" +
		"  echo 'daemon unavailable' >&2\n" +
		"  exit 1\n" +
		"fi\n" +
		"exit 0\n"
	if err := os.WriteFile(fakeDocker, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	err := New(Options{}).Remove(context.Background(), backend.SessionRef{Name: "managed"})
	if err == nil {
		t.Fatal("expected finalize error, got nil")
	}
	if !strings.Contains(err.Error(), "finalize auth before removing container managed") {
		t.Fatalf("unexpected error: %v", err)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read docker log: %v", err)
	}
	if strings.Contains(string(raw), "\nrm ") || strings.HasPrefix(string(raw), "rm ") {
		t.Fatalf("docker rm should not run after finalize failure; log:\n%s", raw)
	}
}

func TestRemoveTreatsMissingContainerAsIdempotentAndReapsNetwork(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove func(*Backend, context.Context, backend.SessionRef) error
	}{
		{name: "with finalize", remove: func(b *Backend, ctx context.Context, ref backend.SessionRef) error { return b.Remove(ctx, ref) }},
		{name: "without finalize", remove: func(b *Backend, ctx context.Context, ref backend.SessionRef) error {
			return b.RemoveWithoutFinalize(ctx, ref)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restoreNetworkGlobals(t)
			dir := t.TempDir()
			stub := filepath.Join(dir, "docker")
			script := `#!/bin/sh
printf '%s\n' 'Error response from daemon: No such container: session' >&2
exit 1
`
			if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
				t.Fatalf("write Docker stub: %v", err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

			info := dockercmd.NetworkInspectResponse{
				ID:   "network-id",
				Name: sessionNetworkName("enclave-codex-abc123abc123-main"),
				Labels: map[string]string{
					model.NetworkLabelManaged:     "true",
					model.NetworkLabelContainer:   "enclave-codex-abc123abc123-main",
					model.NetworkLabelProjectHash: "abc123abc123",
				},
			}
			networkInspect = func(context.Context, string) (dockercmd.NetworkInspectResponse, error) { return info, nil }
			sessionRuntimeExists = func(context.Context, string) (bool, error) { return false, nil }
			removedNetwork := ""
			networkRemove = func(_ context.Context, ref string) error { removedNetwork = ref; return nil }

			if err := tc.remove(New(Options{}), context.Background(), backend.SessionRef{Name: "enclave-codex-abc123abc123-main"}); err != nil {
				t.Fatalf("remove missing session error = %v", err)
			}
			if removedNetwork != "network-id" {
				t.Fatalf("removed network = %q, want network-id", removedNetwork)
			}
		})
	}
}

func TestRemoveStopsGatewayByCapturedID(t *testing.T) {
	restoreNetworkGlobals(t)
	logPath := stubCLI(t, "docker", `case "$1" in
container)
	case "$5" in
	enclave-codex-abc123abc123-main-gateway)
		printf '%s\n' '{"Id":"gateway-id","Config":{"Labels":{"enclave.gateway":"true","enclave.gateway.container":"enclave-codex-abc123abc123-main","enclave.gateway.project_hash":"abc123abc123"}},"State":{"Status":"running","Running":true}}'
		;;
	*)
		printf '%s\n' 'Error response from daemon: No such container: session' >&2
		exit 1
		;;
	esac
	;;
esac
exit 0
`)
	networkInspect = func(context.Context, string) (dockercmd.NetworkInspectResponse, error) {
		return dockercmd.NetworkInspectResponse{}, errors.New("Error response from daemon: network enclave-codex-abc123abc123-main-net not found")
	}

	if err := New(Options{}).RemoveWithoutFinalize(context.Background(), backend.SessionRef{Name: "enclave-codex-abc123abc123-main"}); err != nil {
		t.Fatalf("RemoveWithoutFinalize() error = %v", err)
	}
	calls := stubCalls(t, logPath)
	if !hasCallWithPrefix(calls, "stop --time 3 gateway-id") {
		t.Fatalf("gateway must be stopped by its captured ID, got %v", calls)
	}
	for _, call := range calls {
		if strings.HasPrefix(call, "stop ") && strings.HasSuffix(call, "enclave-codex-abc123abc123-main-gateway") {
			t.Fatalf("gateway stopped by mutable name: %s", call)
		}
	}
}

func TestRemoveRemovesStoppedGatewayByCapturedID(t *testing.T) {
	restoreNetworkGlobals(t)
	logPath := stubCLI(t, "docker", `case "$1" in
container)
	case "$5" in
	enclave-codex-abc123abc123-main-gateway)
		printf '%s\n' '{"Id":"gateway-id","Config":{"Labels":{"enclave.gateway":"true","enclave.gateway.container":"enclave-codex-abc123abc123-main","enclave.gateway.project_hash":"abc123abc123"}},"State":{"Status":"exited","Running":false}}'
		;;
	*)
		printf '%s\n' 'Error response from daemon: No such container: session' >&2
		exit 1
		;;
	esac
	;;
esac
exit 0
`)
	networkInspect = func(context.Context, string) (dockercmd.NetworkInspectResponse, error) {
		return dockercmd.NetworkInspectResponse{}, errors.New("Error response from daemon: network enclave-codex-abc123abc123-main-net not found")
	}

	if err := New(Options{}).RemoveWithoutFinalize(context.Background(), backend.SessionRef{Name: "enclave-codex-abc123abc123-main"}); err != nil {
		t.Fatalf("RemoveWithoutFinalize() error = %v", err)
	}
	if calls := stubCalls(t, logPath); !hasCallWithPrefix(calls, "rm gateway-id") {
		t.Fatalf("stopped gateway must be removed by its captured ID, got %v", calls)
	}
}

func TestRemoveSessionContainerControlsAnonymousVolumeRemoval(t *testing.T) {
	for _, tc := range []struct {
		name          string
		removeVolumes bool
		wantCall      string
	}{
		{name: "keep volumes", wantCall: "rm --force session"},
		{name: "remove volumes", removeVolumes: true, wantCall: "rm --force --volumes session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restoreNetworkGlobals(t)
			logPath := stubCLI(t, "docker", `case "$1" in
container)
		printf '%s\n' 'Error response from daemon: No such container: session-gateway' >&2
		exit 1
		;;
esac
exit 0
`)
			networkInspect = func(context.Context, string) (dockercmd.NetworkInspectResponse, error) {
				return dockercmd.NetworkInspectResponse{}, errors.New("Error response from daemon: network session-net not found")
			}

			if err := RemoveSessionContainer(context.Background(), "session", tc.removeVolumes); err != nil {
				t.Fatalf("RemoveSessionContainer() error = %v", err)
			}
			if calls := stubCalls(t, logPath); !hasCallWithPrefix(calls, tc.wantCall) {
				t.Fatalf("calls = %v, want %q", calls, tc.wantCall)
			}
		})
	}
}

func TestRemoveFailureKeepsGatewayAndNetwork(t *testing.T) {
	restoreNetworkGlobals(t)
	logPath := stubCLI(t, "docker", `case "$1" in
container)
	case "$5" in
	session) printf '%s\n' '{"Id":"session-id","Config":{"Labels":{"enclave.hash":"project"}}}' ;;
	session-gateway) printf '%s\n' '{"Id":"gateway-id","Config":{"Labels":{"enclave.gateway":"true","enclave.gateway.container":"session","enclave.gateway.project_hash":"project"}}}' ;;
	esac
	;;
rm)
	printf '%s\n' 'Error response from daemon: cannot remove container session: permission denied' >&2
	exit 1
	;;
esac
exit 0
`)
	networkInspect = func(context.Context, string) (dockercmd.NetworkInspectResponse, error) {
		return dockercmd.NetworkInspectResponse{
			ID:   "network-id",
			Name: sessionNetworkName("session"),
			Labels: map[string]string{
				model.NetworkLabelManaged:     "true",
				model.NetworkLabelContainer:   "session",
				model.NetworkLabelProjectHash: "project",
			},
		}, nil
	}
	sessionRuntimeExists = func(context.Context, string) (bool, error) { return false, nil }
	networkRemove = func(context.Context, string) error {
		t.Fatal("network removed although the session container removal failed")
		return nil
	}

	err := New(Options{}).RemoveWithoutFinalize(context.Background(), backend.SessionRef{Name: "session"})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("expected the removal error to surface, got %v", err)
	}
	for _, call := range stubCalls(t, logPath) {
		if strings.HasPrefix(call, "stop ") || (strings.HasPrefix(call, "rm ") && strings.Contains(call, "session-gateway")) {
			t.Fatalf("gateway touched after a failed container removal: %s", call)
		}
	}
}

func filterPairsEqual(a [][2]string, b [][2]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func lastEnvValue(env []string, key string) string {
	prefix := key + "="
	value := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			value = entry[len(prefix):]
		}
	}
	return value
}

func TestNeutralizeExitError(t *testing.T) {
	t.Parallel()

	if err := neutralizeExitError(nil); err != nil {
		t.Fatalf("neutralizeExitError(nil) = %v, want nil", err)
	}

	var exitErr *backend.ExitError
	err := neutralizeExitError(&dockercmd.ExitError{Code: 7})
	if !errors.As(err, &exitErr) {
		t.Fatalf("neutralizeExitError(docker exit error) = %T, want *backend.ExitError", err)
	}
	if exitErr.Code != 7 {
		t.Fatalf("neutralized exit code = %d, want 7", exitErr.Code)
	}

	plain := errors.New("boom")
	if err := neutralizeExitError(plain); err != plain {
		t.Fatalf("neutralizeExitError(plain) = %v, want the original error", err)
	}
}

// TestExecPreservesExitStatus guards the exec exit-code contract across the
// seam: the command's non-zero status must surface as *backend.ExitError so
// the CLI can exit with the same code.
func TestExecPreservesExitStatus(t *testing.T) {
	orig := execInteractive
	execInteractive = func(context.Context, string, []string, string, bool) error {
		return &dockercmd.ExitError{Code: 7}
	}
	t.Cleanup(func() { execInteractive = orig })

	b := New(Options{})
	err := b.Exec(context.Background(), backend.SessionRef{Name: "missing-session"}, backend.ExecRequest{Argv: []string{"true"}}, backend.AttachIO{})
	var exitErr *backend.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("Exec error = %T (%v), want *backend.ExitError", err, err)
	}
	if exitErr.Code != 7 {
		t.Fatalf("Exec exit code = %d, want 7", exitErr.Code)
	}
}

func TestRemoveSessionContainerChecksResourceProjectAndOwner(t *testing.T) {
	for _, tc := range []struct {
		name, owner, hash string
		wantCleanup       bool
	}{
		{name: "owned", owner: "session", hash: "project", wantCleanup: true},
		{name: "foreign project", owner: "session", hash: "other"},
		{name: "missing project", owner: "session"},
		{name: "missing owner", hash: "project"},
		{name: "foreign owner", owner: "other", hash: "project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restoreNetworkGlobals(t)
			gatewayInfo := dockercmd.InspectResponse{
				ID: "gateway-id",
				Config: &dockercmd.ContainerConfig{Labels: map[string]string{
					model.GatewayLabelManaged:     "true",
					model.GatewayLabelContainer:   tc.owner,
					model.GatewayLabelProjectHash: tc.hash,
				}},
			}
			data, err := json.Marshal(gatewayInfo)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("STUB_GATEWAY_INSPECT", string(data))
			logPath := stubCLI(t, "docker", `case "$1" in
container)
	case "$5" in
	session-gateway) printf '%s\n' "$STUB_GATEWAY_INSPECT" ;;
	session) printf '%s\n' '{"Id":"session-id","Config":{"Labels":{"enclave.hash":"project"}}}' ;;
	esac
	;;
esac
exit 0
`)
			info := dockercmd.NetworkInspectResponse{
				ID: "network-id", Name: "session-net",
				Labels: map[string]string{
					model.NetworkLabelManaged:     "true",
					model.NetworkLabelContainer:   tc.owner,
					model.NetworkLabelProjectHash: tc.hash,
				},
			}
			networkInspect = func(context.Context, string) (dockercmd.NetworkInspectResponse, error) { return info, nil }
			sessionRuntimeExists = func(context.Context, string) (bool, error) { return false, nil }
			removed := false
			networkRemove = func(context.Context, string) error { removed = true; return nil }
			if err := RemoveSessionContainer(context.Background(), "session", false); err != nil {
				t.Fatal(err)
			}
			stopped := hasCallWithPrefix(stubCalls(t, logPath), "stop --time 3 gateway-id")
			if removed != tc.wantCleanup || stopped != tc.wantCleanup {
				t.Fatalf("network removed=%v, gateway stopped=%v; want %v", removed, stopped, tc.wantCleanup)
			}
		})
	}
}
