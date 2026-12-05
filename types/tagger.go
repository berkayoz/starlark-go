// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"fmt"
	"slices"

	"go.starlark.net/internal/spell"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// A Module provides static type information about the environment of
// a file: its predeclared and universal symbols, and the type
// constructors they (and the module's existing globals) denote.
type Module interface {
	// PredeclaredType returns the type of the named predeclared
	// symbol, or nil (meaning Any) if unknown.
	PredeclaredType(name string) Type

	// UniversalType returns the type of the named universal
	// symbol, or nil (meaning Any) if unknown.
	UniversalType(name string) Type

	// TypeConstructor returns the type constructor denoted by the
	// named symbol of the specified scope (Global, Predeclared, or
	// Universal), or nil if it does not denote a type constructor.
	// (Global symbols are those defined by previous chunks of
	// a REPL session.)
	TypeConstructor(scope resolve.Scope, name string) Constructor

	// GlobalType returns the type of the named global variable
	// defined by a previous chunk of a REPL session, or nil (meaning
	// Any) if there is none or its type is unknown.
	GlobalType(name string) Type

	// Context returns the type context for this module.
	Context() Context
}

// A LoadableModule is a static view of a module loaded by a load
// statement: its exported symbols and their types.
type LoadableModule interface {
	// HasExport reports whether the module exports the named symbol.
	HasExport(name string) bool

	// Exports returns the names of the exported symbols.
	Exports() []string

	// ExportType returns the type of the named exported symbol, or
	// nil if it has none.
	ExportType(name string) Type

	// ExportConstructor returns the type constructor value of the
	// named exported symbol, or nil if it has none.
	ExportConstructor(name string) Constructor
}

// A Loader returns the static view of the named module, or an error.
//
// [Tag] calls the loader once for each load statement of the file, in
// order, with the module name of the statement (see
// [syntax.LoadStmt.ModuleName]); it reports an error returned by the
// loader, or a nil module, at the load statement.
type Loader func(module string) (LoadableModule, error)

// A tagger determines the types of the variables and functions of a
// resolved file, based solely on its type annotations. No type
// inference is done.
type tagger struct {
	table  *Table
	module Module
	loader Loader

	// stack of enclosing def statements (nil => toplevel)
	funcs []*resolve.Function

	// bindings of file-local load symbols
	loadBindings map[*resolve.Binding]bool

	// bindings of type aliases not yet defined
	pendingAliases map[*resolve.Binding]bool

	// docstrings that follow top-level statements
	docAfter map[syntax.Stmt]string

	// Interface files only (see interface.go):
	iface       bool
	decls       map[*resolve.Binding]*decl       // declarations of type constructors
	classByCtor map[Constructor]*resolve.Binding // the classes declared by the file
}

func (tg *tagger) errorf(pos syntax.Position, format string, args ...any) {
	tg.table.addError(pos, fmt.Sprintf(format, args...), false)
}

// errorfTyped reports an error that is relevant only in typed code.
func (tg *tagger) errorfTyped(pos syntax.Position, format string, args ...any) {
	tg.table.addError(pos, fmt.Sprintf(format, args...), true)
}

// Tag determines the types of the functions and variables of the
// specified file, which must have been successfully resolved with
// [syntax.FileOptions.ResolveTypes], based on its type annotations,
// and returns a new type table.
//
// The loader is used to obtain the types of loaded symbols, and the
// type constructors they denote (see [Loader]). If it is nil, loaded
// symbols are untyped, and cannot be used as types.
//
// Errors are recorded in the table; see [Table.Errors].
func Tag(file *syntax.File, module Module, loader Loader) *Table {
	tg := newTagger(module, loader)
	tg.docAfter = make(map[syntax.Stmt]string)
	for i, stmt := range file.Stmts {
		if alias, ok := stmt.(*syntax.TypeAliasStmt); ok {
			tg.pendingAliases[canonical(binding(alias.Name))] = true
		}
		if doc := docAfter(file.Stmts, i); doc != "" {
			tg.docAfter[stmt] = doc
		}
	}
	if file.Options.InterfaceFile {
		tg.prepareInterface(file.Stmts)
	}
	tg.stmts(file.Stmts)

	// Globals defined by previous chunks of a REPL session have the
	// types of their current values, as if this chunk followed their
	// first assignment, unless this chunk declares their types.
	if m, ok := file.Module.(*resolve.Module); ok {
		for _, b := range m.Globals {
			if !tg.table.hasBindingType(b) {
				if t := module.GlobalType(b.First.Name); t != nil {
					tg.table.bindingTypes[b] = Lvalue(t)
				}
			}
		}
	}
	return tg.table
}

