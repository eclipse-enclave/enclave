// Copyright (C) 2026 TypeFox GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// A caller without a terminal captures stdout as the command's output, so the
// entrypoint's own messages must stay out of it.
func TestEntrypoint_KeepsStdoutForTheCommand(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "project", ".mcp.json"), "{}")

	cmd := entrypointCommand(t, home, nil, "sh", "-c", "echo out; echo err >&2")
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
