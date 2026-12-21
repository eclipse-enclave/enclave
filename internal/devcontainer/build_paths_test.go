// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package devcontainer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"enclave/internal/docker"
	"enclave/internal/model"
)

// buildPathsFixture lays out <root>/project with a .devcontainer directory and
// <root>/outside with a Dockerfile and a file next to the project.
type buildPathsFixture struct {
	root      string
	project   string
	configDir string
	outside   string
}

func newBuildPathsFixture(t *testing.T) buildPathsFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := buildPathsFixture{
		root:      root,
		project:   filepath.Join(root, "project"),
		configDir: filepath.Join(root, "project", model.DevcontainerDir),
		outside:   filepath.Join(root, "outside"),
	}
	mustWriteFile(t, filepath.Join(f.configDir, "Dockerfile"), "FROM debian:trixie-slim\n")
	mustWriteFile(t, filepath.Join(f.outside, "Dockerfile"), "FROM debian:trixie-slim\n")
	mustWriteFile(t, filepath.Join(f.outside, "notes.txt"), "outside\n")
	return f
}

func (f buildPathsFixture) writeConfig(t *testing.T, content string) {
	t.Helper()
	mustWriteFile(t, filepath.Join(f.configDir, model.DevcontainerFilename), content)
}

func (f buildPathsFixture) resolve() (Spec, error) {
	spec, _, err := ResolveSpec(model.Project{Dir: f.project, RealDir: f.project}, ResolveOptions{})
	return spec, err
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// jsonString returns value as a JSON string literal, so Windows paths keep
// their backslashes.
func jsonString(t *testing.T, value string) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func skipWithoutSymlinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
}

func TestResolveSpecRejectsBuildPathsOutsideProject(t *testing.T) {
	tests := []struct {
		name    string
		config  func(t *testing.T, f buildPathsFixture) string
		setup   func(t *testing.T, f buildPathsFixture)
		setting string
	}{
		{
			name: "context parent of project",
			config: func(*testing.T, buildPathsFixture) string {
				return `{"build":{"dockerfile":"Dockerfile","context":"../.."}}`
			},
			setting: "build.context",
		},
		{
			name: "context absolute path",
			config: func(t *testing.T, f buildPathsFixture) string {
				return `{"build":{"dockerfile":"Dockerfile","context":` + jsonString(t, f.outside) + `}}`
			},
			setting: "build.context",
		},
		{
			name: "context filesystem root",
			config: func(*testing.T, buildPathsFixture) string {
				return `{"build":{"dockerfile":"Dockerfile","context":"/"}}`
			},
			setting: "build.context",
		},
		{
			name: "top-level context",
			config: func(*testing.T, buildPathsFixture) string {
				return `{"dockerFile":"Dockerfile","context":"../../outside"}`
			},
			setting: `context "../../outside"`,
		},
		{
			name: "context symlink",
			config: func(*testing.T, buildPathsFixture) string {
				return `{"build":{"dockerfile":"Dockerfile","context":"ctx"}}`
			},
			setup: func(t *testing.T, f buildPathsFixture) {
				skipWithoutSymlinks(t)
				mustSymlink(t, f.outside, filepath.Join(f.configDir, "ctx"))
			},
			setting: "build.context",
		},
		{
			name: "context below a symlinked directory",
			config: func(*testing.T, buildPathsFixture) string {
				return `{"build":{"dockerfile":"Dockerfile","context":"../link/sub"}}`
			},
			setup: func(t *testing.T, f buildPathsFixture) {
				skipWithoutSymlinks(t)
				mustWriteFile(t, filepath.Join(f.root, "sibling", "sub", "file"), "x\n")
				mustSymlink(t, filepath.Join(f.root, "sibling"), filepath.Join(f.project, "link"))
			},
			setting: "build.context",
		},
		{
			name: "missing context outside project",
			config: func(*testing.T, buildPathsFixture) string {
				return `{"build":{"dockerfile":"Dockerfile","context":"../../missing"}}`
			},
			setting: "build.context",
		},
		{
			name: "dockerfile relative path",
			config: func(*testing.T, buildPathsFixture) string {
				return `{"build":{"dockerfile":"../../outside/Dockerfile"}}`
			},
			setting: "build.dockerfile",
		},
		{
			name: "dockerfile absolute path",
			config: func(t *testing.T, f buildPathsFixture) string {
				return `{"build":{"dockerFile":` + jsonString(t, filepath.Join(f.outside, "Dockerfile")) + `}}`
			},
			setting: "build.dockerFile",
		},
		{
			name:    "top-level dockerFile",
			config:  func(*testing.T, buildPathsFixture) string { return `{"dockerFile":"../../outside/Dockerfile"}` },
			setting: `dockerFile "../../outside/Dockerfile"`,
		},
		{
			name:   "dockerfile symlink",
			config: func(*testing.T, buildPathsFixture) string { return `{"build":{"dockerfile":"Linked.Dockerfile"}}` },
			setup: func(t *testing.T, f buildPathsFixture) {
				skipWithoutSymlinks(t)
				mustSymlink(t, filepath.Join(f.outside, "Dockerfile"), filepath.Join(f.configDir, "Linked.Dockerfile"))
			},
			setting: "build.dockerfile",
		},
		{
			name: "dockerfile in a directory outside the project linked into it",
			config: func(t *testing.T, f buildPathsFixture) string {
				return `{"build":{"dockerfile":` + jsonString(t, filepath.Join(f.outside, "Linked.Dockerfile")) + `}}`
			},
			setup: func(t *testing.T, f buildPathsFixture) {
				skipWithoutSymlinks(t)
				mustSymlink(t, filepath.Join(f.configDir, "Dockerfile"), filepath.Join(f.outside, "Linked.Dockerfile"))
			},
			setting: "build.dockerfile",
		},
		{
			name: "devcontainer directory symlink",
			config: func(*testing.T, buildPathsFixture) string {
				return `{"build":{"dockerfile":"Dockerfile","context":"."}}`
			},
			setup: func(t *testing.T, f buildPathsFixture) {
				skipWithoutSymlinks(t)
				// Replace .devcontainer with a link to a directory outside the
				// project that carries its own config and Dockerfile.
				external := filepath.Join(f.root, "external-devcontainer")
				mustWriteFile(t, filepath.Join(external, "Dockerfile"), "FROM debian:trixie-slim\n")
				mustWriteFile(t, filepath.Join(external, model.DevcontainerFilename), `{"build":{"dockerfile":"Dockerfile","context":"."}}`)
				if err := os.RemoveAll(f.configDir); err != nil {
					t.Fatal(err)
				}
				mustSymlink(t, external, f.configDir)
			},
			setting: "build.dockerfile",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBuildPathsFixture(t)
			f.writeConfig(t, tt.config(t, f))
			if tt.setup != nil {
				tt.setup(t, f)
			}
			spec, err := f.resolve()
			if err == nil {
				t.Fatalf("ResolveSpec accepted a build path outside the project: dockerfile=%q context=%q", spec.DockerfilePath, spec.ContextDir)
			}
			msg := err.Error()
			if !strings.Contains(msg, tt.setting) {
				t.Fatalf("error does not name %s: %v", tt.setting, err)
			}
			if !strings.Contains(msg, "outside the project") {
				t.Fatalf("error does not say the path is outside the project: %v", err)
			}
		})
	}
}

