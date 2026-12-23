// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"enclave/internal/config"
	"enclave/internal/model"
	"enclave/internal/util"
)

// stubHostPorts marks the given host ports as held for the test's duration.
func stubHostPorts(t *testing.T, held ...string) {
	t.Helper()
	original := hostPortHolder
	t.Cleanup(func() { hostPortHolder = original })
	busy := map[string]bool{}
	for _, port := range held {
		busy[port] = true
	}
	hostPortHolder = func(hostIP string, port string) (string, error) {
		if busy[port] {
			return hostIP, nil
		}
		return "", nil
	}
}

func theiaCallbackRuntime(t *testing.T, run model.RunOptions) *Runtime {
	t.Helper()
	return &Runtime{
		host: model.Host{Home: t.TempDir()},
		run:  run,
		profile: model.Profile{
			Name: "theia",
			CallbackPorts: []model.CallbackPortConfig{
				{Port: 1455, Label: "ChatGPT sign-in", OnConflict: model.CallbackPortConflictSkip},
				{Port: 28932, Label: "MCP sign-in", OnConflict: model.CallbackPortConflictNextFree, PortEnv: "THEIA_MCP_OAUTH_CALLBACK_PORT"},
			},
		},
	}
}

func TestApplyCallbackPortsPublishesDeclaredPorts(t *testing.T) {
	stubHostPorts(t)
	r := theiaCallbackRuntime(t, model.RunOptions{})
	r.applyCallbackPorts()

	if want := []string{"1455", "28932"}; !reflect.DeepEqual(r.run.Ports, want) {
		t.Fatalf("published ports = %v, want %v", r.run.Ports, want)
	}
	if want := []string{"1455", "28932"}; !reflect.DeepEqual(r.callbackPorts, want) {
		t.Fatalf("loopback ports = %v, want %v", r.callbackPorts, want)
	}
	if want := []string{"THEIA_MCP_OAUTH_CALLBACK_PORT=28932"}; !reflect.DeepEqual(r.callbackPortEnv, want) {
		t.Fatalf("env = %v, want %v", r.callbackPortEnv, want)
	}
}

func TestApplyCallbackPortsSkipsHeldFixedPort(t *testing.T) {
	stubHostPorts(t, "1455")
	r := theiaCallbackRuntime(t, model.RunOptions{})
	r.applyCallbackPorts()

	if portListHas(r.run.Ports, "1455") || portListHas(r.callbackPorts, "1455") {
		t.Fatalf("held skip port must not be published: ports=%v loopback=%v", r.run.Ports, r.callbackPorts)
	}
	if !portListHas(r.callbackPorts, "28932") {
		t.Fatalf("other callback ports must still be published, got %v", r.callbackPorts)
	}
}

func TestApplyCallbackPortsMovesNextFreePort(t *testing.T) {
	stubHostPorts(t, "28932", "28933")
	r := theiaCallbackRuntime(t, model.RunOptions{})
	r.applyCallbackPorts()

	if !portListHas(r.run.Ports, "28934") || !portListHas(r.callbackPorts, "28934") {
		t.Fatalf("expected the next free port 28934, got ports=%v loopback=%v", r.run.Ports, r.callbackPorts)
	}
	if want := []string{"THEIA_MCP_OAUTH_CALLBACK_PORT=28934"}; !reflect.DeepEqual(r.callbackPortEnv, want) {
		t.Fatalf("env = %v, want %v", r.callbackPortEnv, want)
	}
}

func TestApplyCallbackPortsSkipsWhenSearchRangeIsHeld(t *testing.T) {
	var held []string
	for port := 28932; port <= 28932+model.CallbackPortSearchRange; port++ {
		held = append(held, strconv.Itoa(port))
	}
	stubHostPorts(t, held...)
	r := theiaCallbackRuntime(t, model.RunOptions{})
	r.applyCallbackPorts()

	if len(r.callbackPortEnv) != 0 || portListHas(r.callbackPorts, "28932") {
		t.Fatalf("expected the MCP port to be skipped, got loopback=%v env=%v", r.callbackPorts, r.callbackPortEnv)
	}
}

