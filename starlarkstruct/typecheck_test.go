// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlarkstruct_test

// Tests of the static types of structs and modules.

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// typecheckOpts returns file options with static and dynamic type checking.
func typecheckOpts() *syntax.FileOptions {
	return &syntax.FileOptions{TypeSyntax: true, StaticTypeCheck: true, DynamicTypeCheck: true}
}

// structFunc is the struct built-in function, which is also the type
// constructor struct, as an application would predeclare it so that
// struct types may be used in annotations.
type structFunc struct{ *starlark.Builtin }

func (structFunc) TypeConstructor() types.Constructor { return types.StructConstructor }

// typecheckEnv returns the predeclared environment of the tests.
func typecheckEnv() starlark.StringDict {
	return starlark.StringDict{
		"struct": structFunc{starlark.NewBuiltin("struct", starlarkstruct.Make)},
		"module": starlark.NewBuiltin("module", starlarkstruct.MakeModule),
		"config": starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"name":     starlark.String("web"),
			"replicas": starlark.MakeInt(3),
		}),
	}
}

func execTyped(t *testing.T, src string) (starlark.StringDict, error) {
	t.Helper()
	thread := &starlark.Thread{Name: t.Name()}
	return starlark.ExecFileOptions(typecheckOpts(), thread, "test.star", src, typecheckEnv())
}

func TestStructType(t *testing.T) {
	globals, err := execTyped(t, `
s = struct(a = 1, b = "x", c = struct(d = [1, 2]), e = None)
empty = struct()
m = module("m", f = len, n = 1)

cyclic = struct(l = [])
cyclic.l.append(cyclic)
`)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"s":     `struct[{"a": int, "b": str, "c": struct[{"d": list[int]}], "e": None}]`,
		"empty": `struct[{}]`,
		"m":     `struct[{"f": <def (Collection[object] | str, /) -> int>, "n": int}]`,
	} {
		v := globals[name]
		if got := starlark.StarlarkType(v).String(); got != want {
			t.Errorf("StarlarkType(%s) = %s, want %s", name, got, want)
		}
		// The StarlarkType method agrees.
		if got := v.(starlark.TypedValue).StarlarkType(); got != starlark.StarlarkType(v) {
			t.Errorf("%s.StarlarkType() = %s, want %s", name, got, starlark.StarlarkType(v))
		}
	}
	// The type of a self-referential struct is finite.
	if got := starlark.StarlarkType(globals["cyclic"]).String(); !strings.HasPrefix(got, `struct[{"l": list[struct[{"l": list[`) {
		t.Errorf("StarlarkType(cyclic) = %s", got)
	}
}

func TestStructStaticTypes(t *testing.T) {
	// The fields of a predeclared struct have static types.
	if _, err := execTyped(t, `
n: int = config.replicas
s: str = config.name
both = config + struct(extra = True)
b: bool = both.extra
c: struct[{"name": str}] = config
`); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ src, want string }{
		{"config.replica\n_: bool", "'config' of type 'struct[{\"name\": str, \"replicas\": int}]' does not have field 'replica'"},
		{"s: str = config.replicas", "cannot assign type 'int' to 's' of type 'str'"},
	} {
		_, err := execTyped(t, test.src)
		var errs types.ErrorList
		if !errors.As(err, &errs) || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got error %v, want static error %q", test.src, err, test.want)
		}
	}
}

func TestStructDynamicTypes(t *testing.T) {
	const defs = `
def f(s: struct[{"a": int}]) -> int:
    return s.a

def g(s: struct[{"a": int}] | None) -> None:
    pass

def h(s: struct) -> None:
    pass

def call(fn, x):  # untyped, to avoid static checks
    return fn(x)
`
	if _, err := execTyped(t, defs+`
call(f, struct(a = 1, b = "extra"))
call(g, struct(a = 1))
call(g, None)
call(h, struct())
call(h, module("m", x = 1))
`); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ call, want string }{
		{`call(f, struct(a = "x"))`, `in call to f(), parameter 's' got value of type 'struct[{"a": str}]', want 'struct[{"a": int}]'`},
		{`call(f, struct(b = 1))`, `in call to f(), parameter 's' got value of type 'struct[{"b": int}]', want 'struct[{"a": int}]'`},
		{`call(g, struct(a = None))`, `in call to g(), parameter 's' got value of type 'struct[{"a": None}]', want 'struct[{"a": int}] | None'`},
		{`call(f, 1)`, `in call to f(), parameter 's' got value of type 'int', want 'struct[{"a": int}]'`},
	} {
		_, err := execTyped(t, defs+test.call)
		var evalErr *starlark.EvalError
		if !errors.As(err, &evalErr) || evalErr.Msg != test.want {
			t.Errorf("%s: got error %v, want %q", test.call, err, test.want)
		}
	}
}

