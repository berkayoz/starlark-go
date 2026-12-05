// Copyright 2023 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package syntax

import _ "unsafe" // for linkname

// FileOptions specifies various per-file options that affect static
// aspects of an individual file such as parsing, name resolution, and
// code generation. (Options that affect global dynamics are typically
// controlled through [go.starlark.net/starlark.Thread].)
//
// The zero value of FileOptions is the default behavior.
//
// Many functions in this package come in two versions: the legacy
// standalone function (such as [Parse]) uses [LegacyFileOptions],
// whereas the more recent method (such as [FileOptions.Parse]) honors the
// provided options. The second form is preferred. In other packages,
// the modern version is a standalone function with a leading
// FileOptions parameter and the name suffix "Options", such as
// [go.starlark.net/starlark.ExecFileOptions].
type FileOptions struct {
	// resolver
	Set               bool // allow references to the 'set' built-in function
	While             bool // allow 'while' statements
	TopLevelControl   bool // allow if/for/while statements at top-level
	GlobalReassign    bool // allow reassignment to top-level names
	LoadBindsGlobally bool // load creates global not file-local bindings (deprecated)

	// Type syntax (experimental). These options follow the
	// experimental type system of the Bazel (Java) implementation
	// of Starlark; see https://github.com/bazelbuild/bazel/issues/27370.
	// The language is unstable and may change incompatibly.
	//
	// TypeSyntax permits type annotations on def parameters and
	// results, on assignments, and in var declarations (x: T),
	// type alias statements (type T = ...), and the cast(T, x)
	// expression. Unless type checking is also enabled, annotations
	// are parsed but otherwise ignored. It also makes cast and
	// isinstance keywords; isinstance(x, T) is parsed, but not yet
	// supported, so the resolver rejects it.
	//
	// TolerateInvalidTypes permits type expressions to be any
	// expression (except an unparenthesized tuple), rather than
	// requiring the restricted type grammar. This aids forward
	// compatibility but yields an AST unsuitable for type checking.
	// It has no effect unless TypeSyntax is set, and is ignored
	// if StaticTypeCheck or DynamicTypeCheck is set.
	//
	// StaticTypeCheck causes the type annotations of the file to be
	// statically checked (by package [go.starlark.net/types])
	// before execution. It implies that names within type
	// expressions are resolved.
	//
	// DynamicTypeCheck causes the arguments, default values, and
	// results of calls to functions with annotated signatures to be
	// checked against their declared types at run time. It implies
	// that names within type expressions are resolved.
	//
	// CheckUntypedCalls extends static type checking, which otherwise
	// applies only to typed code, to the calls and dot expressions of
	// untyped code: the arguments of calls are checked against the
	// types of the callees, and the fields of dot expressions against
	// the types of their operands. Within untyped code, only the
	// declared types of symbols are used: unannotated variables and
	// parameters have type Any, even if a type could be inferred, and
	// no other errors are reported. It has no effect unless
	// StaticTypeCheck is set (and so TypeSyntax).
	TypeSyntax           bool
	TolerateInvalidTypes bool
	StaticTypeCheck      bool
	DynamicTypeCheck     bool
	CheckUntypedCalls    bool

	// InterfaceFile marks the file as an interface file (by
	// convention, with the extension .stari): a declaration-only
	// file, like Python's .pyi stub files, that describes the static
	// types of a module or of a predeclared environment. Interface
	// files are never executed.
	//
	// InterfaceFile implies TypeSyntax and the resolution of type
	// expressions (see [FileOptions.ResolveTypes]). It permits
	// class statements of records and dict shapes, the decorators
	// @property and @name.setter on their methods, and '...' as an
	// expression (as the body of a def, or a default value). The
	// parser rejects statements other than declarations: load
	// statements, docstrings, var declarations (x: T), type alias
	// statements, def statements whose body is a docstring or '...',
	// class statements, and assignments of the forms x = y (an
	// alias) and x = TypedDict(...). See doc/types.md.
	InterfaceFile bool

	// compiler
	Recursion bool // disable recursion check for functions in this file
}

// ResolveTypes reports whether the names within type expressions
// should be resolved (and type annotations given meaning), which is
// required for any form of type checking.
func (opts *FileOptions) ResolveTypes() bool {
	return opts.InterfaceFile || opts.TypeSyntax && (opts.StaticTypeCheck || opts.DynamicTypeCheck)
}

// typeSyntax reports whether type syntax is enabled.
func (opts *FileOptions) typeSyntax() bool {
	return opts.TypeSyntax || opts.InterfaceFile
}

// tolerateInvalidTypes reports whether the parser should accept
// arbitrary expressions in place of type expressions.
func (opts *FileOptions) tolerateInvalidTypes() bool {
	return opts.TolerateInvalidTypes && !opts.ResolveTypes()
}

// TODO(adonovan): provide a canonical flag parser for FileOptions.
// (And use it in the testdata "options:" strings.)

// LegacyFileOptions returns a new FileOptions containing the current
// values of the resolver package's legacy global variables such as
// [resolve.AllowRecursion], etc.
// These variables may be associated with command-line flags.
func LegacyFileOptions() *FileOptions {
	return &FileOptions{
		Set:               resolverAllowSet,
		While:             resolverAllowGlobalReassign,
		TopLevelControl:   resolverAllowGlobalReassign,
		GlobalReassign:    resolverAllowGlobalReassign,
		Recursion:         resolverAllowRecursion,
		LoadBindsGlobally: resolverLoadBindsGlobally,
	}
}

// Access resolver (legacy) flags, if they are linked in; false otherwise.
var (
	//go:linkname resolverAllowSet go.starlark.net/resolve.AllowSet
	resolverAllowSet bool
	//go:linkname resolverAllowGlobalReassign go.starlark.net/resolve.AllowGlobalReassign
	resolverAllowGlobalReassign bool
	//go:linkname resolverAllowRecursion go.starlark.net/resolve.AllowRecursion
	resolverAllowRecursion bool
	//go:linkname resolverLoadBindsGlobally go.starlark.net/resolve.LoadBindsGlobally
	resolverLoadBindsGlobally bool
)
