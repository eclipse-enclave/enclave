// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"enclave/internal/backend"
	"enclave/internal/buildinfo"
	"enclave/internal/cli"
	"enclave/internal/config"
	"enclave/internal/envflag"
	"enclave/internal/logx"
	"enclave/internal/model"
	"enclave/internal/runtime"
	"enclave/internal/theia"
	"enclave/internal/usercmd"
	"enclave/internal/util"
)

func Run(args []string) int {
	userCmds := discoverUserCommands()

	baseOpts := config.DefaultOptions()
	// Unset, a binary updates from the channel it was published on; set here
	// rather than in config so the gateway proxy, which links config, stays
	// independent of build stamps.
	baseOpts.UpdateChannel = buildinfo.Channel()
	parsed, err := cli.Parse(args, baseOpts, userCmds...)
	if parsed.Action == cli.ActionImgImport {
		// Its stdout carries only the import result.
		defer logx.ReserveStdout()()
	}
	if err != nil {
		// Under --json a rejected request still owes stdout one result envelope.
		if parsed.Action == cli.ActionExtensionManage && parsed.ExtRequest != nil {
			return reportExtensionResults(*parsed.ExtRequest, nil, err)
		}
		return reportFailure(parsed, err)
	}
	printWarnings(parsed.Warnings)
	if parsed.HelpShown || parsed.VersionShown {
		return 0
	}
	if parsed.Action == "completion" {
		return 0
	}
	if parsed.Action == "version" {
		info := buildinfo.Read()
		if parsed.VersionJSON {
			if err := json.NewEncoder(os.Stdout).Encode(info); err != nil {
				logx.Errorf("write version: %v", err)
				return 1
			}
		} else {
			fmt.Printf("%s: %s\n", model.AppName, info)
		}
		return 0
	}

	// Everything above (user command discovery, parsing, help, version, and
	// completion) only reads. Anything that writes state (the tool question,
	// asset extraction, stores) comes after the guard, so a refused root run
	// leaves no root-owned files. Folding the env opt-in into the options
	// gives host user commands one value to pass on.
	parsed.Options.AllowRoot = rootAllowed(parsed.Options.AllowRoot)
	if err := checkRootGuard(parsed.Options.AllowRoot); err != nil {
		if parsed.Action == cli.ActionExtensionManage && parsed.ExtRequest != nil {
			return reportExtensionResults(*parsed.ExtRequest, nil, err)
		}
		return reportStartupError(parsed, "", err)
	}
	// Updating the binary needs neither the project nor its config, so a broken
	// one cannot keep a fix from being installed.
	if parsed.Action == "self-update" {
		return runSelfUpdate(parsed.Options.Verbose)
	}

	projectDir, err := resolveProjectDir()
	if err != nil {
		return reportStartupError(parsed, "", err)
	}

	globalDefaults, projectDefaults, configWarnings, err := config.LoadDefaults(projectDir)
	if err != nil {
		return reportStartupError(parsed, projectDir, err)
	}
	for _, warning := range configWarnings {
		logx.Warnf(warning.Message)
	}
	var userCommandMount *model.UserCommandMount
	if parsed.Action == "user-command" {
		home, err := config.ResolveHostHome()
		if err != nil {
			logx.Errorf("%v", err)
			return 1
		}
		switch parsed.UserCommand.Target {
		case usercmd.TargetHost:
			if parsed.Options.Verbose {
				logx.SetLevel("debug")
			}
			return runUserHostCommand(*parsed.UserCommand, parsed.UserCommandArgs, projectDir, home, parsed.Options.AllowRoot)
		case usercmd.TargetSession:
			// Session commands run through the standard run pipeline as a
			// shell-style execution; fall through with a rewritten action.
			userCommandMount = prepareUserSessionCommand(&parsed, home)
		default:
			logx.Errorf("unknown user command target %q", parsed.UserCommand.Target)
			return 1
		}
	}
	if attachesStdio(parsed) && !runtime.AttachTTY() {
		// Without a TTY, stdout carries only the session command's output.
		defer logx.ReserveStdout()()
	}

	// Folded like --allow-root, so `enclave config` reports the env opt-in too.
	parsed.Options.AllowSensitiveMounts = sensitiveMountsAllowed(parsed.Options.AllowSensitiveMounts, parsed.Sources.AllowSensitiveMounts)
	applyBuildEnvironment(&parsed)
	cliOpts := parsed.Options
	cliSources := parsed.Sources
	opts, toolDefaults, hasToolDefaults := config.ResolveOptionsForTool(cliOpts, cliSources, globalDefaults, projectDefaults, "")
	// The tool is resolved before anything reads it: per-tool overrides,
	// image identity and store paths all key on the concrete name, so the
	// options are layered again once the unset "auto" has an answer. Verbs
	// that never read the default tool leave it unresolved.
	if actionNeedsTool(parsed) {
		tool, err := resolveTool(opts.Tool, promptAllowed(parsed))
		if err != nil {
			return reportStartupError(parsed, projectDir, err)
		}
		if tool != opts.Tool {
			opts, toolDefaults, hasToolDefaults = config.ResolveOptionsForTool(cliOpts, cliSources, globalDefaults, projectDefaults, tool)
		}
	}
	configuredBackend, err := resolveActionBackend(parsed.Action, &opts, promptAllowed(parsed))
	if err != nil {
		return reportStartupError(parsed, projectDir, err)
	}
	sources := opts.Sources
	parsed.Options = opts

	// Apply verbose here, before the per-action early returns below, so that
	// --verbose is honored uniformly for every command (cleanup/ps/stop/attach
	// bypass dispatchCommand via early return).
	if opts.Verbose {
		logx.SetLevel("debug")
	}
	if maybeAutomaticSelfUpdate(parsed, globalDefaults) {
		return backend.ExitCodeInterrupted
	}

	if parsed.Action == "cleanup" {
		return runCleanup(parsed.Options)
	}

	if parsed.Action == "ps" {
		return runPS(parsed.Options)
	}

	if parsed.Action == "stop" {
		return runStop(parsed.Options, projectDir)
	}

	if parsed.Action == "attach" {
		return runAttach(parsed.Options, projectDir)
	}

	if parsed.Action == cli.ActionImgImport {
		return runImgImport(parsed.Options, projectDir)
	}

	if parsed.Action == "review-target" {
		return runReviewTarget(projectDir, parsed.ReviewTarget)
	}

	if parsed.Action == "theia" || parsed.Action == "theia-next" {
		// Preferences come from the variant's tool override, whatever tool the
		// options select for finding the session.
		theiaOpts, _, _ := config.ResolveOptionsForTool(cliOpts, cliSources, globalDefaults, projectDefaults, parsed.Action)
		return runTheia(theia.Variant(parsed.Action), projectDir, parsed.Options, theiaOpts.Preferences)
	}

	paths, err := config.ResolvePaths()
	if err != nil {
		code := reportStartupError(parsed, projectDir, err)
		if !parsed.NetworkPrintJSON {
			logx.Infof("Set %s to the directory containing Dockerfile and profiles.", model.EnvHome)
		}
		return code
	}
	ctx := NewAppContext(paths, projectDir)

	command := CommandInput{
		Ctx:               ctx,
		Action:            parsed.Action,
		Options:           opts,
		Sources:           sources,
		CLIOptions:        cliOpts,
		CLISources:        cliSources,
		BaseOptions:       baseOpts,
		GlobalDefaults:    globalDefaults,
		ProjectDefaults:   projectDefaults,
		ToolDefaults:      toolDefaults,
		HasToolDefaults:   hasToolDefaults,
		ConfigView:        parsed.ConfigView,
		ConfigWarnings:    configWarnings,
		NetworkLogView:    parsed.NetworkLogView,
		NetworkPrintJSON:  parsed.NetworkPrintJSON,
		UserCommandMount:  userCommandMount,
		ExtRequest:        parsed.ExtRequest,
		ConfiguredBackend: configuredBackend,
	}
	return dispatchCommand(&command)
}