// TagExpr is like [Tag] but for an expression, which must have been
// resolved by [resolve.ExprOptions].
func TagExpr(expr syntax.Expr, module Module) (*Table, error) {
	tg := newTagger(module, nil)
	tg.expr(expr)
	return tg.table, tg.table.Err()
}

func newTagger(module Module, loader Loader) *tagger {
	return &tagger{
		table:          newTable(),
		module:         module,
		loader:         loader,
		funcs:          []*resolve.Function{nil},
		loadBindings:   make(map[*resolve.Binding]bool),
		pendingAliases: make(map[*resolve.Binding]bool),
	}
}

// setUsesTypeSyntax marks the current def statement and the toplevel
// as using type syntax.
func (tg *tagger) setUsesTypeSyntax() {
	tg.table.usesTypeSyntax[nil] = true
	tg.table.usesTypeSyntax[tg.funcs[len(tg.funcs)-1]] = true
}

func binding(id *syntax.Ident) *resolve.Binding {
	return id.Binding.(*resolve.Binding)
}

// resolveConstructor returns the type constructor denoted by
// identifier id, or reports an error and returns nil.
func (tg *tagger) resolveConstructor(id *syntax.Ident) Constructor {
	b := binding(id)
	cb := canonical(b)
	switch cb.Scope {
	case resolve.Undefined:
		// The resolver has reported the error.
		return nil
	case resolve.Universal, resolve.Predeclared:
		// handled below
	case resolve.Global:
		if c := tg.table.Constructor(cb); c != nil {
			return c
		}
	default:
		// Non-file-level local names cannot be types. Don't allow
		// `x: Foo` to succeed if Foo is a local shadowing a type.
		if tg.loadBindings[cb] {
			if c := tg.table.Constructor(cb); c != nil {
				return c
			}
		}
		tg.errorf(id.NamePos, "local symbol '%s' cannot be used as a type", id.Name)
		return nil
	}

	if c := tg.module.TypeConstructor(cb.Scope, id.Name); c != nil {
		return c
	}
	if d := tg.decls[cb]; d != nil {
		// In an interface file, a type alias may be used before
		// its declaration.
		if d.state == declInProgress {
			tg.errorf(id.NamePos, "type alias '%s' refers to itself", id.Name)
			return nil
		}
		tg.declare(d)
		return tg.table.Constructor(cb)
	}
	if cb.Scope == resolve.Global && tg.pendingAliases[cb] {
		// A type alias used before its definition (or recursively).
		tg.errorf(id.NamePos, "name '%s' is not defined", id.Name)
		return nil
	}
	tg.errorf(id.NamePos, "%s symbol '%s' cannot be used as a type", cb.Scope, id.Name)
	return nil
}

