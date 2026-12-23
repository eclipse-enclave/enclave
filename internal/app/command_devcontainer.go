// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"enclave/internal/config"
	"enclave/internal/devcontainer"
	"enclave/internal/logx"
)

func runDevcontainerGenerate(input *CommandInput) int {
	project, err := input.Ctx.Project()
	if err != nil {
		logx.Errorf("%v", err)
		return 1
	}

	buildOptions, warnings, err := normalizeConfiguredBuildOptions(input.Ctx.Paths, input.Options, input.Sources.Features)
	if err != nil {
		logx.Errorf("%v", err)
		return 1
	}
	for _, warning := range warnings {
		logx.Warnf("%s", warning)
	}

	buildCfg, err := resolveBuildConfig(buildOptions, input.Options.Tool, project, input.Ctx.Paths.AppRoot)
	if err != nil {
		logx.Errorf("%v", err)
		return 1
	}

	profile, err := loadProfileOrReport(input.Ctx.Paths, input.Options.Tool)
	if err != nil {
		return 1
	}

	// Credentials of the features the tool requires are the tool's too.
	required, err := config.RequiredFeatures(input.Ctx.Paths, profile)
	if err != nil {
		logx.Errorf("%v", err)
		return 1
	}
	secretEnvVars := profile.DeclaredSecretEnvVars()
	for _, feature := range required {
		secretEnvVars = append(secretEnvVars, feature.DeclaredSecretEnvVars()...)
	}

	force := input.Options.Force

	outPath, err := devcontainer.Generate(devcontainer.GenerateConfig{
		Image:         buildCfg.ImageName,
		Tool:          input.Options.Tool,
		ProjectDir:    project.Dir,
		SecretEnvVars: secretEnvVars,
		Force:         force,
	})
	if err != nil {
		logx.Errorf("%v", err)
		return 1
	}

	logx.Successf("Generated %s", outPath)
	return 0
}