func TestResolveSpecAcceptsBuildPathsInsideProject(t *testing.T) {
	tests := []struct {
		name           string
		config         string
		setup          func(t *testing.T, f buildPathsFixture)
		wantContext    func(f buildPathsFixture) string
		wantDockerfile func(f buildPathsFixture) string
		// wantName is the Dockerfile name the engine gets; it defaults to
		// wantDockerfile.
		wantName func(f buildPathsFixture) string
	}{
		{
			name:           "default context",
			config:         `{"build":{"dockerfile":"Dockerfile"}}`,
			wantContext:    func(f buildPathsFixture) string { return f.configDir },
			wantDockerfile: func(f buildPathsFixture) string { return filepath.Join(f.configDir, "Dockerfile") },
		},
		{
			name:           "context is the project root",
			config:         `{"build":{"dockerfile":"Dockerfile","context":".."}}`,
			wantContext:    func(f buildPathsFixture) string { return f.project },
			wantDockerfile: func(f buildPathsFixture) string { return filepath.Join(f.configDir, "Dockerfile") },
		},
		{
			name:           "dockerfile spelled with a dot segment and a trailing separator",
			config:         `{"build":{"dockerfile":"./Dockerfile/"}}`,
			wantContext:    func(f buildPathsFixture) string { return f.configDir },
			wantDockerfile: func(f buildPathsFixture) string { return filepath.Join(f.configDir, "Dockerfile") },
		},
		{
			name:   "dockerfile at the project root",
			config: `{"dockerFile":"../Dockerfile","context":".."}`,
			setup: func(t *testing.T, f buildPathsFixture) {
				mustWriteFile(t, filepath.Join(f.project, "Dockerfile"), "FROM debian:trixie-slim\n")
			},
			wantContext:    func(f buildPathsFixture) string { return f.project },
			wantDockerfile: func(f buildPathsFixture) string { return filepath.Join(f.project, "Dockerfile") },
		},
		{
			name:   "symlinks inside the project resolve to their targets",
			config: `{"build":{"dockerfile":"Linked.Dockerfile","context":"ctx"}}`,
			setup: func(t *testing.T, f buildPathsFixture) {
				skipWithoutSymlinks(t)
				mustWriteFile(t, filepath.Join(f.project, "build", "Dockerfile"), "FROM debian:trixie-slim\n")
				mustSymlink(t, filepath.Join("..", "build", "Dockerfile"), filepath.Join(f.configDir, "Linked.Dockerfile"))
				mustSymlink(t, filepath.Join("..", "build"), filepath.Join(f.configDir, "ctx"))
			},
			wantContext:    func(f buildPathsFixture) string { return filepath.Join(f.project, "build") },
			wantDockerfile: func(f buildPathsFixture) string { return filepath.Join(f.project, "build", "Dockerfile") },
			wantName:       func(f buildPathsFixture) string { return filepath.Join(f.configDir, "Linked.Dockerfile") },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBuildPathsFixture(t)
			f.writeConfig(t, tt.config)
			if tt.setup != nil {
				tt.setup(t, f)
			}
			spec, err := f.resolve()
			if err != nil {
				t.Fatalf("ResolveSpec: %v", err)
			}
			if want := tt.wantContext(f); spec.ContextDir != want {
				t.Fatalf("ContextDir = %q, want %q", spec.ContextDir, want)
			}
			if want := tt.wantDockerfile(f); spec.DockerfilePath != want {
				t.Fatalf("DockerfilePath = %q, want %q", spec.DockerfilePath, want)
			}
			wantName := tt.wantDockerfile
			if tt.wantName != nil {
				wantName = tt.wantName
			}
			if want := wantName(f); spec.DockerfileName != want {
				t.Fatalf("DockerfileName = %q, want %q", spec.DockerfileName, want)
			}
		})
	}
}

