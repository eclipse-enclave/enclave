// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package kitspec

import (
	"reflect"
	"strings"
	"testing"
)

func credentialEntry(config string) string {
	return "  - type: com.docker.sandbox/credential@1\n    optional: true\n    config: " + config + "\n"
}

func policyEntry(config string) string {
	return "  - type: com.docker.sandbox/network-policy@1\n    config: " + config + "\n"
}

func TestParseDecodesCredentialAndPolicy(t *testing.T) {
	descriptor, err := Parse([]byte(head + "capabilities:\n" +
		credentialEntry(`{service: github, phase: [install, runtime], apiKey: {name: GH_TOKEN, proxyManaged: true, inject: [`+
			`{domain: api.github.com, header: Authorization, format: "Bearer %s"}, {domain: github.com, scheme: basic, username: x}]}}`) +
		credentialEntry(`{service: claude, phase: runtime, oauth: {resourceHosts: [a.example.com]}}`) +
		policyEntry(`{install: {allow: ["**"]}, runtime: {allow: ["api.github.com:443", github.com], deny: [x.example.com]}}`)))
	if err != nil {
		t.Fatal(err)
	}
	want := &Credential{Service: "github", Phase: Phases{PhaseInstall, PhaseRuntime}, APIKey: &APIKey{
		Name: "GH_TOKEN", ProxyManaged: true, Inject: []InjectRule{
			{Domain: "api.github.com", Header: "Authorization", Format: "Bearer %s"},
			{Domain: "github.com", Scheme: "basic", Username: "x"},
		},
	}}
	if got := descriptor.Capabilities[0].Credential; !reflect.DeepEqual(got, want) {
		t.Fatalf("credential = %+v, want %+v", got, want)
	}
	if got := descriptor.Capabilities[1].Credential; got.APIKey != nil || got.OAuth == nil || got.Phase[0] != PhaseRuntime {
		t.Fatalf("oauth credential = %+v", got)
	}
	wantPolicy := &NetworkPolicy{
		Install: &NetworkRules{Allow: []string{"**"}},
		Runtime: &NetworkRules{Allow: []string{"api.github.com:443", "github.com"}, Deny: []string{"x.example.com"}},
	}
	if got := descriptor.Capabilities[2].NetworkPolicy; !reflect.DeepEqual(got, wantPolicy) {
		t.Fatalf("policy = %+v, want %+v", got, wantPolicy)
	}
}

func TestParseRefusesCredential(t *testing.T) {
	const key = "apiKey: {name: K, proxyManaged: true}"
	inject := func(domain string) string {
		return credentialEntry("{service: k, phase: runtime, apiKey: {inject: [{domain: " + domain + ", header: h}]}}")
	}
	for name, tc := range map[string]struct{ entries, want string }{
		"unknown field":      {credentialEntry("{service: k, phase: runtime, apiKey: {name: K, nope: 1}}"), `"config.apiKey.nope"`},
		"field case":         {credentialEntry("{Service: k, phase: runtime, " + key + "}"), `"config.Service"`},
		"no service":         {credentialEntry("{phase: runtime, " + key + "}"), "service"},
		"service name":       {credentialEntry("{service: a_b, phase: runtime, " + key + "}"), `service "a_b"`},
		"no phase":           {credentialEntry("{service: k, " + key + "}"), "needs a phase"},
		"empty phase list":   {credentialEntry("{service: k, phase: [], " + key + "}"), "needs a phase"},
		"unknown phase":      {credentialEntry("{service: k, phase: boot, " + key + "}"), `got "boot"`},
		"phase type":         {credentialEntry("{service: k, phase: 1, " + key + "}"), "a list of phases"},
		"phase twice":        {credentialEntry("{service: k, phase: [runtime, runtime], " + key + "}"), "twice"},
		"no presentation":    {credentialEntry("{service: k, phase: runtime}"), "needs apiKey or oauth"},
		"empty key":          {credentialEntry("{service: k, phase: runtime, apiKey: {proxyManaged: true}}"), "needs a name or inject rules"},
		"variable name":      {credentialEntry("{service: k, phase: runtime, apiKey: {name: A-B}}"), `"A-B"`},
		"no domain":          {inject(`""`), "needs a domain"},
		"no policy":          {inject("a.example.com"), "missing from network-policy@1 runtime.allow"},
		"policy version 2":   {inject("a.example.com") + "  - {type: com.docker.sandbox/network-policy@2, optional: true}\n", "network-policy@2 is not supported"},
		"other phase":        {inject("a.example.com") + policyEntry("{install: {allow: [a.example.com]}}"), "runtime.allow"},
		"subdomain":          {inject("a.example.com") + policyEntry("{runtime: {allow: [example.com]}}"), "runtime.allow"},
		"wildcard in policy": {inject("a.example.com") + policyEntry("{runtime: {allow: ['*.example.com']}}"), "runtime.allow"},
		"service twice": {credentialEntry("{service: k, phase: [install, runtime], "+key+"}") +
			credentialEntry("{service: k, phase: runtime, apiKey: {name: OTHER}}"), "declared twice for phase runtime"},
		"two policies":     {policyEntry("{runtime: {allow: [a]}}") + policyEntry("{runtime: {allow: [b]}}"), "already declared at capabilities[0]"},
		"policy versions":  {policyEntry("{}") + "  - {type: com.docker.sandbox/network-policy@2, optional: true}\n", "already declared at capabilities[0]"},
		"policy misspells": {policyEntry("{runtime: {alow: [a]}}"), `"config.runtime.alow"`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(head + "capabilities:\n" + tc.entries)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestParseAcceptsSameServiceInDifferentPhases(t *testing.T) {
	_, err := Parse([]byte(head + "capabilities:\n" +
		credentialEntry("{service: k, phase: install, apiKey: {name: K}}") +
		credentialEntry("{service: k, phase: runtime, apiKey: {name: K}}")))
	if err != nil {
		t.Fatal(err)
	}
}
