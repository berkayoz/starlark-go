// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

// Test harness for the type tagger and checker.

import (
	"strings"
	"testing"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// testModule is a types.Module whose predeclared symbols are
// specified by the test. Universal symbols are the type constructors
// of types.Universe; their value types are unknown (Any).
type testModule struct {
	// predeclared maps each predeclared name to its type
	// constructor, or nil if it is not a type constructor.
	predeclared map[string]types.Constructor
	// predeclaredTypes gives the value types of predeclared names (default Any).
	predeclaredTypes map[string]types.Type
	ctx              types.Context
}

func (m *testModule) PredeclaredType(name string) types.Type { return m.predeclaredTypes[name] }
func (m *testModule) UniversalType(name string) types.Type   { return nil }
func (m *testModule) GlobalType(name string) types.Type      { return nil }
func (m *testModule) Context() types.Context                 { return m.ctx }
func (m *testModule) TypeConstructor(scope resolve.Scope, name string) types.Constructor {
	switch scope {
	case resolve.Predeclared:
		return m.predeclared[name]
	case resolve.Universal:
		return types.Universe[name]
	}
	return nil
}

func (m *testModule) isPredeclared(name string) bool {
	_, ok := m.predeclared[name]
	if !ok {
		_, ok = m.predeclaredTypes[name]
	}
	return ok
}

func isUniversal(name string) bool {
	_, ok := types.Universe[name]
	return ok
}

// harness holds the configuration of a test.
type harness struct {
	t      *testing.T
	opts   syntax.FileOptions
	module *testModule
	loader types.Loader
}

func newHarness(t *testing.T) *harness {
	return &harness{
		t: t,
		opts: syntax.FileOptions{
			TypeSyntax:      true,
			StaticTypeCheck: true,
			// This lets us construct simpler test cases without wrapper def statements.
			GlobalReassign:  true,
			TopLevelControl: true,
			While:           true,
			Set:             true,
		},
		module: &testModule{},
	}
}

func dedent(src string) string {
	// Remove common leading indentation, so that tests may use indented raw strings.
	lines := strings.Split(strings.Trim(src, "\n"), "\n")
	indent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		n := len(line) - len(strings.TrimLeft(line, " \t"))
		if indent < 0 || n < indent {
			indent = n
		}
	}
	for i, line := range lines {
		if len(line) >= indent && indent > 0 {
			lines[i] = line[indent:]
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// parseResolve parses and resolves a file, failing the test on error.
func (h *harness) parseResolve(src string) *syntax.File {
	h.t.Helper()
	f, err := h.opts.Parse("test.star", dedent(src), 0)
	if err != nil {
		h.t.Fatalf("parsing: %v", err)
	}
	if err := resolve.File(f, h.module.isPredeclared, isUniversal); err != nil {
		h.t.Fatalf("resolving: %v", err)
	}
	return f
}

// prepare parses, resolves, and tags a file, failing on any error.
func (h *harness) prepare(src string) (*syntax.File, *types.Table) {
	h.t.Helper()
	f := h.parseResolve(src)
	table := types.Tag(f, h.module, h.loader)
	if errs := table.Errors(); len(errs) > 0 {
		h.t.Fatalf("type-tagging: %v", errorsString(errs))
	}
	return f, table
}

// tag parses, resolves, and tags a file, returning the table (which may have errors).
func (h *harness) tag(src string) (*syntax.File, *types.Table) {
	h.t.Helper()
	f := h.parseResolve(src)
	return f, types.Tag(f, h.module, h.loader)
}

// check parses, resolves, tags, and checks a file. Only the checking may fail.
func (h *harness) check(src string) (*syntax.File, *types.Table) {
	h.t.Helper()
	f, table := h.prepare(src)
	types.Check(f, table, h.module)
	return f, table
}

func errorsString(errs types.ErrorList) string {
	var msgs []string
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}
	return strings.Join(msgs, "\n")
}

// assertInvalid asserts that type checking fails with (at least) an
// error containing the specified substring.
func (h *harness) assertInvalid(want, src string) {
	h.t.Helper()
	_, table := h.check(src)
	assertContainsError(h.t, table.Errors(), want, src)
}

// assertTagError asserts that type tagging fails with (at least) an
// error containing the specified substring.
func (h *harness) assertTagError(want, src string) {
	h.t.Helper()
	_, table := h.tag(src)
	assertContainsError(h.t, table.Errors(), want, src)
}

func assertContainsError(t *testing.T, errs types.ErrorList, want, src string) {
	t.Helper()
	if len(errs) == 0 {
		t.Errorf("type checking succeeded unexpectedly (want error %q) in:\n%s", want, dedent(src))
		return
	}
	for _, e := range errs {
		if strings.Contains(e.Error(), want) {
			return
		}
	}
	t.Errorf("no error containing %q; got:\n%s\nin:\n%s", want, errorsString(errs), dedent(src))
}

// inferType returns the inferred type of an expression, given
// declarations of the identifiers appearing within it.
func (h *harness) inferType(expr string, decls ...string) types.Type {
	h.t.Helper()
	f, table := h.prepare(strings.Join(append(decls, expr), "\n"))
	e := f.Stmts[len(f.Stmts)-1].(*syntax.ExprStmt).X
	t, err := types.InferType(e, table, h.module)
	if err != nil {
		h.t.Fatalf("inferring type of %s: %v", expr, err)
	}
	return t
}

// inferTypeErr is like inferType but returns the error.
func (h *harness) inferTypeErr(expr string, decls ...string) (types.Type, error) {
	h.t.Helper()
	f, table := h.prepare(strings.Join(append(decls, expr), "\n"))
	e := f.Stmts[len(f.Stmts)-1].(*syntax.ExprStmt).X
	return types.InferType(e, table, h.module)
}

// mustParseType parses a type expression using the universe.
func mustParseType(t *testing.T, s string) types.Type {
	t.Helper()
	typ, err := types.ParseType(s, nil)
	if err != nil {
		t.Fatalf("ParseType(%q): %v", s, err)
	}
	return typ
}

// withT returns a copy of the harness that reports failures to t,
// for use in a subtest.
func (h *harness) withT(t *testing.T) *harness {
	h2 := *h
	h2.t = t
	return &h2
}

// An inferTest is a test of the type inferred for an expression.
type inferTest struct {
	expr  string     // the expression
	decls string     // declarations of the expression's free variables
	want  types.Type // the expected type
}

func (test inferTest) declList() []string {
	if test.decls == "" {
		return nil
	}
	return []string{test.decls}
}

// runInferTests runs each test as a subtest, checking the type
// inferred for its expression, given its declarations.
func runInferTests(t *testing.T, h *harness, tests []inferTest) {
	t.Helper()
	for _, test := range tests {
		t.Run(test.expr, func(t *testing.T) {
			if got := h.withT(t).inferType(test.expr, test.declList()...); got != test.want {
				t.Errorf("type of %s = %s, want %s, given:\n%s", test.expr, got, test.want, test.decls)
			}
		})
	}
}

// runInferAfterCheckTests is like runInferTests, but it type-checks
// the declarations first, so that the types of unannotated variables
// are inferred from their assignments.
func runInferAfterCheckTests(t *testing.T, h *harness, tests []inferTest) {
	t.Helper()
	for _, test := range tests {
		t.Run(test.expr, func(t *testing.T) {
			h := h.withT(t)
			f, table := h.check(strings.Join(append(test.declList(), test.expr), "\n"))
			if errs := table.Errors(); len(errs) > 0 {
				t.Fatalf("unexpected errors: %v", errorsString(errs))
			}
			e := f.Stmts[len(f.Stmts)-1].(*syntax.ExprStmt).X
			got, err := types.InferType(e, table, h.module)
			if err != nil {
				t.Fatalf("inferring type of %s: %v", test.expr, err)
			}
			if got != test.want {
				t.Errorf("type of %s = %s, want %s, given:\n%s", test.expr, got, test.want, test.decls)
			}
		})
	}
}

// mandatoryParamNames returns the names of the mandatory parameters of c.
func mandatoryParamNames(c types.CallableType) []string {
	var names []string
	for i, name := range c.ParamNames() {
		if c.IsMandatory(i) {
			names = append(names, name)
		}
	}
	return names
}
