// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"fmt"
	"strings"

	kitspec "github.com/docker/sandbox-kit-spec/v3/spec"

	"enclave/internal/model"
)

// RequiredFeatures returns the features that profile's requires resolve to
// among the features under paths.
func RequiredFeatures(paths model.Paths, profile model.Profile) ([]model.Extension, error) {
	if len(profile.Requires) == 0 {
		return nil, nil
	}
	features, err := ListFeatures(paths)
	if err != nil {
		return nil, err
	}
	return ResolveRequiredFeatures(profile, features)
}

// ResolveRequiredFeatures resolves each of profile's requires to the single
// feature among features that provides it, in the order of requires and
// without repeating a feature. There is no selection to fall back on: no
// provider and more than one provider are both errors.
func ResolveRequiredFeatures(profile model.Profile, features []model.Extension) ([]model.Extension, error) {
	var resolved []model.Extension
	seen := map[string]bool{}
	for _, entry := range profile.Requires {
		require, err := kitspec.ParseRequire(entry)
		if err != nil {
			return nil, fmt.Errorf("tool %q: %w", profile.Name, err)
		}
		var providers []model.Extension
		var unmet []string
		for _, feature := range features {
			for _, offered := range feature.Provides {
				provide, err := kitspec.ParseProvide(offered)
				if err != nil {
					return nil, fmt.Errorf("feature %q: %w", feature.Name, err)
				}
				if provide.Name != require.Name {
					continue
				}
				if !kitspec.Satisfies(provide, require) {
					unmet = append(unmet, fmt.Sprintf("%s (%s)", feature.Name, offered))
					continue
				}
				providers = append(providers, feature)
				break
			}
		}
		switch len(providers) {
		case 0:
			if len(unmet) != 0 {
				return nil, fmt.Errorf("tool %q requires %q, which the installed providers do not satisfy: %s",
					profile.Name, entry, strings.Join(unmet, ", "))
			}
			return nil, fmt.Errorf("tool %q requires %q, which no installed feature provides", profile.Name, entry)
		case 1:
			if !seen[providers[0].Name] {
				seen[providers[0].Name] = true
				resolved = append(resolved, providers[0])
			}
		default:
			names := make([]string, 0, len(providers))
			for _, provider := range providers {
				names = append(names, provider.Name)
			}
			return nil, fmt.Errorf("tool %q requires %q, which more than one feature provides: %s",
				profile.Name, entry, strings.Join(names, ", "))
		}
	}
	return resolved, nil
}