// term extracts a type term from a type expression.
// typeParams maps the bindings of type parameters to their indices.
func (tg *tagger) term(e syntax.Expr, typeParams map[*resolve.Binding]int) Term {
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return tg.term(e.X, typeParams)

	case *syntax.BinaryExpr:
		// Syntactic sugar for union types: a|b.
		if e.Op == syntax.PIPE {
			x := tg.typeOrOpenTerm(e.X, typeParams)
			y := tg.typeOrOpenTerm(e.Y, typeParams)
			if isOpen(x) || isOpen(y) {
				return &decomposedUnion{x, y}
			}
			return Union(x.(Type), y.(Type))
		}
		tg.errorf(e.OpPos, "binary operator '%s' is not supported", e.Op)
		return Any

	case *syntax.TypeApplyExpr:
		ctor := tg.resolveConstructor(e.Fn)
		if ctor == nil {
			return Any
		}
		if tg.iface && !tg.completeClass(e.Fn.NamePos, ctor) {
			return Any
		}
		args := make([]Term, len(e.Args))
		open := false
		for i, arg := range e.Args {
			args[i] = tg.term(arg, typeParams)
			open = open || isOpen(args[i])
		}
		if open {
			return &decomposedApply{ctor, args}
		}
		t, err := ctor.Apply(args)
		if err != nil {
			tg.errorf(syntax.Start(e), "%v", err)
			return Any
		}
		return t

	case *syntax.Ident:
		if i, ok := typeParams[canonical(binding(e))]; ok {
			return &typeVar{e.Name, i}
		}
		ctor := tg.resolveConstructor(e)
		if ctor == nil {
			return Any
		}
		t, err := ctor.Apply(nil)
		if err != nil {
			tg.errorf(e.NamePos, "%v", err)
			return Any
		}
		return t

	case *syntax.Ellipsis:
		return Ellipsis

	case *syntax.Literal:
		// A string literal, which the parser permits as a type
		// argument for the use of application-defined constructors.
		if e.Token == syntax.STRING {
			return StringTerm{e.Value.(string)}
		}

	case *syntax.TupleExpr:
		if len(e.List) == 0 {
			return EmptyTupleTerm
		}

	case *syntax.ListExpr:
		terms := make([]Term, len(e.List))
		for i, elem := range e.List {
			terms[i] = tg.term(elem, typeParams)
		}
		return &TypeList{terms}

	case *syntax.DictExpr:
		d := new(TypeDict)
		seen := make(map[string]bool)
		for _, entry := range e.List {
			entry := entry.(*syntax.DictEntry)
			lit, ok := entry.Key.(*syntax.Literal)
			if !ok || lit.Token != syntax.STRING {
				tg.errorf(syntax.Start(entry.Key), "expected a string literal but got '%s'", exprString(entry.Key))
				continue
			}
			key := lit.Value.(string)
			value := tg.typeOrOpenTerm(entry.Value, typeParams)
			if seen[key] {
				tg.errorf(lit.TokenPos, "dictionary expression has duplicate key: %s", syntax.Quote(key, false))
				continue
			}
			seen[key] = true
			d.Keys = append(d.Keys, key)
			d.Values = append(d.Values, value)
		}
		return d
	}
	tg.errorf(syntax.Start(e), "unexpected expression '%s'", exprString(e))
	return Any
}

// typeOrOpenTerm extracts a type expression and checks that it is a
// Type or (if there are type parameters) a term that evaluates to one.
func (tg *tagger) typeOrOpenTerm(e syntax.Expr, typeParams map[*resolve.Binding]int) Term {
	t := tg.term(e, typeParams)
	if _, ok := t.(Type); ok {
		return t
	}
	if len(typeParams) > 0 && evaluatesToType(t) {
		return t
	}
	what := "is not a valid type"
	if len(typeParams) > 0 {
		what = "does not evaluate to a type"
	}
	tg.errorf(syntax.Start(e), "expression '%s' %s.", exprString(e), what)
	return Any
}

// typ extracts the type denoted by a type expression.
func (tg *tagger) typ(e syntax.Expr) Type {
	return tg.typeOrOpenTerm(e, nil).(Type)
}

