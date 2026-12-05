// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// newTaggerHarness returns a harness whose module has the universal
// types plus a predeclared 'struct'.
func newTaggerHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.module.predeclared = map[string]types.Constructor{"struct": types.StructConstructor}
	return h
}

// extractType tags
// the declaration "_: <typ>" and returns the declared type, or the
// message (without position) of the first resolver or tagger error.
func extractType(h *harness, typ string) (types.Type, string) {
	h.t.Helper()
	f, err := h.opts.Parse("test.star", "_: "+typ+"\n", 0)
	if err != nil {
		return nil, err.(syntax.Error).Msg
	}
	if err := resolve.File(f, h.module.isPredeclared, isUniversal); err != nil {
		return nil, err.(resolve.ErrorList)[0].Msg
	}
	table := types.Tag(f, h.module, h.loader)
	if errs := table.Errors(); len(errs) > 0 {
		return nil, errs[0].Msg
	}
	v := f.Stmts[0].(*syntax.VarStmt)
	return table.BindingType(v.Name.Binding.(*resolve.Binding)), ""
}

// allErrors returns the resolver errors, or if none, the tagger
// errors, of the source.
func allErrors(h *harness, src string) []string {
	h.t.Helper()
	f, err := h.opts.Parse("test.star", dedent(src), 0)
	if err != nil {
		h.t.Fatalf("parsing: %v", err)
	}
	var msgs []string
	if err := resolve.File(f, h.module.isPredeclared, isUniversal); err != nil {
		for _, e := range err.(resolve.ErrorList) {
			msgs = append(msgs, "resolver: "+e.Error())
		}
		return msgs
	}
	for _, e := range types.Tag(f, h.module, h.loader).Errors() {
		msgs = append(msgs, e.Error())
	}
	return msgs
}

// globalType returns the type of the named global defined by a
// toplevel statement of f, or nil.
func globalType(f *syntax.File, table *types.Table, name string) types.Type {
	for _, stmt := range f.Stmts {
		switch stmt := stmt.(type) {
		case *syntax.AssignStmt:
			for _, id := range lhsIdents(stmt.LHS) {
				if id.Name == name {
					return table.BindingType(id.Binding.(*resolve.Binding))
				}
			}
		case *syntax.DefStmt:
			if stmt.Name.Name == name {
				return table.FuncType(stmt.Function.(*resolve.Function))
			}
		case *syntax.TypeAliasStmt:
			if stmt.Name.Name == name {
				return table.BindingType(stmt.Name.Binding.(*resolve.Binding))
			}
		case *syntax.VarStmt:
			if stmt.Name.Name == name {
				return table.BindingType(stmt.Name.Binding.(*resolve.Binding))
			}
		}
	}
	return nil
}

func lhsIdents(e syntax.Expr) []*syntax.Ident {
	switch e := e.(type) {
	case *syntax.Ident:
		return []*syntax.Ident{e}
	case *syntax.ListExpr:
		var ids []*syntax.Ident
		for _, x := range e.List {
			ids = append(ids, lhsIdents(x)...)
		}
		return ids
	case *syntax.TupleExpr: // Go: unparenthesized "a, b = ..." is a TupleExpr
		var ids []*syntax.Ident
		for _, x := range e.List {
			ids = append(ids, lhsIdents(x)...)
		}
		return ids
	}
	return nil
}

func identType(table *types.Table, id *syntax.Ident) types.Type {
	return table.BindingType(id.Binding.(*resolve.Binding))
}

// paramIdent returns the identifier of a parameter, or nil for bare '*'.
func paramIdent(param syntax.Expr) *syntax.Ident {
	switch p := param.(type) {
	case *syntax.Ident:
		return p
	case *syntax.BinaryExpr:
		return p.X.(*syntax.Ident)
	case *syntax.UnaryExpr:
		id, _ := p.X.(*syntax.Ident)
		return id
	}
	return nil
}

// defFunction returns the resolved function of the first def with the given name.
func defFunction(t *testing.T, f *syntax.File, name string) *resolve.Function {
	t.Helper()
	var fn *resolve.Function
	syntax.Walk(f, func(n syntax.Node) bool {
		if def, ok := n.(*syntax.DefStmt); ok && fn == nil && def.Name.Name == name {
			fn = def.Function.(*resolve.Function)
		}
		return fn == nil
	})
	if fn == nil {
		t.Fatalf("no def %s", name)
	}
	return fn
}

func toplevelUsesTypeSyntax(t *testing.T, src string) bool {
	t.Helper()
	_, table := newTaggerHarness(t).prepare(src)
	return table.UsesTypeSyntax(nil)
}

func defUsesTypeSyntax(t *testing.T, name, src string) bool {
	t.Helper()
	f, table := newTaggerHarness(t).prepare(src)
	return table.UsesTypeSyntax(defFunction(t, f, name))
}

// loadableModule is a LoadableModule with the specified exported types and type constructors.
type loadableModule struct {
	types map[string]types.Type
	ctors map[string]types.Constructor
}

