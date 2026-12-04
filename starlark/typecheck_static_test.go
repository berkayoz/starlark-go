// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark

// Tests of static type checking of Starlark programs, using the
// universal types and the signatures of the built-in functions.
// Most cases are in testdata/typecheck_static.star.

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.starlark.net/internal/chunkedfile"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// staticOpts returns the file options for static type checking tests.
func staticOpts() *syntax.FileOptions {
	return &syntax.FileOptions{
		TypeSyntax:      true,
		StaticTypeCheck: true,
		GlobalReassign:  true,
		Set:             true,
		TopLevelControl: true,
		While:           true,
	}
}

// staticPredeclared returns the predeclared environment of the
// static type checking tests: values of various static types.
func staticPredeclared() StringDict {
	return StringDict{
		"PREDECLARED_INT": MakeInt(123),
		"PREDECLARED_STR": String("abc"),

		// Values of application-defined types. A value of a subtype
		// reports the static type of its base type.
		"my_type_value":                       &testTypedValue{"MyType", myTypeT},
		"my_type_subclass_value":              &testTypedValue{"MyTypeSubclass", myTypeT},
		"my_unannotated_subclass_value":       &testTypedValue{"MyUnannotatedSubclass", myTypeT},
		"my_self_call_value":                  &testTypedValue{"MySelfCallType", mySelfCallTypeT},
		"my_explicitly_typed_value":           &testTypedValue{"MyExplicitlyTypedType", types.AnyStruct},
		"my_explicitly_typed_self_call_value": &testTypedValue{"MyExplicitlyTypedSelfCallType", explicitlyTypedSelfCallT},
		"self_ref":                            &testTypedValue{"SelfReferentialType", selfRefT},
		"mutually_ref_a":                      &testTypedValue{"MutuallyReferentialTypeA", mutRefA_T},
		"mutually_ref_b":                      &testTypedValue{"MutuallyReferentialTypeB", mutRefB_T},
		"unannotated_value":                   testUntypedValue{},

		// Built-in functions, with and without declared types.
		"deploy":             NewTypedBuiltin("deploy", deploy, deployType),
		"untyped_builtin":    NewBuiltin("untyped_builtin", deploy),
		"typed_method_value": &testMethodValue{},

		// Values of application-defined collection types.
		"k8s_obj": &testTypedValue{"Deployment", deploymentT},
		"int_seq": &testTypedValue{"IntSeq", intSeqT},
	}
}

// deployType is the type of the built-in deploy:
// (name: str, *, replicas: int = 1) -> str.
var deployType = types.NewCallable(
	[]string{"name", "replicas"}, []types.Type{types.Str, types.Int},
	0, 1, []bool{true, false}, nil, nil, types.Str)

// deploy is the implementation of the built-in deploy.
func deploy(thread *Thread, b *Builtin, args Tuple, kwargs []Tuple) (Value, error) {
	var name string
	replicas := 1
	if err := UnpackArgs(b.Name(), args, kwargs, "name", &name, "replicas?", &replicas); err != nil {
		return nil, err
	}
	return String(fmt.Sprintf("%s x%d", name, replicas)), nil
}

// TestStaticTypeCheckFiles type-checks (but does not execute) each
// chunk of testdata/typecheck_static.star and compares the errors
// with the expectations.
func TestStaticTypeCheckFiles(t *testing.T) {
	const filename = "testdata/typecheck_static.star"
	predeclared := staticPredeclared()
	for _, chunk := range chunkedfile.Read(filename, t) {
		f, err := staticOpts().Parse(filename, chunk.Source, 0)
		if err == nil {
			_, err = FileProgramEnv(f, predeclared)
		}
		for _, e := range positionedErrors(err) {
			chunk.GotError(int(e.Pos.Line), e.Error())
		}
		chunk.Done()
	}
}

// positionedErrors returns the individual errors of a (possibly
// list) error reported by parsing, resolving, or type checking.
func positionedErrors(err error) []types.Error {
	var (
		sl syntax.Error
		rl resolve.ErrorList
		tl types.ErrorList
	)
	switch {
	case err == nil:
		return nil
	case errors.As(err, &tl):
		return tl
	case errors.As(err, &rl):
		var errs []types.Error
		for _, e := range rl {
			errs = append(errs, types.Error{Pos: e.Pos, Msg: e.Msg})
		}
		return errs
	case errors.As(err, &sl):
		return []types.Error{{Pos: sl.Pos, Msg: sl.Msg}}
	}
	panic(fmt.Sprintf("unexpected error %T: %v", err, err))
}

