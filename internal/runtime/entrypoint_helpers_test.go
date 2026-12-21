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
	"strconv"
	"testing"
)

const claudeCredentialsFile = ".credentials.json"

func runEntrypointCommand(t *testing.T, extraEnv []string, args ...string) (string, string, error) {
	t.Helper()

	home := t.TempDir()
	output, err := runEntrypointCommandInHome(t, home, extraEnv, args...)
	return home, output, err
}

// runEntrypointCommandInHome runs the entrypoint against a caller-owned home so
// tests can seed files or invoke it repeatedly with the same state.
func runEntrypointCommandInHome(t *testing.T, home string, extraEnv []string, args ...string) (string, error) {
	t.Helper()

	output, err := entrypointCommand(t, home, extraEnv, args...).CombinedOutput()
	return string(output), err
}

// entrypointCommand prepares the entrypoint invocation without running it, so
// a test can capture stdout and stderr apart.
func entrypointCommand(t *testing.T, home string, extraEnv []string, args ...string) *exec.Cmd {
	t.Helper()

	projectDir := filepath.Join(home, "project")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("mkdir project dir: %v", err)
	}

	entrypointPath := filepath.Join("..", "..", "entrypoint.sh")
	cmdArgs := append([]string{entrypointPath}, args...)
	cmd := exec.Command("bash", cmdArgs...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"PROJECT_DIR=" + projectDir,
		"TOOL=pi",
		"ENCLAVE_HOST_GITCONFIG_PATH=" + filepath.Join(home, "missing-host-gitconfig"),
	}
	cmd.Env = append(cmd.Env, extraEnv...)
	return cmd
}

func claudeCreds(expiresAt int) string {
	return `{"claudeAiOauth":{"expiresAt":` + strconv.Itoa(expiresAt) + `}}`
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func assertFileContent(t *testing.T, path string, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, string(got), want)
	}
}

// fakeJQDir provides a jq shim that extracts .claudeAiOauth.expiresAt, so the
// reconcile paths under test do not depend on a host jq installation.
func fakeJQDir(t *testing.T) string {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available to provide test jq shim")
	}
	dir := t.TempDir()
	jqPath := filepath.Join(dir, "jq")
	script := `#!/bin/sh
file=""
for arg do
  file=$arg
done
exec ` + python + ` - "$file" <<'PY'
import json
import sys
try:
    with open(sys.argv[1], encoding="utf-8") as f:
        payload = json.load(f)
    value = (payload.get("claudeAiOauth") or {}).get("expiresAt")
except Exception:
    value = None
if value is not None:
    print(value)
PY
`
	if err := os.WriteFile(jqPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write jq shim: %v", err)
	}
	return dir
}