func (m *loadableModule) HasExport(name string) bool {
	_, ok := m.types[name]
	return ok
}
func (m *loadableModule) Exports() []string {
	var names []string
	for k := range m.types {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
func (m *loadableModule) ExportType(name string) types.Type { return m.types[name] }
func (m *loadableModule) ExportConstructor(name string) types.Constructor {
	return m.ctors[name]
}

func numericLoader(module string) (types.LoadableModule, error) {
	return &loadableModule{
		types: map[string]types.Type{"numeric": types.Any},
		ctors: map[string]types.Constructor{"numeric": types.WrapType("numeric", types.Numeric)},
	}, nil
}

// TestTagTypeExpr tests the evaluation of type expressions by the tagger.
func TestTagTypeExpr(t *testing.T) {
	h := newTaggerHarness(t)
	for _, test := range []struct {
		expr string
		want types.Type // the expected type, if no error
		err  string     // the expected error, if any
	}{
		// primitives
		{"None", types.None, ""},
		{"bool", types.Bool, ""},
		{"int", types.Int, ""},
		{"float", types.Float, ""},
		{"str", types.Str, ""},
		{"None[bool]", nil, "'None' does not accept arguments"},
		{"bool[bool]", nil, "'bool' does not accept arguments"},
		{"int[bool]", nil, "'int' does not accept arguments"},
		{"float[bool]", nil, "'float' does not accept arguments"},
		{"str[bool]", nil, "'str' does not accept arguments"},

		// union
		{"int|bool", types.Union(types.Int, types.Bool), ""},

		// list
		{"list[int]", types.List(types.Int), ""},
		{"list[list[int]]", types.List(types.List(types.Int)), ""},
		{"list", types.List(types.Any), ""},
		{"list[int, bool]", nil, "list[] accepts exactly 1 argument but got 2"},
		{"list[[int]]", nil, "in application to list, got '[int]', expected a type"},
		{"list[int, ...]", nil, "in application to list, got '...', expected a type"},
		{"list[()]", nil, "in application to list, got '()', expected a type"},

		// dict
		{"dict[int, str]", types.Dict(types.Int, types.Str), ""},
		{"dict[int, list[str]]", types.Dict(types.Int, types.List(types.Str)), ""},
		{"dict", types.Dict(types.Any, types.Any), ""},
		{"dict[int]", nil, "dict[] accepts exactly 2 arguments but got 1"},
		{"dict[int, str, bool]", nil, "dict[] accepts exactly 2 arguments but got 3"},

		// tuple
		{"tuple[()]", types.EmptyTuple, ""},
		{"tuple[int]", types.Tuple(types.Int), ""},
		{"tuple[int, str, bool]", types.Tuple(types.Int, types.Str, types.Bool), ""},
		{"tuple[tuple[int, str], bool]", types.Tuple(types.Tuple(types.Int, types.Str), types.Bool), ""},
		{"tuple[int, ...]", types.HomogeneousTuple(types.Int), ""},
		{"tuple", types.HomogeneousTuple(types.Any), ""},
		{"tuple[...]", nil, "in application to tuple, '...' can only appear as the second of exactly 2 arguments, where" + " the first argument is a type"},
		{"tuple[int, str, ...]", nil, "in application to tuple, '...' can only appear as the second of exactly 2 arguments, where" + " the first argument is a type"},
		{"tuple[(), int]", nil, "in application to tuple, '()' can only appear if it is the only argument"},

		// struct
		{"struct[{}]", types.Struct(map[string]types.Type{}), ""},
		{"struct[{'foo': int, 'bar': list[str]}]", types.Struct(map[string]types.Type{"foo": types.Int, "bar": types.List(types.Str)}), ""},
		{"struct", types.AnyStruct, ""},
		{"struct[{'foo': int}, ...]", types.PartialStruct(map[string]types.Type{"foo": types.Int}), ""},
		{"struct[...]", nil, "in application to struct, got '...', expected a dict"},
		{"struct[{'a': int}, int]", nil, "in application to struct, got 'int' for optional argument #2, expected '...'"},
		{"struct[{'a': int}, ..., ...]", nil, "struct[] accepts at most 2 arguments but got 3"},

		// struct duplicateKey
		// Just like for eval-time dict literals, keys must be unique.
		{"struct[{'foo': int, 'foo': bool}]", nil, "dictionary expression has duplicate key: \"foo\""},

		// callable
		{"Callable", types.AnyCallable, ""},
		{"Callable[[], int]", types.SimpleCallable(nil, false, types.Int), ""},
		{"Callable[[int, bool], str]", types.SimpleCallable([]types.Type{types.Int, types.Bool}, false, types.Str), ""},
		{"Callable[..., int]", types.SimpleCallable(nil, true, types.Int), ""},
		// Argument count
		{"Callable[int]", nil, "Callable[] accepts exactly 2 arguments but got 1"},
		{"Callable[[int]]", nil, "Callable[] accepts exactly 2 arguments but got 1"},
		{"Callable[...]", nil, "Callable[] accepts exactly 2 arguments but got 1"},
		{"Callable[[int], str, ...]", nil, "Callable[] accepts exactly 2 arguments but got 3"},
		{"Callable[[int], str, int]", nil, "Callable[] accepts exactly 2 arguments but got 3"},
		// Argument type and shape
		{"Callable[int, int]", nil, "in application to Callable, got 'int' for argument #1, expected a list or '...'"},
		{"Callable[[int], ...]", nil, "in application to Callable, got '...' for argument #2, expected a type"},
		{"Callable[[[int]], int]", nil, "in application to Callable, got '[int]', expected a type"},
		{"Callable[[..., ...], int]", nil, "in application to Callable, got '...', expected a type"},

		// string literal arguments are rejected by built-in constructors
		{`list["x"]`, nil, `in application to list, got string literal "x", expected a type`},
		{`dict[str, "x"]`, nil, `in application to dict, got string literal "x", expected a type`},
		{`Mapping["k", int]`, nil, `in application to Mapping, got string literal "k", expected a type`},
		{`tuple[int, "x"]`, nil, `in application to tuple, got string literal "x", expected a type`},
		{`struct["x"]`, nil, `in application to struct, got string literal "x", expected a dict`},
		{`struct[{}, "x"]`, nil, `in application to struct, got string literal "x" for optional argument #2, expected '...'`},
		{`Callable["x", int]`, nil, `in application to Callable, got string literal "x" for argument #1, expected a list or '...'`},
		{`Callable[["x"], int]`, nil, `in application to Callable, got string literal "x", expected a type`},
		{`Callable[[], "x"]`, nil, `in application to Callable, got string literal "x" for argument #2, expected a type`},
		{`int["x"]`, nil, `'int' does not accept arguments`},
		// (the parser permits string literals only as type arguments)
		{`"x"`, nil, `got string literal, expected a type`},
		{`int | "x"`, nil, `got string literal, expected a type`},
		{`list[1]`, nil, `got int literal, expected a type argument`},

		// unknown identifier (reported by the resolver)
		{"Foo", nil, "undefined: Foo"},
		{"Foo[int]", nil, "undefined: Foo"},
	} {
		t.Run(test.expr, func(t *testing.T) {
			got, err := extractType(h.withT(t), test.expr)
			switch {
			case err != test.err:
				t.Errorf("error = %q, want %q", err, test.err)
			case got != test.want:
				t.Errorf("type = %v, want %v", got, test.want)
			}
		})
	}
}

func TestTaggerLocalCannotShadowPredeclaredType(t *testing.T) {
	h := newTaggerHarness(t)
	h.assertTagError("local symbol 'int' cannot be used as a type", `
		def f():
		    int = 123
		    x : int
	`)
}

func TestTaggerNonTypeCannotBeUsedAsType(t *testing.T) {
	h := newTaggerHarness(t)
	h.module.predeclared = map[string]types.Constructor{"Foo": nil}
	h.assertTagError("predeclared symbol 'Foo' cannot be used as a type", `
		x : Foo
	`)
}

func TestTaggerAnnotationMustBeAtFirstOccurrenceAssignment(t *testing.T) {
	h := newTaggerHarness(t)
	h.assertTagError("type annotation on 'x' may only appear at its declaration", `
		def f():
		    x = 123
		    x : int = 123
	`)
}

func TestTaggerAnnotationMustBeAtFirstOccurrenceVarStatementAfterAssignment(t *testing.T) {
	h := newTaggerHarness(t)
	h.assertTagError("type annotation on 'y' may only appear at its declaration", `
		def f():
		    x, y, z = 123
		    y : int
	`)
}

func TestTaggerAnnotationMustBeAtFirstOccurrenceParameters(t *testing.T) {
	h := newTaggerHarness(t)
	h.assertTagError("type annotation on 'x' may only appear at its declaration", `
		def f(x):
		    # Invalid even though x has no type annotation above.
		    x : int
	`)
}

func TestTaggerAnnotationMustBeAtFirstOccurrenceLocalVar(t *testing.T) {
	h := newTaggerHarness(t)
	src := `
		def f():
		    x : int
		    x : str
	`
	_, table := h.tag(src)
	errs := table.Errors()
	if len(errs) == 0 {
		t.Fatal("tagging succeeded unexpectedly")
	}
	assertContainsError(t, errs, "3:5: type annotation on 'x' may only appear at its declaration", src)
	assertContainsError(t, errs, "2:5: 'x' previously declared here", src)
}

func TestTaggerAnnotationMustBeAtFirstOccurrenceInnerFunctionInTypedCode(t *testing.T) {
	// In a file containing any typed code, every function definition implicitly annotates its
	// identifier as at least a Callable, even if the definition has no parameter or return type
	// annotations.
	h := newTaggerHarness(t)
	h.assertTagError("function 'g' was previously declared", `
		def f():
		    def g():
		        pass
		    def g():
		        pass

		def h():
		    x: Any  # typed code
		    pass
	`)

	h.assertTagError("function 'g' was previously declared", `
		def f():
		    g = 1
		    def g():
		        pass

		_: Any  # typed code
	`)
}

func TestTaggerRedeclaredInnerFunctionsIgnoredInUntypedCode(t *testing.T) {
	h := newTaggerHarness(t)
	h.prepare(`
		def f():
		    def g():
		        pass
		    def g():
		        pass
	`)
	h.prepare(`
		def f():
		    g = 1
		    def g():
		        pass
	`)
}

func TestTaggerAnnotationMustBeAtFirstOccurrenceLoadedGlobal(t *testing.T) {
	h := newTaggerHarness(t)
	// These options are needed to exercise attempting to annotate a loaded symbol.
	h.opts.LoadBindsGlobally = true
	h.opts.GlobalReassign = true
	// (The loader is nil, so the loaded symbol is untyped.)
	h.assertTagError("type annotation on 'x' may only appear at its declaration", `
		load("...", "x")
		x : int = 1
	`)
}

func TestTaggerSetsFunctionTypeBasic(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		def f(a : int, b = 1, *c : bool, d : str = "abc", e, **f : int) -> bool:
		    pass
	`)
	typ := table.FuncType(f.Stmts[0].(*syntax.DefStmt).Function.(*resolve.Function))
	if typ == nil {
		t.Fatal("nil type")
	}
	if got, want := typ.ParamNames(), []string{"a", "b", "d", "e"}; !reflect.DeepEqual(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
	if !typ.HasParamTypes() {
		t.Errorf("no param types")
	}
	wantTypes := []types.Type{types.Int, types.Any, types.Str, types.Any}
	for i, w := range wantTypes {
		if got := typ.ParamType(i); got != w {
			t.Errorf("param %d type = %v, want %v", i, got, w)
		}
	}
	if got := typ.NumPositionalOnlyParams(); got != 0 {
		t.Errorf("numPositionalOnly = %d", got)
	}
	if got := typ.NumPositionalParams(); got != 2 {
		t.Errorf("numPositional = %d", got)
	}
	if got, want := mandatoryParamNames(typ), []string{"a", "e"}; !reflect.DeepEqual(got, want) {
		t.Errorf("mandatory = %v, want %v", got, want)
	}
	if got := typ.VarargsType(); got != types.Bool {
		t.Errorf("varargs = %v", got)
	}
	if got := typ.KwargsType(); got != types.Int {
		t.Errorf("kwargs = %v", got)
	}
	if got := typ.ResultType(); got != types.Bool {
		t.Errorf("result = %v", got)
	}
}

func TestTaggerSetsFunctionTypeOmittedDetailsHandledCorrectly(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		def f(*a, **b):
		    pass
	`)
	typ := table.FuncType(f.Stmts[0].(*syntax.DefStmt).Function.(*resolve.Function))
	if typ == nil {
		t.Fatal("nil type")
	}
	if len(typ.ParamNames()) != 0 {
		t.Errorf("names = %v", typ.ParamNames())
	}
	if typ.HasParamTypes() {
		t.Errorf("HasParamTypes = true")
	}
	if typ.VarargsType() != types.Any || typ.KwargsType() != types.Any || typ.ResultType() != types.Any {
		t.Errorf("got %v %v %v", typ.VarargsType(), typ.KwargsType(), typ.ResultType())
	}

	f, table = h.prepare(`
		def f():
		    pass
	`)
	typ = table.FuncType(f.Stmts[0].(*syntax.DefStmt).Function.(*resolve.Function))
	if typ == nil {
		t.Fatal("nil type")
	}
	if typ.VarargsType() != nil || typ.KwargsType() != nil {
		t.Errorf("varargs/kwargs = %v %v, want nil", typ.VarargsType(), typ.KwargsType())
	}
	if typ.ResultType() != types.Any {
		t.Errorf("result = %v", typ.ResultType())
	}
}

func TestTaggerReachesInnerFunctions(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		def f():
		    def g(a : int):
		        pass
	`)
	inner := f.Stmts[0].(*syntax.DefStmt).Body[0].(*syntax.DefStmt)
	typ := table.FuncType(inner.Function.(*resolve.Function))
	if typ == nil {
		t.Fatal("nil type")
	}
	if got := typ.ParamNames(); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("names = %v", got)
	}
	if !typ.HasParamTypes() || typ.ParamType(0) != types.Int {
		t.Errorf("param types wrong: %v", typ)
	}
}

func TestTaggerSetsFunctionTypeOnLambdas(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		lambda x: 123
	`)
	lambda := f.Stmts[0].(*syntax.ExprStmt).X.(*syntax.LambdaExpr)
	typ := table.FuncType(lambda.Function.(*resolve.Function))
	if typ == nil {
		t.Fatal("nil type")
	}
	if got := typ.ParamNames(); !reflect.DeepEqual(got, []string{"x"}) {
		t.Errorf("names = %v", got)
	}
	if typ.HasParamTypes() {
		t.Errorf("HasParamTypes = true")
	}
	if typ.ParamType(0) != types.Any || typ.ResultType() != types.Any {
		t.Errorf("got %v", typ)
	}

	f, table = h.prepare(`
		lambda x: lambda y: 123
	`)
	outer := f.Stmts[0].(*syntax.ExprStmt).X.(*syntax.LambdaExpr)
	inner := outer.Body.(*syntax.LambdaExpr)
	if table.FuncType(inner.Function.(*resolve.Function)) == nil {
		t.Errorf("nil type for inner lambda")
	}
}

