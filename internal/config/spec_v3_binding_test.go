// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"reflect"
	"strings"
	"testing"

	"enclave/internal/model"
)

const hostVariableEntry = "  - type: org.eclipse.enclave/host-variable@1\n    config: {name: quill-host, env: [QUILL_HOST, QUILL_URL]}\n"

func bindingEntry(fields string) string {
	return "  - type: org.eclipse.enclave/credential-binding@1\n    config: {service: quillriver-key" + fields + "}\n"
}

// Every field of a binding must load to what its v1 spelling loads to, on a
// feature and on a tool.
func TestCredentialBindingLoadsLikeV1(t *testing.T) {
	const v1 = `schemaVersion: "1"
kind: mixin
name: quillriver
credentials:
  sources:
    quillriver-key: {%source}
%host
network:
  serviceAuth:
    quillriver-key: {headerName: x-quill, valueFormat: "Bearer %s", hosts: [upload.example.com, api.example.com]%auth}
`
	const env = "env: [QUILLRIVER_TOKEN]"
	for name, tc := range map[string]struct{ entries, source, auth, host string }{
		"no binding":           {"", env, "", ""},
		"empty":                {bindingEntry(""), env, "", ""},
		"env in order":         {bindingEntry(", env: [FIRST, QUILLRIVER_TOKEN]"), "env: [FIRST, QUILLRIVER_TOKEN]", "", ""},
		"file":                 {bindingEntry(", file: {path: ~/key}"), env + ", file: {path: ~/key}", "", ""},
		"file with a parser":   {bindingEntry(`, file: {path: ~/key, parser: "json:a.b"}`), env + `, file: {path: ~/key, parser: "json:a.b"}`, "", ""},
		"priority":             {bindingEntry(", file: {path: ~/key}, priority: file-first"), env + ", file: {path: ~/key}, priority: file-first", "", ""},
		"login token":          {bindingEntry(", apiKey: false"), env + ", apiKey: false", "", ""},
		"explicit API key":     {bindingEntry(", apiKey: true"), env + ", apiKey: true", "", ""},
		"placeholder":          {bindingEntry(", placeholder: {prefix: a_, suffix: _z, random: {encoding: hex, length: 48}}"), env + ", placeholder: {prefix: a_, suffix: _z, random: {encoding: hex, length: 48}}", "", ""},
		"required prefix":      {bindingEntry(`, requiredValuePrefix: "at-"`), env, `, requiredValuePrefix: "at-"`, ""},
		"host variable":        {bindingEntry(", hostsFrom: quill-host") + hostVariableEntry, env, ", hostsFromCredential: quill-host", "quill-host: {env: [QUILL_HOST, QUILL_URL], apiKey: false}"},
		"host variable before": {hostVariableEntry + bindingEntry(", hostsFrom: quill-host"), env, ", hostsFromCredential: quill-host", "quill-host: {env: [QUILL_HOST, QUILL_URL], apiKey: false}"},
	} {
		t.Run(name, func(t *testing.T) {
			previous := strings.NewReplacer("%source", tc.source, "%host", "    "+tc.host, "%auth", tc.auth).Replace(v1)
			// The binding stands before the credential it refers to.
			current := strings.Replace(apiKeyMixin, apiKeyCredential, tc.entries+apiKeyCredential, 1)
			var secrets []map[string]model.SecretConfig
			for _, spec := range []string{previous, current} {
				tool := strings.NewReplacer(`"1"`+"\nkind: mixin", `"1"`+"\nkind: sandbox", "kind: mixin", "kind: workload").Replace(spec)
				paths := model.Paths{FeaturesDir: t.TempDir(), ToolsDir: t.TempDir()}
				writeSpec(t, paths.FeaturesDir, "quillriver", spec)
				writeSpec(t, paths.ToolsDir, "quillriver", tool)
				feature, err := LoadFeatureExtension(paths, "quillriver")
				if err != nil {
					t.Fatal(err)
				}
				profile, err := LoadProfile(paths, "quillriver")
				if err != nil {
					t.Fatal(err)
				}
				secrets = append(secrets, feature.Secrets, profile.Secrets)
			}
			for _, got := range secrets[1:] {
				if !reflect.DeepEqual(got, secrets[0]) {
					t.Fatalf("got %+v, want %+v", got, secrets[0])
				}
			}
		})
	}
}

