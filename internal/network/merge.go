// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package network

import (
	"path/filepath"
	"sort"
	"strings"

	"enclave/internal/config"
	"enclave/internal/model"
	"enclave/internal/util"
)

// EffectivePolicy is the resolved policy after merging all sources.
type EffectivePolicy struct {
	Mode                 string
	ModeSource           string
	InheritToolAllowlist bool
	Domains              []string
	ToolDomains          map[string][]string
	// DeniedDomains lists domains that must be blackholed even when a broader
	// allow would otherwise resolve them (deny wins via most-specific match).
	// They are kept out of Domains and never resolve to a real IP.
	DeniedDomains []string
	// GovernedDomains are the domains request filters govern, each with every
	// name below it. Their addresses also go to DNSMasqGovernedIPSet, which
	// the gateway lets only its proxy reach.
	GovernedDomains []string
	// ConfinedDomains are domains request filters confine: names equal to or
	// below them that no filter governs are blackholed.
	ConfinedDomains []string
	Resolvers       []string
	Sources         []PolicySource
}

// PolicySource identifies a policy file that contributed to the effective policy.
type PolicySource struct {
	Name string
	Path string
}

// MergeConfig holds all inputs for policy merge.
type MergeConfig struct {
	BuiltInAllowlistPath string
	AllowlistsDir        string
	GlobalPolicy         Policy
	ProjectPolicy        Policy
	// SpecAllowedDomains carries a spec.yaml extension's network.allowedDomains.
	// It is additive to the built-in allowlist and policy-derived domains, not
	// a replacement.
	SpecAllowedDomains []string
	// SpecDeniedDomains carries a spec.yaml extension's network.deniedDomains.
	// These are collected into EffectivePolicy.DeniedDomains (never the allow
	// set) so the renderer can blackhole them; deny wins over any broader allow.
	SpecDeniedDomains []string
}

// Merge resolves an EffectivePolicy from all sources.
func Merge(cfg MergeConfig) EffectivePolicy {
	ep := EffectivePolicy{
		Mode:                 model.NetworkModeRestricted,
		ModeSource:           "default",
		InheritToolAllowlist: true,
		ToolDomains:          make(map[string][]string),
	}

	ep.resolveModeAndFlags(cfg)

	// Collect domains from all sources (union, deduplicated)
	seen := make(map[string]bool)
	addDomain := func(d string) {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" && !seen[d] {
			seen[d] = true
			ep.Domains = append(ep.Domains, d)
		}
	}

	ep.collectBuiltInDomains(cfg, addDomain)
	ep.collectPolicyDomains(cfg, addDomain)
	ep.collectSpecDomains(cfg, addDomain)
	ep.collectSpecDeniedDomains(cfg)

	sort.Strings(ep.Domains)
	sort.Strings(ep.DeniedDomains)
	return ep
}

// resolveModeAndFlags applies mode and inherit-tool-allowlist precedence
// (project > global > default) onto ep and collects resolvers global first, so
// a global resolver wins.
func (ep *EffectivePolicy) resolveModeAndFlags(cfg MergeConfig) {
	// Resolve mode: project > global > default
	if mode := normalizeMode(cfg.GlobalPolicy.Mode); mode != "" {
		ep.Mode = mode
		ep.ModeSource = "global"
	}
	if mode := normalizeMode(cfg.ProjectPolicy.Mode); mode != "" {
		ep.Mode = mode
		ep.ModeSource = "project"
	}

	// Resolve inherit_tool_allowlist: project > global > true
	if cfg.GlobalPolicy.InheritToolAllowlist != nil {
		ep.InheritToolAllowlist = *cfg.GlobalPolicy.InheritToolAllowlist
	}
	if cfg.ProjectPolicy.InheritToolAllowlist != nil {
		ep.InheritToolAllowlist = *cfg.ProjectPolicy.InheritToolAllowlist
	}

	// Resolve advanced settings
	ep.Resolvers = append(ep.Resolvers, cfg.GlobalPolicy.Advanced.Resolvers...)
	ep.Resolvers = append(ep.Resolvers, cfg.ProjectPolicy.Advanced.Resolvers...)
}

func normalizeMode(mode string) string {
	return strings.ToLower(strings.TrimSpace(mode))
}

// collectBuiltInDomains adds the built-in tool allowlist when tool-allowlist
// inheritance is enabled.
func (ep *EffectivePolicy) collectBuiltInDomains(cfg MergeConfig, addDomain func(string)) {
	if cfg.BuiltInAllowlistPath != "" && cfg.AllowlistsDir != "" && ep.InheritToolAllowlist {
		if builtIn, err := ExtractDomainsRecursive(cfg.BuiltInAllowlistPath, cfg.AllowlistsDir); err == nil {
			for _, d := range builtIn {
				addDomain(d)
			}
			ep.Sources = append(ep.Sources, PolicySource{Name: "built-in allowlist", Path: cfg.BuiltInAllowlistPath})
		}
	}
}

