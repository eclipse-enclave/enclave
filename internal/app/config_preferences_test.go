// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"strings"
	"testing"

	"enclave/internal/theia"
)

func TestRenderIDESessionPreferences_ListsEachKeyWithItsLayer(t *testing.T) {
	effective := []theia.EffectivePref{
		{Key: "ai-features.AiEnable.enableAI", Value: true, Source: theia.SourceDefault},
		{Key: "editor.fontSize", Value: 18, Source: theia.SourceConfig},
	}
	prefs := ideSessionPreferences{variant: theia.VariantTheia, effective: effective}
	out := captureStdout(t, func() { renderIDESessionPreferences(prefs, true) })
	for _, want := range []string{
		"Theia preferences sent when theia opens",
		"ai-features.AiEnable.enableAI=true",
		"editor.fontSize=18",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output must contain %q:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "editor.fontSize") && !strings.HasSuffix(strings.TrimSpace(line), "config") {
			t.Fatalf("each key must name its layer: %q", line)
		}
	}
}

func TestRenderIDESessionPreferences_SkipsToolsWithoutIDE(t *testing.T) {
	out := captureStdout(t, func() { renderIDESessionPreferences(ideSessionPreferences{}, false) })
	if out != "" {
		t.Fatalf("tools without an IDE must print nothing, got %q", out)
	}
}