// No type is set for the callable created for evaluating a file.
func TestTaggerDoesNotSetTypeOnStarlarkFileFunction(t *testing.T) {
	// Go: there is no resolve.Function for the toplevel; the nil
	// function denotes it in Table APIs.
	h := newTaggerHarness(t)
	_, table := h.prepare("pass")
	if typ := table.AnnotatedFuncType(nil); typ != nil {
		t.Errorf("toplevel type = %v, want nil", typ)
	}
}

func TestTaggerSetsBindingTypeNullByDefault(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`x = 1`)
	if typ := identType(table, f.Stmts[0].(*syntax.AssignStmt).LHS.(*syntax.Ident)); typ != nil {
		t.Errorf("type = %v, want nil", typ)
	}
}

func TestTaggerSetsBindingTypeVar(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`x : int`)
	if typ := identType(table, f.Stmts[0].(*syntax.VarStmt).Name); typ != types.Int {
		t.Errorf("type = %v, want int", typ)
	}
}

func TestTaggerSetsBindingTypeAssignment(t *testing.T) {
	h := newTaggerHarness(t)
	h.opts.GlobalReassign = true
	f, table := h.prepare(`
		x : int = 5
		x = 6  # not clobbered by annotation-less reassignment
	`)
	if typ := identType(table, f.Stmts[0].(*syntax.AssignStmt).LHS.(*syntax.Ident)); typ != types.Int {
		t.Errorf("type = %v, want int", typ)
	}
}

