// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package kitspec

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// defaultNamespace qualifies a bare capability name: "gh" and
// "com.docker.kit/gh" are the same capability.
const defaultNamespace = "com.docker.kit"

// derivedNamespaces hold names that publishing reads out of a file system.
// They can be required, but no author may provide them.
var derivedNamespaces = []string{"deb", "apk"}

// Provide is a parsed provides entry. Name is normalized; Version is empty
// when the entry has none.
type Provide struct {
	Name    string
	Version string
}

// Require is a parsed requires or integrates entry. Name is normalized; all
// Constraints must hold.
type Require struct {
	Name        string
	Constraints []Constraint
}

// Constraint limits the version of a provided capability. Op is one of >=, >,
// <=, < and =.
type Constraint struct {
	Op      string
	Version string
}

var (
	namePattern      = regexp.MustCompile(`^[a-z0-9]([a-z0-9.+-]*[a-z0-9+])?$`)
	domainPattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	versionPattern   = regexp.MustCompile(`^[0-9]+(\.[0-9A-Za-z-]+)*$`)
	numericPattern   = regexp.MustCompile(`^[0-9]+$`)
	constraintsStart = regexp.MustCompile(`[<>=]`)
	constraintParts  = regexp.MustCompile(`^(>=|<=|>|<|=)\s*(.*)$`)
)

// ParseProvide parses "name" or "name@version".
func ParseProvide(entry string) (Provide, error) {
	rawName, version, versioned := strings.Cut(strings.TrimSpace(entry), "@")
	name, err := normalizeName(rawName)
	if err != nil {
		return Provide{}, fmt.Errorf("provides entry %q: %w", entry, err)
	}
	if namespace, _, _ := strings.Cut(name, "/"); slices.Contains(derivedNamespaces, namespace) {
		return Provide{}, fmt.Errorf("provides entry %q: namespace %q is reserved for installed packages", entry, namespace)
	}
	if versioned && !versionPattern.MatchString(version) {
		return Provide{}, fmt.Errorf("provides entry %q: invalid version %q", entry, version)
	}
	return Provide{Name: name, Version: version}, nil
}

// ParseRequire parses "name" or "name <op> version", with more constraints
// separated by commas. Constraints that no version can meet are an error.
func ParseRequire(entry string) (Require, error) {
	return parseConstrained("requires", entry)
}

// ParseIntegrate parses an integrates entry, which has the form of a requires
// entry.
func ParseIntegrate(entry string) (Require, error) {
	return parseConstrained("integrates", entry)
}

// ParseConflict parses a conflicts entry and returns its normalized name.
func ParseConflict(entry string) (string, error) {
	name, err := normalizeName(entry)
	if err != nil {
		return "", fmt.Errorf("conflicts entry %q: %w", entry, err)
	}
	return name, nil
}

func parseConstrained(field string, entry string) (Require, error) {
	rawName, rest := entry, ""
	if start := constraintsStart.FindStringIndex(entry); start != nil {
		rawName, rest = entry[:start[0]], entry[start[0]:]
	}
	name, err := normalizeName(strings.TrimSpace(rawName))
	if err != nil {
		return Require{}, fmt.Errorf("%s entry %q: %w", field, entry, err)
	}
	require := Require{Name: name}
	if rest == "" {
		return require, nil
	}
	for _, part := range strings.Split(rest, ",") {
		match := constraintParts.FindStringSubmatch(strings.TrimSpace(part))
		if match == nil || !versionPattern.MatchString(match[2]) {
			return Require{}, fmt.Errorf("%s entry %q: invalid constraint %q", field, entry, strings.TrimSpace(part))
		}
		require.Constraints = append(require.Constraints, Constraint{Op: match[1], Version: match[2]})
	}
	if !satisfiable(require.Constraints) {
		return Require{}, fmt.Errorf("%s entry %q: no version can satisfy the constraints", field, entry)
	}
	return require, nil
}

// Satisfies reports whether provide meets require. A provide without a version
// meets only a require without constraints.
func Satisfies(provide Provide, require Require) bool {
	if provide.Name != require.Name {
		return false
	}
	if provide.Version == "" {
		return len(require.Constraints) == 0
	}
	return holdsAll(provide.Version, require.Constraints)
}

func holdsAll(version string, constraints []Constraint) bool {
	for _, constraint := range constraints {
		order := compareVersions(version, constraint.Version)
		var holds bool
		switch constraint.Op {
		case ">=":
			holds = order >= 0
		case ">":
			holds = order > 0
		case "<=":
			holds = order <= 0
		case "<":
			holds = order < 0
		case "=":
			holds = order == 0
		}
		if !holds {
			return false
		}
	}
	return true
}

// satisfiable reports whether constraints leave room for a version. A pin has
// to hold every other constraint, and a lower bound has to be below every
// upper bound, or equal to it when both include their version.
func satisfiable(constraints []Constraint) bool {
	for _, a := range constraints {
		if a.Op == "=" && !holdsAll(a.Version, constraints) {
			return false
		}
		for _, b := range constraints {
			if a.Op[0] != '>' || b.Op[0] != '<' {
				continue
			}
			order := compareVersions(a.Version, b.Version)
			if order > 0 || order == 0 && (a.Op != ">=" || b.Op != "<=") {
				return false
			}
		}
	}
	return true
}

// compareVersions compares segment by segment: two numeric segments as
// numbers, all others as text. When one version runs out, it is the smaller
// one.
func compareVersions(a string, b string) int {
	return slices.CompareFunc(strings.Split(a, "."), strings.Split(b, "."), func(x string, y string) int {
		if !numericPattern.MatchString(x) || !numericPattern.MatchString(y) {
			return cmp.Compare(x, y)
		}
		// Compared as text, so that no segment is too large.
		x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
		return cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(x, y))
	})
}

// normalizeName checks a capability name and qualifies a bare one.
func normalizeName(name string) (string, error) {
	namespace, base, qualified := strings.Cut(name, "/")
	if !qualified {
		namespace, base = defaultNamespace, name
	}
	if !namePattern.MatchString(base) {
		return "", fmt.Errorf("invalid capability name %q", name)
	}
	if slices.Contains(derivedNamespaces, namespace) {
		return namespace + "/" + base, nil
	}
	if len(namespace) > 253 || !domainPattern.MatchString(namespace) {
		return "", errors.New("the namespace of a capability name must be a domain in reverse, such as com.example")
	}
	return namespace + "/" + base, nil
}