func TestResolveSpecAcceptsProjectReachedThroughSymlink(t *testing.T) {
	skipWithoutSymlinks(t)
	f := newBuildPathsFixture(t)
	f.writeConfig(t, `{"build":{"dockerfile":"Dockerfile","context":".."}}`)
	link := filepath.Join(f.root, "project-link")
	mustSymlink(t, f.project, link)

	spec, _, err := ResolveSpec(model.Project{Dir: link, RealDir: link}, ResolveOptions{})
	if err != nil {
		t.Fatalf("ResolveSpec: %v", err)
	}
	if spec.ContextDir != f.project {
		t.Fatalf("ContextDir = %q, want %q", spec.ContextDir, f.project)
	}
}

// fakeEngine is a container CLI stand-in that records its arguments.
type fakeEngine struct {
	argsPath string
}

func installFakeEngine(t *testing.T, dir string) fakeEngine {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake container engine is a shell script")
	}
	engine := fakeEngine{argsPath: filepath.Join(dir, "engine-args")}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FAKE_ENGINE_ARGS\"\n"
	path := filepath.Join(dir, "fake-engine")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_ENGINE_ARGS", engine.argsPath)
	t.Setenv("DOCKER_BUILDKIT", "0")
	oldBinary := docker.Binary()
	docker.SetBinary(path)
	t.Cleanup(func() { docker.SetBinary(oldBinary) })
	return engine
}

func (e fakeEngine) invoked() bool {
	_, err := os.Stat(e.argsPath)
	return err == nil
}