// applyBuildEnvironment folds ENCLAVE_NO_REBUILD into the commands that can
// build, plus config so it reports what those commands will use. An explicit
// --no-rebuild=true|false wins over the environment.
func applyBuildEnvironment(parsed *cli.Result) {
	if !isRunAction(parsed.Action) && parsed.Action != "update" && parsed.Action != "config" {
		return
	}
	if parsed.Sources.NoRebuild == model.SourceCLI {
		return
	}
	parsed.Options.NoRebuild = parsed.Options.NoRebuild || rebuildSuppressedByEnv()
}

func rebuildSuppressedByEnv() bool {
	return envflag.Truthy(os.LookupEnv(model.EnvNoRebuild))
}

// rebuildSuppressionCause names the switches that disabled builds, so errors
// only tell users to undo what they actually set.
func rebuildSuppressionCause(opts model.Options) string {
	fromEnv := rebuildSuppressedByEnv()
	switch {
	case fromEnv && opts.Sources.NoRebuild == model.SourceCLI:
		return "--no-rebuild and " + model.EnvNoRebuild
	case fromEnv:
		return model.EnvNoRebuild
	default:
		return "--no-rebuild"
	}
}

// reportStartupError reports an error raised before dispatch; `network print
// --json` still owes stdout its envelope.
func reportStartupError(parsed cli.Result, projectDir string, err error) int {
	if parsed.NetworkPrintJSON {
		resolveProject := func() (model.Project, error) { return config.ResolveProjectFromDir(projectDir) }
		return writeNetworkPolicyEnvelope(os.Stdout, networkPolicyEnvelope{}, resolveProject, err)
	}
	return reportFailure(parsed, err)
}

