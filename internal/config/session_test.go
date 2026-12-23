// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"enclave/internal/model"
)

func TestDecodeV3SpecReadsKitReferences(t *testing.T) {
	for _, kind := range []string{"mixin", "workload"} {
		doc, err := decodeSpecDocument([]byte("schemaVersion: \"3\"\nkind: "+kind+"\nversion: \"1.4\"\n"+
			"provides: [llm, \"llm-api@2.1\"]\nrequires: [\"git >= 2\"]\nintegrates: [\"node < 24\"]\nconflicts: [podman]\n"+
			"capabilities:\n"+v3RuntimeEntry), "spec.yaml")
		if err != nil {
			t.Fatal(err)
		}
		ext, _ := specToExtension(doc)
		profile := specToProfile(doc)
		for _, got := range [][][]string{
			{ext.Provides, ext.Requires, ext.Integrates, ext.Conflicts},
			{profile.Provides, profile.Requires, profile.Integrates, profile.Conflicts},
		} {
			// The descriptor's version fills in for a missing one only.
			want := [][]string{{"llm@1.4", "llm-api@2.1"}, {"git >= 2"}, {"node < 24"}, {"podman"}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: got %v, want %v", kind, got, want)
			}
		}
	}
}

func TestResolveSession(t *testing.T) {
	features := []model.Extension{
		{Name: "one", Provides: []string{"llm", "llm-api@2.1"}},
		{Name: "two", Provides: []string{"other", "shared"}},
		{Name: "three", Provides: []string{"shared", "side"}},
		{Name: "hidden", Provides: []string{"shared"}, RequiredOnly: true},
		{Name: "old", Provides: []string{"tool@1"}},
		{Name: "new", Provides: []string{"tool@2"}},
		{Name: "lock-a", Provides: []string{"lock"}, RequiredOnly: true},
		{Name: "lock-b", Provides: []string{"lock"}, RequiredOnly: true},
		{Name: "plain"},
		{Name: "key", Secrets: map[string]model.SecretConfig{"key": {EnvVars: []string{"KEY"}}}},
		{Name: "same-id", Secrets: map[string]model.SecretConfig{"key": {EnvVars: []string{"OTHER"}}}},
		{Name: "same-env", Secrets: map[string]model.SecretConfig{"other": {EnvVars: []string{"KEY"}}}},
		{Name: "tool-env", Secrets: map[string]model.SecretConfig{"mine": {EnvVars: []string{"TOOL_KEY"}}}},
	}
	for name, tc := range map[string]struct {
		requires []string
		selected []string
		want     []string
		err      string
	}{
		"none":                            {nil, nil, nil, ""},
		"selection only":                  {nil, []string{"plain", "one"}, []string{"one", "plain"}, ""},
		"by name":                         {[]string{"other", "llm"}, nil, []string{"one", "two"}, ""},
		"added to the selection":          {[]string{"llm"}, []string{"plain"}, []string{"one", "plain"}, ""},
		"one feature twice":               {[]string{"llm", "llm-api"}, nil, []string{"one"}, ""},
		"constraint met":                  {[]string{"llm-api >= 2.0"}, nil, []string{"one"}, ""},
		"constraint unmet":                {[]string{"llm-api >= 3"}, nil, nil, "installed providers do not satisfy: one (llm-api@2.1)"},
		"unversioned provider":            {[]string{"llm >= 1"}, nil, nil, "do not satisfy"},
		"constraint decides":              {[]string{"tool >= 2"}, nil, []string{"new"}, ""},
		"no provider":                     {[]string{"missing"}, nil, nil, "no installed feature provides"},
		"feature name is not a provide":   {[]string{"plain"}, nil, nil, "no installed feature provides"},
		"several installed":               {[]string{"shared"}, nil, nil, "provides: two, three, hidden; select one with --features +two or --features +three"},
		"several, none selectable":        {[]string{"lock"}, nil, nil, "remove all but one"},
		"selected one wins":               {[]string{"shared"}, []string{"three"}, []string{"three"}, ""},
		"selected one in a wrong version": {[]string{"tool >= 2"}, []string{"old"}, nil, "session does not satisfy: it has old (tool@1)"},
		"two selected providers":          {nil, []string{"two", "three"}, nil, `feature "two" and feature "three" both provide "shared"`},
		"added one repeats a name":        {[]string{"side"}, []string{"two"}, nil, `feature "two" and feature "three" both provide "shared"`},
		"malformed":                       {[]string{"llm >="}, nil, nil, "requires entry"},
		"credential id twice":             {nil, []string{"key", "same-id"}, nil, `secret "key" is declared by both feature "key" and feature "same-id"`},
		"variable twice":                  {nil, []string{"key", "same-env"}, nil, `env var "KEY" is declared by both feature "key" and feature "same-env"`},
		"variable of the tool":            {nil, []string{"tool-env"}, nil, `env var "TOOL_KEY" is declared by both tool "demo" and feature "tool-env"`},
	} {
		t.Run(name, func(t *testing.T) {
			var selected []model.Extension
			for _, wanted := range tc.selected {
				for _, feature := range features {
					if feature.Name == wanted {
						selected = append(selected, feature)
					}
				}
			}
			profile := model.Profile{
				Name:     "demo",
				Requires: tc.requires,
				Secrets:  map[string]model.SecretConfig{"tool-key": {EnvVars: []string{"TOOL_KEY"}}},
			}
			got, err := resolveSession(model.Paths{}, profile, selected, features)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("want error containing %q, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if names := extensionNames(got.Features); !slices.Equal(names, tc.want) {
				t.Fatalf("got %v, want %v", names, tc.want)
			}
		})
	}
}

