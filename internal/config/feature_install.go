// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"path/filepath"
	"strings"

	"enclave/internal/model"
	"enclave/internal/util"
)

// FeatureHasExecutableInstall reports whether the feature has an install.sh
// that should be run. Built-in install scripts are made executable in the
// generated Dockerfile so a damaged installed app-root mode cannot silently
// skip them; user extension scripts still have to opt in with an execute bit.
func FeatureHasExecutableInstall(paths model.Paths, name string) bool {
	path, ok := ResolveFeatureFile(paths, name, model.InstallScriptFilename)
	if !ok {
		return false
	}
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	if isBuiltinAppRootPath(paths, path) {
		return true
	}
	return info.Mode()&0o111 != 0
}

func isBuiltinAppRootPath(paths model.Paths, path string) bool {
	if strings.TrimSpace(paths.AppRoot) == "" {
		return false
	}
	builtinRoot := filepath.Join(paths.AppRoot, "extensions")
	return util.PathWithin(builtinRoot, path)
}

// FeatureHasBuildSteps reports whether the feature changes the image.
func FeatureHasBuildSteps(paths model.Paths, feature model.Extension) bool {
	return len(feature.AptPackages) != 0 || len(feature.InstallCommandUsers) != 0 || FeatureHasExecutableInstall(paths, feature.Name)
}

// SelectableFeatures returns the features a user can select. The others only
// join the sessions of the tools that require them.
func SelectableFeatures(features []model.Extension) []model.Extension {
	selectable := make([]model.Extension, 0, len(features))
	for _, feature := range features {
		if !feature.RequiredOnly {
			selectable = append(selectable, feature)
		}
	}
	return selectable
}

// DefaultEnabledFeatures returns the features that are selected when the user
// names none.
func DefaultEnabledFeatures(features []model.Extension) []model.Extension {
	enabled := make([]model.Extension, 0, len(features))
	for _, feature := range SelectableFeatures(features) {
		if feature.DefaultEnabled {
			enabled = append(enabled, feature)
		}
	}
	return enabled
}
