// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

// This file infers the types of variables initialized by empty list
// and dict literals from their later uses, as mypy does:
//
//	out = []               # out: list[str], from the append below
//	for x in xs:
//	    out.append(str(x))
//
// The type of an unannotated variable is otherwise inferred from its
// first assignment, but the element type of an empty literal is Never,
// which is useless for a variable: no element could be added to it.
// So the variable instead has a "partial" type, list[Any] or
// dict[Any, Any], until the first statement of the same function (or
// of the top level) that determines its element types:
//
//	x.append(v), x.insert(i, v)    list[T(v)]
//	x.extend(vs), x += vs          list[element type of vs]
//	x[k] = v, x.setdefault(k, v)   dict[T(k), T(v)]
//	x.update(m)                    dict[key and value types of m]
//	x.update(k=v, ...)             dict[str, T(v) | ...]
//	x = [a, ...], x = {k: v, ...}  the type of the non-empty literal
//
// Uses of the variable before that statement see the partial type.
// If no statement determines the element types, the assignment of the
// empty literal is reported as an error, which asks for an annotation.

import (
	"cmp"
	"slices"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// A partialVar is an unannotated variable whose first assignment was
// an empty list or dict literal, and whose element types have not yet
// been determined.
type partialVar struct {
	id   *syntax.Ident // the identifier of the first assignment
	dict bool          // a dict, not a list
	fn   *funcState    // the function in which the variable is assigned
}

// emptyLiteral reports whether t is the type of an empty list or dict
// literal, and whether it is a dict.
func emptyLiteral(t Type) (ok, dict bool) {
	switch t {
	case ListRvalue(Never):
		return true, false
	case DictRvalue(Never, Never):
		return true, true
	}
	return false, false
}

// inferPartial records the type of an unannotated variable id from its
// first assignment, of a value of type rhs.
func (c *checker) inferPartial(id *syntax.Ident, rhs Type) {
	b := canonical(binding(id))
	ok, dict := emptyLiteral(rhs)
	if !ok {
		c.table.setInferredType(b, Lvalue(rhs))
		return
	}
	if c.partials == nil {
		c.partials = make(map[*resolve.Binding]*partialVar)
	}
	c.partials[b] = &partialVar{id: id, dict: dict, fn: c.funcs[len(c.funcs)-1]}
	if dict {
		c.table.setInferredType(b, Dict(Any, Any))
	} else {
		c.table.setInferredType(b, List(Any))
	}
}

// partial returns the partial variable denoted by e, if e is (in
// parentheses or not) a variable with a partial type that was assigned
// by the current function.
func (c *checker) partial(e syntax.Expr) (*resolve.Binding, *partialVar) {
	if len(c.partials) == 0 || len(c.funcs) == 0 {
		return nil, nil
	}
	for {
		paren, ok := e.(*syntax.ParenExpr)
		if !ok {
			break
		}
		e = paren.X
	}
	id, ok := e.(*syntax.Ident)
	if !ok {
		return nil, nil
	}
	b := canonical(binding(id))
	p := c.partials[b]
	if p == nil || p.fn != c.funcs[len(c.funcs)-1] {
		return nil, nil
	}
	return b, p
}

// complete gives the partial variable b its type t, if t is a list or
// dict type (as p requires) whose element types are not Never.
func (c *checker) complete(b *resolve.Binding, p *partialVar, t Type) {
	if t == nil {
		return
	}
	switch t := Lvalue(t).(type) {
	case *ListType:
		if p.dict || t.elem == Never {
			return
		}
		c.table.setInferredType(b, t)
	case *DictType:
		if !p.dict || t.key == Never || t.value == Never {
			return
		}
		c.table.setInferredType(b, t)
	default:
		return
	}
	delete(c.partials, b)
}

// inferQuietly returns the type of e, without reporting its errors,
// which are reported when it is inferred again. Nor do its calls end
// the narrowings of field paths (see narrow.go), which they will when
// it is inferred again.
func (c *checker) inferQuietly(e syntax.Expr) (t Type) {
	epoch := c.epoch
	c.quietly(func() { t = c.infer(e) })
	c.epoch = epoch
	return t
}

// elemType returns the element type of the collection type t
// (or of each element of a union), or nil.
func (c *checker) elemType(t Type) Type {
	if t == Any {
		return Any
	}
	var elems []Type
	for _, u := range Unfold(t) {
		e, ok := ElemType(collectionView(u, c.ctx))
		if !ok {
			return nil
		}
		elems = append(elems, e)
	}
	return Union(elems...)
}

// mappingTypes returns the key and value types of the mapping type t
// (or of each element of a union), or nil.
func (c *checker) mappingTypes(t Type) (k, v Type) {
	if t == Any {
		return Any, Any
	}
	var keys, values []Type
	for _, u := range Unfold(t) {
		k, v, ok := MappingTypes(collectionView(u, c.ctx))
		if !ok {
			return nil, nil
		}
		keys = append(keys, k)
		values = append(values, v)
	}
	return Union(keys...), Union(values...)
}

// completeByCall completes the type of a partial variable x from a
// call to one of its methods that adds elements, such as x.append(v).
func (c *checker) completeByCall(call *syntax.CallExpr) {
	dot, ok := call.Fn.(*syntax.DotExpr)
	if !ok {
		return
	}
	b, p := c.partial(dot.X)
	if p == nil {
		return
	}
	ca := classifyArgs(call)
	if ca.varargs != nil || ca.kwargs != nil {
		return
	}
	var positional []syntax.Expr
	var named []syntax.Expr
	for i, arg := range ca.args {
		if i < ca.numPositional {
			positional = append(positional, arg)
		} else {
			named = append(named, argValue(arg))
		}
	}
	arg := func(i int) Type { return c.inferQuietly(positional[i]) }
	var t Type
	switch name := dot.Name.Name; {
	case !p.dict && name == "append" && len(positional) == 1 && len(named) == 0:
		t = List(arg(0))
	case !p.dict && name == "insert" && len(positional) == 2 && len(named) == 0:
		t = List(arg(1))
	case !p.dict && name == "extend" && len(positional) == 1 && len(named) == 0:
		if e := c.elemType(arg(0)); e != nil {
			t = List(e)
		}
	case p.dict && name == "setdefault" && len(positional) == 2 && len(named) == 0:
		t = Dict(arg(0), arg(1))
	case p.dict && name == "update" && len(positional) == 1 && len(named) == 0:
		if k, v := c.mappingTypes(arg(0)); k != nil {
			t = Dict(k, v)
		}
	case p.dict && name == "update" && len(positional) == 0 && len(named) > 0:
		values := make([]Type, len(named))
		for i, v := range named {
			values[i] = c.inferQuietly(v)
		}
		t = Dict(Str, Union(values...))
	}
	c.complete(b, p, t)
}

// completeByAssign completes the type of a partial variable from an
// assignment to it, or to one of its elements (x[k] = v), of a value
// of type rhs.
func (c *checker) completeByAssign(lhs syntax.Expr, rhs Type) {
	if index, ok := lhs.(*syntax.IndexExpr); ok {
		if b, p := c.partial(index.X); p != nil && p.dict {
			c.complete(b, p, Dict(c.inferQuietly(index.Y), rhs))
		}
		return
	}
	if b, p := c.partial(lhs); p != nil {
		c.complete(b, p, rhs) // e.g. x = [1, 2]
	}
}

// completeByAugmentedAssign completes the type of a partial variable
// from an augmented assignment to it, x += vs or x |= m.
func (c *checker) completeByAugmentedAssign(stmt *syntax.AssignStmt) {
	b, p := c.partial(stmt.LHS)
	if p == nil {
		return
	}
	switch {
	case !p.dict && stmt.Op == syntax.PLUS_EQ:
		if e := c.elemType(c.inferQuietly(stmt.RHS)); e != nil {
			c.complete(b, p, List(e))
		}
	case p.dict && stmt.Op == syntax.PIPE_EQ:
		if k, v := c.mappingTypes(c.inferQuietly(stmt.RHS)); k != nil {
			c.complete(b, p, Dict(k, v))
		}
	}
}

// reportPartials reports, in order, the variables of the function
// whose types remain partial at its end.
func (c *checker) reportPartials(fn *funcState) {
	var unresolved []*partialVar
	for b, p := range c.partials {
		if p.fn == fn {
			unresolved = append(unresolved, p)
			delete(c.partials, b)
		}
	}
	slices.SortFunc(unresolved, func(x, y *partialVar) int {
		px, py := x.id.NamePos, y.id.NamePos
		return cmp.Or(cmp.Compare(px.Line, py.Line), cmp.Compare(px.Col, py.Col))
	})
	for _, p := range unresolved {
		name := p.id.Name
		if p.dict {
			c.errorf(p.id.NamePos, "cannot infer the key and value types of the empty dict assigned to '%s'; annotate the variable, for example %s: dict[str, Any] = {}", name, name)
		} else {
			c.errorf(p.id.NamePos, "cannot infer the element type of the empty list assigned to '%s'; annotate the variable, for example %s: list[str] = []", name, name)
		}
	}
}
