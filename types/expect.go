// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

// Checking against expected types (bidirectional inference).
//
// Where the context of an expression determines the type it should
// have, such as the declared type of a variable to which it is
// assigned or the type of the parameter to which it is passed, the
// checker infers the type of the expression with that expected type
// in mind. This matters for literals whose type is not otherwise
// determined:
//
//   - a string literal whose expected type contains literal types
//     has a literal type, Literal["v"], rather than str;
//   - a dict literal (or comprehension) whose expected type is a dict
//     shape, or a union containing exactly one, is checked against the
//     shape, as pyright does;
//   - the elements of list, tuple, and dict literals and the bodies of
//     comprehensions, the branches of conditional expressions, and
//     the operands of 'or' have the expected types implied by theirs.
//
// The expected type is only a hint: the caller still checks that the
// resulting type is assignable to the type it wants. The expected
// types of expressions are recorded in the table (see
// [Table.ExpectedType]), for tools such as language servers.

import (
	"fmt"
	"strings"

	"go.starlark.net/internal/spell"
	"go.starlark.net/syntax"
)

// check infers the type of e, given the type expected of it (or nil).
func (c *checker) checkExpr(e syntax.Expr, want Type) Type {
	if want == nil || want == Any {
		return c.infer(e)
	}
	c.table.setExpected(e, want)
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return c.check(e.X, want)

	case *syntax.Literal:
		if e.Token == syntax.STRING {
			value := e.Value.(string)
			if has, _ := containsLiteral(want, value); has {
				return Literal(value)
			}
			return Str
		}

	case *syntax.DictExpr:
		if shape := expectedShape(want); shape != nil {
			return c.checkDictShape(e, shape)
		}
		k, v := expectedMapping(want)
		var keys, values []Type
		for _, entry := range e.List {
			entry := entry.(*syntax.DictEntry)
			keys = append(keys, c.check(entry.Key, k))
			values = append(values, c.check(entry.Value, v))
		}
		return DictRvalue(Union(keys...), Union(values...))

	case *syntax.ListExpr:
		elem := expectedElem(want)
		elems := make([]Type, len(e.List))
		for i, x := range e.List {
			elems[i] = c.check(x, elem)
		}
		return ListRvalue(Union(elems...))

	case *syntax.TupleExpr:
		elems := make([]Type, len(e.List))
		for i, x := range e.List {
			elems[i] = c.check(x, expectedTupleElem(want, i, len(e.List)))
		}
		return Tuple(elems...)

	case *syntax.Comprehension:
		return c.inferComprehension(e, want)

	case *syntax.CondExpr:
		cond := c.infer(e.Cond)
		var t, f Type
		c.narrowed(c.facts(e.Cond, true), func() { t = c.check(e.True, want) })
		c.narrowed(c.facts(e.Cond, false), func() { f = c.check(e.False, want) })
		if cond == Never {
			return Never
		}
		return Union(t, f)

	case *syntax.BinaryExpr:
		if e.Op == syntax.OR {
			// x or y: y is evaluated only if x is false.
			x := c.check(e.X, want)
			var y Type
			c.narrowed(c.facts(e.X, false), func() { y = c.check(e.Y, want) })
			return c.inferBinary(e.X, x, e.Op, e.OpPos, e.Y, y, false)
		}
	}
	return c.infer(e)
}

// expectedShape returns the dict shape expected of a dict literal
// whose expected type is want: want itself, or the only dict shape
// in the union want; or nil.
func expectedShape(want Type) *DictShape {
	var shape *DictShape
	for _, t := range Unfold(want) {
		if s, ok := t.(*DictShape); ok {
			if shape != nil {
				return nil // ambiguous
			}
			shape = s
		}
	}
	return shape
}

