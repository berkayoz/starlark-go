// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package iface loads Starlark interface files, and checks Starlark
// files statically, without executing anything.
//
// An interface file (by convention, with the extension .stari) is a
// declaration-only Starlark file, like Python's .pyi stub files and
// TypeScript's .d.ts files, parsed with
// [syntax.FileOptions.InterfaceFile]. It describes the static types of
// a module, or of a predeclared environment: the names it declares,
// their types, and the types (records, dict shapes, and aliases)
// they denote. See doc/types.md for its syntax.
//
// A [Loader] loads interface files and Starlark source files into
// [Module] values, which implement [types.LoadableModule], resolving
// load statements and caching the results by content. Its
// [Loader.For] method provides the [types.Loader] for a file, for use
// by [starlark.FileProgramLoader] or [Check]. An [Env] is the static
// predeclared environment of a file, such as one declared by an
// interface file.
package iface // import "go.starlark.net/types/iface"

import (
	"fmt"
	"sort"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// Ext is the conventional extension of interface files.
const Ext = ".stari"

// FileOptions returns the options for parsing an interface file:
// [syntax.FileOptions.InterfaceFile], and the set type.
func FileOptions() *syntax.FileOptions {
	return &syntax.FileOptions{InterfaceFile: true, Set: true}
}

// IsUniversal reports whether the name is universal in a file parsed
// with the specified options: a member of [starlark.Universe], or, in
// a file that resolves types, of [types.Universe] (or, in an interface
// file, of [types.InterfaceUniverse]).
func IsUniversal(opts *syntax.FileOptions, name string) bool {
	if starlark.Universe.Has(name) {
		return true
	}
	if opts.InterfaceFile {
		return types.InterfaceUniverse[name] != nil
	}
	return opts.ResolveTypes() && types.Universe[name] != nil
}

// An Error is an error in a file: a parse, resolve, load, or type error.
type Error struct {
	Pos syntax.Position
	Msg string
}

func (e Error) Error() string { return e.Pos.String() + ": " + e.Msg }

// An ErrorList is a non-empty list of errors. Like
// [resolve.ErrorList], its Error method reports only the first.
type ErrorList []Error

func (e ErrorList) Error() string {
	if len(e) > 1 {
		return fmt.Sprintf("%v (and %d more errors)", e[0], len(e)-1)
	}
	return e[0].Error()
}

// appendErrors appends the errors described by err, which may be a
// syntax.Error, resolve.ErrorList, types.ErrorList, or other error.
func appendErrors(errs []Error, err error, pos syntax.Position) []Error {
	switch err := err.(type) {
	case nil:
	case syntax.Error:
		errs = append(errs, Error{err.Pos, err.Msg})
	case resolve.ErrorList:
		for _, e := range err {
			errs = append(errs, Error{e.Pos, e.Msg})
		}
	case types.ErrorList:
		for _, e := range err {
			errs = append(errs, Error{e.Pos, e.Msg})
		}
	case ErrorList:
		errs = append(errs, err...)
	default:
		errs = append(errs, Error{pos, err.Error()})
	}
	return errs
}

// An Env is the static predeclared environment of a file: the names
// declared by a module, such as an interface file, together with
// the universal names. It implements [types.Module].
type Env struct {
	predeclared types.LoadableModule // may be nil
	key         string
}

var _ types.Module = (*Env)(nil)

// NewEnv returns the environment whose predeclared names are the
// exports of the specified module (typically a [Module] loaded from
// an interface file), which may be nil, meaning that only the
// universal names are defined.
//
// The names of the environment, their types, and the type
// constructors they denote come from the module. The names that
// denote types may be used in annotations.
func NewEnv(predeclared types.LoadableModule) *Env {
	env := &Env{predeclared: predeclared}
	switch m := predeclared.(type) {
	case nil:
	case *Module:
		env.key = m.Key
	default:
		env.key = fmt.Sprintf("%p", m)
	}
	return env
}

// Predeclared returns the module that declares the predeclared names, or nil.
func (e *Env) Predeclared() types.LoadableModule {
	if e == nil {
		return nil
	}
	return e.predeclared
}

// IsPredeclared reports whether the name is predeclared.
func (e *Env) IsPredeclared(name string) bool {
	return e != nil && e.predeclared != nil && e.predeclared.HasExport(name)
}

// Names returns the predeclared names, in order.
func (e *Env) Names() []string {
	if e == nil || e.predeclared == nil {
		return nil
	}
	names := e.predeclared.Exports()
	sort.Strings(names)
	return names
}

func (e *Env) PredeclaredType(name string) types.Type {
	if e.IsPredeclared(name) {
		return e.predeclared.ExportType(name)
	}
	return nil
}

// UniversalType returns the type of a universal name. In interface
// files, struct is also universal, with the type
// [types.StructFunction] (see [types.InterfaceUniverse]).
func (e *Env) UniversalType(name string) types.Type {
	if t := starlark.UniversalType(name); t != nil {
		return t
	}
	if name == "struct" {
		return types.StructFunction
	}
	return nil
}

func (e *Env) TypeConstructor(scope resolve.Scope, name string) types.Constructor {
	switch scope {
	case resolve.Universal:
		return types.InterfaceUniverse[name]
	case resolve.Predeclared:
		if e.IsPredeclared(name) {
			return e.predeclared.ExportConstructor(name)
		}
	}
	return nil
}

func (e *Env) GlobalType(name string) types.Type { return nil }

func (e *Env) Context() types.Context { return starlark.TypeContext() }

// Check resolves a parsed file in the environment env (which may be
// nil, meaning that only the universal names are defined), and, if
// its options resolve types (see [syntax.FileOptions.ResolveTypes]),
// determines the types of its declarations; and if the options
// enable static type checking, it checks the file. It uses the loader
// (which may be nil) to obtain the static types of the symbols loaded
// by the file's load statements.
//
// It returns the file's type table (nil if the options do not resolve
// types) and its errors, an [ErrorList] or nil: resolve errors, then
// type errors. Resolve errors do not prevent the determination of
// types (an undefined name has an unknown type), so that tools can
// work on files that are being edited. For an interface file, Check
// determines the types of its declarations but does not check
// anything else, since there is nothing to execute.
//
// Resolving a file mutates it; do not call Check twice on the same
// file.
func Check(f *syntax.File, env *Env, loader types.Loader) (*types.Table, error) {
	table, errs, _ := check(f, env, loader)
	if len(errs) > 0 {
		return table, ErrorList(errs)
	}
	return table, nil
}

// check is like Check, but also reports whether there were resolve errors.
func check(f *syntax.File, env *Env, loader types.Loader) (*types.Table, []Error, bool) {
	opts := f.Options
	isUniversal := func(name string) bool { return IsUniversal(opts, name) }
	rerr := resolve.File(f, env.IsPredeclared, isUniversal)
	errs := appendErrors(nil, rerr, syntax.Position{})
	if !opts.ResolveTypes() {
		return nil, errs, rerr != nil
	}
	if env == nil {
		env = NewEnv(nil)
	}
	table := types.Tag(f, env, loader)
	if opts.StaticTypeCheck && !opts.InterfaceFile {
		types.Check(f, table, env)
	}
	if terrs := table.Errors(); len(terrs) > 0 {
		errs = appendErrors(errs, terrs, syntax.Position{})
	}
	return table, errs, rerr != nil
}

// A Module is the static view of a loaded file, an interface file or
// a Starlark source file: its syntax tree, types, and exports. It
// implements [types.LoadableModule].
//
// The exports of a module are its global names, except those that
// begin with an underscore. (As in any Starlark file, loaded names
// are local to the file. An interface file re-exports a loaded name
// with an alias, x = _x.)
type Module struct {
	Path string // file name
	Key  string // content key: a hash of the file and everything it depends on

	File  *syntax.File  // the resolved syntax tree, or nil if it could not be parsed
	Table *types.Table  // the type table, or nil
	Env   *Env          // the predeclared environment
	Loads []*LoadResult // the results of the load statements, in order
	Doc   string        // the module docstring

	errors     []Error
	unresolved bool // the file has resolve errors
	globals    map[string]*resolve.Binding
	docs       map[string]string
}

// A LoadResult is the result of a load statement of a module.
type LoadResult struct {
	Stmt   *syntax.LoadStmt
	Path   string  // the path of the loaded file, if resolved
	Module *Module // the loaded module, or nil
	Err    error   // the error, if the module could not be loaded
}

var _ types.LoadableModule = (*Module)(nil)

// IsInterface reports whether the module is an interface file.
func (m *Module) IsInterface() bool { return m.File != nil && m.File.Options.InterfaceFile }

// Errors returns the errors of the module: parse, resolve, load, and
// type errors, in that order.
func (m *Module) Errors() []Error { return m.errors }

// Err returns the module's errors as an [ErrorList], or nil.
func (m *Module) Err() error {
	if len(m.errors) == 0 {
		return nil
	}
	return ErrorList(m.errors)
}

func (m *Module) HasExport(name string) bool {
	return !strings.HasPrefix(name, "_") && m.globals[name] != nil
}

func (m *Module) Exports() []string {
	var names []string
	for name := range m.globals {
		if !strings.HasPrefix(name, "_") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (m *Module) ExportType(name string) types.Type {
	if b := m.ExportBinding(name); b != nil && m.Table != nil {
		return m.Table.BindingType(b)
	}
	return nil
}

func (m *Module) ExportConstructor(name string) types.Constructor {
	if b := m.ExportBinding(name); b != nil && m.Table != nil {
		return m.Table.Constructor(b)
	}
	return nil
}

// ExportBinding returns the binding of the named export, or nil.
func (m *Module) ExportBinding(name string) *resolve.Binding {
	if m.HasExport(name) {
		return m.globals[name]
	}
	return nil
}

// ExportPosition returns the position of the declaration of the named
// export, or the zero position.
func (m *Module) ExportPosition(name string) syntax.Position {
	if b := m.ExportBinding(name); b != nil && b.First != nil {
		return b.First.NamePos
	}
	return syntax.Position{}
}

// ExportDoc returns the documentation of the named export: the
// docstring of a def or class statement, or the docstring that
// follows the declaration of a variable or type alias.
func (m *Module) ExportDoc(name string) string {
	if m.HasExport(name) {
		return m.docs[name]
	}
	return ""
}

// newModule returns the module for a checked file.
func newModule(path string, f *syntax.File, table *types.Table, env *Env) *Module {
	m := &Module{
		Path:    path,
		File:    f,
		Table:   table,
		Env:     env,
		globals: make(map[string]*resolve.Binding),
		docs:    make(map[string]string),
	}
	if f == nil {
		return m
	}
	if rm, ok := f.Module.(*resolve.Module); ok {
		for _, b := range rm.Globals {
			if b.First != nil {
				m.globals[b.First.Name] = b
			}
		}
	}
	if len(f.Stmts) > 0 {
		doc, _ := syntax.Docstring(f.Stmts[0])
		m.Doc = types.CleanDocstring(doc)
	}
	for i, stmt := range f.Stmts {
		var (
			name string
			doc  string
		)
		after := ""
		if i+1 < len(f.Stmts) {
			after, _ = syntax.Docstring(f.Stmts[i+1])
		}
		switch stmt := stmt.(type) {
		case *syntax.DefStmt:
			name = stmt.Name.Name
			if len(stmt.Body) > 0 {
				doc, _ = syntax.Docstring(stmt.Body[0])
			}
		case *syntax.ClassStmt:
			name = stmt.Name.Name
			doc, _ = syntax.Docstring(stmt.Body[0])
		case *syntax.VarStmt:
			name, doc = stmt.Name.Name, after
		case *syntax.TypeAliasStmt:
			name, doc = stmt.Name.Name, after
		case *syntax.AssignStmt:
			if id, ok := stmt.LHS.(*syntax.Ident); ok {
				name, doc = id.Name, after
			}
		}
		doc = types.CleanDocstring(doc)
		if name != "" && doc != "" {
			if _, ok := m.docs[name]; !ok {
				m.docs[name] = doc
			}
		}
	}
	return m
}
