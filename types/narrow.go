// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

// This file defines the narrowing of the types of variables by
// comparisons with None, such as:
//
//	def f(x: int | None) -> int:
//	    if x == None:
//	        fail("no x")
//	    return x          # x: int
//
// A comparison x == None or x != None narrows the type of x to
// exclude None where the comparison is known to be false or true,
// respectively: within the branches of an if statement or conditional
// expression, within the body of a while loop, in the right operand
// of 'and' or 'or', and after an if statement one of whose branches
// cannot complete normally (because it ends with return, break,
// continue, or a call to fail). Conditions may combine comparisons
// using not, and, and or.
//
// Narrowing is sound because a Starlark variable can be rebound only
// by its own function (there are no nonlocal declarations, and
// functions cannot assign globals): a narrowing ends at the first
// statement that may assign the variable, and does not extend into
// nested functions, which may be called later.
//
// This is an extension to the Java implementation, which does not
// narrow types.

import (
	"maps"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// narrowings maps the (canonical) bindings of variables to their
// narrowed types.
type narrowings map[*resolve.Binding]Type

// facts returns the narrowings implied by the truth (if positive) or
// falsity of the condition e.
func (c *checker) facts(e syntax.Expr, positive bool) narrowings {
	var facts narrowings
	var visit func(e syntax.Expr, positive bool)
	visit = func(e syntax.Expr, positive bool) {
		switch e := e.(type) {
		case *syntax.ParenExpr:
			visit(e.X, positive)
		case *syntax.UnaryExpr:
			if e.Op == syntax.NOT {
				visit(e.X, !positive)
			}
		case *syntax.BinaryExpr:
			switch e.Op {
			case syntax.AND:
				if positive { // x and y: both are true
					visit(e.X, true)
					visit(e.Y, true)
				}
			case syntax.OR:
				if !positive { // not (x or y): both are false
					visit(e.X, false)
					visit(e.Y, false)
				}
			case syntax.EQL, syntax.NEQ:
				x, y := e.X, e.Y
				if isNone(x) {
					x, y = y, x // None == x
				}
				id, ok := x.(*syntax.Ident)
				if ok && isNone(y) && (e.Op == syntax.NEQ) == positive {
					b := canonical(binding(id))
					if b.Scope != resolve.Local && b.Scope != resolve.Cell && b.Scope != resolve.Global {
						return // e.g. a predeclared name
					}
					t := c.typeOf(id)
					if nt := withoutNone(t); nt != t {
						if facts == nil {
							facts = make(narrowings)
						}
						facts[b] = nt
					}
				}
			}
		}
	}
	visit(e, positive)
	return facts
}

// isNone reports whether e is the universal name None.
func isNone(e syntax.Expr) bool {
	id, ok := e.(*syntax.Ident)
	return ok && id.Name == "None" && binding(id).Scope == resolve.Universal
}

// withoutNone returns t without None, if t is a union containing it.
func withoutNone(t Type) Type {
	u, ok := t.(*UnionType)
	if !ok {
		return t
	}
	var rest []Type
	for _, e := range u.types {
		if e != None {
			rest = append(rest, e)
		}
	}
	if len(rest) == len(u.types) {
		return t
	}
	return Union(rest...)
}

// narrowed calls f with the narrowings in effect extended by facts.
func (c *checker) narrowed(facts narrowings, f func()) {
	saved := c.narrowings
	c.addNarrowings(facts)
	f()
	c.narrowings = saved
}

// addNarrowings extends the narrowings in effect by facts.
//
// A narrowings map is shared by the blocks that restore it on exit,
// so it is never modified in place, only replaced.
func (c *checker) addNarrowings(facts narrowings) {
	if len(facts) > 0 {
		next := make(narrowings, len(c.narrowings)+len(facts))
		maps.Copy(next, c.narrowings)
		maps.Copy(next, facts)
		c.narrowings = next
	}
}

// unnarrowed calls f with no narrowings in effect,
// as when checking the body of a nested function.
func (c *checker) unnarrowed(f func()) {
	saved := c.narrowings
	c.narrowings = nil
	f()
	c.narrowings = saved
}

// forgetAssigned ends the narrowings of the variables that stmt may assign.
func (c *checker) forgetAssigned(stmt syntax.Stmt) {
	if len(c.narrowings) == 0 {
		return
	}
	assigned := assignedVars(stmt)
	c.narrowings = maps.Clone(c.narrowings)
	maps.DeleteFunc(c.narrowings, func(b *resolve.Binding, _ Type) bool { return assigned[b] })
}

// assignedVars returns the set of (canonical) bindings of the
// variables that stmt may assign, including within nested statements.
func assignedVars(stmt syntax.Stmt) map[*resolve.Binding]bool {
	assigned := make(map[*resolve.Binding]bool)
	var target func(e syntax.Expr)
	target = func(e syntax.Expr) {
		switch e := e.(type) {
		case *syntax.Ident:
			assigned[canonical(binding(e))] = true
		case *syntax.ParenExpr:
			target(e.X)
		case *syntax.TupleExpr:
			for _, x := range e.List {
				target(x)
			}
		case *syntax.ListExpr:
			for _, x := range e.List {
				target(x)
			}
		}
	}
	syntax.Walk(stmt, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.AssignStmt:
			target(n.LHS)
		case *syntax.ForStmt:
			target(n.Vars)
		case *syntax.DefStmt:
			target(n.Name)
		case *syntax.LoadStmt:
			for _, id := range n.To {
				target(id)
			}
		case *syntax.TypeAliasStmt:
			target(n.Name)
		}
		return true
	})
	return assigned
}

// narrowAfterIf adds the narrowings that hold after the if statement
// because one of its branches cannot complete normally.
func (c *checker) narrowAfterIf(stmt *syntax.IfStmt) {
	var facts narrowings
	switch {
	case c.terminates(stmt.True):
		facts = c.facts(stmt.Cond, false)
	case c.terminates(stmt.False):
		facts = c.facts(stmt.Cond, true)
	}
	if len(facts) == 0 {
		return
	}
	// The variable may have been assigned by the other branch.
	assigned := assignedVars(stmt)
	maps.DeleteFunc(facts, func(b *resolve.Binding, _ Type) bool { return assigned[b] })
	c.addNarrowings(facts)
}

// terminates reports whether control cannot reach the end of the
// non-empty block, because it ends with a return, break, or continue
// statement, a call to a function that never returns such as fail,
// or an if statement both of whose branches terminate.
func (c *checker) terminates(body []syntax.Stmt) bool {
	if len(body) == 0 {
		return false
	}
	switch last := body[len(body)-1].(type) {
	case *syntax.ReturnStmt:
		return true
	case *syntax.BranchStmt:
		return last.Token == syntax.BREAK || last.Token == syntax.CONTINUE
	case *syntax.ExprStmt:
		return c.funcs[len(c.funcs)-1].fails[last]
	case *syntax.IfStmt:
		return c.terminates(last.True) && c.terminates(last.False)
	}
	return false
}
