// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"enclave/internal/config"
	"enclave/internal/docker"
	"enclave/internal/model"
)

// requiredFeaturePaths returns features in which priority alone would install
// base after wrapper, which requires it, and a tool that requires wrapper.
func requiredFeaturePaths(t *testing.T) (model.Paths, model.Profile) {
	t.Helper()
	paths := writeTestBuildPaths(t)
	paths.FeaturesDir = filepath.Join(paths.ExtensionsDir, "features")
	paths.Entrypoint = filepath.Join(paths.AppRoot, "entrypoint.sh")
	writeAppFile(t, paths.Entrypoint, "", 0o644)
	writeRequiresSpec(t, paths.FeaturesDir, "base", requiresFeatureSpec("base", "      defaultEnabled: false\n      priority: 90\n"))
	writeAppFile(t, filepath.Join(paths.FeaturesDir, "base", "files", "home", ".base"), "v1\n", 0o644)
	writeRequiresSpec(t, paths.FeaturesDir, "wrapper", "requires: [base-api]\n"+requiresFeatureSpec("wrapper", "      defaultEnabled: false\n      priority: 10\n      aptPackages: [jq]\n"))
	writeRequiresSpec(t, paths.FeaturesDir, "extra", requiresFeatureSpec("extra", "      priority: 50\n"))
	return paths, model.Profile{Name: "codex", Requires: []string{"wrapper-api"}}
}

func TestImageContainsRequiredFeatures(t *testing.T) {
	var built docker.BuildRequest
	var staged []string
	paths, profile := requiredFeaturePaths(t)
	stubBuildTestHooks(t,
		func(_ context.Context, req docker.BuildRequest, _ io.Writer) error {
			built = req
			dirs, err := filepath.Glob(filepath.Join(req.ContextDir, "extensions", "features", "*"))
			for i, dir := range dirs {
				dirs[i] = filepath.Base(dir)
			}
			staged = dirs
			return err
		},
		func(context.Context, string) (bool, error) { return false, nil },
		func(context.Context, string) (docker.PruneReport, error) { return docker.PruneReport{}, nil },
	)

	for name, tc := range map[string]struct {
		opts  model.BuildOptions
		image string
		order []string
	}{
		"default":           {model.BuildOptions{}, "enclave-codex:latest", []string{"extra", "base", "wrapper"}},
		"slim":              {model.BuildOptions{Slim: true}, "enclave-codex:slim", []string{"base", "wrapper"}},
		"removed":           {model.BuildOptions{Features: []string{"-base", "-extra"}}, "enclave-codex:custom-", []string{"base", "wrapper"}},
		"none":              {model.BuildOptions{Features: []string{}}, "enclave-codex:custom-", []string{"base", "wrapper"}},
		"devcontainer":      {model.BuildOptions{Devcontainer: true, ForceBaseImage: true}, "enclave-codex:devcontainer-", []string{"base", "wrapper"}},
		"devcontainer, set": {model.BuildOptions{Devcontainer: true, ForceBaseImage: true, Features: []string{"extra"}}, "enclave-codex:devcontainer-", []string{"extra", "base", "wrapper"}},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			writeDevcontainerImageConfig(t, project, "debian:trixie")
			tc.opts.ImageName = model.ImageName
			cfg, err := resolveBuildConfig(tc.opts, profile.Name, model.Project{RealDir: project, Dir: project}, "")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(cfg.ImageName, tc.image) {
				t.Errorf("image name = %q, want %q", cfg.ImageName, tc.image)
			}
			session := resolveTestSession(t, paths, tc.opts, profile)
			host := model.Host{Home: t.TempDir(), UID: "1000", GID: "1000"}
			if err := buildImage(context.Background(), paths, host, "hash", cfg, tc.opts, session, agentUpdatePlan{}); err != nil {
				t.Fatal(err)
			}

			if got := strings.Fields(built.BuildArgs["FEATURES"]); !reflect.DeepEqual(got, tc.order) {
				t.Errorf("FEATURES = %v, want %v", got, tc.order)
			}
			if len(staged) != len(tc.order) {
				t.Errorf("staged features = %v, want %v", staged, tc.order)
			}
			var blocks []string
			for _, line := range strings.Split(string(built.DockerfileContent), "\n") {
				if feature, ok := strings.CutPrefix(line, "# feature: "); ok {
					blocks = append(blocks, strings.Fields(feature)[0])
				}
			}
			if !reflect.DeepEqual(blocks, tc.order) {
				t.Errorf("install blocks = %v, want %v", blocks, tc.order)
			}
		})
	}
}

