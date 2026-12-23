// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"enclave/internal/kitspec"
	"enclave/internal/model"
)

// Session is a tool together with the features that take part in one of its
// sessions.
type Session struct {
	Profile model.Profile
	// Features holds the selected features and the ones that requires entries
	// add, each after the features it requires or integrates with.
	Features []model.Extension
	// required holds the features that the tool requires, directly or through
	// another feature, selected or not.
	required []model.Extension
	// requiredBy names the first member that requires a feature.
	requiredBy map[string]string
}

// ResolveSession resolves a session of profile with the selected features. It
// is the only place that resolves kit references, so that a preview, a build
// and a session accept and refuse the same combinations.
//
// A requires entry, of the tool or of a feature, is met by a member of the
// session, otherwise by the only installed feature that provides it, which then
// joins. The result is refused if two members provide the same name or declare
// the same credential, if a conflicts or integrates entry does not hold, or if
// the references form a cycle.
func ResolveSession(paths model.Paths, profile model.Profile, selected []model.Extension) (Session, error) {
	requires := func(feature model.Extension) bool { return len(feature.Requires) != 0 }
	var installed []model.Extension
	if len(profile.Requires) != 0 || slices.ContainsFunc(selected, requires) {
		var err error
		if installed, err = ListFeatures(paths); err != nil {
			return Session{}, err
		}
	}
	return resolveSession(paths, profile, selected, installed)
}

func resolveSession(paths model.Paths, profile model.Profile, selected []model.Extension, installed []model.Extension) (Session, error) {
	refs, err := newReferences(paths, profile, selected, installed)
	if err != nil {
		return Session{}, err
	}
	// Before requires, so that one selected provider is all a requirement can
	// find.
	if err := refs.checkSingleProviders(); err != nil {
		return Session{}, err
	}
	refs.resolveRequires()
	for _, m := range refs.members {
		if err := refs.unresolved[m]; err != nil {
			return Session{}, err
		}
	}
	// Again, as an added feature may provide more than the name it was added
	// for.
	if err := refs.checkSingleProviders(); err != nil {
		return Session{}, err
	}
	if err := refs.checkConflicts(); err != nil {
		return Session{}, err
	}
	if err := refs.checkIntegrates(); err != nil {
		return Session{}, err
	}
	ordered, err := refs.order(refs.members)
	if err != nil {
		return Session{}, err
	}
	session := Session{
		Profile:    profile,
		Features:   memberFeatures(ordered),
		required:   memberFeatures(refs.requiredByTool()),
		requiredBy: map[string]string{},
	}
	for _, m := range refs.members {
		if requirers := refs.requirers(m); len(requirers) != 0 {
			session.requiredBy[m.feature.Name] = requirers[0].String()
		}
	}
	if err := session.checkCredentialOwners(); err != nil {
		return Session{}, err
	}
	if err := session.checkProviderCredentials(); err != nil {
		return Session{}, err
	}
	return session, nil
}

// RequiredFeatures returns the features that profile requires, directly or
// through another feature, for a running session whose feature selection is
// unknown. It assumes the default selection where that decides between several
// providers, and checks nothing else about it.
func RequiredFeatures(paths model.Paths, profile model.Profile) ([]model.Extension, error) {
	if len(profile.Requires) == 0 {
		return nil, nil
	}
	installed, err := ListFeatures(paths)
	if err != nil {
		return nil, err
	}
	refs, err := newReferences(paths, profile, DefaultEnabledFeatures(installed), installed)
	if err != nil {
		return nil, err
	}
	refs.resolveRequires()
	required := refs.requiredByTool()
	for _, m := range required {
		if err := refs.unresolved[m]; err != nil {
			return nil, err
		}
	}
	if required, err = refs.order(required); err != nil {
		return nil, err
	}
	return memberFeatures(required), nil
}