func TestTaggerSetsBindingTypeFunctionIdentifier(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		def f(x : int):
		    pass
	`)
	typ := identType(table, f.Stmts[0].(*syntax.DefStmt).Name)
	c, ok := typ.(types.CallableType)
	if !ok {
		t.Fatalf("type = %v, want callable", typ)
	}
	if c.ParamType(0) != types.Int {
		t.Errorf("param 0 = %v", c.ParamType(0))
	}
}

func TestTaggerSetsBindingTypeFunctionParams(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		def f(a : int, b = 1, *c : bool, d : str = "abc", e, **f : int) -> bool:
		    pass
	`)
	var got []types.Type
	for _, param := range f.Stmts[0].(*syntax.DefStmt).Params {
		got = append(got, identType(table, paramIdent(param)))
	}
	want := []types.Type{
		types.Int,
		types.Any,
		types.HomogeneousTuple(types.Bool),
		types.Str,
		types.Any,
		types.Dict(types.Str, types.Int),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestTaggerSetsBindingTypeLambdaParams(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`lambda x, y: 123`)
	lambda := f.Stmts[0].(*syntax.ExprStmt).X.(*syntax.LambdaExpr)
	var got []types.Type
	for _, param := range lambda.Params {
		got = append(got, identType(table, paramIdent(param)))
	}
	if want := []types.Type{types.Any, types.Any}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestTaggerSetsBindingTypeInsideFunctions(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		def f():
		    x : int
	`)
	v := f.Stmts[0].(*syntax.DefStmt).Body[0].(*syntax.VarStmt)
	if typ := identType(table, v.Name); typ != types.Int {
		t.Errorf("type = %v, want int", typ)
	}
}

func TestTaggerToleratesBareStarParam(t *testing.T) {
	h := newTaggerHarness(t)
	h.prepare(`
		def f(*, x):
		    pass
	`)
}

func TestTaggerToplevelUsesTypeSyntax(t *testing.T) {
	// <toplevel> is considered to use static type syntax if any part of the file uses static type
	// syntax.
	check := func(src string, want bool) {
		t.Helper()
		if got := toplevelUsesTypeSyntax(t, src); got != want {
			t.Errorf("toplevel usesTypeSyntax = %v, want %v, for:\n%s", got, want, src)
		}
	}
	check(`
		# No type syntax anywhere.
		z = 1
		def f(x):
		    return lambda y: x + 2
		f(z)
	`, false)

	check("type X = int", true)
	check("x: int", true)
	check("x: int = 1", true)
	check("x = cast(int, 1)", true)
	// nested lambda and def statements
	check("lambda x: cast(int, x)", true)
	check(`
		def f(x: int):
		    pass
	`, true)
	check(`
		def f(x) -> int:
		    pass
	`, true)
	check(`
		def f(x):
		    def g(y):
		        z: int = 42
		        return z + y
	`, true)
}

func TestTaggerDefStatementUsesTypeSyntax(t *testing.T) {
	// A def statement uses static type syntax if it has type annotations in its declarations on in
	// its body (including nested lambdas but not nested def statements).
	check := func(name, src string, want bool) {
		t.Helper()
		if got := defUsesTypeSyntax(t, name, src); got != want {
			t.Errorf("usesTypeSyntax(%s) = %v, want %v, for:\n%s", name, got, want, src)
		}
	}
	check("f", "def f(x): return x", false)
	check("f", "def f(x) -> int: return 42", true)
	check("f", "def f(x: int): return x", true)
	check("f", "def f(x): return cast(int, x)", true)

	// Nesting
	check("untyped_in_typed_toplevel", `
		X: int = 42
		def untyped_in_typed_toplevel(x):
		    return X
	`, false)
	typedInUntypedDef := `
		def untyped_with_nested_typed(x):
		    def typed_nested_in_untyped(y: int) -> int:
		        return cast(int, x) + y
		    return typed_nested_in_untyped(x)
	`
	check("untyped_with_nested_typed", typedInUntypedDef, false)
	check("typed_nested_in_untyped", typedInUntypedDef, true)
	check("untyped_with_nested_typed_lambda", `
		def untyped_with_nested_typed_lambda(x):
		    return (lambda y: cast(int, y) + 42)(x)
	`, true)
	check("untyped_with_nested_untyped_def_with_nested_typed_lambda", `
		def untyped_with_nested_untyped_def_with_nested_typed_lambda(x):
		    def nested(y):
		        return (lambda z: cast(int, z) + 42)(y)
		    return (lambda w: w)(nested(x))
	`, false)
}

func TestTaggerLoadStatement(t *testing.T) {
	h := newTaggerHarness(t)
	h.loader = func(string) (types.LoadableModule, error) {
		return &loadableModule{types: map[string]types.Type{"typed": types.Int, "untyped": types.Any}}, nil
	}
	f, table := h.prepare("load('//x:x.bzl', local_t = 'typed', local_u = 'untyped')")
	load := f.Stmts[0].(*syntax.LoadStmt)
	var got []types.Type
	for _, id := range load.To {
		got = append(got, identType(table, id))
	}
	if want := []types.Type{types.Int, types.Any}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The resolver reports an empty name in a load statement and leaves
// it unbound; tagging the file anyway (as an editor does) must not
// panic, and the other names are still typed.
func TestTaggerLoadStatementEmptyName(t *testing.T) {
	h := newTaggerHarness(t)
	h.loader = func(string) (types.LoadableModule, error) {
		return &loadableModule{types: map[string]types.Type{"typed": types.Int}}, nil
	}
	f, err := h.opts.Parse("test.star", "load('//x:x.bzl', 'typed', '')\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := resolve.File(f, h.module.isPredeclared, isUniversal); err == nil {
		t.Fatal("resolve: no error for empty name")
	}
	table := types.Tag(f, h.module, h.loader)
	load := f.Stmts[0].(*syntax.LoadStmt)
	if got := identType(table, load.To[0]); got != types.Int {
		t.Errorf("type of typed = %v, want int", got)
	}
}

// Without a loader, load statements are permitted, and loaded symbols are untyped.
func TestTaggerLoadStatementWithoutLoader(t *testing.T) {
	h := newTaggerHarness(t)
	h.loader = nil
	f, table := h.prepare("load('//x:x.bzl', 'x')")
	load := f.Stmts[0].(*syntax.LoadStmt)
	if typ := identType(table, load.To[0]); typ != nil {
		t.Errorf("type of loaded symbol x = %v, want none", typ)
	}
}

func TestTaggerLoadStatementRequiresLoadableModule(t *testing.T) {
	h := newTaggerHarness(t)
	h.loader = func(string) (types.LoadableModule, error) { return nil, nil }
	h.assertTagError("module '//x:x.bzl' not found", "load('//x:x.bzl', 'x')")
}

func TestTaggerLoadStatementRequiresExportedGlobal(t *testing.T) {
	h := newTaggerHarness(t)
	h.loader = func(string) (types.LoadableModule, error) { return &loadableModule{}, nil }
	h.assertTagError("module '//x:x.bzl' does not contain symbol 'x'", "load('//x:x.bzl', 'x')")
}

func TestTaggerLoadStatementLoadsTypeConstructor(t *testing.T) {
	h := newTaggerHarness(t)
	h.loader = numericLoader
	f, table := h.prepare(`
		load("//x:x.bzl", "numeric")
		x: numeric = 1
	`)
	if got := globalType(f, table, "x"); got != types.Numeric {
		t.Errorf("type of x = %v, want %v", got, types.Numeric)
	}
}

func TestTaggerLoadedTypeConstructorCannotBeReboundInTypedCode(t *testing.T) {
	h := newTaggerHarness(t)
	h.loader = numericLoader
	h.opts.GlobalReassign = true
	h.opts.LoadBindsGlobally = true

	h.assertTagError(":2:1: type 'numeric' redeclared", `
		load("//x:x.bzl", "numeric")
		type numeric = int
	`)
	h.assertTagError(":2:1: type 'numeric' redeclared", `
		load("//x:x.bzl", "numeric")
		numeric = 123
		_: Any  # enable type syntax
	`)
	h.assertTagError(":2:1: type 'numeric' redeclared", `
		load("//x:x.bzl", "numeric")
		foo, bar, numeric = 123, 456, 789
		_: Any  # enable type syntax
	`)
	h.assertTagError(":2:1: type 'numeric' redeclared", `
		load("//x:x.bzl", "numeric")
		def numeric(x):
		    return cast(int|float, x)  # `+"`cast`"+` means typed code!
	`)
}

func TestTaggerLoadedTypeConstructorCanBeReboundInUntypedCode(t *testing.T) {
	h := newTaggerHarness(t)
	h.loader = numericLoader
	h.opts.GlobalReassign = true
	h.opts.LoadBindsGlobally = true

	f, table := h.prepare(`
		load("//x:x.bzl", "numeric")
		numeric = 123
	`)
	if got := globalType(f, table, "numeric"); got != types.Any {
		t.Errorf("type = %v, want Any", got)
	}

	f, table = h.prepare(`
		load("//x:x.bzl", "numeric")
		foo, bar, numeric = 123, 456, 789
	`)
	if got := globalType(f, table, "numeric"); got != types.Any {
		t.Errorf("type = %v, want Any", got)
	}

	f, table = h.prepare(`
		load("//x:x.bzl", "numeric")
		def numeric(x):
		    return x + 0
	`)
	if got, ok := globalType(f, table, "numeric").(types.CallableType); !ok {
		t.Errorf("type = %v, want callable", got)
	}
}

func TestTaggerTypeAlias(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		type int_or_str = int | str
		x: int_or_str

		type int_or_str_or_list[T] = int_or_str | list[T]
		y: int_or_str_or_list[float]

		type custom_struct[T, U] = struct[{'a': T, 'b': U}, ...]
		z: custom_struct[int, int_or_str_or_list[bool]]
	`)
	checkGlobals(t, f, table, map[string]types.Type{
		"int_or_str":         types.TypeT,
		"int_or_str_or_list": types.TypeT,
		"custom_struct":      types.TypeT,
		"x":                  types.Union(types.Int, types.Str),
		"y":                  types.Union(types.Int, types.Str, types.List(types.Float)),
		"z": types.PartialStruct(map[string]types.Type{
			"a": types.Int,
			"b": types.Union(types.Int, types.Str, types.List(types.Bool)),
		}),
	})
}