// funcType computes the type of a def statement with annotations.
// It also returns the types denoted by the parameter annotations,
// parallel to def.Params (nil for an unannotated parameter), so that
// each annotation is evaluated, and its errors reported, only once.
func (tg *tagger) funcType(def *syntax.DefStmt, fn *resolve.Function) (*GeneralCallable, []Type) {
	annots := make([]Type, len(def.Params))
	for i := range def.Params {
		if annot := def.ParamType(i); annot != nil {
			annots[i] = tg.typ(annot)
		}
	}
	var (
		names      []string
		types      []Type
		mandatory  []bool
		varargs    Type
		kwargs     Type
		result     = Any
		starParam  *syntax.UnaryExpr
		numPosOrKw int
		numPosOnly int
	)
	for i, param := range def.Params {
		annot := annots[i]
		switch param := param.(type) {
		case *syntax.UnaryExpr:
			if param.Op == syntax.SLASH {
				// (interface files only; the resolver reports a
				// misplaced or repeated '/', so ignore one here)
				if starParam == nil && kwargs == nil && numPosOnly == 0 {
					numPosOnly = len(names)
				}
				continue
			}
			if param.Op == syntax.STAR {
				starParam = param
				if param.X != nil {
					varargs = Any
					if annot != nil {
						varargs = annot
					}
				}
			} else {
				kwargs = Any
				if annot != nil {
					kwargs = annot
				}
			}
			continue
		case *syntax.Ident:
			names = append(names, param.Name)
			mandatory = append(mandatory, true)
		case *syntax.BinaryExpr:
			names = append(names, param.X.(*syntax.Ident).Name)
			mandatory = append(mandatory, false)
		}
		if starParam == nil {
			numPosOrKw++
		}
		t := Any
		if annot != nil {
			t = annot
		}
		types = append(types, t)
	}
	if def.ResultType != nil {
		// The result of a property, or of the __getitem__ of a key,
		// declares a field, so it may be Required[T].
		if kind, _ := decoratorKind(def); kind == "property" || kind == "overload" && def.Name.Name == "__getitem__" {
			result, _ = tg.fieldType(def.ResultType)
		} else {
			result = tg.typ(def.ResultType)
		}
	}
	return NewCallable(names, types, numPosOnly, numPosOrKw, mandatory, varargs, kwargs, result), annots
}

// setIdentType records the declared type of the binding of id,
// which must be its first binding occurrence.
func (tg *tagger) setIdentType(pos syntax.Position, id *syntax.Ident, t Type, isDef bool) {
	if !tg.errorIfTypeAlreadySet(pos, id, isDef) {
		tg.table.setDeclaredType(binding(id), t)
	}
}

// errorIfTypeAlreadySet reports an error and returns true if id is
// not the first binding occurrence of its symbol.
func (tg *tagger) errorIfTypeAlreadySet(pos syntax.Position, id *syntax.Ident, isDef bool) bool {
	b := canonical(binding(id))
	if b.First != id {
		if isDef {
			// A def statement in typed code constitutes an implicit
			// type annotation on the function name, even if the
			// signature has no annotations. Therefore it must be the
			// first binding occurrence.
			tg.errorfTyped(id.NamePos, "function '%s' was previously declared", id.Name)
		} else {
			tg.errorfTyped(id.NamePos, "type annotation on '%s' may only appear at its declaration", id.Name)
		}
		if b.First != nil {
			tg.errorfTyped(b.First.NamePos, "'%s' previously declared here", id.Name)
		}
		tg.errorIfConstructor(pos, id)
		tg.table.clearType(b) // no usable type for this binding
		return true
	}
	return false
}

// errorIfConstructor reports an error and returns true if the
// symbol of id has been associated with a type constructor.
func (tg *tagger) errorIfConstructor(pos syntax.Position, id *syntax.Ident) bool {
	b := canonical(binding(id))
	if tg.table.ctors[b] != nil {
		// A type may not be redeclared, even with GlobalReassign.
		// TODO(bazel#27370): permit redeclaration in a REPL.
		tg.errorfTyped(pos, "type '%s' redeclared", id.Name)
		if b.First != nil {
			tg.errorfTyped(b.First.NamePos, "'%s' previously declared here", id.Name)
		}
		return true
	}
	return false
}

// setConstructor associates the type constructor with the binding of id.
func (tg *tagger) setConstructor(pos syntax.Position, id *syntax.Ident, ctor Constructor) {
	if tg.errorIfConstructor(pos, id) {
		return
	}
	tg.table.ctors[canonical(binding(id))] = ctor
}

func (tg *tagger) stmts(stmts []syntax.Stmt) {
	for _, stmt := range stmts {
		tg.stmt(stmt)
	}
}

