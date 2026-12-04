// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark

// Tests of dynamic type checking and of the static types of built-ins.
// Most dynamic type checking cases are in testdata/typecheck_dynamic.star.

import (
	"errors"
	"sort"
	"strings"
	"testing"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// A dynEval executes successive chunks of code, each of whose
// globals are visible (as predeclared names) to later chunks.
type dynEval struct {
	t       *testing.T
	opts    *syntax.FileOptions
	globals StringDict
}

// newDynEval returns an evaluator with dynamic type checking enabled.
func newDynEval(t *testing.T) *dynEval {
	return &dynEval{
		t: t,
		opts: &syntax.FileOptions{
			TypeSyntax:       true,
			DynamicTypeCheck: true,
			Set:              true,
		},
		globals: make(StringDict),
	}
}

func (ev *dynEval) execErr(lines ...string) error {
	src := strings.Join(lines, "\n") + "\n"
	thread := &Thread{Name: ev.t.Name()}
	g, err := ExecFileOptions(ev.opts, thread, "test.star", src, ev.globals)
	for k, v := range g {
		ev.globals[k] = v
	}
	return err
}

func (ev *dynEval) exec(lines ...string) {
	ev.t.Helper()
	if err := ev.execErr(lines...); err != nil {
		ev.t.Errorf("exec(%q) failed: %v", lines, err)
	}
}

// assertExecThrows asserts that exec fails with an evaluation error
// whose message is exactly want.
func (ev *dynEval) assertExecThrows(want string, lines ...string) {
	ev.t.Helper()
	err := ev.execErr(lines...)
	if err == nil {
		ev.t.Errorf("exec(%q) succeeded, want error %q", lines, want)
		return
	}
	var evalErr *EvalError
	if !errors.As(err, &evalErr) {
		ev.t.Errorf("exec(%q) failed with non-EvalError %T: %v; want %q", lines, err, err, want)
		return
	}
	if evalErr.Msg != want {
		ev.t.Errorf("exec(%q):\ngot  %q\nwant %q", lines, evalErr.Msg, want)
	}
}

func TestDynamicTypeCheckNestedFunctionTypes(t *testing.T) {
	ev := newDynEval(t)
	ev.exec(`
def sibling(a: int) -> int:
    return a

def outer():
    def middle(x: str) -> Callable:
        return lambda y: x + y
    return middle

middle_fn = outer()
inner_fn = middle_fn("abc")
`)
	siblingFn := ev.globals["sibling"].(*Function)
	outerFn := ev.globals["outer"].(*Function)
	middleFn := ev.globals["middle_fn"].(*Function)
	innerFn := ev.globals["inner_fn"].(*Function)

	// Each compiled function records its own type (Funcode.Type),
	// or nil if its signature is not annotated.
	if siblingFn.funcode.Type == nil || siblingFn.StarlarkType() != types.Type(siblingFn.funcode.Type) {
		t.Errorf("sibling: annotated type not recorded")
	}
	if middleFn.funcode.Type == nil || middleFn.StarlarkType() != types.Type(middleFn.funcode.Type) {
		t.Errorf("middle: annotated type not recorded")
	}
	if outerFn.funcode.Type != nil {
		t.Errorf("outer: unexpected annotated type %v", outerFn.funcode.Type)
	}
	if innerFn.funcode.Type != nil {
		t.Errorf("inner: unexpected annotated type %v", innerFn.funcode.Type)
	}
	if toplevel := outerFn.funcode.Prog.Toplevel; toplevel.Type != nil {
		t.Errorf("<toplevel>: unexpected annotated type %v", toplevel.Type)
	}

	for _, c := range []struct {
		fn   *Function
		want string
	}{
		{outerFn, "<def () -> Any>"},
		{middleFn, "<def (x: str) -> Callable>"},
		{innerFn, "<def (y: Any) -> Any>"},
	} {
		if got := c.fn.StarlarkType().String(); got != c.want {
			t.Errorf("type of %s = %q, want %q", c.fn.Name(), got, c.want)
		}
	}

	// Verify that middle_fn() is type-checked.
	ev.assertExecThrows("in call to middle(), parameter 'x' got value of type 'int', want 'str'",
		"middle_fn(123)")
}

// describeType formats a named value's type: a callable's
// signature, or else the type's string. If asCallable, a type with
// a callable supertype is formatted as a callable.
func describeType(name string, typ types.Type, ctx types.Context, asCallable bool) string {
	var callable types.CallableType
	if asCallable {
		callable = types.AsCallable(typ, ctx)
	} else {
		callable, _ = typ.(types.CallableType)
	}
	if callable != nil {
		return name + ": " + types.Signature(callable)
	}
	return name + ": " + typ.String()
}

// assertContainsAtLeast reports each element of want missing from got.
func assertContainsAtLeast(t *testing.T, got, want []string) {
	t.Helper()
	set := make(map[string]bool)
	for _, s := range got {
		set[s] = true
	}
	for _, w := range want {
		if !set[w] {
			t.Errorf("missing %q", w)
		}
	}
	if t.Failed() {
		t.Logf("got:\n%s", strings.Join(got, "\n"))
	}
}

func TestUniverseTypes(t *testing.T) {
	ctx := TypeContext()
	var got []string
	for name, v := range Universe {
		typ := StarlarkType(v)
		desc := describeType(name, typ, ctx, true)
		if types.AssignableFrom(types.TypeT, typ, ctx) {
			desc += "; is a reified type"
		}
		got = append(got, desc)
	}
	sort.Strings(got)

	assertContainsAtLeast(t, got, []string{
		"False: bool",
		"True: bool",
		"None: None; is a reified type",
		"hash: (bytes | str, /) -> int",
		"bool: ([object], /) -> bool; is a reified type",
		"getattr: (object, str, [object], /) -> Any",
		"hasattr: (object, str, /) -> bool",
		"repr: (object, /) -> str",
		"str: (object, /) -> str; is a reified type",
		"type: (object, /) -> str",
		"float: ([bool | float | int | str], /) -> float; is a reified type",
		// int's parameter x is positional-or-keyword, so it is printed with its name.
		"int: (x: bool | float | int | str, base: [int]) -> int; is a reified type",
		"dir: (object, /) -> list[str]",
		"all: (Collection[object], /) -> bool",
		"any: (Collection[object], /) -> bool",
		"range: (int, [int], [int], /) -> Sequence[int]",
		"len: (Collection[object] | str, /) -> int",
	})
}

func TestStringMethodTypes(t *testing.T) {
	ctx := TypeContext()
	s := String("Hello!")
	var got []string
	for _, name := range s.AttrNames() {
		v, err := s.Attr(name)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, describeType(name, StarlarkType(v), ctx, false))
	}

	assertContainsAtLeast(t, got, []string{
		"capitalize: () -> str",
		"count: (str, [int | None], [int | None], /) -> int",
		"elems: () -> Sequence[str]",
		"find: (str, [int | None], [int | None], /) -> int",
		"index: (str, [int | None], [int | None], /) -> int",
		"isalnum: () -> bool",
		"isalpha: () -> bool",
		"isdigit: () -> bool",
		"islower: () -> bool",
		"isspace: () -> bool",
		"istitle: () -> bool",
		"isupper: () -> bool",
		"join: (Collection[str], /) -> str",
		"lower: () -> str",
		"lstrip: ([str], /) -> str",
		"removeprefix: (str, /) -> str",
		"removesuffix: (str, /) -> str",
		"replace: (str, str, [int], /) -> str",
		"rfind: (str, [int | None], [int | None], /) -> int",
		"rindex: (str, [int | None], [int | None], /) -> int",
		"rsplit: ([str | None], [int], /) -> list[str]",
		"rstrip: ([str], /) -> str",
		"split: ([str | None], [int], /) -> list[str]",
		"splitlines: ([bool], /) -> Sequence[str]",
		"strip: ([str], /) -> str",
		"title: () -> str",
		"upper: () -> str",
	})
}

