// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

// This file defines the narrowing of the types of variables (and of
// field paths rooted at variables) by tests that exclude None, such as:
//
//	def f(x: int | None) -> int:
//	    if x == None:
//	        fail("no x")
//	    return x          # x: int
//
// A comparison x == None or x != None narrows the type of x to
// exclude None where the comparison is known to be false or true,
// respectively; and a truth test of x (if x:, while x:, x and ...)
// narrows it where x is known to be true, since None is false.
// Narrowing applies within the branches of an if statement or
// conditional expression, within the body of a while loop, in the
// right operand of 'and' or 'or', in the clauses of a comprehension
// that follow an 'if' clause and in its body, and after an if
// statement one of whose branches cannot complete normally (because
// it ends with return, break, continue, or a call to fail).
// Conditions may combine tests using not, and, and or.
//
// An assignment x = v (but not a for loop, or an annotated
// assignment, which declares the type of x) narrows the type of x
// to the elements of its union type that may hold the value of v;
// see narrowByAssignment.
//
// Narrowing of a variable is sound because a Starlark variable can
// be rebound only by its own function (there are no nonlocal
// declarations, and functions cannot assign globals): a narrowing
// ends at the first statement that may assign the variable, and does
// not extend into nested functions, which may be called later.
//
// A field path rooted at a variable, such as v.a or v.a.b, is
// narrowed similarly, but its value may also change without an
// assignment to the variable: the field may be assigned through
// another reference to the same value, or by a function. So the
// narrowing of a field path also ends at the first call (of any
// function, after its arguments are evaluated) and at the first
// assignment to any field or index (x.f = y or x[i] = y). A loop or
// comprehension that contains such a call or assignment ends it on
// entry, since a later iteration follows the call. Narrowing assumes
// that reading a field or index, or applying an operator, does not
// itself change the fields of a value, as is the case for the values
// of the language and should be for those of applications.
//
// This is an extension to the Java implementation, which does not
// narrow types.

import (
	"maps"
	"slices"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// A narrowKey identifies a narrowed variable (path == "") or field
// path (such as path == ".a.b" for v.a.b) by the canonical binding of
// its root variable.
type narrowKey struct {
	b    *resolve.Binding
	path string
}

// A narrowing is the narrowed type of a variable or field path.
type narrowing struct {
	t Type
	// For a field path, the value of checker.epoch when the
	// narrowing was established: it holds only while the epoch is
	// unchanged.
	epoch int
}

// narrowings maps variables and field paths to their narrowed types.
type narrowings map[narrowKey]narrowing

// narrowedVar returns the narrowed type of the (canonical) variable
// binding b, if any.
func (c *checker) narrowedVar(b *resolve.Binding) (Type, bool) {
	if len(c.narrowings) == 0 {
		return nil, false
	}
	n, ok := c.narrowings[narrowKey{b, ""}]
	return n.t, ok
}

// narrowedPath returns the narrowed type of the field path e, or nil.
func (c *checker) narrowedPath(e *syntax.DotExpr) Type {
	if len(c.narrowings) == 0 {
		return nil
	}
	if key, ok := narrowableKey(e); ok {
		if n, ok := c.narrowings[key]; ok && n.epoch == c.epoch {
			return n.t
		}
	}
	return nil
}

// narrowableKey returns the key of e, if e is a variable of the
// current function or file, or a field path rooted at one.
func narrowableKey(e syntax.Expr) (narrowKey, bool) {
	var names []string
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
			continue
		case *syntax.DotExpr:
			names = append(names, x.Name.Name)
			e = x.X
			continue
		case *syntax.Ident:
			b := canonical(binding(x))
			if b.Scope != resolve.Local && b.Scope != resolve.Cell && b.Scope != resolve.Global {
				return narrowKey{}, false // e.g. a predeclared name
			}
			var path strings.Builder
			for i := len(names) - 1; i >= 0; i-- {
				path.WriteByte('.')
				path.WriteString(names[i])
			}
			return narrowKey{b, path.String()}, true
		}
		return narrowKey{}, false
	}
}