func extensionNames(features []model.Extension) []string {
	var names []string
	for _, feature := range features {
		names = append(names, feature.Name)
	}
	return names
}

// References between all members of a session. "demo" is the tool.
func TestResolveSessionReferences(t *testing.T) {
	feature := func(name string, priority int, edit func(*model.Extension)) model.Extension {
		f := model.Extension{Name: name, Priority: priority}
		edit(&f)
		return f
	}
	provides := func(entries ...string) func(*model.Extension) {
		return func(f *model.Extension) { f.Provides = entries }
	}
	features := []model.Extension{
		feature("key", 100, provides("key@2")),
		feature("sdk", 50, func(f *model.Extension) { f.Provides, f.Requires = []string{"sdk"}, []string{"key"} }),
		feature("app", 10, func(f *model.Extension) { f.Provides, f.Requires = []string{"app"}, []string{"sdk"} }),
		feature("early", 1, func(f *model.Extension) { f.Integrates = []string{"key >= 2"} }),
		feature("outdated", 1, func(f *model.Extension) { f.Integrates = []string{"key < 2"} }),
		feature("no-key", 60, func(f *model.Extension) { f.Conflicts = []string{"key"} }),
		feature("lonely", 60, func(f *model.Extension) { f.Provides, f.Conflicts = []string{"lonely"}, []string{"lonely"} }),
		feature("narcissist", 60, func(f *model.Extension) { f.Provides, f.Requires = []string{"mirror"}, []string{"mirror"} }),
		feature("needs-missing", 60, func(f *model.Extension) { f.Requires = []string{"missing"} }),
		feature("needs-old-key", 60, func(f *model.Extension) { f.Requires = []string{"key < 2"} }),
		feature("ping", 60, func(f *model.Extension) { f.Provides, f.Requires = []string{"ping"}, []string{"pong"} }),
		feature("pong", 60, func(f *model.Extension) { f.Provides, f.Integrates = []string{"pong"}, []string{"ping"} }),
		feature("behind-cycle", 1, func(f *model.Extension) { f.Requires = []string{"ping"} }),
		feature("either-a", 60, provides("either", "extra")),
		feature("either-b", 60, provides("either")),
		feature("plugin", 1, func(f *model.Extension) { f.Provides, f.Requires = []string{"plugin"}, []string{"tool-api"} }),
		feature("same-as-tool", 60, provides("tool-api")),
	}
	for name, tc := range map[string]struct {
		tool     model.Profile
		selected string
		want     string
		err      string
	}{
		"chain of the tool":        {model.Profile{Requires: []string{"app"}}, "", "key sdk app", ""},
		"chain of a feature":       {model.Profile{}, "app", "key sdk app", ""},
		"shared by two":            {model.Profile{Requires: []string{"key"}}, "sdk", "key sdk", ""},
		"feature without provides": {model.Profile{}, "early", "early", ""},

		"integrates orders":           {model.Profile{}, "early key", "key early", ""},
		"integrates unmet":            {model.Profile{}, "outdated key", "", `feature "outdated" integrates with "key < 2", which the session does not satisfy: it has key (key@2); leave one out with --features -key or --features -outdated`},
		"integrates unmet, added":     {model.Profile{Requires: []string{"key"}}, "outdated", "", "leave it out with --features -outdated"},
		"integrates absent":           {model.Profile{}, "outdated", "outdated", ""},
		"tool integrates, not met":    {model.Profile{Integrates: []string{"key > 2"}}, "key", "", `tool "demo" integrates with "key > 2"`},
		"tool integrates, never adds": {model.Profile{Integrates: []string{"key"}}, "", "", ""},

		"conflict of two selected":     {model.Profile{}, "key no-key", "", `feature "no-key" conflicts with "key", which feature "key" provides; leave one out with --features -no-key or --features -key`},
		"conflict with an added one":   {model.Profile{}, "no-key sdk", "", `which feature "key" (required by feature "sdk") provides; leave one out with --features -no-key or --features -sdk`},
		"conflict with the tool's own": {model.Profile{Requires: []string{"key"}}, "no-key", "", `which feature "key" (required by tool "demo") provides; leave it out with --features -no-key`},
		"required and selected":        {model.Profile{Requires: []string{"key"}}, "no-key key", "", `which feature "key" provides; leave it out with --features -no-key`},
		"tool conflicts":               {model.Profile{Conflicts: []string{"key"}}, "key", "", `tool "demo" conflicts with "key", which feature "key" provides; leave it out with --features -key`},
		"conflicts with a tool":        {model.Profile{Provides: []string{"key"}}, "no-key", "", `which tool "demo" provides; leave it out with --features -no-key`},
		"nothing to leave out":         {model.Profile{Requires: []string{"key"}, Conflicts: []string{"key"}}, "", "", `provides$`},
		"conflict with an own name":    {model.Profile{}, "lonely", "lonely", ""},

		"own name does not count":    {model.Profile{}, "narcissist", "", `neither tool "demo" nor an installed feature provides; leave it out with --features -narcissist`},
		"missing, for a feature":     {model.Profile{}, "needs-missing", "", `feature "needs-missing" requires "missing"`},
		"wrong version, for feature": {model.Profile{}, "needs-old-key", "", "installed providers do not satisfy: key (key@2); leave it out with --features -needs-old-key"},

		"cycle":                 {model.Profile{}, "ping", "", `form a cycle: feature "ping" needs feature "pong" needs feature "ping"$`},
		"cycle behind a member": {model.Profile{}, "behind-cycle", "", `form a cycle: feature "ping" needs feature "pong" needs feature "ping"$`},
		"cycle with the tool":   {model.Profile{Provides: []string{"tool-api"}, Requires: []string{"plugin"}}, "", "", `tool "demo" needs feature "plugin" needs tool "demo"$`},

		"decided by a later entry": {model.Profile{Requires: []string{"either", "extra"}}, "", "either-a", ""},
		"undecided":                {model.Profile{Requires: []string{"either"}}, "", "", "more than one installed feature provides"},

		"tool provides":              {model.Profile{Provides: []string{"tool-api"}}, "plugin", "plugin", ""},
		"order through the tool":     {model.Profile{Provides: []string{"tool-api"}, Requires: []string{"key"}}, "plugin", "key plugin", ""},
		"tool and feature, one name": {model.Profile{Provides: []string{"tool-api"}}, "same-as-tool", "", `tool "demo" and feature "same-as-tool" both provide "tool-api"`},
	} {
		t.Run(name, func(t *testing.T) {
			var selected []model.Extension
			for _, f := range features {
				if slices.Contains(strings.Fields(tc.selected), f.Name) {
					selected = append(selected, f)
				}
			}
			tc.tool.Name = "demo"
			session, err := resolveSession(model.Paths{}, tc.tool, selected, features)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error()+"$", tc.err) {
					t.Fatalf("want error containing %q, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(extensionNames(session.Features), " "); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestToolSecretsFollowRequiredFeatures(t *testing.T) {
	features := []model.Extension{
		{Name: "sdk", Provides: []string{"sdk"}, Requires: []string{"key"}},
		{Name: "key", Provides: []string{"key"}, Secrets: map[string]model.SecretConfig{"key": {EnvVars: []string{"KEY"}}}},
	}
	for requires, want := range map[string]int{"sdk": 1, "": 0} {
		profile := model.Profile{Name: "demo", Requires: strings.Fields(requires)}
		session, err := resolveSession(model.Paths{}, profile, features[:1], features)
		if err != nil {
			t.Fatal(err)
		}
		if len(session.Features) != 2 || len(session.ToolSecrets()) != want || session.RequiredBy("key") != `feature "sdk"` {
			t.Fatalf("requires %q: features %v, tool credentials %v, required by %s",
				requires, extensionNames(session.Features), session.ToolSecrets(), session.RequiredBy("key"))
		}
	}
}

func TestToolSecretsLeavesOutSelectedFeatures(t *testing.T) {
	secret := func(id string) map[string]model.SecretConfig {
		return map[string]model.SecretConfig{id: {EnvVars: []string{strings.ToUpper(id)}}}
	}
	features := []model.Extension{
		{Name: "extra", Secrets: secret("extra")},
		{Name: "llm", Provides: []string{"llm"}, Secrets: secret("llm")},
	}
	profile := model.Profile{Name: "demo", Requires: []string{"llm"}, Secrets: secret("own")}
	for _, selected := range [][]model.Extension{features[:1], features} {
		session, err := resolveSession(model.Paths{}, profile, selected, features)
		if err != nil {
			t.Fatal(err)
		}
		if got := model.SecretEnvVars(session.ToolSecrets()); !slices.Equal(got, []string{"LLM", "OWN"}) {
			t.Fatalf("tool credentials = %v", got)
		}
	}
	if len(profile.Secrets) != 1 {
		t.Fatalf("the profile was changed: %v", profile.Secrets)
	}
}

// Without the session's selection, a provider that is enabled by default wins,
// and conflicts among the default features are not this caller's concern.
func TestRequiredFeaturesAssumesTheDefaultSelection(t *testing.T) {
	paths := model.Paths{FeaturesDir: t.TempDir()}
	writeSpec(t, paths.FeaturesDir, "llm", strings.Replace(llmFeatureSpec, "      name: llm\n", "      name: llm\n      selectable: false\n", 1))
	profile := model.Profile{Name: "demo", Requires: []string{"llm"}}
	check := func(want ...string) {
		t.Helper()
		required, err := RequiredFeatures(paths, profile)
		if err != nil {
			t.Fatal(err)
		}
		if names := extensionNames(required); !slices.Equal(names, want) {
			t.Fatalf("required = %v, want %v", names, want)
		}
	}
	check("llm")
	writeSpec(t, paths.FeaturesDir, "mine", strings.Replace(llmFeatureSpec, "name: llm\n", "name: mine\n", 1))
	writeSpec(t, paths.FeaturesDir, "same-key", "schemaVersion: \"1\"\nkind: mixin\nname: same-key\ncredentials:\n  sources:\n    llm-key: { env: [LLM_KEY] }\n")
	check("mine")
	// Unlike a session, it does not refuse default features that fail for
	// reasons of their own.
	writeSpec(t, paths.FeaturesDir, "broken", strings.Replace(strings.Replace(llmFeatureSpec, "provides: [llm]", "requires: [missing]\nconflicts: [llm]", 1), "name: llm\n", "name: broken\n", 1))
	check("mine")
	writeSpec(t, paths.FeaturesDir, "mine", strings.Replace(strings.Replace(llmFeatureSpec, "provides: [llm]", "provides: [llm]\nrequires: [base]", 1), "name: llm\n", "name: mine\n", 1))
	if _, err := RequiredFeatures(paths, profile); err == nil || !strings.Contains(err.Error(), `feature "mine" requires "base"`) {
		t.Fatalf("want the requirement of a required feature reported, got %v", err)
	}
	writeSpec(t, paths.FeaturesDir, "base", strings.Replace(strings.Replace(llmFeatureSpec, "provides: [llm]", "provides: [base]", 1), "name: llm\n", "name: base\n", 1))
	check("base", "mine")
}

func TestMissingProviderNamesTheReplacingUserFeature(t *testing.T) {
	paths := model.Paths{ToolsDir: t.TempDir(), FeaturesDir: t.TempDir(), UserFeaturesDir: t.TempDir()}
	writeSpec(t, paths.FeaturesDir, "llm", llmFeatureSpec)
	profile := model.Profile{Name: "demo", Requires: []string{"llm"}}
	if _, err := ResolveSession(paths, profile, nil); err != nil {
		t.Fatal(err)
	}
	writeSpec(t, paths.UserFeaturesDir, "llm", "schemaVersion: \"1\"\nkind: mixin\nname: llm\n")
	_, err := ResolveSession(paths, profile, nil)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(paths.UserFeaturesDir, "llm")) {
		t.Fatalf("want the replacing directory named, got %v", err)
	}
}

func TestSelectableIsReadFromTheSpec(t *testing.T) {
	paths := model.Paths{FeaturesDir: t.TempDir()}
	spec := func(extra string) string {
		return strings.Replace(llmFeatureSpec, "      name: llm\n", "      name: llm\n"+extra, 1)
	}
	for name, tc := range map[string]struct {
		spec       string
		selectable bool
		enabled    bool
		err        string
	}{
		"default":                {spec(""), true, true, ""},
		"true":                   {spec("      selectable: true\n"), true, true, ""},
		"false":                  {spec("      selectable: false\n"), false, false, ""},
		"false, on by default":   {spec("      selectable: false\n      defaultEnabled: true\n"), false, false, "cannot be combined"},
		"false without provides": {strings.Replace(spec("      selectable: false\n"), "provides: [llm]\n", "", 1), false, false, "needs provides"},
		"false in v1":            {"schemaVersion: \"1\"\nkind: mixin\nname: llm\nselectable: false\n", false, false, "needs provides"},
	} {
		t.Run(name, func(t *testing.T) {
			writeSpec(t, paths.FeaturesDir, "llm", tc.spec)
			feature, err := LoadFeatureExtension(paths, "llm")
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("want error containing %q, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := len(SelectableFeatures([]model.Extension{feature})) == 1; got != tc.selectable || feature.DefaultEnabled != tc.enabled {
				t.Fatalf("selectable = %v, enabled = %v", got, feature.DefaultEnabled)
			}
		})
	}
}

func writeSpec(t *testing.T, root string, name string, spec string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name, SpecFilename), []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}
}

const (
	llmFeatureSpec = "schemaVersion: \"3\"\nkind: mixin\nprovides: [llm]\ncapabilities:\n" +
		"  - type: org.eclipse.enclave/runtime@1\n    config:\n      name: llm\n" + llmCredential
	llmCredential = "  - type: com.docker.sandbox/credential@1\n    optional: true\n    config:\n" +
		"      service: llm-key\n      phase: runtime\n      apiKey:\n        name: LLM_KEY\n        proxyManaged: true\n" +
		"        inject: [{ domain: llm.example.com, header: x-key }]\n" +
		"  - type: com.docker.sandbox/network-policy@1\n    config: { runtime: { allow: [llm.example.com] } }\n"
	llmToolSpec = "schemaVersion: \"3\"\nkind: workload\n%scapabilities:\n" +
		"  - type: org.eclipse.enclave/runtime@1\n    config:\n      name: demo\n" +
		"      providers:\n        - name: llm\n          credentials: [llm-key]\n%s"
)

func TestProviderValidationSeesRequiredFeatureCredentials(t *testing.T) {
	ownKey := strings.Replace(llmCredential, "LLM_KEY", "OTHER_KEY", 1)
	for name, tc := range map[string]struct {
		requires, credentials, feature string
		loadErr, sessionErr            string
	}{
		"required feature declares it": {"requires: [llm]\n", "", llmFeatureSpec, "", ""},
		"not required":                 {"", "", llmFeatureSpec, `credential secret "llm-key" is not declared`, ""},
		"provider missing":             {"requires: [llm]\n", "", "", "", "no installed feature provides"},
		"declared twice":               {"requires: [llm]\n", ownKey, llmFeatureSpec, "", `declared by both tool "demo" and feature "llm"`},
		"required feature lacks it":    {"requires: [llm]\n", "", strings.Replace(llmFeatureSpec, "service: llm-key", "service: other", 1), "", `provider "llm" names credential "llm-key"`},
	} {
		t.Run(name, func(t *testing.T) {
			paths := model.Paths{ToolsDir: t.TempDir(), FeaturesDir: t.TempDir()}
			writeSpec(t, paths.ToolsDir, "demo", strings.Replace(strings.Replace(llmToolSpec, "%s", tc.requires, 1), "%s", tc.credentials, 1))
			if tc.feature != "" {
				writeSpec(t, paths.FeaturesDir, "llm", tc.feature)
			}
			profile, err := LoadProfile(paths, "demo")
			if err == nil && tc.loadErr == "" {
				_, err = ResolveSession(paths, profile, nil)
			} else if tc.loadErr == "" {
				t.Fatalf("loading the tool failed: %v", err)
			}
			if want := tc.loadErr + tc.sessionErr; want != "" {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("want error containing %q, got %v", want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(profile.Secrets) != 0 || !reflect.DeepEqual(profile.Providers[0].CredentialSecrets, []string{"llm-key"}) {
				t.Fatalf("unexpected profile: %+v", profile)
			}
		})
	}
}

// The tools gave their provider API keys and hosts to the provider features.
// Together with the features they require they must declare what their v1
// originals did.
func TestRequiredProviderFeaturesRestoreTheV1Declarations(t *testing.T) {
	builtin := model.Paths{ToolsDir: builtinSpecKinds[0].root, FeaturesDir: builtinSpecKinds[1].root}
	legacy := model.Paths{ToolsDir: builtinSpecKinds[0].legacy, FeaturesDir: builtinSpecKinds[1].legacy}
	for name, want := range requireProviders {
		t.Run(name, func(t *testing.T) {
			current, err := LoadProfile(builtin, name)
			if err != nil {
				t.Fatal(err)
			}
			previous, err := LoadProfile(legacy, name)
			if err != nil {
				t.Fatal(err)
			}
			session, err := ResolveSession(builtin, current, nil)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, feature := range session.Features {
				names = append(names, feature.Name)
				secret := providerFeatures[feature.Name]
				if feature.DefaultEnabled || !feature.RequiredOnly {
					t.Fatalf("feature %s can be selected", feature.Name)
				}
				if _, ok := current.Secrets[secret]; ok {
					t.Fatalf("the tool still declares %s", secret)
				}
				if _, ok := feature.Secrets[secret]; !ok || len(feature.Secrets) != 1 {
					t.Fatalf("feature %s should declare %s alone: %+v", feature.Name, secret, feature.Secrets)
				}
				if len(feature.AllowedDomains) != 0 || len(feature.EnvVariables) != 0 || len(feature.AptPackages) != 0 {
					t.Fatalf("the feature declares more than the credential: %+v", feature)
				}
			}
			if !reflect.DeepEqual(names, want) {
				t.Fatalf("required features = %v, want %v", names, want)
			}
			if merged := session.ToolSecrets(); !reflect.DeepEqual(merged, previous.Secrets) {
				t.Fatalf("session secrets differ:\n got %+v\nwant %+v", merged, previous.Secrets)
			}
			current.Secrets, previous.Secrets, current.Requires = nil, nil, nil
			if !reflect.DeepEqual(current, previous) {
				t.Fatalf("profile differs beyond its secrets:\n got %+v\nwant %+v", current, previous)
			}
		})
	}
}

const mixinRuntime = `schemaVersion: "3"
kind: mixin
capabilities:
  - type: org.eclipse.enclave/runtime@1
    config:
      name: quillriver
`

const apiKeyCredential = `  - type: com.docker.sandbox/credential@1
    optional: true
    config:
      service: quillriver-key
      phase: [runtime]
      apiKey:
        name: QUILLRIVER_TOKEN
        proxyManaged: true
`

const apiKeyInject = `        inject:
          - {domain: api.example.com, header: x-quill, format: "Bearer %s"}
          - {domain: upload.example.com, header: x-quill, format: "Bearer %s"}
`

const apiKeyPolicy = `  - type: com.docker.sandbox/network-policy@1
    config:
      runtime:
        allow: [upload.example.com, api.example.com]
`

const apiKeyMixin = mixinRuntime + apiKeyCredential + apiKeyInject + apiKeyPolicy

func TestAPIKeyCredentialBindsFromSpec(t *testing.T) {
	paths := model.Paths{FeaturesDir: t.TempDir()}
	writeSpec(t, paths.FeaturesDir, "quillriver", apiKeyMixin)
	ext, err := loadSpecExtension(paths, "quillriver", KindMixin)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]model.SecretConfig{
		"quillriver-key": releasedKey("QUILLRIVER_TOKEN", "x-quill", "api.example.com", "upload.example.com"),
	}
	if !reflect.DeepEqual(ext.Secrets, want) || len(ext.AllowedDomains) != 0 {
		t.Fatalf("got secrets %+v and allowed domains %v, want %+v and no extra domains", ext.Secrets, ext.AllowedDomains, want)
	}
}

func releasedKey(env string, header string, hosts ...string) model.SecretConfig {
	return model.SecretConfig{EnvVars: []string{env}, Release: &model.SecretReleaseConfig{
		HTTP: &model.HTTPSecretReleaseConfig{Hosts: hosts, Header: header, Format: "Bearer %s"},
	}}
}

// otherCredential shares a host with apiKeyCredential, which must keep it.
const otherCredential = `  - type: com.docker.sandbox/credential@1
    optional: true
    config:
      service: other-key
      phase: runtime
      apiKey:
        name: OTHER_TOKEN
        proxyManaged: true
        inject:
          - {domain: api.example.com, header: x-other, format: "Bearer %s"}
          - {domain: "*.Example.net", header: x-other, format: "Bearer %s"}
`

const widePolicy = `  - type: com.docker.sandbox/network-policy@1
    config:
      runtime:
        allow: [upload.example.com, api.example.com, "*.Example.net", docs.example.org, "*.cdn.example.org"]
        deny: [telemetry.example.com, "*.ads.example.com"]
`

// API keys next to a login token, on a feature and on a tool.
func TestSeveralCredentialsBindFromOneSpec(t *testing.T) {
	const loginToken = `  - type: org.eclipse.enclave/credential-binding@1
    config: {service: login-token, apiKey: false}
  - type: com.docker.sandbox/credential@1
    optional: true
    config:
      service: login-token
      phase: runtime
      apiKey:
        name: LOGIN_TOKEN
        proxyManaged: true
        inject: [{domain: api.example.com, header: x-login, format: "Bearer %s"}]
`
	spec := mixinRuntime + loginToken + apiKeyCredential + apiKeyInject + otherCredential + widePolicy
	paths := model.Paths{FeaturesDir: t.TempDir(), ToolsDir: t.TempDir()}
	writeSpec(t, paths.FeaturesDir, "quillriver", spec)
	writeSpec(t, paths.ToolsDir, "quillriver", strings.Replace(spec, "kind: mixin", "kind: workload", 1))
	ext, err := loadSpecExtension(paths, "quillriver", KindMixin)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := LoadProfile(paths, "quillriver")
	if err != nil {
		t.Fatal(err)
	}
	summary, err := SummarizeSpecDir(filepath.Join(paths.FeaturesDir, "quillriver"))
	if err != nil {
		t.Fatal(err)
	}

	login := releasedKey("LOGIN_TOKEN", "x-login", "api.example.com")
	login.APIKey = new(bool)
	secrets := map[string]model.SecretConfig{
		"login-token":    login,
		"quillriver-key": releasedKey("QUILLRIVER_TOKEN", "x-quill", "api.example.com", "upload.example.com"),
		"other-key":      releasedKey("OTHER_TOKEN", "x-other", "*.example.net", "api.example.com"),
	}
	allowed := []string{"docs.example.org", "*.cdn.example.org"}
	denied := []string{"telemetry.example.com", "*.ads.example.com"}
	for name, got := range map[string][]any{
		"feature": {ext.Secrets, ext.AllowedDomains, ext.DeniedDomains},
		"tool":    {profile.Secrets, profile.AllowedDomains, profile.DeniedDomains},
	} {
		if want := []any{secrets, allowed, denied}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}
	if !reflect.DeepEqual(summary.AllowedDomains, allowed) || !reflect.DeepEqual(summary.DeniedDomains, denied) || len(summary.CredentialSources) != 3 {
		t.Errorf("installer summary = %+v", summary)
	}
}

func TestNetworkPolicyWithoutCredential(t *testing.T) {
	for name, tc := range map[string]struct {
		config string
		want   *specNetwork
	}{
		"allow and deny": {"{runtime: {allow: [a.example.com], deny: [b.example.com]}}",
			&specNetwork{AllowedDomains: []string{"a.example.com"}, DeniedDomains: []string{"b.example.com"}}},
		"deny only":  {"{runtime: {deny: [b.example.com]}}", &specNetwork{DeniedDomains: []string{"b.example.com"}}},
		"no rules":   {"{runtime: {}}", nil},
		"no runtime": {"{}", nil},
	} {
		t.Run(name, func(t *testing.T) {
			doc, err := decodeSpecDocument([]byte(mixinRuntime+
				"  - type: com.docker.sandbox/network-policy@1\n    config: "+tc.config+"\n"), SpecFilename)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(doc.Network, tc.want) || doc.Credentials != nil {
				t.Fatalf("network = %+v, want %+v; credentials = %+v", doc.Network, tc.want, doc.Credentials)
			}
		})
	}
}

func TestAPIKeyCredentialRejectsUnmappedFields(t *testing.T) {
	for _, tc := range []struct{ name, from, to, want string }{
		{"required", "optional: true", "optional: false", `credential@1 "quillriver-key" requires optional: true`},
		{"oauth", "phase: [runtime]", "phase: runtime\n      oauth: {}", `credential@1 "quillriver-key": oauth`},
		{"unknown", "phase: [runtime]", "phase: runtime\n      unexpected: true", "unexpected"},
		{"inject only", "name: QUILLRIVER_TOKEN", "", "apiKey.name is required"},
		{"unmanaged", "proxyManaged: true", "proxyManaged: false", "apiKey.proxyManaged must be true"},
		{"no inject", apiKeyInject, "", "at least one apiKey.inject rule"},
		{"install", apiKeyCredential + apiKeyInject, strings.Replace(apiKeyCredential, "[runtime]", "install", 1), "only phase runtime"},
		{"both phases", "phase: [runtime]", "phase: [install, runtime]", "missing from network-policy@1 install.allow"},
		{"header", "header: x-quill", "header: other", "same non-empty header"},
		{"format", "Bearer %s", "Token %s", "same format"},
		{"scheme", "header: x-quill", "scheme: basic", "scheme and username"},
		{"username", "header: x-quill", "username: user", "scheme and username"},
		{"missing host", "allow: [upload.example.com, ", "allow: [", "missing from network-policy@1 runtime.allow"},
		{"only a wildcard covers the host", "allow: [upload.example.com, api.example.com]", `allow: ["*.example.com"]`,
			"missing from network-policy@1 runtime.allow"},
		{"no policy", apiKeyPolicy, "", "missing from network-policy@1 runtime.allow"},
		{"install policy", "runtime:\n", "install: {allow: [example.org]}\n      runtime:\n", "network-policy@1: install is not supported"},
		{"optional policy", "network-policy@1", "network-policy@1\n    optional: true", "network-policy@1 requires optional: false"},
		{"runtime allowedDomains", "name: quillriver", "name: quillriver\n      network: {allowedDomains: [example.org]}", "network-policy@1"},
		{"runtime deniedDomains", "name: quillriver", "name: quillriver\n      network: {deniedDomains: []}", "network-policy@1"},
		{"runtime serviceAuth", "name: quillriver",
			"name: quillriver\n      network: {serviceAuth: {other: {headerName: a}}}", "network does not belong in the org.eclipse.enclave/runtime@1 config"},
		{"runtime serviceDomains", "name: quillriver",
			"name: quillriver\n      network: {serviceDomains: {example.org: other}}", "apiKey.inject of its com.docker.sandbox/credential@1"},
		{"runtime network without a value", "name: quillriver", "name: quillriver\n      network:", "network does not belong"},
		{"runtime credentials", "name: quillriver", "name: quillriver\n      credentials: {sources: {other: {env: [A]}}}",
			"credentials does not belong in the org.eclipse.enclave/runtime@1 config: declare each credential with com.docker.sandbox/credential@1"},
		{"runtime credentials without a value", "name: quillriver", "name: quillriver\n      credentials:", "org.eclipse.enclave/credential-binding@1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := strings.Replace(apiKeyMixin, tc.from, tc.to, 1)
			if spec == apiKeyMixin {
				t.Fatal("the case changes nothing")
			}
			if _, err := decodeSpecDocument([]byte(spec), SpecFilename); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestV3HostsThatEnclaveCannotLimitAreRefused(t *testing.T) {
	for _, host := range []string{"*", "**", "api.example.com:443", "*.example.com:443", "**.example.com", "*.com", "https://example.com"} {
		quoted := strconv.Quote(host)
		for name, spec := range map[string]string{
			"runtime.allow entry ": strings.Replace(apiKeyMixin, "allow: [", "allow: ["+quoted+", ", 1),
			"runtime.deny entry ":  strings.Replace(apiKeyMixin, "allow: [", "deny: ["+quoted+"]\n        allow: [", 1),
			// Listed in both places, as the reader wants it.
			"apiKey.inject domain ": strings.ReplaceAll(apiKeyMixin, "upload.example.com", quoted),
		} {
			if _, err := decodeSpecDocument([]byte(spec), SpecFilename); err == nil || !strings.Contains(err.Error(), name+quoted+" is not supported") {
				t.Errorf("%s%s: got %v", name, quoted, err)
			}
		}
	}
}

func TestOneEnvironmentVariablePerCredential(t *testing.T) {
	paths := model.Paths{FeaturesDir: t.TempDir()}
	writeSpec(t, paths.FeaturesDir, "quillriver", mixinRuntime+apiKeyCredential+apiKeyInject+
		strings.Replace(otherCredential, "OTHER_TOKEN", "QUILLRIVER_TOKEN", 1)+widePolicy)
	if _, err := LoadFeatureExtension(paths, "quillriver"); err == nil || !strings.Contains(err.Error(), "already declared by") {
		t.Fatalf("got %v", err)
	}
}

func TestConfigHasNoProviderLiterals(t *testing.T) {
	provider := regexp.MustCompile(`(?i)anthropic|openai|gemini|googleapis`)
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if provider.MatchString(line) {
				t.Errorf("%s:%d: provider literal: %s", path, i+1, line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