func checkGlobals(t *testing.T, f *syntax.File, table *types.Table, want map[string]types.Type) {
	t.Helper()
	var names []string
	for name := range want {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if got := globalType(f, table, name); got != want[name] {
			t.Errorf("type of %s = %v, want %v", name, got, want[name])
		}
	}
}

func TestTaggerTypeAliasMayIgnoreParams(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		type int_or_str[T] = int | str  # T is ignored
		x: int_or_str[int]

		type optional_of_second_arg[T, U, V] = U | None  # T and V are ignored
		y: optional_of_second_arg[bool, str, float]
	`)
	checkGlobals(t, f, table, map[string]types.Type{
		"x": types.Union(types.Int, types.Str),
		"y": types.Union(types.Str, types.None),
	})
}

func TestTaggerTypeAliasMayUseLoadedTypeConstructors(t *testing.T) {
	h := newTaggerHarness(t)
	h.loader = numericLoader
	f, table := h.prepare(`
		load("//x:x.bzl", "numeric")
		type numeric_or_str_or[T] = numeric | str | T
		x: numeric_or_str_or[bool]
	`)
	checkGlobals(t, f, table, map[string]types.Type{
		"x": types.Union(types.Numeric, types.Str, types.Bool),
	})
}

func TestTaggerTypeAliasWithArgsMayBeUsedWithoutTypeArgs(t *testing.T) {
	// If an alias is invoked with no arguments, the type arguments are set to `Any`.
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		type optional_list[T] = list[T] | None
		type dict_or_mapping[K, V] = dict[K, V] | Mapping[K, V]

		x: optional_list
		y: dict_or_mapping
	`)
	checkGlobals(t, f, table, map[string]types.Type{
		"x": types.Union(types.List(types.Any), types.None),
		"y": types.Union(types.Dict(types.Any, types.Any), types.Mapping(types.Any, types.Any)),
	})
}