func (tg *tagger) stmt(stmt syntax.Stmt) {
	switch stmt := stmt.(type) {
	case *syntax.AssignStmt:
		if tg.iface {
			// The parser permits only x = y and x = TypedDict(...).
			tg.declare(tg.decls[canonical(binding(stmt.LHS.(*syntax.Ident)))])
			return
		}
		if stmt.Type != nil {
			tg.setUsesTypeSyntax()
			t := tg.typ(stmt.Type)
			tg.setIdentType(syntax.Start(stmt), stmt.LHS.(*syntax.Ident), t, false)
		}
		for _, id := range boundIdents(stmt.LHS) {
			// TODO(bazel#27370): this is brittle if load binds globally.
			tg.errorIfConstructor(syntax.Start(stmt), id)
		}
		tg.expr(stmt.RHS) // may contain lambdas and casts
		tg.lhs(stmt.LHS)

	case *syntax.DefStmt:
		fn := stmt.Function.(*resolve.Function)
		tg.funcs = append(tg.funcs, fn)
		var annots []Type
		if stmt.HasTypeAnnotations() || tg.iface {
			var t *GeneralCallable
			t, annots = tg.funcType(stmt, fn)
			if !tg.errorIfTypeAlreadySet(stmt.Def, stmt.Name, true) {
				var declared Type = t
				if tg.iface {
					declared = documentDef(stmt, stmt.Name.Name, t)
				}
				tg.table.setDeclaredType(binding(stmt.Name), declared)
			}
			tg.table.funcTypes[fn] = t
			tg.setUsesTypeSyntax()
		} else {
			if !tg.errorIfTypeAlreadySet(stmt.Def, stmt.Name, true) {
				tg.table.setUnannotatedFunc(binding(stmt.Name), fn)
			}
		}
		tg.params(stmt.Params, annots)
		tg.stmts(stmt.Body)
		tg.funcs = tg.funcs[:len(tg.funcs)-1]

	case *syntax.LoadStmt:
		if !tg.iface { // (already tagged by prepareInterface)
			tg.load(stmt)
		}

	case *syntax.TypeAliasStmt:
		if tg.iface {
			tg.declare(tg.decls[canonical(binding(stmt.Name))])
		} else {
			tg.typeAlias(stmt)
		}

	case *syntax.ClassStmt:
		// (Only in interface files.)
		tg.declare(tg.decls[canonical(binding(stmt.Name))])

	case *syntax.VarStmt:
		t := tg.typ(stmt.Type)
		tg.setIdentType(syntax.Start(stmt), stmt.Name, t, false)
		tg.setUsesTypeSyntax()

	case *syntax.ExprStmt:
		tg.expr(stmt.X)

	case *syntax.IfStmt:
		tg.expr(stmt.Cond)
		tg.stmts(stmt.True)
		tg.stmts(stmt.False)

	case *syntax.ForStmt:
		tg.expr(stmt.X)
		tg.lhs(stmt.Vars)
		tg.stmts(stmt.Body)

	case *syntax.WhileStmt:
		tg.expr(stmt.Cond)
		tg.stmts(stmt.Body)

	case *syntax.ReturnStmt:
		if stmt.Result != nil {
			tg.expr(stmt.Result)
		}

	case *syntax.BranchStmt:
		// no-op
	}
}

// typeAlias tags a type alias statement.
func (tg *tagger) typeAlias(stmt *syntax.TypeAliasStmt) {
	tg.setUsesTypeSyntax()
	name := stmt.Name.Name
	doc := tg.docAfter[stmt]
	var ctor Constructor
	if len(stmt.Params) == 0 {
		ctor = &wrappedType{name: name, t: tg.typ(stmt.Value), doc: doc, pos: stmt.Name.NamePos}
	} else {
		typeParams := make(map[*resolve.Binding]int)
		for i, param := range stmt.Params {
			typeParams[canonical(binding(param))] = i
		}
		root := tg.typeOrOpenTerm(stmt.Value, typeParams)
		ctor = &compositeConstructor{name: name, arity: len(stmt.Params), root: root, doc: doc, pos: stmt.Name.NamePos}
	}
	tg.setIdentType(stmt.TypePos, stmt.Name, TypeT, false)
	tg.setConstructor(stmt.TypePos, stmt.Name, ctor)
	delete(tg.pendingAliases, canonical(binding(stmt.Name)))
}

