// Copyright (C) 2026 TypeFox GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"os"

	"golang.org/x/term"
)

// stdioIsTerminal is a variable so tests can stub the terminal state.
var stdioIsTerminal = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) // #nosec G115 -- file descriptors fit in int on all supported platforms.
}

// AttachTTY reports whether a foreground session or an exec is attached with a
// TTY: only when stdin and stdout are terminals. Otherwise both pass through
// unchanged, so a script can pipe input in and capture the command's output.
func AttachTTY() bool {
	return stdioIsTerminal()
}
