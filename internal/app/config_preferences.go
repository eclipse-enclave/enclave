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
	"text/tabwriter"

	"enclave/internal/config"
	"enclave/internal/model"
	"enclave/internal/theia"
)

const preferencesOption = "preferences"

// ideSessionPreferences is what an IDE launch of the selected tool sends:
// built-in defaults and legacy preference files (yolo sessions only) and the
// preferences option, with null removals applied.
type ideSessionPreferences struct {
	variant   theia.Variant
	values    map[string]any
	effective []theia.EffectivePref
	warnings  []theia.LegacyFileWarning
	err       error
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
	effective, err := theia.Effective(theia.Inputs{
		Home:       home,
		ProjectDir: projectDir,
		Variant:    variant,
		Configured: opts.Preferences,
		Yolo:       yolo,
	})
	prefs := ideSessionPreferences{
		variant:   variant,
		effective: effective,
		warnings:  theia.LegacyFileWarnings(home, projectDir, variant),
		err:       err,
	}
	if err == nil {
		prefs.values = make(map[string]any, len(effective))
		for _, pref := range effective {
			prefs.values[pref.Key] = pref.Value
		}
	}
	return prefs, true
}

// renderIDESessionPreferences lists what an IDE launch sends, one key per
// line with the layer that supplied it. The preferences row of the table
// shows the raw option instead, like other options.
func renderIDESessionPreferences(prefs ideSessionPreferences, isIDE bool) {
	if !isIDE || prefs.err != nil {
		return
	}
	fmt.Printf("\nTheia preferences sent when %s opens (highest wins: config > legacy_project > legacy_global > default):\n", prefs.variant)
	if len(prefs.effective) == 0 {
		fmt.Println("  none")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, pref := range prefs.effective {
		encoded, err := json.Marshal(pref.Value)
		if err != nil {
			encoded = []byte(fmt.Sprint(pref.Value))
		}
		_, _ = fmt.Fprintf(w, "  %s=%s\t%s\n", pref.Key, encoded, pref.Source)
	}
	_ = w.Flush()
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