// lhs visits the subexpressions of an assignment target.
func (tg *tagger) lhs(e syntax.Expr) {
	switch e := e.(type) {
	case *syntax.Ident:
		// no-op
	case *syntax.ParenExpr:
		tg.lhs(e.X)
	case *syntax.TupleExpr:
		for _, x := range e.List {
			tg.lhs(x)
		}
	case *syntax.ListExpr:
		for _, x := range e.List {
			tg.lhs(x)
		}
	default:
		tg.expr(e)
	}
}

// params records the types of the parameters of a def or lambda.
// annots, the types denoted by their annotations (see funcType), is
// nil or parallel to params.
func (tg *tagger) params(params []syntax.Expr, annots []Type) {
	for i, param := range params {
		var id *syntax.Ident
		switch param := param.(type) {
		case *syntax.Ident:
			id = param
		case *syntax.BinaryExpr:
			id = param.X.(*syntax.Ident)
			tg.expr(param.Y) // default value
		case *syntax.UnaryExpr:
			id, _ = param.X.(*syntax.Ident)
		}
		if id == nil {
			continue // bare *
		}
		// Unannotated parameters default to Any.
		t := Any
		if annots != nil && annots[i] != nil {
			tg.setUsesTypeSyntax()
			t = annots[i]
			if unary, ok := param.(*syntax.UnaryExpr); ok {
				if unary.Op == syntax.STAR {
					t = HomogeneousTuple(t)
				} else {
					t = Dict(Str, t)
				}
			}
		}
		tg.setIdentType(syntax.Start(param), id, t, false)
	}
}

func (tg *tagger) load(load *syntax.LoadStmt) {
	for _, id := range load.To {
		if id.Binding != nil { // the resolver does not bind load("m", "")
			tg.loadBindings[canonical(binding(id))] = true
		}
	}
	if tg.loader == nil {
		return // loaded symbols are untyped
	}
	modname := load.ModuleName()
	m, err := tg.loader(modname)
	if err != nil {
		tg.errorf(load.Load, "%v", err)
		return
	}
	if m == nil {
		tg.errorf(load.Load, "module '%s' not found", modname)
		return
	}
	for i, from := range load.From {
		to := load.To[i]
		if to.Binding == nil {
			continue // an empty name, reported by the resolver
		}
		if !m.HasExport(from.Name) {
			exports := slices.Sorted(slices.Values(m.Exports()))
			hint := ""
			if n := spell.Nearest(from.Name, exports); n != "" {
				hint = fmt.Sprintf(" (did you mean '%s'?)", n)
			}
			tg.errorf(from.NamePos, "module '%s' does not contain symbol '%s'%s", modname, from.Name, hint)
			continue
		}
		if t := m.ExportType(from.Name); t != nil {
			tg.setIdentType(load.Load, to, t, false)
		} else {
			// Even if the export has no type, check that the
			// local name was not already typed.
			tg.errorIfTypeAlreadySet(load.Load, to, false)
		}
		if c := m.ExportConstructor(from.Name); c != nil {
			tg.setConstructor(load.Load, to, c)
		}
	}
}

// expr visits an expression, looking for lambdas and casts.
func (tg *tagger) expr(e syntax.Expr) {
	syntax.Walk(e, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.CastExpr:
			tg.setUsesTypeSyntax()
			tg.table.castTypes[n] = tg.typ(n.Type)
			tg.expr(n.X)
			return false
		case *syntax.LambdaExpr:
			// Lambda parameters have no annotations.
			tg.params(n.Params, nil)
			tg.expr(n.Body)
			return false
		}
		return true
	})
}

// boundIdents returns the identifiers bound by an assignment target.
func boundIdents(lhs syntax.Expr) []*syntax.Ident {
	var ids []*syntax.Ident
	var visit func(e syntax.Expr)
	visit = func(e syntax.Expr) {
		switch e := e.(type) {
		case *syntax.Ident:
			ids = append(ids, e)
		case *syntax.ParenExpr:
			visit(e.X)
		case *syntax.TupleExpr:
			for _, x := range e.List {
				visit(x)
			}
		case *syntax.ListExpr:
			for _, x := range e.List {
				visit(x)
			}
		}
	}
	visit(lhs)
	return ids
}