func (e fakeEngine) args(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(e.argsPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestBuildImageRejectsBuildPathReplacedAfterResolve(t *testing.T) {
	skipWithoutSymlinks(t)
	for _, tt := range []struct{ name, config string }{
		{"directory of the Dockerfile and context", `{"build":{"dockerfile":"../build/Dockerfile","context":"../build"}}`},
		{"context directory only", `{"build":{"dockerfile":"Dockerfile","context":"../build"}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newBuildPathsFixture(t)
			mustWriteFile(t, filepath.Join(f.project, "build", "Dockerfile"), "FROM debian:trixie-slim\n")
			f.writeConfig(t, tt.config)
			spec, err := f.resolve()
			if err != nil {
				t.Fatalf("ResolveSpec: %v", err)
			}

			// Swap the checked directory for a link to a directory outside the project.
			if err := os.Rename(filepath.Join(f.project, "build"), filepath.Join(f.project, "build.orig")); err != nil {
				t.Fatal(err)
			}
			mustSymlink(t, f.outside, filepath.Join(f.project, "build"))
			engine := installFakeEngine(t, f.root)

			err = BuildImage(spec)
			if err == nil {
				t.Fatal("BuildImage ran a build after its context was replaced by a symlink")
			}
			if !strings.Contains(err.Error(), "changed after it was checked") {
				t.Fatalf("unexpected error: %v", err)
			}
			if engine.invoked() {
				t.Fatal("the container engine was invoked")
			}
		})
	}
}

func TestBuildImageRejectsProjectDirectoryReplacedAfterResolve(t *testing.T) {
	skipWithoutSymlinks(t)
	tests := []struct {
		name    string
		replace func(t *testing.T, f buildPathsFixture)
	}{
		{
			name: "symlink to another directory",
			replace: func(t *testing.T, f buildPathsFixture) {
				mustSymlink(t, f.outside, f.project)
			},
		},
		{
			name: "another directory moved into place",
			replace: func(t *testing.T, f buildPathsFixture) {
				if err := os.Rename(f.outside, f.project); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBuildPathsFixture(t)
			f.writeConfig(t, `{"build":{"dockerfile":"Dockerfile","context":".."}}`)
			mustWriteFile(t, filepath.Join(f.outside, model.DevcontainerDir, "Dockerfile"), "FROM debian:trixie-slim\n")
			spec, err := f.resolve()
			if err != nil {
				t.Fatalf("ResolveSpec: %v", err)
			}

			if err := os.Rename(f.project, f.project+".orig"); err != nil {
				t.Fatal(err)
			}
			tt.replace(t, f)
			engine := installFakeEngine(t, f.root)

			err = BuildImage(spec)
			if err == nil {
				t.Fatal("BuildImage ran a build after the project directory was replaced")
			}
			if !strings.Contains(err.Error(), "was replaced after the devcontainer build paths were checked") {
				t.Fatalf("error does not say the project directory was replaced: %v", err)
			}
			if engine.invoked() {
				t.Fatal("the container engine was invoked")
			}
		})
	}
}

func TestBuildImagePassesResolvedPaths(t *testing.T) {
	skipWithoutSymlinks(t)
	f := newBuildPathsFixture(t)
	mustWriteFile(t, filepath.Join(f.project, "build", "Dockerfile"), "FROM debian:trixie-slim\n")
	mustSymlink(t, filepath.Join("..", "build"), filepath.Join(f.configDir, "ctx"))
	f.writeConfig(t, `{"build":{"dockerfile":"ctx/Dockerfile","context":"ctx"}}`)
	spec, err := f.resolve()
	if err != nil {
		t.Fatalf("ResolveSpec: %v", err)
	}
	engine := installFakeEngine(t, f.root)

	if err := BuildImage(spec); err != nil {
		t.Fatalf("BuildImage: %v", err)
	}
	args := engine.args(t)
	build := filepath.Join(f.project, "build")
	if !strings.Contains(args, "--file\n"+filepath.Join(build, "Dockerfile")+"\n") {
		t.Fatalf("the engine did not get the resolved Dockerfile:\n%s", args)
	}
	if !strings.HasSuffix(args, "\n"+build+"\n") {
		t.Fatalf("the engine did not get the resolved context:\n%s", args)
	}
}

func TestBuildImageKeepsSymlinkedDockerfileName(t *testing.T) {
	skipWithoutSymlinks(t)
	f := newBuildPathsFixture(t)
	mustSymlink(t, "Dockerfile", filepath.Join(f.configDir, "Linked.Dockerfile"))
	f.writeConfig(t, `{"build":{"dockerfile":"Linked.Dockerfile"}}`)
	spec, err := f.resolve()
	if err != nil {
		t.Fatalf("ResolveSpec: %v", err)
	}
	engine := installFakeEngine(t, f.root)

	if err := BuildImage(spec); err != nil {
		t.Fatalf("BuildImage: %v", err)
	}
	// The engine looks for <Dockerfile>.dockerignore beside the name it gets.
	if args := engine.args(t); !strings.Contains(args, "--file\n"+filepath.Join(f.configDir, "Linked.Dockerfile")+"\n") {
		t.Fatalf("the engine did not get the Dockerfile name from devcontainer.json:\n%s", args)
	}
}

func TestBuildImageRejectsDockerfileLinkRepointedAfterResolve(t *testing.T) {
	skipWithoutSymlinks(t)
	f := newBuildPathsFixture(t)
	link := filepath.Join(f.configDir, "Linked.Dockerfile")
	mustSymlink(t, "Dockerfile", link)
	f.writeConfig(t, `{"build":{"dockerfile":"Linked.Dockerfile"}}`)
	spec, err := f.resolve()
	if err != nil {
		t.Fatalf("ResolveSpec: %v", err)
	}

	// Point the checked link at a Dockerfile outside the project.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, filepath.Join(f.outside, "Dockerfile"), link)
	engine := installFakeEngine(t, f.root)

	err = BuildImage(spec)
	if err == nil {
		t.Fatal("BuildImage ran a build after its Dockerfile link was pointed outside the project")
	}
	if !strings.Contains(err.Error(), "changed after it was checked") || !strings.Contains(err.Error(), f.outside) {
		t.Fatalf("error does not say where the Dockerfile now leads: %v", err)
	}
	if engine.invoked() {
		t.Fatal("the container engine was invoked")
	}
}

func TestResolveSpecHashesDockerfileContent(t *testing.T) {
	f := newBuildPathsFixture(t)
	f.writeConfig(t, `{"build":{"dockerfile":"Dockerfile"}}`)
	first, err := f.resolve()
	if err != nil {
		t.Fatalf("ResolveSpec: %v", err)
	}
	mustWriteFile(t, filepath.Join(f.configDir, "Dockerfile"), "FROM debian:trixie\n")
	second, err := f.resolve()
	if err != nil {
		t.Fatalf("ResolveSpec: %v", err)
	}
	if first.Hash == second.Hash {
		t.Fatal("the spec hash did not change with the Dockerfile content")
	}
}

func TestResolveSpecRejectsIgnoreFileOutsideProject(t *testing.T) {
	skipWithoutSymlinks(t)
	// The context is the project root, so its ignore files sit there.
	for _, name := range []string{
		filepath.Join(model.DevcontainerDir, "Dockerfile.dockerignore"),
		filepath.Join(model.DevcontainerDir, "Dockerfile.containerignore"),
		".dockerignore",
		".containerignore",
	} {
		t.Run(name, func(t *testing.T) {
			f := newBuildPathsFixture(t)
			f.writeConfig(t, `{"build":{"dockerfile":"Dockerfile","context":".."}}`)
			mustSymlink(t, filepath.Join(f.outside, "notes.txt"), filepath.Join(f.project, name))

			_, err := f.resolve()
			if err == nil {
				t.Fatalf("ResolveSpec accepted %s linked to a file outside the project", name)
			}
			for _, want := range []string{filepath.Join(f.project, name), filepath.Join(f.outside, "notes.txt"), "outside the project"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error does not mention %q: %v", want, err)
				}
			}
		})
	}
}

func TestResolveSpecRejectsDanglingIgnoreFileLink(t *testing.T) {
	skipWithoutSymlinks(t)
	f := newBuildPathsFixture(t)
	f.writeConfig(t, `{"build":{"dockerfile":"Dockerfile","context":".."}}`)
	mustSymlink(t, filepath.Join(f.outside, "later"), filepath.Join(f.project, ".dockerignore"))

	if _, err := f.resolve(); err == nil || !strings.Contains(err.Error(), "devcontainer build ignore file") {
		t.Fatalf("ResolveSpec = %v, want an error for the ignore file that does not resolve", err)
	}
}

func TestResolveSpecAcceptsIgnoreFilesInsideProject(t *testing.T) {
	skipWithoutSymlinks(t)
	f := newBuildPathsFixture(t)
	f.writeConfig(t, `{"build":{"dockerfile":"Dockerfile","context":".."}}`)
	mustWriteFile(t, filepath.Join(f.project, ".dockerignore"), "node_modules\n")
	mustSymlink(t, filepath.Join("..", ".dockerignore"), filepath.Join(f.configDir, "Dockerfile.dockerignore"))

	if _, err := f.resolve(); err != nil {
		t.Fatalf("ResolveSpec: %v", err)
	}
}

func TestBuildImageRejectsIgnoreFileLinkedOutsideAfterResolve(t *testing.T) {
	skipWithoutSymlinks(t)
	f := newBuildPathsFixture(t)
	f.writeConfig(t, `{"build":{"dockerfile":"Dockerfile","context":".."}}`)
	spec, err := f.resolve()
	if err != nil {
		t.Fatalf("ResolveSpec: %v", err)
	}
	mustSymlink(t, filepath.Join(f.outside, "notes.txt"), filepath.Join(f.project, ".containerignore"))
	engine := installFakeEngine(t, f.root)

	err = BuildImage(spec)
	if err == nil || !strings.Contains(err.Error(), "outside the project") {
		t.Fatalf("BuildImage = %v, want the ignore file outside the project refused", err)
	}
	if engine.invoked() {
		t.Fatal("the container engine was invoked")
	}
}
