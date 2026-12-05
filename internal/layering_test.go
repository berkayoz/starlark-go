// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package internal_test

// The layering of the module's packages: dependencies point downward
// only. From the bottom up:
//
//	language core    syntax, resolve, types
//	static loading   types/iface, types/stubgen (and the interpreter, starlark)
//	host contract    hostapi
//	project model    internal/workspace
//	session          internal/session
//	features         internal/ide (whose vocabulary is lsp/protocol)
//	server           lsp
//	host testing     hostapi/hosttest (for a host's tests; above the features)
//	programs         cmd/...

import (
	"os/exec"
	"strings"
	"testing"
)

const module = "go.starlark.net"

// A layerRule constrains the packages of the module on which the
// packages matching Pkg depend, directly or not. Patterns are relative
// to the module; "x/..." matches x and the packages below it.
type layerRule struct {
	Pkg   string   // the packages constrained
	Only  []string // if non-nil, the only packages of the module they may depend on
	Deny  []string // packages of the module they must not depend on...
	Allow []string // ...except these
}

// Groups of packages, for the rules.
var (
	// aboveCore are the packages above the language core.
	aboveCore = []string{"types/iface", "types/stubgen", "starlark", "hostapi/...", "internal/workspace", "internal/session", "internal/ide", "lsp/...", "cmd/..."}
	// editor are the packages of editor support.
	editor = []string{"hostapi/...", "internal/workspace", "internal/session", "internal/ide", "lsp/..."}
)

var layerRules = []layerRule{
	// The language core imports nothing above it.
	{Pkg: "syntax", Only: []string{}},
	{Pkg: "resolve", Deny: append([]string{"types"}, aboveCore...)},
	{Pkg: "types", Deny: aboveCore},
	// The static loader and the interpreter know nothing of editors.
	{Pkg: "types/...", Deny: editor},
	{Pkg: "starlark", Deny: editor},
	// The host contract is all that a host imports.
	{Pkg: "hostapi", Only: []string{"syntax"}},
	// The project model knows nothing of sessions or the protocol.
	{Pkg: "internal/workspace", Deny: []string{"lsp/...", "internal/session", "internal/ide", "hostapi/hosttest"}},
	// Sessions know nothing of the protocol or the features.
	{Pkg: "internal/session", Deny: []string{"lsp/...", "internal/ide", "hostapi/hosttest"}},
	// The features use the protocol's data types, but not the server
	// or its connection.
	{Pkg: "internal/ide", Deny: []string{"lsp/...", "hostapi/hosttest"}, Allow: []string{"lsp/protocol"}},
	// A host's tests check its description as the check command does,
	// without the server.
	{Pkg: "hostapi/hosttest", Deny: []string{"lsp/...", "cmd/..."}, Allow: []string{"lsp/protocol"}},
	// The server does not use the helpers of hosts' tests.
	{Pkg: "lsp/...", Deny: []string{"hostapi/hosttest"}},
}

// match reports whether the package path (relative to the module)
// matches the pattern.
func match(pattern, path string) bool {
	if base, ok := strings.CutSuffix(pattern, "/..."); ok {
		return path == base || strings.HasPrefix(path, base+"/")
	}
	return path == pattern
}

func matchAny(patterns []string, path string) bool {
	for _, p := range patterns {
		if match(p, path) {
			return true
		}
	}
	return false
}

// TestLayering checks the dependencies of the module's packages (not
// of their tests) against layerRules.
func TestLayering(t *testing.T) {
	goCmd, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	cmd := exec.Command(goCmd, "list", "-f", `{{.ImportPath}}{{range .Deps}} {{.}}{{end}}`, module+"/...")
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("go list: %v\n%s", err, ee.Stderr)
		}
		t.Fatalf("go list: %v", err)
	}
	deps := make(map[string][]string) // package => packages of the module it depends on
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		pkg := rel(fields[0])
		deps[pkg] = []string{}
		for _, d := range fields[1:] {
			if d == module || strings.HasPrefix(d, module+"/") {
				deps[pkg] = append(deps[pkg], rel(d))
			}
		}
	}
	for _, r := range layerRules {
		matched := false
		for pkg, ds := range deps {
			if !match(r.Pkg, pkg) {
				continue
			}
			matched = true
			for _, d := range ds {
				if r.Only != nil && !matchAny(r.Only, d) {
					t.Errorf("%s depends on %s; it may depend only on %v in the module", pkg, d, r.Only)
				}
				if matchAny(r.Deny, d) && !matchAny(r.Allow, d) {
					t.Errorf("%s depends on %s, which is above it", pkg, d)
				}
			}
		}
		if !matched {
			t.Errorf("rule for %s matches no package", r.Pkg)
		}
	}
}

// rel returns a package path relative to the module.
func rel(path string) string {
	if path == module {
		return "."
	}
	return strings.TrimPrefix(path, module+"/")
}