// expectedMapping returns the key and value types expected of the
// entries of a dict literal or comprehension whose expected type is
// want, from the dict and Mapping types among its elements; or nils.
func expectedMapping(want Type) (k, v Type) {
	var keys, values []Type
	for _, t := range Unfold(want) {
		switch t := t.(type) {
		case *DictType, *MappingType:
			kt, vt, _ := MappingTypes(t)
			keys = append(keys, kt)
			values = append(values, vt)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	return Union(keys...), Union(values...)
}

// expectedElem returns the type expected of the elements of a list
// literal or comprehension whose expected type is want, from the
// list, Sequence, and Collection types among its elements; or nil.
func expectedElem(want Type) Type {
	var elems []Type
	for _, t := range Unfold(want) {
		switch t := t.(type) {
		case *ListType, *SequenceType, *CollectionType:
			elems = append(elems, t.(collectionLike).ElemType())
		}
	}
	if len(elems) == 0 {
		return nil
	}
	return Union(elems...)
}

// expectedTupleElem returns the type expected of element i of a tuple
// literal of n elements whose expected type is want; or nil.
func expectedTupleElem(want Type, i, n int) Type {
	var elems []Type
	for _, t := range Unfold(want) {
		switch t := t.(type) {
		case *FixedTupleType:
			if len(t.elems) == n {
				elems = append(elems, t.elems[i])
			}
		case *HomogeneousTupleType, *SequenceType, *CollectionType:
			elems = append(elems, t.(collectionLike).ElemType())
		}
	}
	if len(elems) == 0 {
		return nil
	}
	return Union(elems...)
}

// checkDictShape checks a dict literal against the dict shape expected
// of it, and returns the shape. (Errors are reported here, so that the
// caller, which checks that the shape is assignable to the type it
// wants, reports no more.)
//
// Since a dict literal may be expected to have a shape only in typed
// code, or in the argument of a call (which untyped code checks too),
// its errors are reported in both.
func (c *checker) checkDictShape(e *syntax.DictExpr, shape *DictShape) Type {
	seen := make(map[string]bool)
	for _, entry := range e.List {
		entry := entry.(*syntax.DictEntry)
		key, ok := stringValue(entry.Key)
		if !ok {
			kt := c.check(entry.Key, Literals(shape.KeyNames()...))
			values := LiteralValues(kt)
			if len(values) == 0 || !allLiteralType(kt) {
				c.errorfUntyped(syntax.Start(entry.Key), "dict literal of type '%s' must have string literal keys, but got key of type '%s'", shape, kt)
				c.infer(entry.Value)
				continue
			}
			// A key of literal type: the value must suit each.
			var wants []Type
			for _, v := range values {
				k := shape.Key(v)
				if k == nil {
					if extra := shape.extraType(); extra != nil {
						wants = append(wants, extra)
						continue
					}
					c.errorUnknownKey(entry.Key, shape, v)
					continue
				}
				seen[v] = len(values) == 1
				wants = append(wants, k.Type)
			}
			c.checkShapeValue(entry, shape, kt.String(), wants...)
			continue
		}
		k := shape.Key(key)
		if k == nil {
			if extra := shape.extraType(); extra != nil {
				// (PEP 728) An extra item.
				c.checkShapeValue(entry, shape, syntax.Quote(key, false), extra)
				continue
			}
			c.errorUnknownKey(entry.Key, shape, key)
			c.infer(entry.Value)
			continue
		}
		seen[key] = true
		c.checkShapeValue(entry, shape, syntax.Quote(key, false), k.Type)
	}
	var missing []string
	for _, name := range shape.RequiredKeys() {
		if !seen[name] {
			missing = append(missing, syntax.Quote(name, false))
		}
	}
	if len(missing) > 0 {
		c.errorfUntyped(e.Lbrace, "dict literal of type '%s' is missing required key%s: %s",
			shape, plural(len(missing)), strings.Join(missing, ", "))
	}
	return shape
}

// checkShapeValue checks the value of an entry of a dict literal of a
// dict shape against the types of the key or keys it may have.
func (c *checker) checkShapeValue(entry *syntax.DictEntry, shape *DictShape, keyDesc string, wants ...Type) {
	var want Type
	if len(wants) == 1 {
		want = wants[0]
	}
	vt := c.check(entry.Value, want)
	for _, w := range wants {
		if !AssignableFrom(w, vt, c.ctx) {
			c.errorfUntyped(syntax.Start(entry.Value), "in dict literal of type '%s', key %s got value of type '%s', want '%s'%s",
				shape, keyDesc, vt, w, sameNameNote(w, vt))
			return
		}
	}
}

func (c *checker) errorUnknownKey(key syntax.Expr, shape *DictShape, name string) {
	c.errorfUntyped(syntax.Start(key), "dict literal of type '%s' has unknown key %s%s",
		shape, syntax.Quote(name, false), keyHint(name, shape.KeyNames()))
}

// keyHint returns a spelling suggestion for an unknown key.
func keyHint(name string, candidates []string) string {
	if n := spell.Nearest(name, candidates); n != "" {
		return fmt.Sprintf(" (did you mean %s?)", syntax.Quote(n, false))
	}
	return ""
}

// allLiteralType reports whether t is a literal type or a union of them.
func allLiteralType(t Type) bool {
	switch t := t.(type) {
	case *LiteralType:
		return true
	case *UnionType:
		return allLiterals(t)
	}
	return false
}

// checkDictComprehensionShape checks the body of a dict comprehension
// against the dict shape expected of it. Its keys must have literal
// types naming keys of the shape, and its values must suit each.
// (Whether the comprehension supplies the required keys cannot be
// determined.)
func (c *checker) checkDictComprehensionShape(entry *syntax.DictEntry, shape *DictShape) Type {
	kt := c.check(entry.Key, Literals(shape.KeyNames()...))
	values := LiteralValues(kt)
	if len(values) == 0 || !allLiteralType(kt) {
		c.errorfUntyped(syntax.Start(entry.Key), "dict comprehension of type '%s' must have keys of literal type, but got key of type '%s'", shape, kt)
		c.infer(entry.Value)
		return shape
	}
	var wants []Type
	for _, v := range values {
		if k := shape.Key(v); k != nil {
			wants = append(wants, k.Type)
		} else if extra := shape.extraType(); extra != nil {
			wants = append(wants, extra)
		} else {
			c.errorfUntyped(syntax.Start(entry.Key), "dict comprehension of type '%s' has unknown key %s%s",
				shape, syntax.Quote(v, false), keyHint(v, shape.KeyNames()))
		}
	}
	c.checkShapeValue(entry, shape, "of type '"+kt.String()+"'", wants...)
	return shape
}

// expectedTarget returns the type expected of the value assigned to
// the target of an (ordinary) assignment, or nil: the declared (or
// inferred) type of a variable, or the assignment type of a field or
// constant key. Targets whose operands might have effects, such as
// f().x, have no expected type, since their operands are evaluated
// after the value.
func (c *checker) expectedTarget(lhs syntax.Expr) Type {
	if c.untypedMode() {
		return nil
	}
	lhs = unparen(lhs)
	switch e := lhs.(type) {
	case *syntax.Ident:
		return c.table.BindingType(binding(e))
	case *syntax.DotExpr:
		if !pureExpr(e.X) {
			return nil
		}
	case *syntax.IndexExpr:
		if !pureExpr(e.X) || !pureExpr(e.Y) {
			return nil
		}
	default:
		return nil
	}
	var meet []Type
	c.quietly(func() { meet, _ = c.inferTarget(lhs, false) })
	if len(meet) == 1 {
		return meet[0]
	}
	return nil
}

func unparen(e syntax.Expr) syntax.Expr {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// pureExpr reports whether the evaluation of e (an identifier,
// literal, or dot or index expression of them) has no effects.
func pureExpr(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.Ident, *syntax.Literal:
		return true
	case *syntax.ParenExpr:
		return pureExpr(e.X)
	case *syntax.DotExpr:
		return pureExpr(e.X)
	case *syntax.IndexExpr:
		return pureExpr(e.X) && pureExpr(e.Y)
	}
	return false
}

// expectedArg returns the type of the parameter of callable to which
// argument i of the call (classified by ca) is passed, or nil.
func expectedArg(callable CallableType, ca *callArgs, i int) Type {
	if callable == nil {
		return nil
	}
	if i < ca.numPositional {
		if i < callable.NumPositionalParams() {
			return callable.ParamType(i)
		}
		return callable.VarargsType()
	}
	if j := keywordParamIndex(callable, argName(ca.args[i])); j >= 0 {
		return callable.ParamType(j)
	}
	return callable.KwargsType()
}

// constKeyNames returns the known constant keys of type t, for the
// spelling suggestions of unknown keys.
func constKeyNames(t Type, ctx Context) []string {
	switch t := t.(type) {
	case *DictShape:
		return t.KeyNames()
	case *Record:
		var names []string
		for _, f := range t.Fields() {
			if !f.Method {
				names = append(names, f.Name)
			}
		}
		return names
	}
	return FieldNames(t, ctx)
}
