// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

import (
	"fmt"

	"go.starlark.net/internal/session"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// An analysis is the analysis of one file in a snapshot.
type analysis struct {
	snap *session.Snapshot
	// root is the root file on whose behalf the file is analyzed:
	// the file itself, or the file of a request that looks for
	// references in other files (see [session.Snapshot.LoadIn]).
	root    string
	name    string
	content []byte
	mod     *iface.Module // nil if the file could not be read
	info    *types.Info   // nil if the file has no type information

	// repaired reports whether mod is the module of a repaired
	// version of content (see [session.Snapshot.Module]), with the same
	// positions.
	repaired bool
}

// analyze analyzes the named file as a root file.
func analyze(s *session.Snapshot, name string) (*analysis, error) {
	return analyzeIn(s, name, name)
}

// analyzeIn analyzes the named file loaded on behalf of the root file
// root, in the project of root.
func analyzeIn(s *session.Snapshot, root, name string) (*analysis, error) {
	content, err := s.ReadFile(name)
	if err != nil {
		return nil, err
	}
	m, repaired, err := s.ModuleIn(root, name)
	if err != nil {
		return nil, err
	}
	return &analysis{snap: s, root: root, name: name, content: content, mod: m, info: s.Info(m), repaired: repaired}, nil
}

// analyzeContent analyzes the named file with modified contents.
func analyzeContent(s *session.Snapshot, name string, content []byte) (*analysis, error) {
	m, err := s.LoadContent(name, content)
	if err != nil {
		return nil, err
	}
	return &analysis{snap: s, root: name, name: name, content: content, mod: m, info: s.Info(m)}, nil
}

func (a *analysis) file() *syntax.File {
	if a.mod == nil {
		return nil
	}
	return a.mod.File
}

// typeOf returns the type of an expression, or nil.
func (a *analysis) typeOf(e syntax.Expr) types.Type {
	if a.info == nil || e == nil {
		return nil
	}
	if t := a.info.TypeOf(e); t != nil {
		return t
	}
	if id, ok := e.(*syntax.Ident); ok {
		return a.identType(id)
	}
	return nil
}

// identType returns the type of an identifier's binding.
func (a *analysis) identType(id *syntax.Ident) types.Type {
	b := bindingOf(id)
	if b == nil {
		return nil
	}
	switch b.Scope {
	case resolve.Universal:
		if c := types.InterfaceUniverse[id.Name]; c != nil {
			return nil
		}
		return typeCtxUniversal(id.Name)
	case resolve.Predeclared:
		if a.mod != nil && a.mod.Env != nil {
			if pm := a.mod.Env.Predeclared(); pm != nil {
				return pm.ExportType(id.Name)
			}
		}
		return nil
	}
	if a.info != nil {
		if t := a.info.BindingType(b); t != nil {
			return t
		}
	}
	if a.mod != nil && a.mod.Table != nil {
		return a.mod.Table.BindingType(b)
	}
	return nil
}

// nameType returns the type of the value of an identifier: its
// recorded type, or the type of its binding if it is not local. The
// checker gives the target of an assignment in untyped code the type
// Any, while its uses have the type of the assigned value; so, as
// Pyright does, a target whose type would be Any has the type of the
// value assigned to it, unless it is declared Any.
func (a *analysis) nameType(id *syntax.Ident, path []syntax.Node) types.Type {
	b := canonical(bindingOf(id))
	typ := a.typeOf(id)
	if t := a.identType(id); typ == nil || t != nil && b != nil && b.Scope != resolve.Local && b.Scope != resolve.Cell {
		if t != nil {
			typ = t
		}
	}
	if typ == nil || typ == types.Any {
		if rhs := assignedValue(path, id); rhs != nil {
			if t := a.typeOf(rhs); t != nil {
				typ = t
			}
		}
	}
	return typ
}

// assignedValue returns the value assigned to id by the innermost
// assignment of the path, x = v or x, y = v, w (but not x: T = v or
// x += v), or nil.
func assignedValue(path []syntax.Node, id *syntax.Ident) syntax.Expr {
	for i := len(path) - 1; i >= 0; i-- {
		assign, ok := path[i].(*syntax.AssignStmt)
		if !ok {
			continue
		}
		if assign.Op != syntax.EQ || assign.Type != nil {
			return nil
		}
		lhs, rhs := unparen(assign.LHS), unparen(assign.RHS)
		if lhs == id {
			return rhs
		}
		ls, rs := tupleElems(lhs), tupleElems(rhs)
		if ls == nil || len(ls) != len(rs) {
			return nil
		}
		for j, l := range ls {
			if unparen(l) == id {
				return rs[j]
			}
		}
		return nil
	}
	return nil
}

// tupleElems returns the elements of a tuple or list expression, or nil.
func tupleElems(e syntax.Expr) []syntax.Expr {
	switch e := e.(type) {
	case *syntax.TupleExpr:
		return e.List
	case *syntax.ListExpr:
		return e.List
	}
	return nil
}

// expectedOf returns the type expected of an expression, or nil.
func (a *analysis) expectedOf(e syntax.Expr) types.Type {
	if a.info == nil || e == nil {
		return nil
	}
	return a.info.ExpectedType(e)
}

// constructorOf returns the type constructor denoted by an identifier
// (in a type expression), or nil.
func (a *analysis) constructorOf(id *syntax.Ident) types.Constructor {
	b := bindingOf(id)
	if b == nil {
		return nil
	}
	switch b.Scope {
	case resolve.Universal:
		return types.InterfaceUniverse[id.Name]
	case resolve.Predeclared:
		if a.mod != nil && a.mod.Env != nil {
			return a.mod.Env.TypeConstructor(resolve.Predeclared, id.Name)
		}
		return nil
	}
	if a.mod != nil && a.mod.Table != nil {
		return a.mod.Table.Constructor(canonical(b))
	}
	return nil
}

// A location is a range in a file, as syntax positions.
type location struct {
	start, end syntax.Position
}

func (l location) valid() bool { return l.start.IsValid() }

// key returns a comparable key for the location.
func (l location) key() string {
	return fmt.Sprintf("%s:%d:%d-%d:%d", l.start.Filename(), l.start.Line, l.start.Col, l.end.Line, l.end.Col)
}

func identLoc(id *syntax.Ident) location {
	start, end := id.Span()
	return location{start, end}
}

func nodeLoc(n syntax.Node) location {
	start, end := n.Span()
	return location{start, end}
}

// pointLoc returns the location of the token at a position, or of
// the position itself, found by loading its file.
func pointLoc(s *session.Snapshot, p syntax.Position) location {
	if !p.IsValid() {
		return location{}
	}
	if m, _, err := s.Module(p.Filename()); err == nil && m.File != nil {
		path := pathAt(m.File, p)
		if n := innermost(path); n != nil {
			switch n := n.(type) {
			case *syntax.Ident, *syntax.Literal:
				if samePos(startPos(n), p) {
					return nodeLoc(n)
				}
			}
		}
	}
	return location{p, p}
}

// A decl describes the declaration of a name in a module: the
// defining identifier, and the statement that declares it.
type decl struct {
	mod  *iface.Module
	id   *syntax.Ident // the defining identifier
	stmt syntax.Stmt   // its toplevel statement (nil for locals)
	load *iface.LoadResult
	from string // the exported name, for a loaded name
}

// declOf returns the toplevel declaration that binds id (the first
// binding use of a global or file-local binding) in module m.
func declOf(m *iface.Module, id *syntax.Ident) decl {
	d := decl{mod: m, id: id}
	if m.File == nil {
		return d
	}
	for _, stmt := range m.File.Stmts {
		if !contains(stmt, startPos(id)) {
			continue
		}
		d.stmt = stmt
		if load, ok := stmt.(*syntax.LoadStmt); ok {
			for i, to := range load.To {
				if to == id {
					d.from = load.From[i].Name
				}
			}
			for _, res := range m.Loads {
				if res.Stmt == load {
					d.load = res
				}
			}
		}
		break
	}
	return d
}

// origin follows a declaration through loads and re-exports (x = y,
// where y is loaded or another alias) to the declaration of the
// value. It returns the identifier and its module.
func origin(m *iface.Module, id *syntax.Ident) (*iface.Module, *syntax.Ident) {
	for depth := 0; depth < 32; depth++ {
		d := declOf(m, id)
		switch stmt := d.stmt.(type) {
		case *syntax.LoadStmt:
			if d.load == nil || d.load.Module == nil {
				return m, id
			}
			next := d.load.Module.ExportBinding(d.from)
			if next == nil || next.First == nil {
				return m, id
			}
			m, id = d.load.Module, next.First
			continue
		case *syntax.AssignStmt:
			// A re-export: x = y, where y is loaded (or, in an
			// interface file, any alias).
			if stmt.LHS == id {
				if rhs, ok := unparen(stmt.RHS).(*syntax.Ident); ok {
					if b := bindingOf(rhs); b != nil && b.First != nil && b.First != id &&
						(b.Scope == resolve.Global || b.Scope == resolve.Local || b.Scope == resolve.Cell) &&
						(m.IsInterface() || isLoadIdent(m, b.First)) {
						id = b.First
						continue
					}
				}
			}
		}
		return m, id
	}
	return m, id
}

// bindingDecl returns the module and defining identifier of the
// binding of an identifier of the analyzed file, following loads and
// re-exports if follow is set. It returns nil for universal and
// undefined names.
func (a *analysis) bindingDecl(id *syntax.Ident, follow bool) (*iface.Module, *syntax.Ident) {
	b := canonical(bindingOf(id))
	if b == nil {
		return nil, nil
	}
	switch b.Scope {
	case resolve.Predeclared:
		if a.mod == nil || a.mod.Env == nil {
			return nil, nil
		}
		pm, ok := a.mod.Env.Predeclared().(*iface.Module)
		if !ok {
			return nil, nil
		}
		eb := pm.ExportBinding(id.Name)
		if eb == nil || eb.First == nil {
			return nil, nil
		}
		if follow {
			return origin(pm, eb.First)
		}
		return pm, eb.First
	case resolve.Universal, resolve.Undefined:
		return nil, nil
	}
	if b.First == nil {
		return nil, nil
	}
	if follow && (b.Scope == resolve.Global || b.Scope == resolve.Local || b.Scope == resolve.Cell) {
		return origin(a.mod, b.First)
	}
	return a.mod, b.First
}

// paramDecl returns the location of the declaration of the named
// parameter of a callable, if it was declared by a def statement
// (of a Starlark or interface file), or of the field of a record or
// shape whose constructor it is.
func paramDecl(s *session.Snapshot, callee types.Type, name string) location {
	if c, ok := callee.(*types.ClassType); ok {
		if f, ok := fieldOf(c.InstanceType(), name); ok && f.pos.IsValid() {
			return pointLoc(s, f.pos)
		}
	}
	p := posOf(callee)
	if !p.IsValid() {
		if c := callableOf(callee); c != nil {
			p = posOf(c)
		}
	}
	if !p.IsValid() {
		return location{}
	}
	m, _, err := s.Module(p.Filename())
	if err != nil || m.File == nil {
		return location{}
	}
	var def *syntax.DefStmt
	syntax.Walk(m.File, func(n syntax.Node) bool {
		if d, ok := n.(*syntax.DefStmt); ok && (samePos(d.Def, p) || samePos(d.Name.NamePos, p)) {
			def = d
		}
		return def == nil
	})
	if def == nil {
		return location{}
	}
	if id := paramIdent(def, name); id != nil {
		return identLoc(id)
	}
	return identLoc(def.Name)
}

// paramIdent returns the identifier of the named parameter of a def.
func paramIdent(def *syntax.DefStmt, name string) *syntax.Ident {
	for _, param := range def.Params {
		var id *syntax.Ident
		switch p := param.(type) {
		case *syntax.Ident:
			id = p
		case *syntax.BinaryExpr:
			id, _ = p.X.(*syntax.Ident)
		case *syntax.UnaryExpr:
			id, _ = p.X.(*syntax.Ident)
		}
		if id != nil && id.Name == name {
			return id
		}
	}
	return nil
}

// defOf returns the def statement whose name is the identifier, or nil.
func defOf(m *iface.Module, id *syntax.Ident) *syntax.DefStmt {
	if m == nil || m.File == nil {
		return nil
	}
	var def *syntax.DefStmt
	syntax.Walk(m.File, func(n syntax.Node) bool {
		if def != nil {
			return false
		}
		if d, ok := n.(*syntax.DefStmt); ok && d.Name == id {
			def = d
		}
		return true
	})
	return def
}

// bindingType returns the type of a binding of the file, or nil.
func (a *analysis) bindingType(b *resolve.Binding) types.Type {
	if a.info != nil {
		if t := a.info.BindingType(b); t != nil {
			return t
		}
	}
	if a.mod != nil && a.mod.Table != nil {
		return a.mod.Table.BindingType(b)
	}
	return nil
}

// bindingCtor returns the type constructor of a binding, or nil.
func (a *analysis) bindingCtor(b *resolve.Binding) types.Constructor {
	if a.mod != nil && a.mod.Table != nil {
		return a.mod.Table.Constructor(b)
	}
	return nil
}

// isLoadIdent reports whether id is a name bound by a load statement of m.
func isLoadIdent(m *iface.Module, id *syntax.Ident) bool {
	_, ok := declOf(m, id).stmt.(*syntax.LoadStmt)
	return ok
}

// kwargDecl returns the declaration of the parameter (or field) named
// by a keyword argument of a call.
func (a *analysis) kwargDecl(call *syntax.CallExpr, name string) location {
	if id, ok := unparen(call.Fn).(*syntax.Ident); ok {
		dm, did := a.bindingDecl(id, true)
		if def := defOf(dm, did); def != nil {
			if p := paramIdent(def, name); p != nil {
				return identLoc(p)
			}
		}
	}
	return paramDecl(a.snap, a.typeOf(call.Fn), name)
}

// callParamDoc returns the doc of a parameter of the callee of a
// call: from its type, or from the "Args:" section of the docstring of
// the def statement that declares it.
func (a *analysis) callParamDoc(call *syntax.CallExpr, callee types.Type, c types.CallableType, name string) string {
	if doc := paramDoc(callee, c, name); doc != "" {
		return doc
	}
	if id, ok := unparen(call.Fn).(*syntax.Ident); ok {
		dm, did := a.bindingDecl(id, true)
		if def := defOf(dm, did); def != nil && len(def.Body) > 0 {
			if doc, ok := syntax.Docstring(def.Body[0]); ok {
				return types.DocstringParams(types.CleanDocstring(doc))[name]
			}
		}
	}
	return ""
}

// exprType returns the type of an expression: its inferred type, or,
// if that is unknown (for example, because of a type error, such as a
// field of an optional value), the type computed from its operands,
// ignoring None, so that tools can still offer something.
func (a *analysis) exprType(e syntax.Expr) types.Type {
	t := a.typeOf(e)
	if t != nil && t != types.Any {
		return t
	}
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return a.exprType(e.X)
	case *syntax.DotExpr:
		if f, ok := fieldOf(a.exprType(e.X), e.Name.Name); ok && f.read != nil {
			return f.read
		}
	case *syntax.IndexExpr:
		x := a.exprType(e.X)
		if k, ok := stringValue(e.Y); ok {
			if f, ok := keyOf(x, k); ok {
				return f.read
			}
		}
		if el := elemType(x); el != nil {
			if mv := mappingValue(x); mv != nil {
				return mv
			}
			return el
		}
	case *syntax.CallExpr:
		if c := callableOf(a.exprType(e.Fn)); c != nil {
			return c.ResultType()
		}
	}
	return t
}