// Without type checking, type names that are not also functions
// (such as Any) are not defined, even as values.
func TestStaticTypeCheckDisabledTypeNames(t *testing.T) {
	opts := staticOpts()
	opts.StaticTypeCheck = false
	for _, name := range []string{"Any", "object", "Collection", "Mapping", "Sequence"} {
		f, err := opts.Parse("test.star", fmt.Sprintf("print(%s)", name), 0)
		if err == nil {
			_, err = FileProgramEnv(f, nil)
		}
		if want := "undefined: " + name; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("print(%s): got error %v, want %q", name, err, want)
		}
	}
}

// In a REPL session, the globals defined by previous chunks have the
// types of their values.
func TestStaticTypeCheckREPLGlobals(t *testing.T) {
	opts := staticOpts()
	thread := new(Thread)
	globals := make(StringDict)
	for _, test := range []struct{ src, wantErr string }{
		{"def f(x: int) -> int:\n    return x", ""},
		{"n = 1", ""},
		{"x: int = f(1)", ""},
		{"y: str = f(1)", "cannot assign type 'int' to 'y' of type 'str'"},
		{"f('a')\n_: None", "parameter 'x' got value of type 'str', want 'int'"},
		{"s: str = n", "cannot assign type 'int' to 's' of type 'str'"},
		{"n: str = 'redeclared'", ""}, // a declaration takes precedence
		{"n = 2", ""},                 // untyped code is not checked
	} {
		f, err := opts.Parse("chunk", test.src, 0)
		if err != nil {
			t.Fatal(err)
		}
		err = ExecREPLChunk(f, thread, globals)
		switch {
		case test.wantErr == "" && err != nil:
			t.Errorf("%q: unexpected error: %v", test.src, err)
		case test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)):
			t.Errorf("%q: got error %v, want %q", test.src, err, test.wantErr)
		}
	}
}

func TestStaticInferType(t *testing.T) {
	for _, test := range []struct {
		src  string
		want types.Type
	}{
		{"fail('Some error message')", types.Never},
		// a lambda wrapper around fail()
		{"(lambda msg: fail('Error: ' + msg))('message')", types.Never},
		{`
def fail_wrapper(msg: str) -> Never:
    fail("Error: " + msg)

fail_wrapper("message")
`, types.Never},
		{`
def fail_wrapper_with_branches(msg: str, exclaim: bool) -> Never:
    if exclaim:
        fail("Error: " + msg + "!")
    else:
        fail("Error: " + msg)

fail_wrapper_with_branches("message", exclaim = True)
`, types.Never},
		{`
def fail_wrapper_without_return_type(msg: str):
    fail("Error: " + msg)

fail_wrapper_without_return_type("message")
`, types.Any},
	} {
		if got := staticInferType(t, test.src); got != test.want {
			t.Errorf("inferred type of %s = %v, want %v", test.src, got, test.want)
		}
	}
}