func TestCredentialBindingRefuses(t *testing.T) {
	host := func(config string) string {
		return bindingEntry(", hostsFrom: quill-host") + "  - type: org.eclipse.enclave/host-variable@1\n    config: " + config + "\n"
	}
	for name, tc := range map[string]struct{ entries, want string }{
		"other service": {"  - type: org.eclipse.enclave/credential-binding@1\n    config: {service: typo-key}\n",
			`credential-binding@1 "typo-key": no credential@1 declares this service`},
		"no service": {"  - type: org.eclipse.enclave/credential-binding@1\n    config: {apiKey: false}\n",
			`credential-binding@1 "": no credential@1 declares this service`},
		"twice":              {bindingEntry("") + bindingEntry(", apiKey: false"), `credential-binding@1 "quillriver-key" is declared twice`},
		"unknown field":      {bindingEntry(", hosts: [a.example.com]"), "org.eclipse.enclave/credential-binding@1: unknown field \"config.hosts\""},
		"env without name":   {bindingEntry(", env: [OTHER]"), `credential-binding@1 "quillriver-key": env must contain "QUILLRIVER_TOKEN"`},
		"empty env":          {bindingEntry(", env: []"), `env must contain "QUILLRIVER_TOKEN"`},
		"priority":           {bindingEntry(", priority: later"), `secrets["quillriver-key"]: invalid priority "later"`},
		"file without path":  {bindingEntry(", file: {parser: \"json:a\"}"), `secrets["quillriver-key"]: file source requires a non-empty path`},
		"short placeholder":  {bindingEntry(", placeholder: {random: {encoding: hex, length: 8}}"), `secrets["quillriver-key"]`},
		"optional":           {strings.Replace(bindingEntry(""), "@1\n", "@1\n    optional: true\n", 1), "org.eclipse.enclave/credential-binding@1 requires optional: false"},
		"no variable":        {bindingEntry(", hostsFrom: quill-host"), `credential-binding@1 "quillriver-key": hostsFrom: no host-variable@1 is named "quill-host"`},
		"hostsFrom a key":    {bindingEntry(", hostsFrom: quillriver-key"), `hostsFrom: no host-variable@1 is named "quillriver-key"`},
		"unused variable":    {hostVariableEntry, `host-variable@1 "quill-host": no credential-binding@1 names it in hostsFrom`},
		"binds the variable": {hostVariableEntry + strings.Replace(bindingEntry(""), "quillriver-key", "quill-host", 1), `credential-binding@1 "quill-host": no credential@1`},
		"optional variable":  {strings.Replace(hostVariableEntry, "@1\n", "@1\n    optional: true\n", 1), "org.eclipse.enclave/host-variable@1 requires optional: false"},
		"unnamed variable":   {host("{env: [QUILL_HOST]}"), "name is required"},
		"variable env":       {host("{name: quill-host}"), `host-variable@1 "quill-host": env needs at least one variable`},
		"variable field":     {host("{name: quill-host, env: [QUILL_HOST], file: {path: a}}"), `unknown field "config.file"`},
		"variable twice":     {host("{name: quill-host, env: [A]}") + hostVariableEntry, `host-variable@1 "quill-host": the name is already taken`},
		"service name":       {host("{name: quillriver-key, env: [A]}"), `host-variable@1 "quillriver-key": the name is already taken`},
		"shared env":         {host("{name: quill-host, env: [QUILLRIVER_TOKEN]}"), `env var "QUILLRIVER_TOKEN" already declared by`},
	} {
		t.Run(name, func(t *testing.T) {
			paths := model.Paths{FeaturesDir: t.TempDir()}
			writeSpec(t, paths.FeaturesDir, "quillriver", apiKeyMixin+tc.entries)
			if _, err := LoadFeatureExtension(paths, "quillriver"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
	for _, entry := range []string{bindingEntry(""), hostVariableEntry} {
		if _, err := decodeSpecDocument([]byte(mixinRuntime+entry), SpecFilename); err == nil || !strings.Contains(err.Error(), "credential@1") {
			t.Errorf("a spec without a credential: %v", err)
		}
	}
}

func TestProxyManagedNamesTheV3Capabilities(t *testing.T) {
	paths := model.Paths{FeaturesDir: t.TempDir()}
	environment := func(name string) string {
		return strings.Replace(apiKeyMixin, "name: quillriver\n", "name: quillriver\n      environment: {proxyManaged: ["+name+"]}\n", 1) +
			bindingEntry(", env: [QUILLRIVER_TOKEN, SECOND]")
	}
	writeSpec(t, paths.FeaturesDir, "quillriver", environment("SECOND"))
	if _, err := LoadFeatureExtension(paths, "quillriver"); err != nil {
		t.Fatal(err)
	}
	writeSpec(t, paths.FeaturesDir, "quillriver", environment("TYPO"))
	if _, err := LoadFeatureExtension(paths, "quillriver"); err == nil || !strings.Contains(err.Error(), `["TYPO"] does not match any variable of a credential@1`) {
		t.Fatalf("got %v", err)
	}
}
