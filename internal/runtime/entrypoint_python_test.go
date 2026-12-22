// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"enclave/internal/model"
)

func TestEntrypointSkipsPythonVenvForReadonlyProjectMount(t *testing.T) {
	t.Parallel()
	output, _ := runEntrypointPythonProject(t, model.ProjectMountReadonly, "exit 99", false)

	if !strings.Contains(output, "project mount is read-only") {
		t.Fatalf("expected readonly project mount skip message, got:\n%s", output)
	}
	if strings.Contains(output, "uv should not run") {
		t.Fatalf("expected uv not to run for readonly project mount, got:\n%s", output)
	}
}

func TestEntrypointSkipsPythonVenvWithoutTerminal(t *testing.T) {
	t.Parallel()
	output, projectDir := runEntrypointPythonProject(t, model.ProjectMountWritable, "mkdir -p .venv", false)

	if !strings.Contains(output, "stdin is not a terminal. Skipping venv creation") {
		t.Fatalf("expected no-terminal skip message, got:\n%s", output)
	}
	if strings.Contains(output, "uv should not run") {
		t.Fatalf("expected uv not to run without a terminal, got:\n%s", output)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".venv")); !os.IsNotExist(err) {
		t.Fatalf("expected no .venv in the project without a terminal, stat err: %v", err)
	}
}

func TestEntrypointCreatesPythonVenvWithTerminal(t *testing.T) {
	t.Parallel()
	output, projectDir := runEntrypointPythonProject(t, model.ProjectMountWritable, "mkdir -p .venv", true)

	if !strings.Contains(output, "Virtual environment created at .venv/") {
		t.Fatalf("expected venv creation with a terminal, got:\n%s", output)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".venv")); err != nil {
		t.Fatalf("expected .venv in the project with a terminal: %v", err)
	}
}

func TestEntrypointContinuesWhenPythonVenvCreationFails(t *testing.T) {
	t.Parallel()
	output, _ := runEntrypointPythonProject(t, model.ProjectMountWritable, "echo uv failed >&2\nexit 99", true)

	if !strings.Contains(output, "failed to create Python virtual environment") {
		t.Fatalf("expected venv failure warning, got:\n%s", output)
	}
}

// runEntrypointPythonProject runs entrypoint.sh for a Python project and
// returns its output and the project directory. With tty, stdin is a
// terminal (see terminalCommand); otherwise stdin is /dev/null.
func runEntrypointPythonProject(t *testing.T, projectMount string, uvBody string, tty bool) (string, string) {
	t.Helper()

	home := t.TempDir()
	projectDir := filepath.Join(home, "project")
	fakeBin := filepath.Join(home, "bin")
	toolsDir := filepath.Join(home, "tools")
	featuresDir := filepath.Join(home, "features")
	for _, dir := range []string{projectDir, fakeBin, toolsDir, featuresDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(projectDir, "pyproject.toml"), []byte("[project]\nname = \"sample\"\n"), 0o644); err != nil {
		t.Fatalf("write pyproject.toml: %v", err)
	}
	uvPath := filepath.Join(fakeBin, "uv")
	uvScript := "#!/bin/sh\necho uv should not run >&2\n" + uvBody + "\n"
	if err := os.WriteFile(uvPath, []byte(uvScript), 0o755); err != nil {
		t.Fatalf("write uv stub: %v", err)
	}

	entrypoint, err := filepath.Abs(filepath.Join("..", "..", "entrypoint.sh"))
	if err != nil {
		t.Fatalf("entrypoint path: %v", err)
	}
	cmd := exec.Command("bash", entrypoint, "true")
	if tty {
		cmd = terminalCommand(t, entrypoint)
	}
	cmd.Env = []string{
		"PATH=" + fakeBin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + home,
		"PROJECT_DIR=" + projectDir,
		"TOOL=claude",
		"ENCLAVE_PROJECT_MOUNT=" + projectMount,
		"ENCLAVE_TOOLS_DIR=" + toolsDir,
		"ENCLAVE_FEATURES_DIR=" + featuresDir,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("entrypoint failed: %v\noutput:\n%s", err, string(out))
	}
	return string(out), projectDir
}

// terminalCommand runs entrypoint.sh on a pseudo-terminal via script(1):
// util-linux on Linux, BSD on macOS. Other variants, such as BusyBox, lack
// the flags used here, so the test is skipped there.
func terminalCommand(t *testing.T, entrypoint string) *exec.Cmd {
	t.Helper()
	if _, err := exec.LookPath("script"); err == nil {
		switch goruntime.GOOS {
		case "darwin":
			return exec.Command("script", "-q", "/dev/null", "bash", entrypoint, "true")
		case "linux":
			if out, err := exec.Command("script", "-V").CombinedOutput(); err == nil && strings.Contains(string(out), "util-linux") {
				return exec.Command("script", "-qec", "bash '"+entrypoint+"' true", "/dev/null")
			}
		}
	}
	t.Skip("util-linux or BSD script is needed to give the entrypoint a terminal")
	return nil
}