func TestListMethodTypes(t *testing.T) {
	ctx := TypeContext()
	list := NewList([]Value{String("abc")})
	list.Freeze()
	var got []string
	for _, name := range list.AttrNames() {
		v, err := list.Attr(name)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, describeType(name, StarlarkType(v), ctx, false))
	}
	sort.Strings(got)

	// TODO(ilist@): Any should be string. Handle type variables
	want := []string{
		"append: (Any, /) -> None",
		"clear: () -> None",
		"extend: (Collection[Any], /) -> None",
		"index: (Any, [int | None], [int | None], /) -> int",
		"insert: (int, Any, /) -> None",
		"pop: ([int], /) -> Any",
		"remove: (Any, /) -> None",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestDynamicTypeCheckFrozenCollections checks that frozen collections,
// such as the globals of a previously executed module, are treated
// covariantly, as by the static checker, since they cannot be mutated.
func TestDynamicTypeCheckFrozenCollections(t *testing.T) {
	ev := newDynEval(t)
	// The globals of this chunk are frozen once it has executed.
	ev.exec(
		`m = {}`,
		`l = []`,
		`s = set()`,
		`cfg = {"image": "nginx", "tag": "1.0"}`,
		`names = ["a", "b"]`,
	)
	ev.exec(
		`def f(x: Mapping[str, str]) -> int:`,
		`    return len(x)`,
		`def g(x: dict[str, str]) -> int:`,
		`    return len(x)`,
		`def h(x: list[str]) -> int:`,
		`    return len(x)`,
		`def k(x: set[str]) -> int:`,
		`    return len(x)`,
		`def opt(x: dict[str, str | None], y: list[str | None]) -> int:`,
		`    return len(x) + len(y)`,
		`f(m)`,
		`g(m)`,
		`h(l)`,
		`k(s)`,
		`f(cfg)`,
		`opt(cfg, names)`,
	)
	// An unfrozen collection is still invariant.
	ev.assertExecThrows(
		`in call to opt(), parameter 'x' got value of type 'dict[str, str]', want 'dict[str, str | None]'`,
		`def opt(x: dict[str, str | None]) -> int:`,
		`    return len(x)`,
		`d = {"a": "b"}`,
		`opt(d)`,
	)
	// A frozen collection must still have suitable elements.
	ev.assertExecThrows(
		`in call to h(), parameter 'x' got value of type 'list[str]', want 'list[int]'`,
		`def h(x: list[int]) -> int:`,
		`    return len(x)`,
		`h(names)`,
	)
}