func TestApplyCallbackPortsKeepsExactUserMapping(t *testing.T) {
	stubHostPorts(t, "1455")
	r := theiaCallbackRuntime(t, model.RunOptions{Ports: []string{"1455"}})
	r.applyCallbackPorts()

	if len(r.run.Ports) != 2 || r.run.Ports[0] != "1455" {
		t.Fatalf("user mapping must be kept without a duplicate, got %v", r.run.Ports)
	}
	if !portListHas(r.callbackPorts, "1455") {
		t.Fatalf("user-mapped callback port must still be forwarded, got %v", r.callbackPorts)
	}
}

func TestApplyCallbackPortsAvoidsPortsMappedOtherwise(t *testing.T) {
	stubHostPorts(t)
	r := theiaCallbackRuntime(t, model.RunOptions{Ports: []string{"28932:3000", "1455:8080"}})
	r.applyCallbackPorts()

	if portListHas(r.callbackPorts, "1455") {
		t.Fatalf("1455 is mapped to another container port and must be skipped, got %v", r.callbackPorts)
	}
	if !portListHas(r.callbackPorts, "28933") {
		t.Fatalf("expected MCP to move past the user's 28932 mapping, got %v", r.callbackPorts)
	}
}

func TestApplyCallbackPortsSkipsShellAndAdmin(t *testing.T) {
	stubHostPorts(t)
	for _, run := range []model.RunOptions{{Shell: true}, {Admin: true}} {
		r := theiaCallbackRuntime(t, run)
		r.applyCallbackPorts()
		if len(r.run.Ports) != 0 || len(r.callbackPorts) != 0 || len(r.callbackPortEnv) != 0 {
			t.Fatalf("shell/admin sessions must not publish callback ports, got ports=%v loopback=%v env=%v",
				r.run.Ports, r.callbackPorts, r.callbackPortEnv)
		}
	}
}

func TestApplyCallbackPortsHoldsPortLocksUntilStarted(t *testing.T) {
	stubHostPorts(t, "1455", "28932")
	r := theiaCallbackRuntime(t, model.RunOptions{})
	releaseStartLock, err := r.acquireSessionStartLock()
	if err != nil {
		t.Fatal(err)
	}
	defer releaseStartLock()

	r.applyCallbackPorts()

	if !portHintLockIsFree(t, r, "1455") || !portHintLockIsFree(t, r, "28932") {
		t.Fatal("expected the locks of held ports to be released at once")
	}
	if portHintLockIsFree(t, r, "28933") {
		t.Fatal("expected the lock of the published port to be held until the session has started")
	}
	releaseStartLock()
	if !portHintLockIsFree(t, r, "28933") {
		t.Fatal("expected the session start to release the callback port lock")
	}
}

func TestWarnPostStartInteractiveMentionsCallbackPortsInShell(t *testing.T) {
	for _, shell := range []bool{false, true} {
		r := theiaCallbackRuntime(t, model.RunOptions{Shell: shell})
		r.profile.PostStart = &model.PostStartActions{OpenIDE: "theia"}
		stderr := captureStderr(t, r.warnPostStartInteractive)
		if got := strings.Contains(stderr, "do not publish theia callback ports"); got != shell {
			t.Fatalf("shell=%v: callback port warning = %v, stderr %q", shell, got, stderr)
		}
	}
}

func TestApplyCallbackPortsTreatsLockedPortsAsTaken(t *testing.T) {
	stubHostPorts(t)
	r := theiaCallbackRuntime(t, model.RunOptions{})
	// Another starting session holds the locks of both declared ports.
	for _, port := range []string{"1455", "28932"} {
		release, ok, err := util.TryAcquireFileLock(config.HostPortHintLockPath(r.host.Home, port))
		if err != nil || !ok {
			t.Fatalf("lock %s: ok=%v err=%v", port, ok, err)
		}
		t.Cleanup(release)
	}

	r.applyCallbackPorts()

	if portListHas(r.run.Ports, "1455") || portListHas(r.run.Ports, "28932") {
		t.Fatalf("expected locked ports to be treated as taken, got %v", r.run.Ports)
	}
	if want := []string{"THEIA_MCP_OAUTH_CALLBACK_PORT=28933"}; !reflect.DeepEqual(r.callbackPortEnv, want) {
		t.Fatalf("env = %v, want %v", r.callbackPortEnv, want)
	}
}