// staticInferType compiles src and returns the inferred type of its
// final expression statement.
func staticInferType(t *testing.T, src string) types.Type {
	t.Helper()
	opts := staticOpts()
	f, err := opts.Parse("test.star", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := resolve.File(f, StringDict(nil).Has, isUniversalFunc(f.Options)); err != nil {
		t.Fatal(err)
	}
	module := &typesModule{}
	table, err := tagAndCheck(f, module)
	if err != nil {
		t.Fatal(err)
	}
	last, ok := f.Stmts[len(f.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		t.Fatalf("last statement is not an expression")
	}
	typ, err := types.InferType(last.X, table, module)
	if err != nil {
		t.Fatal(err)
	}
	return typ
}

// -- application-defined types and values --
//
// testObjType and testTypedValue define application types with
// fields, methods, and supertypes, including self-referential ones.

// testObjType is a named type with fields and optional supertypes.
type testObjType struct {
	types.Base
	name   string
	fields func() map[string]types.Type
	supers []types.Type
}

func (t *testObjType) String() string { return t.name }
func (t *testObjType) Field(name string, ctx types.Context) types.Type {
	if t.fields == nil {
		return nil
	}
	return t.fields()[name]
}
func (t *testObjType) Supertypes(ctx types.Context) []types.Type { return t.supers }

// nullaryInt is the type of a method "() -> int".
var nullaryInt = types.NewCallable(nil, nil, 0, 0, nil, nil, nil, types.Int)

// unaryMethod returns the type of a method "(x: param, /) -> result".
func unaryMethod(param, result types.Type) types.Type {
	return types.NewCallable([]string{"x"}, []types.Type{param}, 1, 1, []bool{true}, nil, nil, result)
}

var (
	myTypeT = &testObjType{name: "MyType", fields: func() map[string]types.Type {
		return map[string]types.Type{"foo": nullaryInt}
	}}
	mySelfCallTypeT = &testObjType{name: "MySelfCallType", fields: func() map[string]types.Type {
		return map[string]types.Type{"bar": nullaryInt}
	}, supers: []types.Type{nullaryInt}}
	explicitlyTypedSelfCallT = &testObjType{name: "ExplicitlyTypedSelfCall", supers: []types.Type{nullaryInt}}

	selfRefT  = &testObjType{name: "SelfReferentialType"}
	mutRefA_T = &testObjType{name: "MutuallyReferentialTypeA"}
	mutRefB_T = &testObjType{name: "MutuallyReferentialTypeB"}
)

func init() {
	selfRefT.fields = func() map[string]types.Type {
		return map[string]types.Type{"self": unaryMethod(selfRefT, selfRefT)}
	}
	mutRefA_T.fields = func() map[string]types.Type {
		return map[string]types.Type{"b": unaryMethod(mutRefB_T, mutRefB_T)}
	}
	mutRefB_T.fields = func() map[string]types.Type {
		return map[string]types.Type{"a": unaryMethod(mutRefA_T, mutRefA_T)}
	}
}

// testTypedValue is a value with a given static type.
type testTypedValue struct {
	name string
	typ  types.Type
}

func (v *testTypedValue) String() string           { return "<" + v.name + ">" }
func (v *testTypedValue) Type() string             { return v.name }
func (v *testTypedValue) Freeze()                  {}
func (v *testTypedValue) Truth() Bool              { return True }
func (v *testTypedValue) Hash() (uint32, error)    { return 0, fmt.Errorf("unhashable") }
func (v *testTypedValue) StarlarkType() types.Type { return v.typ }

// testUntypedValue is an application value that does not report a type.
type testUntypedValue struct{}

func (testUntypedValue) String() string        { return "<unannotated>" }
func (testUntypedValue) Type() string          { return "unannotated" }
func (testUntypedValue) Freeze()               {}
func (testUntypedValue) Truth() Bool           { return True }
func (testUntypedValue) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable") }

// testMethodValue is an application value having a typed method, deploy.
type testMethodValue struct{}

var typedDeploy = NewTypedBuiltin("deploy", deploy, deployType)

func (*testMethodValue) String() string        { return "<method value>" }
func (*testMethodValue) Type() string          { return "method_value" }
func (*testMethodValue) Freeze()               {}
func (*testMethodValue) Truth() Bool           { return True }
func (*testMethodValue) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable") }
func (v *testMethodValue) AttrNames() []string { return []string{"deploy"} }
func (v *testMethodValue) Attr(name string) (Value, error) {
	if name == "deploy" {
		return typedDeploy.BindReceiver(v), nil
	}
	return nil, nil
}
func (v *testMethodValue) StarlarkType() types.Type { return testMethodValueType }

// testMethodValueType is the type of a testMethodValue.
var testMethodValueType = &testObjType{name: "MethodValue", fields: func() map[string]types.Type {
	return map[string]types.Type{"deploy": deployType}
}}

func TestTypedBuiltin(t *testing.T) {
	b := NewTypedBuiltin("deploy", deploy, deployType)
	if got := StarlarkType(b); got != deployType {
		t.Errorf("type of typed built-in = %v, want %v", got, deployType)
	}
	if got := StarlarkType(b.BindReceiver(String("recv"))); got != deployType {
		t.Errorf("type of bound typed built-in = %v, want %v", got, deployType)
	}
	for _, b := range []*Builtin{
		NewBuiltin("f", deploy),
		NewBuiltin("f", deploy).BindReceiver(String("recv")),
		NewTypedBuiltin("f", deploy, nil),
	} {
		if got := StarlarkType(b); got != types.AnyCallable {
			t.Errorf("type of %v = %v, want Callable", b, got)
		}
	}
	// The universal functions and built-in methods keep their types.
	if got, want := StarlarkType(Universe["len"]).String(), "<def (Collection[object] | str, /) -> int>"; got != want {
		t.Errorf("type of len = %s, want %s", got, want)
	}

	// A typed built-in is called as usual,
	// and its type is used by dynamic checks of values.
	ev := newDynEval(t)
	ev.globals["deploy"] = b
	ev.exec(`x = deploy("web", replicas = 2)`)
	if got, want := ev.globals["x"], String("web x2"); got != want {
		t.Errorf("deploy() = %v, want %v", got, want)
	}
	ev.exec(`def call(f: Callable[[str], str]) -> str:`, `    return f("web")`, `x = call(deploy)`)
	ev.assertExecThrows(
		"in call to want_int_callback(), parameter 'f' got value of type '<def (name: str, *, replicas: [int]) -> str>', want 'Callable[[int], str]'",
		`def want_int_callback(f: Callable[[int], str]):`, `    pass`, `want_int_callback(deploy)`)
}

// testCollType is an application-defined type that is a collection
// through its supertypes, and whose fields and constant keys are
// the same.
type testCollType struct {
	testObjType
	settable bool
}

func (t *testCollType) SetIndexable() bool { return t.settable }
func (t *testCollType) IndexType(key string, ctx types.Context) (types.Type, bool) {
	return t.Field(key, ctx), true
}

var (
	// deploymentT is like a Kubernetes object: a Mapping[str, Any]
	// with fields, which are also its known keys.
	deploymentSpecT = types.Struct(map[string]types.Type{"replicas": types.Int})
	deploymentT     = &testCollType{testObjType{
		name: "Deployment",
		fields: func() map[string]types.Type {
			return map[string]types.Type{"kind": types.Str, "spec": deploymentSpecT}
		},
		supers: []types.Type{types.Mapping(types.Str, types.Any)},
	}, true}
	intSeqT = &testCollType{testObjType{name: "IntSeq", supers: []types.Type{types.Sequence(types.Int)}}, false}
)

// With CheckUntypedCalls, the calls and dot expressions of untyped
// code are checked against declared types (here, those of typed
// built-ins and application values). Without it (the default),
// untyped code is not checked.
func TestStaticTypeCheckUntypedCalls(t *testing.T) {
	const src = `
def main(ctx):
    deploy("web", replica = 3)
    deploy(ctx.name, replicas = ctx.replicas)
    typed_method_value.deploy(replicas = "3")
    k8s_obj.spce
    x = 1
    x + "a"
    return [deploy(n) for n in ctx.names]
`
	for _, enabled := range []bool{false, true} {
		opts := staticOpts()
		opts.CheckUntypedCalls = enabled
		f, err := opts.Parse("main.star", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = FileProgramEnv(f, staticPredeclared())
		var got []string
		for _, e := range positionedErrors(err) {
			got = append(got, e.Error())
		}
		var want []string
		if enabled {
			want = []string{
				"main.star:3:19: 'deploy()' got unexpected keyword argument: replica (did you mean 'replicas'?)",
				"main.star:5:31: in call to 'typed_method_value.deploy()', parameter 'replicas' got value of type 'str', want 'int'",
				"main.star:6:12: 'k8s_obj' of type 'Deployment' does not have field 'spce'",
			}
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("CheckUntypedCalls=%t: got errors:\n%s\nwant:\n%s", enabled, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// TestEmptyLiteralInferenceKeepsNarrowing checks that the call that
// determines the type of a variable initialized by an empty literal
// does not end the narrowing of a field path within its arguments
// before they are checked.
func TestEmptyLiteralInferenceKeepsNarrowing(t *testing.T) {
	f, err := staticOpts().Parse("images.star", `
def images(cs: list[struct[{"image": str | None}]]) -> list[str]:
    out = []
    for c in cs:
        if c.image != None:
            out.append(c.image + str(len(c.image)))
    return out
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	predeclared := StringDict{"struct": NewTypeValue(types.StructConstructor)}
	if _, err := FileProgramEnv(f, predeclared); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}
