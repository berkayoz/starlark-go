// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"strings"

	"go.starlark.net/syntax"
)

// A LiteralType is the type Literal["v"], whose only value is the
// string v. It is a subtype of str. A union of literal types, such as
// Literal["a", "b"], is an ordinary [UnionType], printed in the
// compact form.
//
// As in Python's typing module, a literal type applies only where it
// is the expected type: the checker gives a string literal the type
// Literal["v"] when it is checked against a type containing literal
// types (such as the declared type of a variable, or the type of a
// parameter), and the type str otherwise, so x = "a" infers str.
type LiteralType struct {
	Base
	internedType
	value  string
	quoted string // String(), precomputed for the sorting of unions
}

// Literal returns the type Literal[value].
func Literal(value string) *LiteralType {
	return intern(
		func() internKey { return internKey{kind: "Literal", n: -1, rest: value} },
		func() *LiteralType {
			return &LiteralType{value: value, quoted: "Literal[" + syntax.Quote(value, false) + "]"}
		})
}

// Literals returns the union of the literal types of the values,
// Literal[values...].
func Literals(values ...string) Type {
	elems := make([]Type, len(values))
	for i, v := range values {
		elems[i] = Literal(v)
	}
	return Union(elems...)
}

// Value returns the string value of the literal type.
func (t *LiteralType) Value() string  { return t.value }
func (t *LiteralType) String() string { return t.quoted }

func (t *LiteralType) Supertypes(ctx Context) []Type { return []Type{Str} }

// The operations of a literal are those of str.
func (t *LiteralType) Field(name string, ctx Context) Type { return builtinField(Str, name, ctx) }
func (t *LiteralType) Binary(op syntax.Token, that Type, thisLeft bool) Type {
	return Str.(HasBinary).Binary(op, widenLiteral(that), thisLeft)
}
func (t *LiteralType) ComparableWith(that Type, ctx Context) bool {
	return Str.(HasComparable).ComparableWith(widenLiteral(that), ctx)
}

// widenLiteral returns str if t is a literal type, and t otherwise.
func widenLiteral(t Type) Type {
	if _, ok := t.(*LiteralType); ok {
		return Str
	}
	return t
}

// WidenLiterals returns t with each literal type replaced by str,
// as for the inferred type of a variable.
func WidenLiterals(t Type) Type {
	switch t := t.(type) {
	case *LiteralType:
		return Str
	case *UnionType:
		if !t.hasLiterals() {
			return t
		}
		elems := make([]Type, len(t.types))
		for i, e := range t.types {
			elems[i] = widenLiteral(e)
		}
		return Union(elems...)
	}
	return t
}

// LiteralValues returns the values of the literal types among the
// elements of t (a literal type, or a union containing literal
// types), in sorted order, or nil if there are none.
func LiteralValues(t Type) []string {
	var values []string
	for _, e := range Unfold(t) {
		if lit, ok := e.(*LiteralType); ok {
			values = append(values, lit.value)
		}
	}
	return values
}

// hasLiterals reports whether some element of the union is a literal type.
func (u *UnionType) hasLiterals() bool {
	for _, e := range u.types {
		if _, ok := e.(*LiteralType); ok {
			return true
		}
	}
	return false
}

// containsLiteral reports whether t (a type or union) has literal type
// elements, and whether one of them is Literal[value].
func containsLiteral(t Type, value string) (hasLiterals, contains bool) {
	switch t := t.(type) {
	case *LiteralType:
		return true, t.value == value
	case *UnionType:
		if !t.hasLiterals() {
			return false, false
		}
		return true, t.contains(Literal(value))
	}
	return false, false
}

// writeLiterals prints a list of literal types in the compact form
// Literal["a", "b"].
func writeLiterals(buf *strings.Builder, lits []*LiteralType) {
	buf.WriteString("Literal[")
	for i, l := range lits {
		if i > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(syntax.Quote(l.value, false))
	}
	buf.WriteString("]")
}

// literalConstructor is the constructor Literal, which accepts one or
// more string literals: Literal["a", "b"]. Applied to no arguments, it
// is str, the most permissive literal type.
type literalConstructor struct{}

func (literalConstructor) String() string { return "Literal" }
func (literalConstructor) Apply(args []Term) (Type, error) {
	if len(args) == 0 {
		return Str, nil
	}
	elems := make([]Type, len(args))
	for i, arg := range args {
		switch arg := arg.(type) {
		case StringTerm:
			elems[i] = Literal(arg.Value)
		case *LiteralType:
			elems[i] = arg // Literal[Literal["a"]], as Python permits
		case *UnionType:
			if !allLiterals(arg) {
				return nil, fmt.Errorf("in application to Literal, got %s, expected a string literal", describeTerm(arg))
			}
			elems[i] = arg
		default:
			return nil, fmt.Errorf("in application to Literal, got %s, expected a string literal", describeTerm(arg))
		}
	}
	return Union(elems...), nil
}

func allLiterals(u *UnionType) bool {
	for _, e := range u.types {
		if _, ok := e.(*LiteralType); !ok {
			return false
		}
	}
	return true
}

// LiteralConstructor is the type constructor Literal.
var LiteralConstructor Constructor = literalConstructor{}
