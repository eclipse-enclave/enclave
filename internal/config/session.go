// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"enclave/internal/kitspec"
	"enclave/internal/model"
)

// Session is a tool together with the features that take part in one of its
// sessions.
type Session struct {
	Profile model.Profile
	// Features holds the selected features, then the ones that only the tool's
	// requires add.
	Features []model.Extension
	// required holds the features that meet the tool's requires, selected or
	// not.
	required []model.Extension
}

// ResolveSession resolves a session of profile with the selected features. It
// is the only place that resolves kit references, so that a preview, a build
// and a session accept and refuse the same combinations.
//
// A requires entry is met by a selected feature, otherwise by the only
// installed one that provides it. The result is refused if two of its features
// provide the same name or two of its members declare the same credential.
func ResolveSession(paths model.Paths, profile model.Profile, selected []model.Extension) (Session, error) {
	var installed []model.Extension
	if len(profile.Requires) != 0 {
		var err error
		if installed, err = ListFeatures(paths); err != nil {
			return Session{}, err
		}
	}
	return resolveSession(paths, profile, selected, installed)
}

func resolveSession(paths model.Paths, profile model.Profile, selected []model.Extension, installed []model.Extension) (Session, error) {
	// Before requires, so that one selected provider is all a requirement can
	// find.
	if err := checkSingleProviders(selected); err != nil {
		return Session{}, err
	}
	required, err := requiredFeatures(paths, profile, selected, installed)
	if err != nil {
		return Session{}, err
	}
	session := Session{Profile: profile, Features: slices.Clone(selected), required: required}
	for _, feature := range required {
		if !containsFeature(selected, feature.Name) {
			session.Features = append(session.Features, feature)
		}
	}
	// Again, as an added feature may provide more than the name it was added
	// for.
	if err := checkSingleProviders(session.Features); err != nil {
		return Session{}, err
	}
	if err := session.checkCredentialOwners(); err != nil {
		return Session{}, err
	}
	if err := session.checkProviderCredentials(); err != nil {
		return Session{}, err
	}
	return session, nil
}

// RequiredFeatures returns the features that profile requires, for a running
// session whose feature selection is unknown. It assumes the default selection
// where that decides between several providers, and checks nothing else about
// it.
func RequiredFeatures(paths model.Paths, profile model.Profile) ([]model.Extension, error) {
	if len(profile.Requires) == 0 {
		return nil, nil
	}
	installed, err := ListFeatures(paths)
	if err != nil {
		return nil, err
	}
	return requiredFeatures(paths, profile, DefaultEnabledFeatures(installed), installed)
}

// requiredFeatures resolves profile's requires in their order, without
// repeating a feature.
func requiredFeatures(paths model.Paths, profile model.Profile, selected []model.Extension, installed []model.Extension) ([]model.Extension, error) {
	var required []model.Extension
	for _, entry := range profile.Requires {
		provider, err := resolveRequire(paths, profile.Name, entry, selected, installed)
		if err != nil {
			return nil, err
		}
		if !containsFeature(required, provider.Name) {
			required = append(required, provider)
		}
	}
	return required, nil
}

// ToolSecrets returns the credentials the tool itself uses: its own and those
// of the features it requires. Features that are only selected are left out.
func (s Session) ToolSecrets() map[string]model.SecretConfig {
	secrets := make(map[string]model.SecretConfig, len(s.Profile.Secrets))
	maps.Copy(secrets, s.Profile.Secrets)
	for _, feature := range s.required {
		maps.Copy(secrets, feature.Secrets)
	}
	return secrets
}

// resolveRequire returns the feature that meets one requires entry of tool.
func resolveRequire(paths model.Paths, tool string, entry string, selected []model.Extension, installed []model.Extension) (model.Extension, error) {
	require, err := kitspec.ParseRequire(entry)
	if err != nil {
		return model.Extension{}, fmt.Errorf("tool %q: %w", tool, err)
	}
	providers, unmet, err := findProviders(selected, require)
	if err != nil {
		return model.Extension{}, err
	}
	if len(providers) == 0 && len(unmet) != 0 {
		// Another installed provider cannot help: the session would then have
		// two features that provide the name.
		return model.Extension{}, fmt.Errorf("tool %q requires %q, which the selected feature does not satisfy: %s",
			tool, entry, strings.Join(unmet, ", "))
	}
	if len(providers) == 0 {
		if providers, unmet, err = findProviders(installed, require); err != nil {
			return model.Extension{}, err
		}
	}
	switch {
	case len(providers) == 1:
		return providers[0], nil
	case len(providers) > 1:
		return model.Extension{}, fmt.Errorf("tool %q requires %q, which more than one installed feature provides: %s; %s",
			tool, entry, strings.Join(featureNames(providers), ", "), chooseProviderHint(providers))
	case len(unmet) != 0:
		return model.Extension{}, fmt.Errorf("tool %q requires %q, which the installed providers do not satisfy: %s",
			tool, entry, strings.Join(unmet, ", "))
	}
	return model.Extension{}, fmt.Errorf("tool %q requires %q, which no installed feature provides%s",
		tool, entry, replacedProviderHint(paths, require))
}