func TestTaggerTypeAliasRequiresCorrectNonzeroNumberOfTypeArgs(t *testing.T) {
	h := newTaggerHarness(t)
	h.assertTagError("'int_or_str' does not accept arguments", `
		type int_or_str = int | str
		x: int_or_str[int]
	`)
	h.assertTagError("optional_list[] accepts exactly 1 argument but got 2", `
		type optional_list[T] = list[T] | None
		x: optional_list[int, float]
	`)
	h.assertTagError("optional_dict[] accepts exactly 2 arguments but got 1", `
		type optional_dict[K, V] = dict[K, V] | None
		x: optional_dict[str]
	`)
	h.assertTagError("optional_dict[] accepts exactly 2 arguments but got 3", `
		type optional_dict[K, V] = dict[K, V] | None
		x: optional_dict[str, int, bool]
	`)
}

func TestTaggerTypeAliasRequiresArgsToBeTypes(t *testing.T) {
	h := newTaggerHarness(t)
	h.assertTagError(`in application to pair, got string literal "x", expected a type`, `
		type pair[T] = tuple[T, T]
		x: pair["x"]
	`)
	h.assertTagError("in application to optional_struct, got '{\"a\": int}', expected a type", `
		type optional_struct[T] = struct[T] | None
		x: optional_struct[{"a": int}]
	`)
	h.assertTagError("in application to optional_singleton_tuple, got '()', expected a type", `
		type optional_singleton_tuple[T] = tuple[T] | None
		x: optional_singleton_tuple[()]
	`)
}