// facts returns the narrowings implied by the truth (if positive) or
// falsity of the condition e.
func (c *checker) facts(e syntax.Expr, positive bool) narrowings {
	var facts narrowings
	// exclude records that the variable or field path x is not None.
	exclude := func(x syntax.Expr) {
		key, ok := narrowableKey(x)
		if !ok {
			return
		}
		var t Type
		if key.path == "" {
			t = c.typeOf(x.(*syntax.Ident))
		} else {
			// (Its errors, if any, were reported by the
			// inference of the condition.)
			c.quietly(func() { t = c.infer(x) })
		}
		if nt := withoutNone(t); nt != t {
			if facts == nil {
				facts = make(narrowings)
			}
			facts[key] = narrowing{nt, c.epoch}
		}
	}
	var visit func(e syntax.Expr, positive bool)
	// sequence visits x then y, both evaluated, in that order, so
	// that the facts of x hold while y is evaluated (as in
	// x != None and x.f != None). A call in y ends the narrowings
	// of the field paths tested by x.
	sequence := func(x, y syntax.Expr, positive bool) {
		visit(x, positive)
		if len(facts) > 0 && mayMutate(y) {
			maps.DeleteFunc(facts, func(k narrowKey, _ narrowing) bool { return k.path != "" })
		}
		saved := c.narrowings
		c.addNarrowings(facts)
		visit(y, positive)
		c.narrowings = saved
	}
	visit = func(e syntax.Expr, positive bool) {
		switch e := e.(type) {
		case *syntax.ParenExpr:
			visit(e.X, positive)
		case *syntax.Ident, *syntax.DotExpr:
			if positive { // x is true, so not None
				exclude(e)
			}
		case *syntax.UnaryExpr:
			if e.Op == syntax.NOT {
				visit(e.X, !positive)
			}
		case *syntax.BinaryExpr:
			switch e.Op {
			case syntax.AND:
				if positive { // x and y: both are true
					sequence(e.X, e.Y, true)
				}
			case syntax.OR:
				if !positive { // not (x or y): both are false
					sequence(e.X, e.Y, false)
				}
			case syntax.EQL, syntax.NEQ:
				x, y := e.X, e.Y
				if isNone(x) {
					x, y = y, x // None == x
				}
				if isNone(y) && (e.Op == syntax.NEQ) == positive {
					exclude(x)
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

// truthy returns the type of the values of type t that are true:
// t without None.
func truthy(t Type) Type {
	if t == None {
		return Never
	}
	return withoutNone(t)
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
//
// Since the body is not executed here, its calls and assignments do
// not end the narrowings of field paths in effect afterwards.
func (c *checker) unnarrowed(f func()) {
	saved, epoch := c.narrowings, c.epoch
	c.narrowings = nil
	f()
	c.narrowings, c.epoch = saved, epoch
}

// forget ends the narrowings whose keys satisfy pred.
func (c *checker) forget(pred func(narrowKey) bool) {
	if len(c.narrowings) == 0 {
		return
	}
	c.narrowings = maps.Clone(c.narrowings)
	maps.DeleteFunc(c.narrowings, func(k narrowKey, _ narrowing) bool { return pred(k) })
}

// forgetTargets ends the narrowings of the variables bound by the
// assignment target lhs, and of the field paths rooted at them.
func (c *checker) forgetTargets(lhs syntax.Expr) {
	if len(c.narrowings) == 0 {
		return
	}
	assigned := make(map[*resolve.Binding]bool)
	addBoundVars(assigned, lhs)
	c.forget(func(k narrowKey) bool { return assigned[k.b] })
}

// narrowByAssignment narrows the type of variable id, to which a
// value of type rhs has been assigned, to the elements of its union
// type that may hold the value: those to which an element of rhs is
// assignable. For example, after
//
//	x: list[int | str] | None = None
//	x = [1]
//
// x has type list[int | str], not list[int] (the type of the value),
// to which a str may not be appended.
//
// There is no narrowing if rhs is or includes Any, or if no element
// of the union may hold the value (an error has been reported).
func (c *checker) narrowByAssignment(id *syntax.Ident, rhs Type) {
	key, ok := narrowableKey(id)
	if !ok || rhs == Never {
		return
	}
	declared := Unfold(c.unnarrowedTypeOf(id))
	values := Unfold(rhs)
	if len(declared) < 2 || slices.Contains(values, Any) {
		return
	}
	var keep []Type
	for _, t := range declared {
		if slices.ContainsFunc(values, func(v Type) bool { return AssignableFrom(t, v, c.ctx) }) {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 || len(keep) == len(declared) {
		return
	}
	c.addNarrowings(narrowings{key: {Union(keep...), c.epoch}})
}

// unparenIdent returns the identifier e, if e is one, possibly in
// parentheses.
func unparenIdent(e syntax.Expr) (*syntax.Ident, bool) {
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
		case *syntax.Ident:
			return x, true
		default:
			return nil, false
		}
	}
}

// unnarrowedTypeOf returns the type of an identifier's symbol,
// disregarding narrowings.
func (c *checker) unnarrowedTypeOf(id *syntax.Ident) Type {
	saved := c.narrowings
	c.narrowings = nil
	defer func() { c.narrowings = saved }()
	return c.typeOf(id)
}

// forgetAssigned ends the narrowings of the variables that stmt may
// assign, and of the field paths rooted at them.
func (c *checker) forgetAssigned(stmt syntax.Stmt) {
	if len(c.narrowings) == 0 {
		return
	}
	assigned := assignedVars(stmt)
	c.forget(func(k narrowKey) bool { return assigned[k.b] })
}

// hasPathNarrowings reports whether some field path is narrowed.
func (c *checker) hasPathNarrowings() bool {
	for k := range c.narrowings {
		if k.path != "" {
			return true
		}
	}
	return false
}

// endPathNarrowings ends the narrowings of all field paths.
func (c *checker) endPathNarrowings() { c.epoch++ }

// endPathNarrowingsIfMutates ends the narrowings of all field paths if
// n may call a function or assign a field or index (see [mayMutate]).
// It is used on entry to loops and comprehensions.
func (c *checker) endPathNarrowingsIfMutates(n syntax.Node) {
	if c.hasPathNarrowings() && mayMutate(n) {
		c.endPathNarrowings()
	}
}

// mayMutate reports whether the evaluation of n may change the field
// of a value: whether it contains a call or an assignment to a field
// or index, other than within the body of a nested function.
func mayMutate(n syntax.Node) bool {
	found := false
	var visit func(n syntax.Node) bool
	visit = func(n syntax.Node) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *syntax.CallExpr:
			found = true
		case *syntax.AssignStmt:
			found = assignsFieldOrIndex(n.LHS)
		case *syntax.ForStmt:
			found = assignsFieldOrIndex(n.Vars)
		case *syntax.ForClause:
			found = assignsFieldOrIndex(n.Vars)
		case *syntax.DefStmt:
			// The default values are evaluated, but not the body.
			for _, param := range n.Params {
				syntax.Walk(param, visit)
			}
			return false
		case *syntax.LambdaExpr:
			for _, param := range n.Params {
				syntax.Walk(param, visit)
			}
			return false
		}
		return !found
	}
	syntax.Walk(n, visit)
	return found
}

// assignsFieldOrIndex reports whether the assignment target lhs
// assigns a field or an index.
func assignsFieldOrIndex(lhs syntax.Expr) bool {
	switch e := lhs.(type) {
	case *syntax.DotExpr, *syntax.IndexExpr:
		return true
	case *syntax.ParenExpr:
		return assignsFieldOrIndex(e.X)
	case *syntax.TupleExpr:
		for _, x := range e.List {
			if assignsFieldOrIndex(x) {
				return true
			}
		}
	case *syntax.ListExpr:
		for _, x := range e.List {
			if assignsFieldOrIndex(x) {
				return true
			}
		}
	}
	return false
}

// assignedVars returns the set of (canonical) bindings of the
// variables that stmt may assign, including within nested statements.
func assignedVars(stmt syntax.Stmt) map[*resolve.Binding]bool {
	assigned := make(map[*resolve.Binding]bool)
	syntax.Walk(stmt, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.AssignStmt:
			addBoundVars(assigned, n.LHS)
		case *syntax.ForStmt:
			addBoundVars(assigned, n.Vars)
		case *syntax.DefStmt:
			addBoundVars(assigned, n.Name)
		case *syntax.LoadStmt:
			for _, id := range n.To {
				addBoundVars(assigned, id)
			}
		case *syntax.TypeAliasStmt:
			addBoundVars(assigned, n.Name)
		}
		return true
	})
	return assigned
}

// addBoundVars adds to the set the (canonical) bindings of the
// variables bound by the assignment target e.
func addBoundVars(set map[*resolve.Binding]bool, e syntax.Expr) {
	switch e := e.(type) {
	case *syntax.Ident:
		set[canonical(binding(e))] = true
	case *syntax.ParenExpr:
		addBoundVars(set, e.X)
	case *syntax.TupleExpr:
		for _, x := range e.List {
			addBoundVars(set, x)
		}
	case *syntax.ListExpr:
		for _, x := range e.List {
			addBoundVars(set, x)
		}
	}
}

// narrowAfterIf adds the narrowings that hold after the if statement
// because one of its branches cannot complete normally.
func (c *checker) narrowAfterIf(stmt *syntax.IfStmt) {
	var facts narrowings
	var other []syntax.Stmt // the branch that may complete normally
	switch {
	case c.terminates(stmt.True):
		facts, other = c.facts(stmt.Cond, false), stmt.False
	case c.terminates(stmt.False):
		facts, other = c.facts(stmt.Cond, true), stmt.True
	}
	if len(facts) == 0 {
		return
	}
	// The variable may have been assigned by the other branch,
	// and a field by a call or assignment within it.
	assigned := assignedVars(stmt)
	mutates := false
	for _, s := range other {
		mutates = mutates || mayMutate(s)
	}
	maps.DeleteFunc(facts, func(k narrowKey, _ narrowing) bool {
		return assigned[k.b] || k.path != "" && mutates
	})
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
