// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"maps"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// Info holds the type information that [Infer] computes for a file,
// for tools such as language servers: the type of each expression,
// the type expected of it, and the types of the variables.
type Info struct {
	// Types holds the inferred type of each expression the checker
	// visited, after narrowing. Type expressions (annotations) are
	// not included.
	Types map[syntax.Expr]Type

	table *Table
}

// TypeOf returns the inferred type of the expression, or nil if unknown.
func (info *Info) TypeOf(e syntax.Expr) Type { return info.Types[e] }

// ExpectedType returns the type expected of the expression because of
// its context, or nil; see [Table.ExpectedType].
func (info *Info) ExpectedType(e syntax.Expr) Type { return info.table.ExpectedType(e) }

// BindingType returns the declared or inferred type of the binding,
// or nil; see [Table.BindingType].
func (info *Info) BindingType(b *resolve.Binding) Type { return info.table.BindingType(b) }

// FuncType returns the type of the function; see [Table.FuncType].
func (info *Info) FuncType(fn *resolve.Function) *GeneralCallable { return info.table.FuncType(fn) }

// Infer computes the type information of a file that has been
// resolved and tagged (see [Tag]) without error, for tools. Unlike
// [Check], it infers the types of all code, typed or not, as if it
// were typed (so the variables of untyped code take the types of
// their first assignments), reports no errors, and leaves the table
// unchanged: it works on a copy. It may be called concurrently on
// the same table, and with the file's options, whatever they are.
func Infer(file *syntax.File, table *Table, module Module) *Info {
	info := &Info{
		Types: make(map[syntax.Expr]Type),
		table: table.clone(),
	}
	c := &checker{table: info.table, module: module, ctx: module.Context(), info: info}
	c.quiet = 1
	c.funcs = []*funcState{newFuncState(nil)}
	c.stmts(file.Stmts)
	c.reportPartials(c.funcs[0])
	return info
}

// clone returns a copy of the table that may be changed without
// affecting t.
func (t *Table) clone() *Table {
	return &Table{
		bindingTypes:   maps.Clone(t.bindingTypes),
		inferred:       maps.Clone(t.inferred),
		unannotated:    maps.Clone(t.unannotated),
		ctors:          maps.Clone(t.ctors),
		funcTypes:      maps.Clone(t.funcTypes),
		usesTypeSyntax: maps.Clone(t.usesTypeSyntax),
		castTypes:      maps.Clone(t.castTypes),
		expected:       make(map[syntax.Expr]Type),
		errors:         nil,
	}
}

// infer infers the type of an expression; see inferExpr.
func (c *checker) infer(e syntax.Expr) Type {
	t := c.inferExpr(e)
	if c.info != nil {
		c.info.Types[e] = t
	}
	return t
}

// check infers the type of an expression given the type expected of
// it; see checkExpr.
func (c *checker) check(e syntax.Expr, want Type) Type {
	t := c.checkExpr(e, want)
	if c.info != nil {
		c.info.Types[e] = t
	}
	return t
}
