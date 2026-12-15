// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"enclave/internal/cli"
	"enclave/internal/config"
	"enclave/internal/model"
	"enclave/internal/usercmd"
)

func writeUserScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil { // #nosec G306 -- test fixture must be executable
		t.Fatalf("write script: %v", err)
	}
	return path
}

// captureOutput swaps os.Stdout/os.Stderr around fn so its output (and any
// logx message) can be asserted. Both pipes are drained while fn runs so
// output larger than the pipe buffer cannot block fn.
func captureOutput(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	origOut, origErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	outCh, errCh := drainPipe(outR), drainPipe(errR)

	os.Stdout, os.Stderr = outW, errW
	func() {
		defer func() {
			os.Stdout, os.Stderr = origOut, origErr
			_ = outW.Close()
			_ = errW.Close()
		}()
		fn()
	}()

	outRes, errRes := <-outCh, <-errCh
	if outRes.err != nil {
		t.Fatalf("read stdout: %v", outRes.err)
	}
	if errRes.err != nil {
		t.Fatalf("read stderr: %v", errRes.err)
	}
	return string(outRes.data), string(errRes.data)
}

type pipeResult struct {
	data []byte
	err  error
}

// drainPipe reads r to EOF in the background. Start it before anything writes
// to the pipe: the buffer shrinks to a few pages once the user exceeds
// fs.pipe-user-pages-soft, so even modest output would otherwise block.
func drainPipe(r *os.File) <-chan pipeResult {
	ch := make(chan pipeResult, 1)
	go func() {
		data, err := io.ReadAll(r)
		_ = r.Close()
		ch <- pipeResult{data: data, err: err}
	}()
	return ch
}

func TestCaptureOutputLargeOutput(t *testing.T) {
	origOut, origErr := os.Stdout, os.Stderr
	big := strings.Repeat("x", 1<<20)
	stdout, stderr := captureOutput(t, func() {
		_, _ = os.Stdout.WriteString(big)
		_, _ = os.Stderr.WriteString(big)
	})
	if len(stdout) != len(big) || len(stderr) != len(big) {
		t.Fatalf("captured %d/%d bytes, want %d each", len(stdout), len(stderr), len(big))
	}
	if os.Stdout != origOut || os.Stderr != origErr {
		t.Fatal("captureOutput did not restore stdout and stderr")
	}
}

// hostCommandHelperEnv makes the test binary run one host command and nothing
// else. On Unix runUserHostCommand replaces its process, so a test cannot call
// it in the test process.
const hostCommandHelperEnv = "ENCLAVE_TEST_HOST_COMMAND"

type hostCommandHelperRequest struct {
	Command    usercmd.Command
	Args       []string
	ProjectDir string
	Home       string
	AllowRoot  bool
}

// runHostCommandHelper is the helper side, called from TestMain.
func runHostCommandHelper(encoded string) int {
	var req hostCommandHelperRequest
	if err := json.Unmarshal([]byte(encoded), &req); err != nil {
		panic(err)
	}
	if err := os.Unsetenv(hostCommandHelperEnv); err != nil {
		panic(err)
	}
	return runUserHostCommand(req.Command, req.Args, req.ProjectDir, req.Home, req.AllowRoot)
}

// hostCommandHelper returns the test binary set up to run the host command.
func hostCommandHelper(t *testing.T, cmd usercmd.Command, args []string, projectDir, home string, allowRoot bool) *exec.Cmd {
	t.Helper()
	encoded, err := json.Marshal(hostCommandHelperRequest{Command: cmd, Args: args, ProjectDir: projectDir, Home: home, AllowRoot: allowRoot})
	if err != nil {
		t.Fatalf("encode helper request: %v", err)
	}
	helper := exec.Command(os.Args[0]) // #nosec G204 -- re-runs the test binary
	helper.Env = append(os.Environ(), hostCommandHelperEnv+"="+string(encoded))
	return helper
}

func runHostCommandCaptured(t *testing.T, cmd usercmd.Command, args []string, projectDir, home string, allowRoot bool) (stdout, stderr string, code int) {
	t.Helper()
	helper := hostCommandHelper(t, cmd, args, projectDir, home, allowRoot)
	var out, errOut strings.Builder
	helper.Stdout, helper.Stderr = &out, &errOut
	if err := helper.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run host command helper: %v", err)
		}
		code = exitErr.ExitCode()
	}
	return out.String(), errOut.String(), code
}

func TestRunUserHostCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixtures require a POSIX shell")
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	dir := t.TempDir()
	script := writeUserScript(t, dir, "deploy", "#!/bin/sh\n"+
		"echo \"args:$*\"\n"+
		"echo \"bin:$ENCLAVE_BIN\"\n"+
		"echo \"root:$ENCLAVE_PROJECT_ROOT\"\n"+
		"echo \"cfg:$ENCLAVE_CONFIG_DIR\"\n"+
		"exit 7\n")
	cmd := usercmd.Command{Name: "deploy", Path: script, Target: usercmd.TargetHost}

	stdout, _, code := runHostCommandCaptured(t, cmd, []string{"--env", "prod"}, "/tmp/project", "/home/user", false)

	if code != 7 {
		t.Fatalf("expected exit code 7, got %d", code)
	}
	for _, want := range []string{
		"args:--env prod",
		"root:/tmp/project",
		"cfg:/home/user/.config/enclave",
		"bin:/",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected stdout to contain %q, got:\n%s", want, stdout)
		}
	}
}

func TestRunUserHostCommandStartFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	cmd := usercmd.Command{Name: "ghost", Path: missing, Target: usercmd.TargetHost}

	_, stderr, code := runHostCommandCaptured(t, cmd, nil, "/tmp/project", "/home/user", false)

	if code != 1 {
		t.Fatalf("expected exit code 1 for start failure, got %d", code)
	}
	if !strings.Contains(stderr, missing) {
		t.Fatalf("expected error to name the script path %q, got:\n%s", missing, stderr)
	}
}

func TestRunUserHostCommandForwardsRootOptIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixtures require a POSIX shell")
	}
	t.Setenv(model.EnvAllowRoot, "")
	script := writeUserScript(t, t.TempDir(), "deploy", "#!/bin/sh\necho \"allow:$"+model.EnvAllowRoot+"\"\n")
	cmd := usercmd.Command{Name: "deploy", Path: script, Target: usercmd.TargetHost}

	for _, tc := range []struct {
		allowRoot bool
		want      string
	}{
		{allowRoot: true, want: "allow:1\n"},
		{allowRoot: false, want: "allow:\n"},
	} {
		stdout, _, code := runHostCommandCaptured(t, cmd, nil, "/tmp/project", "/home/user", tc.allowRoot)
		if code != 0 {
			t.Fatalf("allowRoot=%v: expected exit code 0, got %d", tc.allowRoot, code)
		}
		if stdout != tc.want {
			t.Fatalf("allowRoot=%v: expected %q, got %q", tc.allowRoot, tc.want, stdout)
		}
	}
}

func TestPrepareUserSessionCommand(t *testing.T) {
	home := "/home/user"
	uc := usercmd.Command{Name: "triage", Path: "/p/triage", Target: usercmd.TargetSession}
	parsed := cli.Result{
		Action:          "user-command",
		UserCommand:     &uc,
		UserCommandArgs: []string{"--env", "prod", "--", "-x"},
	}

	mount := prepareUserSessionCommand(&parsed, home)

	if parsed.Action != "shell" {
		t.Fatalf("expected action shell, got %q", parsed.Action)
	}
	if !parsed.Options.Shell {
		t.Fatalf("expected Shell to be set")
	}
	containerPath := model.UserCommandsContainerDir + "/triage"
	wantArgs := []string{"-c", `exec "$@"`, "triage", containerPath, "--env", "prod", "--", "-x"}
	if !reflect.DeepEqual(parsed.Options.CmdArgs, wantArgs) {
		t.Fatalf("unexpected CmdArgs:\n got %#v\nwant %#v", parsed.Options.CmdArgs, wantArgs)
	}
	if mount == nil {
		t.Fatalf("expected a user command mount")
		return
	}
	if mount.HostDir != config.HostCommandsSessionDir(home) {
		t.Fatalf("expected host dir %q, got %q", config.HostCommandsSessionDir(home), mount.HostDir)
	}
	if mount.ContainerPath != model.UserCommandsContainerDir {
		t.Fatalf("expected container path %q, got %q", model.UserCommandsContainerDir, mount.ContainerPath)
	}
	// The host command tree must never be referenced by the session mount.
	if strings.Contains(mount.HostDir, filepath.Join("commands", "host")) {
		t.Fatalf("session mount must not reference the host command tree: %q", mount.HostDir)
	}
}

func TestHostCommandEnvReplacesInheritedContext(t *testing.T) {
	base := []string{"PATH=/bin", model.EnvBin + "=/stale/enclave", model.EnvProjectRoot + "=/stale/project", model.EnvAllowRoot + "=0"}

	env := hostCommandEnv(base, "/usr/bin/enclave", "/tmp/project", "/home/user", true)

	seen := map[string][]string{}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		seen[name] = append(seen[name], value)
	}
	for name, want := range map[string]string{
		"PATH":               "/bin",
		model.EnvBin:         "/usr/bin/enclave",
		model.EnvProjectRoot: "/tmp/project",
		model.EnvAllowRoot:   "1",
	} {
		if got := seen[name]; len(got) != 1 || got[0] != want {
			t.Fatalf("%s: got %q, want one entry %q", name, got, want)
		}
	}
}