// findProviders returns the features that satisfy require, and describes the
// ones that provide its name in a version it does not accept.
func findProviders(features []model.Extension, require kitspec.Require) (providers []model.Extension, unmet []string, err error) {
	for _, feature := range features {
		var rejected []string
		satisfied := false
		for _, offered := range feature.Provides {
			provide, err := kitspec.ParseProvide(offered)
			if err != nil {
				return nil, nil, fmt.Errorf("feature %q: %w", feature.Name, err)
			}
			if provide.Name != require.Name {
				continue
			}
			if kitspec.Satisfies(provide, require) {
				satisfied = true
				break
			}
			rejected = append(rejected, fmt.Sprintf("%s (%s)", feature.Name, offered))
		}
		if satisfied {
			providers = append(providers, feature)
		} else {
			unmet = append(unmet, rejected...)
		}
	}
	return providers, unmet, nil
}

// chooseProviderHint says how to settle on one of several providers.
func chooseProviderHint(providers []model.Extension) string {
	var flags []string
	for _, provider := range SelectableFeatures(providers) {
		flags = append(flags, "--features +"+provider.Name)
	}
	if len(flags) == 0 {
		return "remove all but one, as none of them can be selected"
	}
	return "select one with " + strings.Join(flags, " or ")
}

// replacedProviderHint names the user feature directories whose spec replaces a
// built-in feature that provides the required name. It is empty if there are
// none.
func replacedProviderHint(paths model.Paths, require kitspec.Require) string {
	names, err := ListExtensionDirNames(paths, model.KindFeature)
	if err != nil {
		return ""
	}
	builtin := withUserExtensionRoot(paths, model.KindFeature, "")
	var hint strings.Builder
	for _, name := range names {
		builtinDir, userDir := ResolveFeatureDirs(paths, name)
		if builtinDir == "" || userDir == "" || !hasOwnSpecFile(userDir) {
			continue
		}
		original, err := LoadFeatureExtension(builtin, name)
		if err != nil {
			continue
		}
		if providers, _, err := findProviders([]model.Extension{original}, require); err == nil && len(providers) != 0 {
			fmt.Fprintf(&hint, "; the user feature in %s replaces the built-in %q, which provides it", userDir, name)
		}
	}
	return hint.String()
}

// checkSingleProviders refuses two features that provide the same name.
func checkSingleProviders(features []model.Extension) error {
	type claim struct{ feature, entry string }
	owners := map[string]claim{}
	for _, feature := range features {
		for _, offered := range feature.Provides {
			provide, err := kitspec.ParseProvide(offered)
			if err != nil {
				return fmt.Errorf("feature %q: %w", feature.Name, err)
			}
			if owner, ok := owners[provide.Name]; ok && owner.feature != feature.Name {
				return fmt.Errorf("features %q and %q both provide %q; a session can have only one of them",
					owner.feature, feature.Name, owner.entry)
			}
			owners[provide.Name] = claim{feature.Name, offered}
		}
	}
	return nil
}

// checkCredentialOwners refuses a credential id or environment variable that
// two members of the session declare.
func (s Session) checkCredentialOwners() error {
	idOwners := map[string]string{}
	envOwners := map[string]string{}
	check := func(owner string, secrets map[string]model.SecretConfig) error {
		for _, id := range slices.Sorted(maps.Keys(secrets)) {
			if other, ok := idOwners[id]; ok {
				return fmt.Errorf("secret %q is declared by both %s and %s", id, other, owner)
			}
			idOwners[id] = owner
			for _, envVar := range secrets[id].EnvVars {
				if other, ok := envOwners[envVar]; ok {
					return fmt.Errorf("env var %q is declared by both %s and %s", envVar, other, owner)
				}
				envOwners[envVar] = owner
			}
		}
		return nil
	}
	if err := check(fmt.Sprintf("tool %q", s.Profile.Name), s.Profile.Secrets); err != nil {
		return err
	}
	for _, feature := range s.Features {
		if err := check(fmt.Sprintf("feature %q", feature.Name), feature.Secrets); err != nil {
			return err
		}
	}
	return nil
}

// checkProviderCredentials checks the credentials that the tool's providers
// name. Loading the tool cannot do so if it has requires, because the
// credential may belong to a required feature.
func (s Session) checkProviderCredentials() error {
	secrets := s.ToolSecrets()
	for _, provider := range s.Profile.Providers {
		for _, id := range provider.CredentialSecrets {
			if _, ok := secrets[id]; !ok {
				return fmt.Errorf("tool %q: provider %q names credential %q, which neither the tool nor a feature it requires declares",
					s.Profile.Name, provider.Name, id)
			}
		}
	}
	return nil
}

func containsFeature(features []model.Extension, name string) bool {
	return slices.ContainsFunc(features, func(feature model.Extension) bool { return feature.Name == name })
}

func featureNames(features []model.Extension) []string {
	names := make([]string, 0, len(features))
	for _, feature := range features {
		names = append(names, feature.Name)
	}
	return names
}
