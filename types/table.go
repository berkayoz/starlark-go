// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// An Error is a static type error.
type Error struct {
	Pos syntax.Position
	Msg string
}

func (e Error) Error() string { return e.Pos.String() + ": " + e.Msg }

// An ErrorList is a non-empty list of type errors.
// Like [resolve.ErrorList], its Error method reports only the first;
// iterate over the list to report them all.
type ErrorList []Error

func (e ErrorList) Error() string { return e[0].Error() }

// A Table holds the static type information for a Starlark file
// (or expression): the types of its variables, functions, and cast
// expressions, and the type constructors it defines or loads.
//
// This information comes from:
//   - declared types: from type annotations in var and assignment
//     statements (for ordinary variables), function parameter
//     annotations (for parameters), and the signatures of def
//     statements (for functions);
//   - inferred types: computed by the static type checker. These
//     never supersede a declared type;
//   - loaded types: the types of symbols loaded from other modules.
//
// A Table is populated by [Tag] and refined by [Check].
type Table struct {
	// types of bindings (declared or inferred); keyed by canonical binding.
	bindingTypes map[*resolve.Binding]Type
	// bindings whose types in bindingTypes were inferred by the checker.
	inferred map[*resolve.Binding]bool
	// functions with unannotated signatures, whose type is computed on demand.
	unannotated map[*resolve.Binding]*resolve.Function
	// type constructors associated with global or file-local bindings.
	ctors map[*resolve.Binding]Constructor
	// types of functions whose signatures have annotations
	// (and of lambdas, once refined by the checker).
	funcTypes map[*resolve.Function]*GeneralCallable
	// functions that use type syntax; nil key => toplevel.
	usesTypeSyntax map[*resolve.Function]bool
	// types of cast expressions.
	castTypes map[*syntax.CastExpr]Type
	// expected types of expressions (see expect.go).
	expected map[syntax.Expr]Type

	errors []tableError
}

type tableError struct {
	Error
	typedOnly bool // relevant only if the file uses type syntax
}

func newTable() *Table {
	return &Table{
		bindingTypes:   make(map[*resolve.Binding]Type),
		inferred:       make(map[*resolve.Binding]bool),
		unannotated:    make(map[*resolve.Binding]*resolve.Function),
		ctors:          make(map[*resolve.Binding]Constructor),
		funcTypes:      make(map[*resolve.Function]*GeneralCallable),
		usesTypeSyntax: make(map[*resolve.Function]bool),
		castTypes:      make(map[*syntax.CastExpr]Type),
		expected:       make(map[syntax.Expr]Type),
	}
}

func (t *Table) addError(pos syntax.Position, msg string, typedOnly bool) {
	t.errors = append(t.errors, tableError{Error{pos, msg}, typedOnly})
}

// Errors returns the errors recorded in the table, excluding errors
// relevant only to typed code if the file does not use type syntax.
func (t *Table) Errors() ErrorList {
	var errs ErrorList
	typed := t.ToplevelUsesTypeSyntax()
	for _, e := range t.errors {
		if typed || !e.typedOnly {
			errs = append(errs, e.Error)
		}
	}
	return errs
}

// Err returns the errors as an error (an [ErrorList]), or nil if there are none.
func (t *Table) Err() error {
	if errs := t.Errors(); len(errs) > 0 {
		return errs
	}
	return nil
}

// canonical returns the canonical binding for b: a free variable
// is represented by the binding of the variable it captures.
func canonical(b *resolve.Binding) *resolve.Binding {
	for b.Scope == resolve.Free {
		b = b.First.Binding.(*resolve.Binding)
	}
	return b
}

// BindingType returns the (declared or inferred) type of the binding,
// or nil if there is no static type information for it.
func (t *Table) BindingType(b *resolve.Binding) Type {
	b = canonical(b)
	if typ, ok := t.bindingTypes[b]; ok {
		return typ
	}
	if fn, ok := t.unannotated[b]; ok {
		return t.FuncType(fn)
	}
	return nil
}

// declaredType returns the type of the binding if it was declared
// (by an annotation, a def statement with annotations, a load
// statement, or the environment), or nil otherwise. Unlike
// BindingType, it excludes the types inferred by the checker, and
// those of functions with unannotated signatures.
func (t *Table) declaredType(b *resolve.Binding) Type {
	b = canonical(b)
	if t.inferred[b] {
		return nil
	}
	return t.bindingTypes[b]
}

// setInferredType records the inferred type of an untyped binding.
func (t *Table) setInferredType(b *resolve.Binding, typ Type) {
	b = canonical(b)
	t.bindingTypes[b] = typ
	t.inferred[b] = true
}

func (t *Table) hasBindingType(b *resolve.Binding) bool {
	b = canonical(b)
	_, ok1 := t.bindingTypes[b]
	_, ok2 := t.unannotated[b]
	return ok1 || ok2
}