// RequiredBy names a member of the session that requires the feature, such as
// `tool "claude"`. It is empty if none does.
func (s Session) RequiredBy(feature string) string {
	return s.requiredBy[feature]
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

// member is the tool or a feature with its parsed kit references. feature is
// nil for the tool.
type member struct {
	name       string
	feature    *model.Extension
	provides   []provideEntry
	requires   []requireEntry
	integrates []requireEntry
	conflicts  []conflictEntry
}

// The parsed references keep the text of the spec for messages.
type (
	provideEntry struct {
		kitspec.Provide
		text string
	}
	requireEntry struct {
		kitspec.Require
		text string
	}
	conflictEntry struct{ name, text string }
)

func (m *member) String() string {
	if m.feature == nil {
		return fmt.Sprintf("tool %q", m.name)
	}
	return fmt.Sprintf("feature %q", m.name)
}

// priority puts the tool as early as its references allow, so that it does not
// hold back the features that need it.
func (m *member) priority() int {
	if m.feature == nil {
		return math.MinInt
	}
	return m.feature.Priority
}

func newFeatureMember(feature model.Extension) (*member, error) {
	m := &member{name: feature.Name, feature: &feature}
	return m, m.parse(feature.Provides, feature.Requires, feature.Integrates, feature.Conflicts)
}

func (m *member) parse(provides []string, requires []string, integrates []string, conflicts []string) error {
	for _, text := range provides {
		provide, err := kitspec.ParseProvide(text)
		if err != nil {
			return fmt.Errorf("%s: %w", m, err)
		}
		m.provides = append(m.provides, provideEntry{provide, text})
	}
	for _, text := range requires {
		require, err := kitspec.ParseRequire(text)
		if err != nil {
			return fmt.Errorf("%s: %w", m, err)
		}
		m.requires = append(m.requires, requireEntry{require, text})
	}
	for _, text := range integrates {
		integrate, err := kitspec.ParseIntegrate(text)
		if err != nil {
			return fmt.Errorf("%s: %w", m, err)
		}
		m.integrates = append(m.integrates, requireEntry{integrate, text})
	}
	for _, text := range conflicts {
		name, err := kitspec.ParseConflict(text)
		if err != nil {
			return fmt.Errorf("%s: %w", m, err)
		}
		m.conflicts = append(m.conflicts, conflictEntry{name, text})
	}
	return nil
}

// references resolves the kit references between the members of a session.
type references struct {
	paths model.Paths
	tool  *member
	// members holds the tool, the selected features, then the added ones.
	members  []*member
	selected map[*member]bool
	// installed holds the features that are not selected.
	installed []*member
	// providers holds the members that meet a member's requires.
	providers map[*member][]*member
	// unresolved holds the error of the first requires entry of a member that
	// nothing meets.
	unresolved map[*member]error
}

func newReferences(paths model.Paths, profile model.Profile, selected []model.Extension, installed []model.Extension) (*references, error) {
	tool := &member{name: profile.Name}
	if err := tool.parse(profile.Provides, profile.Requires, profile.Integrates, profile.Conflicts); err != nil {
		return nil, err
	}
	refs := &references{
		paths:      paths,
		tool:       tool,
		members:    []*member{tool},
		selected:   map[*member]bool{},
		providers:  map[*member][]*member{},
		unresolved: map[*member]error{},
	}
	for _, feature := range selected {
		m, err := newFeatureMember(feature)
		if err != nil {
			return nil, err
		}
		refs.members = append(refs.members, m)
		refs.selected[m] = true
	}
	for _, feature := range installed {
		if slices.ContainsFunc(selected, func(s model.Extension) bool { return s.Name == feature.Name }) {
			continue
		}
		m, err := newFeatureMember(feature)
		if err != nil {
			return nil, err
		}
		refs.installed = append(refs.installed, m)
	}
	return refs, nil
}

// resolveRequires finds the provider of every requires entry and adds the
// features that are missing. An entry that several installed features meet
// waits until the others are resolved, as one of those may add a provider. The
// result does not depend on the order of the entries.
func (r *references) resolveRequires() {
	type entry struct {
		member  *member
		require requireEntry
	}
	var open []entry
	add := func(m *member) {
		for _, require := range m.requires {
			open = append(open, entry{m, require})
		}
	}
	for _, m := range r.members {
		add(m)
	}
	for progress := true; progress; {
		progress = false
		pending := open
		open = nil
		clear(r.unresolved)
		for _, e := range pending {
			provider, err := r.resolveRequire(e.member, e.require)
			if err != nil {
				open = append(open, e)
				if r.unresolved[e.member] == nil {
					r.unresolved[e.member] = err
				}
				continue
			}
			progress = true
			if !slices.Contains(r.members, provider) {
				r.members = append(r.members, provider)
				add(provider)
			}
			if !slices.Contains(r.providers[e.member], provider) {
				r.providers[e.member] = append(r.providers[e.member], provider)
			}
		}
	}
}

// resolveRequire returns the member or installed feature that meets one
// requires entry of m.
func (r *references) resolveRequire(m *member, entry requireEntry) (*member, error) {
	providers, unmet := findProviders(r.members, m, entry.Require)
	if len(providers) == 0 && len(unmet) != 0 {
		// Another installed provider cannot help: the session would then have
		// two members that provide the name.
		return nil, fmt.Errorf("%s requires %q, which the session does not satisfy: it has %s%s",
			m, entry.text, strings.Join(unmet, ", "), r.leaveOutHint(m))
	}
	if len(providers) == 0 {
		providers, unmet = findProviders(r.installed, m, entry.Require)
	}
	switch {
	case len(providers) == 1:
		return providers[0], nil
	case len(providers) > 1:
		return nil, fmt.Errorf("%s requires %q, which more than one installed feature provides: %s; %s",
			m, entry.text, strings.Join(memberNames(providers), ", "), chooseProviderHint(memberFeatures(providers)))
	case len(unmet) != 0:
		return nil, fmt.Errorf("%s requires %q, which the installed providers do not satisfy: %s%s",
			m, entry.text, strings.Join(unmet, ", "), r.leaveOutHint(m))
	}
	nobody := "no installed feature provides"
	if m != r.tool {
		nobody = fmt.Sprintf("neither %s nor an installed feature provides", r.tool)
	}
	return nil, fmt.Errorf("%s requires %q, which %s%s%s",
		m, entry.text, nobody, replacedProviderHint(r.paths, entry.Require), r.leaveOutHint(m))
}

// findProviders returns the candidates other than self that satisfy require,
// and describes the ones that provide its name in a version it does not accept.
func findProviders(candidates []*member, self *member, require kitspec.Require) (providers []*member, unmet []string) {
	for _, candidate := range candidates {
		if candidate == self {
			continue
		}
		var rejected []string
		satisfied := false
		for _, provide := range candidate.provides {
			if provide.Name != require.Name {
				continue
			}
			if kitspec.Satisfies(provide.Provide, require) {
				satisfied = true
				break
			}
			rejected = append(rejected, fmt.Sprintf("%s (%s)", candidate.name, provide.text))
		}
		if satisfied {
			providers = append(providers, candidate)
		} else {
			unmet = append(unmet, rejected...)
		}
	}
	return providers, unmet
}

// requiredByTool returns the features that the tool requires, directly or
// through another feature. The tool is part of the result.
func (r *references) requiredByTool() []*member {
	reached := []*member{r.tool}
	for i := 0; i < len(reached); i++ {
		for _, provider := range r.providers[reached[i]] {
			if !slices.Contains(reached, provider) {
				reached = append(reached, provider)
			}
		}
	}
	return reached
}

// requirers returns the members that require the feature m.
func (r *references) requirers(m *member) []*member {
	if m == r.tool {
		return nil
	}
	var requirers []*member
	for _, other := range r.members {
		if slices.Contains(r.providers[other], m) {
			requirers = append(requirers, other)
		}
	}
	return requirers
}

// checkSingleProviders refuses two members that provide the same name.
func (r *references) checkSingleProviders() error {
	type claim struct {
		member *member
		text   string
	}
	owners := map[string]claim{}
	for _, m := range r.members {
		for _, provide := range m.provides {
			if owner, ok := owners[provide.Name]; ok && owner.member != m {
				return fmt.Errorf("%s and %s both provide %q; a session can have only one of them",
					owner.member, m, owner.text)
			}
			owners[provide.Name] = claim{m, provide.text}
		}
	}
	return nil
}

// checkConflicts refuses a member that provides a name another one conflicts
// with.
func (r *references) checkConflicts() error {
	for _, m := range r.members {
		for _, conflict := range m.conflicts {
			if providers, _ := findProviders(r.members, m, kitspec.Require{Name: conflict.name}); len(providers) != 0 {
				return fmt.Errorf("%s conflicts with %q, which %s provides%s",
					r.describe(m), conflict.text, r.describe(providers[0]), r.leaveOutHint(m, providers[0]))
			}
		}
	}
	return nil
}

// checkIntegrates refuses a provider in a version that an integrates entry does
// not accept. A missing one is fine.
func (r *references) checkIntegrates() error {
	for _, m := range r.members {
		for _, entry := range m.integrates {
			providers, unmet := findProviders(r.members, m, entry.Require)
			if len(providers) != 0 || len(unmet) == 0 {
				continue
			}
			named, _ := findProviders(r.members, m, kitspec.Require{Name: entry.Name})
			return fmt.Errorf("%s integrates with %q, which the session does not satisfy: it has %s%s",
				r.describe(m), entry.text, strings.Join(unmet, ", "), r.leaveOutHint(append(named, m)...))
		}
	}
	return nil
}

// describe names m, and for an added feature also what requires it.
func (r *references) describe(m *member) string {
	if requirers := r.requirers(m); len(requirers) != 0 && !r.selected[m] {
		return fmt.Sprintf("%s (required by %s)", m, requirers[0])
	}
	return m.String()
}

// leaveOutHint says which selected features to leave out to be rid of one of
// members. It is empty if that is not up to the selection.
func (r *references) leaveOutHint(members ...*member) string {
	var flags []string
	for _, m := range members {
		// An added feature goes with the one that requires it.
		for m != r.tool && !r.selected[m] {
			requirers := r.requirers(m)
			if len(requirers) != 1 {
				break
			}
			m = requirers[0]
		}
		// A selected feature that is also required would be added again.
		if !r.selected[m] || len(r.requirers(m)) != 0 {
			continue
		}
		if flag := "--features -" + m.name; !slices.Contains(flags, flag) {
			flags = append(flags, flag)
		}
	}
	if len(flags) == 0 {
		return ""
	}
	if len(flags) == 1 {
		return "; leave it out with " + flags[0]
	}
	return "; leave one out with " + strings.Join(flags, " or ")
}

// order sorts members so that each one comes after the ones it requires or
// integrates with, then by priority and name. It refuses a cycle.
func (r *references) order(members []*member) ([]*member, error) {
	needs := make(map[*member][]*member, len(members))
	for _, m := range members {
		needed := slices.Clone(r.providers[m])
		for _, entry := range m.integrates {
			providers, _ := findProviders(members, m, entry.Require)
			needed = append(needed, providers...)
		}
		needs[m] = needed
	}
	left := slices.Clone(members)
	slices.SortFunc(left, func(a *member, b *member) int {
		return cmp.Or(cmp.Compare(a.priority(), b.priority()), cmp.Compare(a.name, b.name))
	})
	waits := func(m *member) bool {
		return slices.ContainsFunc(needs[m], func(needed *member) bool { return slices.Contains(left, needed) })
	}
	ordered := make([]*member, 0, len(members))
	for len(left) != 0 {
		next := slices.IndexFunc(left, func(m *member) bool { return !waits(m) })
		if next < 0 {
			return nil, cycleError(left, needs)
		}
		ordered = append(ordered, left[next])
		left = slices.Delete(left, next, next+1)
	}
	return ordered, nil
}

// cycleError names one cycle among left, whose members all need another one of
// them.
func cycleError(left []*member, needs map[*member][]*member) error {
	path := []*member{left[0]}
	for {
		last := path[len(path)-1]
		next := needs[last][slices.IndexFunc(needs[last], func(m *member) bool { return slices.Contains(left, m) })]
		if start := slices.Index(path, next); start >= 0 {
			var names []string
			for _, m := range append(path[start:], next) {
				names = append(names, m.String())
			}
			return fmt.Errorf("requires and integrates form a cycle: %s", strings.Join(names, " needs "))
		}
		path = append(path, next)
	}
}

func memberFeatures(members []*member) []model.Extension {
	var features []model.Extension
	for _, m := range members {
		if m.feature != nil {
			features = append(features, *m.feature)
		}
	}
	return features
}

func memberNames(members []*member) []string {
	names := make([]string, 0, len(members))
	for _, m := range members {
		names = append(names, m.name)
	}
	return names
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
		feature, err := LoadFeatureExtension(builtin, name)
		if err != nil {
			continue
		}
		original, err := newFeatureMember(feature)
		if err != nil {
			continue
		}
		if providers, _ := findProviders([]*member{original}, nil, require); len(providers) != 0 {
			fmt.Fprintf(&hint, "; the user feature in %s replaces the built-in %q, which provides it", userDir, name)
		}
	}
	return hint.String()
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