func TestTaggerTypeAliasCannotBeUsedBeforeDefinition(t *testing.T) {
	cases := []struct{ want, src string }{
		// With GlobalReassign (set by the harness), the resolver resolves
		// toplevel uses eagerly, so it reports these first two cases
		// before the tagger can.
		{"undefined: int_or_str", `
			x: int_or_str
			type int_or_str = int | str
		`},
		{"undefined: optional_list", `
			x: optional_list[int]
			type optional_list[T] = list[T] | None
		`},
		// In particular, this implies that currently, a type alias cannot be used in its own
		// definition.
		{"name 'Node' is not defined", `
			type Node = str | list[Node]
		`},
		{"name 'LinkedList' is not defined", `
			type LinkedList[T] = tuple[()] | tuple[T, LinkedList[T]]
		`},
		// But the following examples are silly, and need to stay illegal.
		{"name 'T' is not defined", `
			type T = list[T]
		`},
		{"name 'T' is not defined", `
			type T[U] = None | T[int]
		`},
		{"name 'U' is not defined", `
			type T = U
			type U = T
		`},
	}
	for _, c := range cases {
		h := newTaggerHarness(t)
		errs := allErrors(h, c.src)
		found := false
		for _, e := range errs {
			found = found || strings.Contains(e, c.want)
		}
		if !found {
			t.Errorf("no error containing %q; got %q in:\n%s", c.want, errs, dedent(c.src))
		}
	}
}