// collectPolicyDomains adds domains from the structured global and project
// policies. The project inherits global domains unless inherit_global_policy is
// explicitly false.
func (ep *EffectivePolicy) collectPolicyDomains(cfg MergeConfig, addDomain func(string)) {
	if cfg.ProjectPolicy.InheritsGlobal() {
		for _, d := range cfg.GlobalPolicy.Domains.Global {
			addDomain(d)
		}
		for tool, domains := range cfg.GlobalPolicy.Domains.Tools {
			addToolDomains(ep.ToolDomains, tool, domains)
		}
		if len(cfg.GlobalPolicy.Domains.Global) > 0 || len(cfg.GlobalPolicy.Domains.Tools) > 0 {
			ep.Sources = append(ep.Sources, PolicySource{Name: "global policy"})
		}
	}
	for _, d := range cfg.ProjectPolicy.Domains.Global {
		addDomain(d)
	}
	for tool, domains := range cfg.ProjectPolicy.Domains.Tools {
		addToolDomains(ep.ToolDomains, tool, domains)
	}
	if len(cfg.ProjectPolicy.Domains.Global) > 0 || len(cfg.ProjectPolicy.Domains.Tools) > 0 {
		ep.Sources = append(ep.Sources, PolicySource{Name: "project policy"})
	}
}

// collectSpecDomains adds domains declared by a spec.yaml extension's
// network.allowedDomains. This is additive to the built-in allowlist and
// structured policy domains, never a replacement.
func (ep *EffectivePolicy) collectSpecDomains(cfg MergeConfig, addDomain func(string)) {
	if len(cfg.SpecAllowedDomains) == 0 {
		return
	}
	for _, d := range NormalizeSpecDomains(cfg.SpecAllowedDomains) {
		addDomain(d)
	}
	ep.Sources = append(ep.Sources, PolicySource{Name: "spec allowedDomains"})
}

// collectSpecDeniedDomains gathers a spec.yaml extension's network.deniedDomains
// into ep.DeniedDomains (lowercased + deduped, like the allow set) — never into
// ep.Domains. The renderer blackholes them so deny wins over any broader allow.
func (ep *EffectivePolicy) collectSpecDeniedDomains(cfg MergeConfig) {
	if len(cfg.SpecDeniedDomains) == 0 {
		return
	}
	ep.DeniedDomains = append(ep.DeniedDomains, NormalizeSpecDomains(cfg.SpecDeniedDomains)...)
	if len(ep.DeniedDomains) > 0 {
		ep.Sources = append(ep.Sources, PolicySource{Name: "spec deniedDomains"})
	}
}

// normalizeSpecDomain maps the domain forms the sbx kit format allows
// (wildcards like "*.cdn.example.com" and ports like "ampcode.com:443") onto
// the host-only form the policy layer enforces.
// dnsmasq server=/x.y/ lines already cover the apex plus all subdomains, so a
// wildcard collapses to its parent domain; ports are DNS-invisible and are
// stripped. Without this, a spec-compliant sbx kit would abort session start
// at render time ("wildcard domains are not supported").
func normalizeSpecDomain(d string) string {
	d = strings.TrimSpace(d)
	d = strings.TrimPrefix(d, "*.")
	if host, port, ok := strings.Cut(d, ":"); ok && port != "" && strings.IndexFunc(port, func(r rune) bool { return r < '0' || r > '9' }) == -1 {
		d = host
	}
	return d
}

// NormalizeSpecDomains returns spec.yaml network domains in the lowercased,
// host-only form the gateway enforces, deduplicated and sorted.
func NormalizeSpecDomains(domains []string) []string {
	seen := make(map[string]bool, len(domains))
	var out []string
	for _, d := range domains {
		d = normalizeSpecDomain(strings.ToLower(d))
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

func addToolDomains(toolDomains map[string][]string, tool string, domains []string) {
	seen := make(map[string]bool)
	for _, d := range toolDomains[tool] {
		seen[strings.ToLower(d)] = true
	}
	for _, d := range domains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" && !seen[d] {
			seen[d] = true
			toolDomains[tool] = append(toolDomains[tool], d)
		}
	}
}

// ResolveToolAllowlist returns the allowlist file for the given tool, falling
// back to base.conf when the tool declares none. The user extension tree is
// searched ahead of the built-in one, so a user-global tool extension's
// gateway-allowlist.conf applies instead of the broader base fallback.
func ResolveToolAllowlist(paths model.Paths, tool string) string {
	if tool == "" {
		return ""
	}
	if allowlist, ok := config.ResolveToolFile(paths, tool, model.GatewayAllowlistFilename); ok {
		return allowlist
	}
	fallback := filepath.Join(paths.AllowlistsDir, "base.conf")
	if util.PathExists(fallback) {
		return fallback
	}
	return ""
}
