// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package util

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRedactSecret(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{"empty", "", "<empty>"},
		{"short", "secret", "****"},
		{"nine characters", "123456789", "****"},
		{"just below two per end", strings.Repeat("x", 15), "****"},
		{"two per end", "ab" + strings.Repeat("x", 12) + "yz", "ab...yz"},
		{"just below four per end", "ab" + strings.Repeat("x", 19) + "yz", "ab...yz"},
		{"four per end from 24", "abcd" + strings.Repeat("x", 16) + "wxyz", "abcd...wxyz"},
		{"long key", "sk-ant-" + strings.Repeat("x", 90) + "WXYZ", "sk-a...WXYZ"},
		{"counts characters, not bytes", "ää" + strings.Repeat("x", 12) + "öö", "ää...öö"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RedactSecret(tt.value); got != tt.want {
				t.Fatalf("RedactSecret(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestRedactSecretShowsAtMostAQuarterBelow24(t *testing.T) {
	for n := 1; n < 24; n++ {
		value := strings.Repeat("x", n)
		visible := utf8.RuneCountInString(strings.Replace(RedactSecret(value), "...", "", 1))
		if strings.HasPrefix(RedactSecret(value), "*") {
			visible = 0
		}
		if visible*4 > n {
			t.Fatalf("length %d: %d characters visible in %q", n, visible, RedactSecret(value))
		}
	}
}
