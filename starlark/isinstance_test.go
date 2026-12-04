// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark

import (
	"testing"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// TestIsInstance checks that the fast paths of isInstance and of
// StarlarkType agree with their definitions.
func TestIsInstance(t *testing.T) {
	const values = `[
    None, True, 1, 1.5, "s", b"b", range(3), len, (), (1,), (1, "a"), ((1,), [None]),
    [], [1], [1, 2, 3], [1, "a", 2, "b", None], [True], [[1], [True]], [[1, True]],
    [None, None], [[]], [{}], [(1, 2), (3,)], [[1], [2], ["a"]],
    {}, {"a": 1}, {1: [1]}, {1: [1], "a": None}, {(1, 2): {3: 4}},
    set(), set([1]), set([1, "a"]), set([(1,)]),
]`
	opts := &syntax.FileOptions{Set: true}
	v, err := EvalOptions(opts, new(Thread), "values", values, nil)
	if err != nil {
		t.Fatal(err)
	}
	vals := v.(*List).elems
	// Frozen collections have different (rvalue) types,
	// so check frozen copies of all the values too.
	frozen, err := EvalOptions(opts, new(Thread), "values", values, nil)
	if err != nil {
		t.Fatal(err)
	}
	frozen.Freeze()
	vals = append(vals, frozen.(*List).elems...)
	for _, x := range []Value{NewList(nil), NewDict(0), NewSet(0)} {
		x.Freeze()
		vals = append(vals, x)
	}

	var typs []types.Type
	for _, s := range []string{
		"Any", "object", "Never", "None", "bool", "int", "float", "str", "bytes", "int | str",
		"list", "list[Any]", "list[int]", "list[bool]", "list[int | str]", "list[int | str | None]",
		"list[Never]", "list[object]", "list[None]", "list[list[int]]", "list[list[int] | list[bool]]",
		"list[list[bool | int]]", "list[list[Any]]", "list[dict[Any, Any]]", "list[tuple[int, int] | tuple[int]]",
		"list | None", "list[int] | None", "list[int] | list[str]", "list | dict", "list[int] | dict",
		"dict", "dict[Any, Any]", "dict[str, int]", "dict[int, list[int]]", "dict[int | str, list[int] | None]",
		"dict[Never, Never]", "dict[str, Any]", "dict[Any, int]", "dict[tuple[int, int], dict[int, int]]",
		"set", "set[int]", "set[int | str]", "set[Never]", "set[tuple[int]]",
		"Collection", "Collection[Any]", "Collection[int]", "Collection[object]", "Collection[Never]",
		"Sequence", "Sequence[int]", "Sequence[int | str | None]", "Sequence[Sequence[int]]", "Sequence[Never]",
		"Mapping", "Mapping[str, int]", "Mapping[Any, Any]", "Mapping[int, Sequence[int]]",
		"tuple", "tuple[()]", "tuple[int]", "tuple[int, str]", "tuple[int, ...]", "tuple[Any, ...]",
		"Callable", "Collection | None", "Sequence | int", "Type",
		"list[str]", "list[int | None]", "list[list[int | None]]", "dict[str, str]", "dict[str, int | None]",
		"dict[str, list[int] | None]", "Mapping[str, str]", "Mapping[int | str, int | None]",
		"set[str]", "set[int | str | None]", "Collection[int | str | None]",
	} {
		typ, err := types.ParseType(s, nil)
		if err != nil {
			t.Fatalf("ParseType(%q): %v", s, err)
		}
		typs = append(typs, typ)
	}

	for _, x := range vals {
		got, want := StarlarkType(x), referenceStarlarkType(x)
		if got != want {
			t.Errorf("StarlarkType(%s) = %s, want %s", x, got, want)
		}
		for _, typ := range typs {
			got := isInstance(x, typ)
			want := types.AssignableFrom(typ, want, TypeContext())
			if got != want {
				t.Errorf("isInstance(%s [frozen=%t], %s) = %t, want %t (type %s)",
					x, isFrozen(x), typ, got, want, StarlarkType(x))
			}
		}
	}
}

func isFrozen(x Value) bool {
	switch x := x.(type) {
	case *List:
		return x.frozen
	case *Dict:
		return x.ht.frozen
	case *Set:
		return x.ht.frozen
	}
	return false
}

// referenceStarlarkType is the straightforward definition of
// StarlarkType, without the optimizations.
func referenceStarlarkType(x Value) types.Type {
	union := func(xs []Value) types.Type {
		ts := make([]types.Type, len(xs))
		for i, x := range xs {
			ts[i] = referenceStarlarkType(x)
		}
		return types.Union(ts...)
	}
	switch x := x.(type) {
	case *List:
		if len(x.elems) == 0 {
			if x.frozen {
				return types.ListRvalue(types.Never)
			}
			return types.List(types.Any)
		}
		if x.frozen {
			return types.ListRvalue(union(x.elems))
		}
		return types.List(union(x.elems))
	case Tuple:
		ts := make([]types.Type, len(x))
		for i, e := range x {
			ts[i] = referenceStarlarkType(e)
		}
		return types.Tuple(ts...)
	case *Dict:
		if x.Len() == 0 {
			if x.ht.frozen {
				return types.DictRvalue(types.Never, types.Never)
			}
			return types.Dict(types.Any, types.Any)
		}
		var keys, values []Value
		for _, item := range x.Items() {
			keys = append(keys, item[0])
			values = append(values, item[1])
		}
		if x.ht.frozen {
			return types.DictRvalue(union(keys), union(values))
		}
		return types.Dict(union(keys), union(values))
	case *Set:
		if x.Len() == 0 {
			if x.ht.frozen {
				return types.SetRvalue(types.Never)
			}
			return types.Set(types.Any)
		}
		var elems []Value
		for e := x.ht.head; e != nil; e = e.next {
			elems = append(elems, e.key)
		}
		if x.ht.frozen {
			return types.SetRvalue(union(elems))
		}
		return types.Set(union(elems))
	}
	return StarlarkType(x) // not a collection
}

// TestIsInstanceFrozen checks that frozen collections are treated
// covariantly by dynamic checks, since they cannot be mutated.
func TestIsInstanceFrozen(t *testing.T) {
	opts := &syntax.FileOptions{Set: true}
	for _, test := range []struct {
		value, typ     string
		frozen, thawed bool // whether isInstance holds when frozen, and when not
	}{
		// Empty collections: Never elements when frozen, Any otherwise.
		{"{}", "dict[str, int]", true, true},
		{"{}", "Mapping[str, str]", true, true},
		{"[]", "list[str]", true, true},
		{"set()", "set[str]", true, true},
		{"[]", "tuple[str, ...]", false, false},
		// Non-empty collections: covariant only when frozen.
		{`{"a": 1}`, "dict[str, int | None]", true, false},
		{`{"a": 1}`, "dict[str | int, int]", true, false},
		{`{"a": 1}`, "Mapping[str | int, int]", true, false}, // (Mapping is invariant in K)
		{`{"a": 1}`, "Mapping[str, int | None]", true, true},
		{`{"a": 1}`, "dict[str, str]", false, false},
		{`["a"]`, "list[str | None]", true, false},
		{`[["a"]]`, "list[list[str | None]]", true, false},
		{`["a"]`, "list[int]", false, false},
		{`["a"]`, "Sequence[str | None]", true, true},
		{`set(["a"])`, "set[str | None]", true, false},
		{`set(["a"])`, "Collection[str | None]", true, true},
		// Rvalue types are not assignable to other kinds of collection.
		{`["a"]`, "dict[str, str]", false, false},
		{`{"a": 1}`, "list[str]", false, false},
		{`set(["a"])`, "list[str]", false, false},
	} {
		typ, err := types.ParseType(test.typ, nil)
		if err != nil {
			t.Fatalf("ParseType(%q): %v", test.typ, err)
		}
		for _, freeze := range []bool{false, true} {
			v, err := EvalOptions(opts, new(Thread), "value", test.value, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := test.thawed
			if freeze {
				v.Freeze()
				want = test.frozen
			}
			if got := isInstance(v, typ); got != want {
				t.Errorf("isInstance(%s [frozen=%t], %s) = %t, want %t (type %s)",
					test.value, freeze, test.typ, got, want, StarlarkType(v))
			}
		}
	}
}
