// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// interruptSignals cancel a start in progress. The foreground run also hands
// them to termtint, so the tint does not intercept a signal the run survives.
// SIGHUP is among them because the terminal going away must not kill the run
// before it removes the gateway. SIGQUIT is among them because Ctrl-\ at a
// terminal sends it to a session without a TTY, and unhandled it ends the
// process with a goroutine dump, again before the gateway is removed.
var interruptSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT}

// interruptContext returns a context that SIGINT, SIGTERM, SIGHUP or SIGQUIT
// cancels. A start still in progress observes the cancellation and tears down
// what it created.
// Registering the signals also keeps this process alive through them: once the
// session is attached, the engine child owns the terminal and receives Ctrl-C
// itself, and the post-session cleanup then runs to completion.
func interruptContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), interruptSignals...)
}
