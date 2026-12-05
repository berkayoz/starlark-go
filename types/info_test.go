// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

import (
	"testing"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

func TestInfer(t *testing.T) {
	h := newHarness(t)
	f, table := h.check(`
x = [1]          # untyped: not checked
def f(y):
    z = {"a": y}
    return z
`) // no annotations: nothing is checked
	before := len(table.Errors())
	info := types.Infer(f, table, h.module)
	if len(table.Errors()) != before {
		t.Errorf("Infer changed the table's errors")
	}
	got := make(map[string]string)
	syntax.Walk(f, func(n syntax.Node) bool {
		if id, ok := n.(*syntax.Ident); ok {
			if typ := info.TypeOf(id); typ != nil {
				got[id.Name] = typ.String()
			}
		}
		return true
	})
	for name, want := range map[string]string{
		"z": "dict[str, Any]",
	} {
		if got[name] != want {
			t.Errorf("type of %s = %q, want %q", name, got[name], want)
		}
	}
	// The untyped variable x takes the type of its first assignment.
	for _, stmt := range f.Stmts {
		if a, ok := stmt.(*syntax.AssignStmt); ok {
			if typ := info.TypeOf(a.RHS); typ == nil || typ.String() != "list[int]" {
				t.Errorf("type of [1] = %v, want list[int]", typ)
			}
			id := a.LHS.(*syntax.Ident)
			if typ := info.BindingType(id.Binding.(*resolve.Binding)); typ == nil || typ.String() != "list[int]" {
				t.Errorf("type of x = %v, want list[int]", typ)
			}
			if typ := table.BindingType(id.Binding.(*resolve.Binding)); typ != nil {
				t.Errorf("Infer changed the table: type of x = %v", typ)
			}
		}
	}
}
