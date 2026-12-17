// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package app

import (
	"strings"

	"enclave/internal/config"
	"enclave/internal/model"
	"enclave/internal/theia"
)

const preferencesOption = "preferences"

// ideSessionPreferences is what an IDE launch of the selected tool sends:
// built-in defaults (yolo sessions only), the legacy preference files, and the
// preferences option, with null removals applied.
type ideSessionPreferences struct {
	values   map[string]any
	warnings []theia.LegacyFileWarning
	err      error
}

// resolveIDESessionPreferences returns the preferences an IDE launch of the
// profile sends, or false when the profile does not open a Theia IDE.
func resolveIDESessionPreferences(profile *model.Profile, opts model.Options, projectDir string) (ideSessionPreferences, bool) {
	if profile == nil || !profile.OpensIDE() {
		return ideSessionPreferences{}, false
	}
	variant := theia.Variant(strings.TrimSpace(profile.PostStart.OpenIDE))
	if !variant.Valid() {
		return ideSessionPreferences{}, false
	}
	home, err := config.ResolveHostHomeReadOnly()
	if err != nil {
		return ideSessionPreferences{err: err}, true
	}
	yolo, _ := resolveYolo(*profile, opts)
	values, err := theia.LoadPreferences(theia.Inputs{
		Home:       home,
		ProjectDir: projectDir,
		Variant:    variant,
		Configured: opts.Preferences,
		Yolo:       yolo,
	})
	return ideSessionPreferences{
		values:   values,
		warnings: theia.LegacyFileWarnings(home, projectDir, variant),
		err:      err,
	}, true
}

// withEffectivePreferences shows what an IDE launch sends in the preferences
// row, instead of the raw option, which keeps null removals and omits the
// defaults and legacy files.
func withEffectivePreferences(rows []configRow, prefs ideSessionPreferences, isIDE bool) []configRow {
	if !isIDE || prefs.err != nil {
		return rows
	}
	for i := range rows {
		if rows[i].Name == preferencesOption {
			rows[i].Effective = config.FormatPreferences(prefs.values)
		}
	}
	return rows
}

// preferencesOptionValue is `options.preferences.value` in `config --json`:
// what an IDE launch of the selected tool sends, an empty object for tools
// that do not open a Theia IDE, and null without a tool or when the legacy
// files cannot be read.
func preferencesOptionValue(profile *model.Profile, prefs ideSessionPreferences, isIDE bool) any {
	if profile == nil || prefs.err != nil {
		return nil
	}
	if !isIDE {
		return map[string]any{}
	}
	return prefs.values
}
