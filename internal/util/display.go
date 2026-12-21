// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package util

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// DisplaySafe prepares text that Enclave did not write itself (file names, spec
// values, logged requests) for a terminal. Every rune that Unicode does not
// class as printable becomes '?': C0 and C1 controls including ESC, CR, LF and
// TAB, DEL, format characters such as the bidirectional overrides and
// isolates, and spaces other than U+0020. Each run of bytes that is not valid
// UTF-8 becomes one '?' as well. The text then prints as one line, in logical
// order. Printable characters that render as blank, such as U+3164, and
// combining marks pass unchanged.
func DisplaySafe(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, strings.ToValidUTF8(value, "?"))
}

// IsDisplaySafe reports whether DisplaySafe would leave value unchanged: it is
// valid UTF-8 and every rune is printable.
func IsDisplaySafe(value string) bool {
	return utf8.ValidString(value) &&
		!strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsPrint(r) })
}

// blankRunes are printable characters that render as empty space.
const blankRunes = "\u115f\u1160\u2800\u3164\uffa0"

// IsCommandName reports whether name can be shown as a command verb: it is
// display safe and holds no printable character that renders as blank, so a
// reader can tell it apart from other names.
func IsCommandName(name string) bool {
	return IsDisplaySafe(name) && !strings.ContainsAny(name, blankRunes)
}

// DisplaySafeLines is DisplaySafe for text whose line structure is part of
// what it says, such as a multi-line error from git: LF and TAB are kept, and
// CRLF line endings become LF.
func DisplaySafeLines(value string) string {
	value = strings.ReplaceAll(strings.ToValidUTF8(value, "?"), "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, value)
}