func (t *Table) setDeclaredType(b *resolve.Binding, typ Type) {
	b = canonical(b)
	delete(t.unannotated, b)
	delete(t.inferred, b)
	t.bindingTypes[b] = typ
}

func (t *Table) setUnannotatedFunc(b *resolve.Binding, fn *resolve.Function) {
	b = canonical(b)
	delete(t.bindingTypes, b)
	t.unannotated[b] = fn
}

func (t *Table) clearType(b *resolve.Binding) {
	b = canonical(b)
	delete(t.bindingTypes, b)
	delete(t.inferred, b)
	delete(t.unannotated, b)
}

// Constructor returns the type constructor associated with a global
// or file-local binding by a type alias or load statement, or nil.
func (t *Table) Constructor(b *resolve.Binding) Constructor {
	return t.ctors[canonical(b)]
}

// FuncType returns the type of the function: its annotated type if it
// has one, otherwise a type whose parameters and result are all Any.
func (t *Table) FuncType(fn *resolve.Function) *GeneralCallable {
	if typ := t.funcTypes[fn]; typ != nil {
		return typ
	}
	return AllAnyFunc(fn)
}

// AnnotatedFuncType returns the declared type of a function whose
// signature has type annotations, or nil otherwise.
// (For lambdas, it returns the type with the inferred result type.)
func (t *Table) AnnotatedFuncType(fn *resolve.Function) *GeneralCallable {
	return t.funcTypes[fn]
}

// resultType returns the declared result type of a function (Any for toplevel).
func (t *Table) resultType(fn *resolve.Function) Type {
	if fn == nil {
		return Any
	}
	if typ := t.funcTypes[fn]; typ != nil {
		return typ.ResultType()
	}
	return Any
}

// ExpectedType returns the type that the checker expected of the
// expression e, because of its context, or nil if none: for example,
// the declared type of the variable to which it is assigned, the type
// of the parameter to which it is passed, or, for the element of a
// list literal, the element type expected of the list. For a dict
// literal expected to have a dict shape, the expected type of each
// value is the type of its key. Expected types are recorded only for
// the expressions of checked code (see [Check]).
func (t *Table) ExpectedType(e syntax.Expr) Type { return t.expected[e] }

func (t *Table) setExpected(e syntax.Expr, typ Type) { t.expected[e] = typ }

// CastType returns the type of a cast expression.
func (t *Table) CastType(e *syntax.CastExpr) Type { return t.castTypes[e] }

// UsesTypeSyntax reports whether the def function fn (or the
// toplevel, if fn is nil) is considered to use static type syntax:
// type annotations or cast expressions. A function uses type syntax
// if its signature or body (including nested lambdas, but not nested
// def statements) does; the toplevel uses type syntax if any part of
// the file does. Lambdas are never marked; check the nearest
// enclosing def or the toplevel instead.
func (t *Table) UsesTypeSyntax(fn *resolve.Function) bool {
	return t.usesTypeSyntax[fn]
}

// ToplevelUsesTypeSyntax reports whether any part of the file uses type syntax.
func (t *Table) ToplevelUsesTypeSyntax() bool { return t.usesTypeSyntax[nil] }

// AllAnyFunc returns the type of a function all of whose parameters
// and result have type Any, determined only by the names, optionality,
// and keyword-ness of its parameters.
func AllAnyFunc(fn *resolve.Function) *GeneralCallable {
	names, mandatory, numPositional := funcParams(fn)
	var varargs, kwargs Type
	if fn.HasVarargs {
		varargs = Any
	}
	if fn.HasKwargs {
		kwargs = Any
	}
	return NewCallable(names, nil, 0, numPositional, mandatory, varargs, kwargs, Any)
}

// funcParams returns the names and mandatory flags of the non-residual
// parameters of fn, in run-time order, and the number of positional
// (that is, not keyword-only) parameters.
func funcParams(fn *resolve.Function) (names []string, mandatory []bool, numPositional int) {
	for _, param := range fn.Params {
		switch param := param.(type) {
		case *syntax.Ident:
			names = append(names, param.Name)
			mandatory = append(mandatory, true)
		case *syntax.BinaryExpr:
			names = append(names, param.X.(*syntax.Ident).Name)
			mandatory = append(mandatory, false)
		}
	}
	numPositional = len(names) - kwonlyParams(fn)
	return
}

// kwonlyParams returns the number of keyword-only parameters of fn.
func kwonlyParams(fn *resolve.Function) int {
	n := 0
	seenStar := false
	for _, param := range fn.Params {
		switch param := param.(type) {
		case *syntax.UnaryExpr:
			if param.Op == syntax.STAR {
				seenStar = true
			}
		default:
			if seenStar {
				n++
			}
		}
	}
	return n
}
