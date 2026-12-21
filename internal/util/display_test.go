// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package util

import "testing"

func TestDisplaySafe(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"plain text", "vnc-viewer (runs on your host)", "vnc-viewer (runs on your host)"},
		{"non-ASCII letters and symbols", "café → 日本 ✓", "café → 日本 ✓"},
		{"CSI sequence", "a\x1b[2Kb", "a?[2Kb"},
		{"OSC sequence with BEL", "\x1b]8;;http://x\x07link\x1b]8;;\x07", "?]8;;http://x?link?]8;;?"},
		{"carriage return", "shown\rhidden", "shown?hidden"},
		{"line feed and tab", "one\ntwo\tthree", "one?two?three"},
		{"NUL and DEL", "a\x00b\x7fc", "a?b?c"},
		{"C1 CSI and NEL", "a\u009b2Kb\u0085c", "a?2Kb?c"},
		{"bidi embeddings and overrides", "a\u202ab\u202bc\u202cd\u202de\u202ef", "a?b?c?d?e?f"},
		{"bidi isolates", "a\u2066b\u2067c\u2068d\u2069e", "a?b?c?d?e"},
		{"directional marks", "a\u200eb\u200fc\u061cd", "a?b?c?d"},
		{"zero-width and BOM", "a\u200bb\u200dc\ufeffd", "a?b?c?d"},
		{"line and paragraph separators", "a\u2028b\u2029c", "a?b?c"},
		{"non-breaking space", "a\u00a0b", "a?b"},
		{"bytes that are not UTF-8", "a\x9b2Kb\xff\xfec", "a?2Kb?c"},
		{"replacement character as text", "a\ufffdb", "a\ufffdb"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DisplaySafe(tc.input); got != tc.want {
				t.Errorf("DisplaySafe(%q) = %q, want %q", tc.input, got, tc.want)
			}
			if got, want := IsDisplaySafe(tc.input), tc.input == tc.want; got != want {
				t.Errorf("IsDisplaySafe(%q) = %v, want %v", tc.input, got, want)
			}
		})
	}
}

func TestDisplaySafeLines(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"keeps line feeds and tabs", "fatal: one\n\tdetail\n", "fatal: one\n\tdetail\n"},
		{"folds CRLF", "one\r\ntwo\r\n", "one\ntwo\n"},
		{"lone carriage return", "shown\rhidden", "shown?hidden"},
		{"CSI sequence", "a\x1b[1Ab", "a?[1Ab"},
		{"bidi override", "a\u202eb", "a?b"},
		{"C1 control", "a\u009bb", "a?b"},
		{"bytes that are not UTF-8", "a\x9bb\r\n", "a?b\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DisplaySafeLines(tc.input); got != tc.want {
				t.Errorf("DisplaySafeLines(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}
