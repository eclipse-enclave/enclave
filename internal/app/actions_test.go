// Copyright (C) 2026 TypeFox GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"testing"

	"enclave/internal/cli"
)

func TestAttachesStdio(t *testing.T) {
	for _, tc := range []struct {
		action     string
		background bool
		want       bool
	}{
		{action: "run", want: true},
		{action: "shell", want: true},
		{action: actionContinue, want: true},
		{action: "resume", want: true},
		{action: "exec", want: true},
		// A background run prints the container name on stdout.
		{action: "run", background: true},
		{action: "ps"},
		{action: "update"},
	} {
		parsed := cli.Result{Action: tc.action}
		parsed.Options.Background = tc.background
		if got := attachesStdio(parsed); got != tc.want {
			t.Errorf("attachesStdio(%s, background %v) = %v, want %v", tc.action, tc.background, got, tc.want)
		}
	}
}
