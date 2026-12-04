// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

import (
	"testing"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

func TestEncodeDecodeType(t *testing.T) {
	sig, err := types.ParseSignature("(x: int, /, y: str = ..., *args: Any, k: bool, **kwargs: Any) -> list[int] | None", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []types.Type{
		types.Any, types.Object, types.Never, types.None, types.Bool, types.Int,
		types.Float, types.Str, types.Bytes, types.TypeT,
		mustParseType(t, "list[int] | dict[str, float] | set[bytes] | None"),
		mustParseType(t, "tuple[int, str] | tuple[()] | tuple[bool, ...]"),
		mustParseType(t, "Collection[int] | Sequence[str] | Mapping[str, Any]"),
		mustParseType(t, "Callable | Callable[[int], str] | Callable[..., None]"),
		types.ListRvalue(types.Int),
		types.DictRvalue(types.Str, types.Never),
		types.SetRvalue(types.Int),
		types.Struct(map[string]types.Type{"a": types.Int, "b": types.Str}),
		types.PartialStruct(map[string]types.Type{"a": types.Int}),
		types.AnyStruct,
		sig,
		types.NewCallable([]string{"a"}, nil, 0, 1, []bool{true}, nil, nil, types.Any),
		types.TypeFunction(sig),
	} {
		data, err := types.EncodeType(typ)
		if err != nil {
			t.Errorf("EncodeType(%s): %v", typ, err)
			continue
		}
		got, err := types.DecodeType(data)
		if err != nil {
			t.Errorf("DecodeType(%s): %v", typ, err)
			continue
		}
		if got != typ {
			t.Errorf("round trip of %s yielded %s", typ, got)
		}
	}
}

func TestEncodeDecodeConstructor(t *testing.T) {
	h := newHarness(t)
	for _, ctor := range []types.Constructor{
		types.ListConstructor, types.TupleConstructor, types.CallableConstructor, types.StructConstructor,
		types.WrapType("X", types.Int),
	} {
		data, err := types.EncodeConstructor(ctor)
		if err != nil {
			t.Fatalf("EncodeConstructor(%s): %v", ctor, err)
		}
		got, err := types.DecodeConstructor(data)
		if err != nil {
			t.Fatalf("DecodeConstructor(%s): %v", ctor, err)
		}
		if types.Nullary(got) != types.Nullary(ctor) {
			t.Errorf("round trip of %s: got %s", ctor, types.Nullary(got))
		}
	}

	// A generic alias survives a round trip and can still be applied.
	f, table := h.prepare(`
		type P[K, V] = dict[K, V] | tuple[K, ...] | Callable[[K], V]
	`)
	ctor := findAliasConstructor(t, f, table, "P")
	data, err := types.EncodeConstructor(ctor)
	if err != nil {
		t.Fatal(err)
	}
	got, err := types.DecodeConstructor(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []types.Constructor{ctor, got} {
		typ, err := c.Apply([]types.Term{types.Str, types.Int})
		if err != nil {
			t.Fatal(err)
		}
		if want := "dict[str, int] | tuple[str, ...] | Callable[[str], int]"; typ.String() != want {
			t.Errorf("P[str, int] = %s, want %s", typ, want)
		}
	}
}

// A string literal type argument within a generic alias survives a
// round trip. (Here it is passed to a built-in constructor, which
// rejects it when the alias is applied.)
func TestEncodeDecodeStringTerm(t *testing.T) {
	h := newHarness(t)
	f, table := h.prepare(`
		type Q[T] = Callable[["x"], T]
	`)
	ctor := findAliasConstructor(t, f, table, "Q")
	data, err := types.EncodeConstructor(ctor)
	if err != nil {
		t.Fatal(err)
	}
	got, err := types.DecodeConstructor(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []types.Constructor{ctor, got} {
		_, err := c.Apply([]types.Term{types.Int})
		if want := `in application to Callable, got string literal "x", expected a type`; err == nil || err.Error() != want {
			t.Errorf("Q[int]: got error %v, want %q", err, want)
		}
	}
}

// Application-defined types cannot be encoded.
func TestEncodeAppType(t *testing.T) {
	if _, err := types.EncodeType(types.List(appType{})); err == nil {
		t.Errorf("EncodeType of application-defined type succeeded")
	}
}

type appType struct{ types.Base }

func (appType) String() string { return "app" }

func findAliasConstructor(t *testing.T, f *syntax.File, table *types.Table, name string) types.Constructor {
	t.Helper()
	for _, stmt := range f.Stmts {
		if alias, ok := stmt.(*syntax.TypeAliasStmt); ok && alias.Name.Name == name {
			return table.Constructor(alias.Name.Binding.(*resolve.Binding))
		}
	}
	t.Fatalf("no alias %s", name)
	return nil
}