// countedValue is a value whose StarlarkType method counts its calls.
type countedValue struct{ calls *atomic.Int64 }

func (v countedValue) String() string        { return "counted" }
func (v countedValue) Type() string          { return "counted" }
func (v countedValue) Freeze()               {}
func (v countedValue) Truth() starlark.Bool  { return true }
func (v countedValue) Hash() (uint32, error) { return 0, nil }
func (v countedValue) StarlarkType() types.Type {
	v.calls.Add(1)
	return types.Int
}

// largeStruct returns a struct with n fields, a counted value in each,
// except for the field "a", whose value is 1.
func largeStruct(n int, calls *atomic.Int64) *starlarkstruct.Struct {
	fields := make(starlark.StringDict, n)
	for i := range n - 1 {
		fields[fmt.Sprintf("f%d", i)] = countedValue{calls}
	}
	fields["a"] = starlark.MakeInt(1)
	return starlarkstruct.FromStringDict(starlarkstruct.Default, fields)
}

// A dynamic check of a struct computes only the types of the fields
// named by the wanted type, so it is cheap even for a large struct.
func TestStructDynamicTypeCheckIsCheap(t *testing.T) {
	const n = 10000
	var calls atomic.Int64
	env := typecheckEnv()
	env["big"] = largeStruct(n, &calls)
	thread := &starlark.Thread{Name: t.Name()}
	opts := &syntax.FileOptions{TypeSyntax: true, DynamicTypeCheck: true}
	if _, err := starlark.ExecFileOptions(opts, thread, "test.star", `
def want_a(s: struct[{"a": int}]) -> struct[{"a": int}]:
    return s

def want_struct(s: struct, t: struct[{}] | None, u: Any) -> None:
    pass

def want_list(xs: list[struct[{"a": int}]], m: dict[str, Sequence[struct[{"a": int}] | None]]) -> None:
    pass

def untyped(s):
    return s

[want_a(big) for _ in range(10)]
want_list([big, big], {"x": (big, None)})
want_struct(big, big, big)
untyped(big)
`, env); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("dynamic checks computed the types of %d field values, want 0", got)
	}

	// The type is computed only when requested.
	if got, want := len(starlark.StarlarkType(env["big"]).(*types.StructType).FieldNames()), n; got != want {
		t.Errorf("struct type has %d fields, want %d", got, want)
	}
	if got := calls.Load(); got != n-1 {
		t.Errorf("StarlarkType computed the types of %d field values, want %d", got, n-1)
	}
}

func BenchmarkStructDynamicTypeCheck(b *testing.B) {
	var calls atomic.Int64
	env := typecheckEnv()
	env["big"] = largeStruct(10000, &calls)
	opts := &syntax.FileOptions{TypeSyntax: true, DynamicTypeCheck: true}
	globals, err := starlark.ExecFileOptions(opts, new(starlark.Thread), "bench.star", `
def want_a(s: struct[{"a": int}]) -> int:
    return s.a
`, env)
	if err != nil {
		b.Fatal(err)
	}
	fn := globals["want_a"]
	args := starlark.Tuple{env["big"]}
	thread := new(starlark.Thread)
	b.ResetTimer()
	for b.Loop() {
		if _, err := starlark.Call(thread, fn, args, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// typedStructFunc is the struct built-in with the static type
// types.StructFunction, which is also the type constructor struct.
type typedStructFunc struct{ *starlark.Builtin }

func (typedStructFunc) TypeConstructor() types.Constructor { return types.StructConstructor }

// A call of the struct function declared with types.StructFunction
// has the struct type of its keyword arguments.
func TestStructFunctionType(t *testing.T) {
	env := starlark.StringDict{
		"struct": typedStructFunc{starlark.NewTypedBuiltin("struct", starlarkstruct.Make, types.StructFunction)},
	}
	opts := &syntax.FileOptions{TypeSyntax: true, StaticTypeCheck: true, DynamicTypeCheck: true}
	exec := func(src string) error {
		thread := &starlark.Thread{Name: t.Name()}
		_, err := starlark.ExecFileOptions(opts, thread, "test.star", src, env)
		return err
	}
	if err := exec(`
s = struct(name = "x", port = 80, tags = [])
n: int = s.port
t: struct[{"name": str}] = s
def f(**kw: int) -> struct:
    return struct(a = 1, **kw)
u = f(b = 2)
v: int = u.a
`); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ src, want string }{
		{`s = struct(name = "x")` + "\nn: int = s.name", "cannot assign type 'str' to 'n' of type 'int'"},
		{`s = struct(name = "x")` + "\ns.nme\nx: int = 1", "does not have field 'nme'"},
		{`s = struct(1)` + "\nx: int = 1", "does not accept positional arguments"},
	} {
		err := exec(test.src)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v, want %q", test.src, err, test.want)
		}
	}
}
