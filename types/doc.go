// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"go.starlark.net/syntax"
)

// Optional interfaces through which types, type constructors, and
// callables describe themselves to tools such as language servers and
// stub writers. Each may be implemented by application-defined types.
// [Record], [DictShape], and [DocumentedCallable] implement them, as do
// the type aliases and declarations of interface files.
type (
	// HasDoc is implemented by types, type constructors, and
	// callables that have a documentation string.
	HasDoc interface {
		Doc() string
	}

	// HasFieldDocs is implemented by types whose fields (or
	// constant keys) have documentation strings. FieldDoc returns
	// the doc string of the named field, or "".
	HasFieldDocs interface {
		FieldDoc(name string) string
	}

	// HasRequiredFields is implemented by types some of whose
	// fields (or keys) must be supplied on construction, such as the
	// required fields of a [Record] or the required keys of a
	// [DictShape].
	HasRequiredFields interface {
		Required(name string) bool
	}

	// HasParamDocs is implemented by callables whose parameters have
	// documentation strings. ParamDoc returns the doc string of the
	// named parameter, or "".
	HasParamDocs interface {
		ParamDoc(name string) string
	}

	// HasPosition is implemented by types, constructors, and
	// callables that know the position of their declaration, such
	// as those declared in interface files.
	HasPosition interface {
		Position() syntax.Position
	}

	// HasFieldPositions is implemented by types that know the
	// positions of the declarations of their fields (or keys).
	// FieldPosition returns the position of the named field's
	// declaration, or the zero Position if unknown.
	HasFieldPositions interface {
		FieldPosition(name string) syntax.Position
	}
)

// DocOf returns the doc string of x (a type, constructor, or callable)
// if it implements [HasDoc], or "".
func DocOf(x any) string {
	if h, ok := x.(HasDoc); ok {
		return h.Doc()
	}
	return ""
}

// FieldDocOf returns the doc string of the named field of type t: that
// reported by t (see [HasFieldDocs]), or else by its first supertype
// that documents the field.
func FieldDocOf(t Type, name string, ctx Context) string {
	seen := make(map[Type]bool)
	var visit func(t Type) string
	visit = func(t Type) string {
		if seen[t] {
			return ""
		}
		seen[t] = true
		if h, ok := t.(HasFieldDocs); ok {
			if doc := h.FieldDoc(name); doc != "" {
				return doc
			}
		}
		for _, super := range Supertypes(t, ctx) {
			if doc := visit(super); doc != "" {
				return doc
			}
		}
		return ""
	}
	return visit(t)
}

// IsRequired reports whether the named field of type t is required
// (see [HasRequiredFields]).
func IsRequired(t Type, name string) bool {
	h, ok := t.(HasRequiredFields)
	return ok && h.Required(name)
}

// PositionOf returns the declaration position of x if it implements
// [HasPosition], or the zero Position.
func PositionOf(x any) syntax.Position {
	if h, ok := x.(HasPosition); ok {
		return h.Position()
	}
	return syntax.Position{}
}

// -- documented callables --

// A CallableDoc documents a callable: its name, doc string,
// per-parameter doc strings, and declaration position.
type CallableDoc struct {
	Name      string
	Doc       string
	ParamDocs map[string]string // by parameter name (including *args and **kwargs names)
	Pos       syntax.Position   // declaration position, if known
}

// A DocumentedCallable is a callable type that carries documentation:
// the function's name, doc string, and per-parameter doc strings. It
// has the signature of, and is assignable to and from, the callable it
// documents; it is a distinct type, but prints like it.
//
// Pass one to starlark.NewTypedBuiltin to document a built-in.
type DocumentedCallable struct {
	Base
	c   CallableType
	doc CallableDoc
}

var (
	_ CallableType = (*DocumentedCallable)(nil)
	_ HasDoc       = (*DocumentedCallable)(nil)
	_ HasParamDocs = (*DocumentedCallable)(nil)
	_ HasPosition  = (*DocumentedCallable)(nil)
)

// Document returns a documented callable with the signature of c.
// If c is itself a DocumentedCallable, its signature is used.
func Document(c CallableType, doc CallableDoc) *DocumentedCallable {
	if d, ok := c.(*DocumentedCallable); ok {
		c = d.c
	}
	return &DocumentedCallable{c: c, doc: doc}
}

// Callable returns the undocumented callable type.
func (d *DocumentedCallable) Callable() CallableType { return d.c }

// Name returns the documented name of the callable.
func (d *DocumentedCallable) Name() string { return d.doc.Name }

// Doc returns the doc string of the callable.
func (d *DocumentedCallable) Doc() string { return d.doc.Doc }

// ParamDoc returns the doc string of the named parameter, or "".
func (d *DocumentedCallable) ParamDoc(name string) string { return d.doc.ParamDocs[name] }

// Position returns the declaration position of the callable, if known.
func (d *DocumentedCallable) Position() syntax.Position { return d.doc.Pos }

// CallableDoc returns the documentation of the callable.
func (d *DocumentedCallable) CallableDoc() CallableDoc { return d.doc }

func (d *DocumentedCallable) String() string               { return d.c.String() }
func (d *DocumentedCallable) ParamNames() []string         { return d.c.ParamNames() }
func (d *DocumentedCallable) NumNonResidualParams() int    { return d.c.NumNonResidualParams() }
func (d *DocumentedCallable) NumPositionalOnlyParams() int { return d.c.NumPositionalOnlyParams() }
func (d *DocumentedCallable) NumPositionalParams() int     { return d.c.NumPositionalParams() }
func (d *DocumentedCallable) NumMandatoryParams() int      { return d.c.NumMandatoryParams() }
func (d *DocumentedCallable) ParamType(i int) Type         { return d.c.ParamType(i) }
func (d *DocumentedCallable) IsMandatory(i int) bool       { return d.c.IsMandatory(i) }
func (d *DocumentedCallable) VarargsType() Type            { return d.c.VarargsType() }
func (d *DocumentedCallable) KwargsType() Type             { return d.c.KwargsType() }
func (d *DocumentedCallable) ResultType() Type             { return d.c.ResultType() }
func (d *DocumentedCallable) Lvalue() Type                 { return d }
func (d *DocumentedCallable) AssignableFrom(t Type, ctx Context) bool {
	return callableAssignable(d, t, ctx)
}

// WithResultType returns a documented callable with the same
// documentation and a different result type.
func (d *DocumentedCallable) WithResultType(result Type) CallableType {
	if result == d.c.ResultType() {
		return d
	}
	return Document(d.c.WithResultType(result), d.doc)
}