func TestTaggerNonToplevelFunctionTypesOmitsUntypedFunctions(t *testing.T) {
	// Go: there is no getAnnotatedFunctionTypes() list; we query
	// AnnotatedFuncType for each function instead.
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		def outer():
		    def inner():
		        pass
		    return inner

		f = lambda x: x
	`)
	syntax.Walk(f, func(n syntax.Node) bool {
		var fn *resolve.Function
		switch n := n.(type) {
		case *syntax.DefStmt:
			fn = n.Function.(*resolve.Function)
		case *syntax.LambdaExpr:
			fn = n.Function.(*resolve.Function)
		}
		if fn != nil && table.AnnotatedFuncType(fn) != nil {
			t.Errorf("AnnotatedFuncType(%s) = %v, want nil", fn.Name, table.AnnotatedFuncType(fn))
		}
		return true
	})

	f, table = h.prepare(`
		def typed_fn(x: int) -> int:
		    return x

		def untyped_fn(y):
		    return lambda z: y + z
	`)
	typedFn := f.Stmts[0].(*syntax.DefStmt).Function.(*resolve.Function)
	untypedDef := f.Stmts[1].(*syntax.DefStmt)
	untypedFn := untypedDef.Function.(*resolve.Function)
	lambda := untypedDef.Body[0].(*syntax.ReturnStmt).Result.(*syntax.LambdaExpr).Function.(*resolve.Function)
	if got := table.AnnotatedFuncType(typedFn); got == nil || got != table.FuncType(typedFn) {
		t.Errorf("AnnotatedFuncType(typed_fn) = %v, want %v", got, table.FuncType(typedFn))
	}
	if got := table.AnnotatedFuncType(untypedFn); got != nil {
		t.Errorf("AnnotatedFuncType(untyped_fn) = %v, want nil", got)
	}
	if got := table.AnnotatedFuncType(lambda); got != nil {
		t.Errorf("AnnotatedFuncType(lambda) = %v, want nil", got)
	}
	if table.FuncType(lambda) == nil {
		t.Errorf("FuncType(lambda) = nil")
	}
}

func TestTaggerFunctionTypeParameterNamesAndUntypedParameterTypes(t *testing.T) {
	h := newTaggerHarness(t)
	f, table := h.prepare(`
		def f(param_a, param_b = 1):
		    pass

		def g(param_x, param_y = 2):
		    pass
	`)
	fType := table.FuncType(f.Stmts[0].(*syntax.DefStmt).Function.(*resolve.Function))
	gType := table.FuncType(f.Stmts[1].(*syntax.DefStmt).Function.(*resolve.Function))
	if got := fType.ParamNames(); !reflect.DeepEqual(got, []string{"param_a", "param_b"}) {
		t.Errorf("f names = %v", got)
	}
	if got := gType.ParamNames(); !reflect.DeepEqual(got, []string{"param_x", "param_y"}) {
		t.Errorf("g names = %v", got)
	}
	if fType.HasParamTypes() || gType.HasParamTypes() {
		t.Errorf("HasParamTypes = %v, %v; want false", fType.HasParamTypes(), gType.HasParamTypes())
	}
	for i := 0; i < 2; i++ {
		if fType.IsMandatory(i) != gType.IsMandatory(i) {
			t.Errorf("IsMandatory(%d) differs", i)
		}
	}
}

func manyParamsDef(numMandatory, total int) string {
	var params []string
	for i := 0; i < numMandatory; i++ {
		params = append(params, fmt.Sprintf("p%d", i))
	}
	for i := numMandatory; i < total; i++ {
		params = append(params, fmt.Sprintf("p%d = 1", i))
	}
	return "def f(" + strings.Join(params, ", ") + "):\n    pass\n"
}

// TestTaggerFunctionTypeManyParams checks the mandatory parameters of
// functions with many parameters, some mandatory beyond the 64th.
func TestTaggerFunctionTypeManyParams(t *testing.T) {
	for _, test := range []struct {
		numMandatory, total int
		want                map[int]bool // IsMandatory(i) for selected i
	}{
		{60, 70, map[int]bool{0: true, 59: true, 60: false, 65: false, 69: false}},
		{65, 70, map[int]bool{0: true, 63: true, 64: true, 65: false, 69: false}},
	} {
		h := newTaggerHarness(t)
		f, table := h.prepare(manyParamsDef(test.numMandatory, test.total))
		fType := table.FuncType(f.Stmts[0].(*syntax.DefStmt).Function.(*resolve.Function))
		if got := fType.NumMandatoryParams(); got != test.numMandatory {
			t.Errorf("%d of %d mandatory: NumMandatoryParams = %d", test.numMandatory, test.total, got)
		}
		for i, want := range test.want {
			if got := fType.IsMandatory(i); got != want {
				t.Errorf("%d of %d mandatory: IsMandatory(%d) = %v, want %v", test.numMandatory, test.total, i, got, want)
			}
		}
	}
}

// An error in a parameter's annotation is reported once, though the
// annotation determines both the function's type and the parameter's.
func TestTaggerReportsParamAnnotationErrorOnce(t *testing.T) {
	h := newTaggerHarness(t)
	got := allErrors(h, `
		def f(a: list[int, str], *args: dict[int], b: set[int, int] = set(), **kwargs: list[int, int]) -> None:
		    pass
		g = lambda x: x
	`)
	want := []string{
		"test.star:1:10: list[] accepts exactly 1 argument but got 2",
		"test.star:1:33: dict[] accepts exactly 2 arguments but got 1",
		"test.star:1:47: set[] accepts exactly 1 argument but got 2",
		"test.star:1:80: list[] accepts exactly 1 argument but got 2",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