// reportFailure reports an error on stderr; `img import` also notifies the
// desktop.
func reportFailure(parsed cli.Result, err error) int {
	if parsed.Action == cli.ActionImgImport {
		reportImportFailure(parsed.Options.ImgOptions, imgImportDesktop(), err)
		return 1
	}
	logx.Errorf("%v", err)
	return 1
}

// discoverUserCommands scans the host command directories best-effort. If home
// cannot be resolved, discovery is skipped (commands that never needed home
// keep working) and warnings from discovery are logged immediately. It runs
// before the root guard, so it resolves home without the write probe.
func discoverUserCommands() []usercmd.Command {
	home, err := config.ResolveHostHomeReadOnly()
	if err != nil {
		logx.Debugf("skipping user command discovery: %v", err)
		return nil
	}
	cmds, warnings := usercmd.Discover(home)
	printWarnings(warnings)
	return cmds
}

// printWarnings prints warnings that name user and extension files, with
// their control characters replaced so each prints as one line.
func printWarnings(warnings []string) {
	for _, warning := range warnings {
		logx.Warnf("%s", util.DisplaySafe(warning))
	}
}

func resolveProjectDir() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return cwd, nil
}

// normalizeToolNames lowercases, validates against the available set, and
// de-duplicates tool names while preserving order. It rejects unknown names and
// an effectively empty list (all blank entries).
func normalizeToolNames(
	tools []string,
	available []string,
	unknownErr func(string) error,
	emptyErr func() error,
) ([]string, error) {
	if len(tools) == 0 {
		return nil, nil
	}
	allowed := make(map[string]struct{}, len(available))
	for _, name := range available {
		trimmed := strings.TrimSpace(strings.ToLower(name))
		if trimmed == "" {
			continue
		}
		allowed[trimmed] = struct{}{}
	}
	seen := map[string]struct{}{}
	normalized := make([]string, 0, len(tools))
	for _, raw := range tools {
		name := strings.TrimSpace(strings.ToLower(raw))
		if name == "" {
			continue
		}
		if _, ok := allowed[name]; !ok {
			return nil, unknownErr(raw)
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		normalized = append(normalized, name)
	}
	if len(normalized) == 0 {
		return nil, emptyErr()
	}
	return normalized, nil
}
