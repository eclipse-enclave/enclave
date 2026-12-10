// Copyright (C) 2026 TypeFox GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A caller without a terminal captures stdout as the command's output, so the
// entrypoint's own messages must stay out of it.
func TestEntrypoint_KeepsStdoutForTheCommand(t *testing.T) {
	home := t.TempDir()
	projectDir := filepath.Join(home, "project")
	writeFile(t, filepath.Join(projectDir, ".mcp.json"), "{}")

	cmd := exec.Command("bash", filepath.Join("..", "..", "entrypoint.sh"), "sh", "-c", "echo out; echo err >&2")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"PROJECT_DIR=" + projectDir,
		"TOOL=pi",
		"ENCLAVE_HOST_GITCONFIG_PATH=" + filepath.Join(home, "missing-host-gitconfig"),
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("entrypoint failed: %v\nstderr:\n%s", err, stderr.String())
	}
	if stdout.String() != "out\n" {
		t.Fatalf("stdout = %q, want only the command's output", stdout.String())
	}
	for _, want := range []string{"MCP configuration detected", "err\n"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr = %q, want %q", stderr.String(), want)
		}
	}
}