func TestRequiredFeatureFilesDecideTheRebuild(t *testing.T) {
	paths, profile := requiredFeaturePaths(t)
	stored := ""
	stubDockerImageInspect(t, func(context.Context, string) (docker.ImageInspectResponse, error) {
		if stored == "" {
			return docker.ImageInspectResponse{}, errors.New("no such image")
		}
		return docker.ImageInspectResponse{Config: &docker.ImageConfig{Labels: map[string]string{model.LabelHash: stored}}}, nil
	})
	project := t.TempDir()
	writeDevcontainerImageConfig(t, project, "debian:trixie")
	for name, opts := range map[string]model.BuildOptions{
		"slim":         {ImageName: model.ImageName, Slim: true},
		"devcontainer": {ImageName: model.ImageName, Devcontainer: true, ForceBaseImage: true},
	} {
		t.Run(name, func(t *testing.T) {
			stored = ""
			cfg, err := resolveBuildConfig(opts, profile.Name, model.Project{RealDir: project, Dir: project}, "")
			if err != nil {
				t.Fatal(err)
			}
			check := func(want bool) {
				t.Helper()
				session := resolveTestSession(t, paths, opts, profile)
				rebuild, hash, err := needsRebuildForSelection(paths, cfg, sessionImageSelection(session))
				if err != nil {
					t.Fatal(err)
				}
				if rebuild != want {
					t.Fatalf("rebuild = %t, want %t", rebuild, want)
				}
				stored = hash
			}
			check(true)
			check(false)
			writeAppFile(t, filepath.Join(paths.FeaturesDir, "base", "files", "home", ".base"), name+"\n", 0o644)
			check(true)
			check(false)
			writeAppFile(t, filepath.Join(paths.FeaturesDir, "extra", "files", "home", ".extra"), name+"\n", 0o644)
			check(false)
		})
	}
}

func TestQEMURefusesFeaturesThatNeedTheImage(t *testing.T) {
	const runtimeOnly = "      environment: { variables: { A: b } }\n" +
		"  - type: com.docker.sandbox/network-policy@1\n    config: { runtime: { allow: [example.com] } }\n"
	for name, tc := range map[string]struct {
		spec   string
		file   string
		refuse bool
	}{
		"network and environment": {spec: runtimeOnly},
		"skill":                   {file: "skills/a/SKILL.md"},
		"apt packages":            {spec: "      aptPackages: [jq]\n", refuse: true},
		"install commands":        {spec: "      commands: { install: [{ command: \"true\" }] }\n", refuse: true},
		"init files":              {spec: "      commands: { initFiles: [{ path: /tmp/a, content: a }] }\n", refuse: true},
		"startup command":         {spec: "      commands: { startup: [{ command: [\"true\"] }] }\n", refuse: true},
		"install script":          {file: model.InstallScriptFilename, refuse: true},
		"home file":               {file: "files/home/.a", refuse: true},
		"workspace file":          {file: "files/workspace/a", refuse: true},
		"entrypoint script":       {file: "feature-entrypoint.d/a.sh", refuse: true},
	} {
		t.Run(name, func(t *testing.T) {
			paths := model.Paths{FeaturesDir: t.TempDir()}
			writeRequiresSpec(t, paths.FeaturesDir, "dep", requiresFeatureSpec("dep", tc.spec))
			if tc.file != "" {
				writeAppFile(t, filepath.Join(paths.FeaturesDir, "dep", filepath.FromSlash(tc.file)), "", 0o755)
			}
			session, err := config.ResolveSession(paths, model.Profile{Name: "demo", Requires: []string{"dep-api"}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = checkQEMUFeatures(paths, session)
			if !tc.refuse {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), `tool "demo" requires feature "dep"`) {
				t.Fatalf("error = %v, want a refusal that names both sides", err)
			}
		})
	}
}
