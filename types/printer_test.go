// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

import (
	"testing"

	. "go.starlark.net/types"
)

// TestPrinterString checks that the zero Printer prints types as
// their String methods do.
func TestPrinterString(t *testing.T) {
	season := Literals("spring", "summer", "autumn")
	rec := NewRecord("Plot")
	shape := NewDictShape("").AddKey(ShapeKey{Name: "k", Type: List(Int), Required: true})
	gc := NewCallable([]string{"a", "b", "c"}, []Type{Int, season, Str}, 1, 2, []bool{true, false, true},
		Union(Int, None), Dict(Str, Any), Union(season, None))
	for _, typ := range []Type{
		Int, None, Any, season, Union(season, None, Int),
		Union(Literal("a"), Int, Literal("b")),
		List(season), ListRvalue(Int), Set(Str), Dict(Str, season), DictRvalue(Str, Int),
		Mapping(Str, Any), Collection(Int), Sequence(season),
		Tuple(), Tuple(Int, season), HomogeneousTuple(Str),
		SimpleCallable([]Type{Int, season}, false, Str), SimpleCallable(nil, true, None),
		gc, TypeFunction(gc), rec, rec.Class(), shape, shape.Class(),
		Struct(map[string]Type{"x": season, "y": Int}), PartialStruct(map[string]Type{"x": Int}),
		PartialStruct(nil), AnyStruct,
	} {
		if got, want := new(Printer).String(typ), typ.String(); got != want {
			t.Errorf("Printer.String = %s, want %s", got, want)
		}
	}
	if got, want := new(Printer).Signature(gc), Signature(gc); got != want {
		t.Errorf("Printer.Signature = %s, want %s", got, want)
	}
}

func TestPrinterAliases(t *testing.T) {
	season := Literals("spring", "summer", "autumn", "winter")
	pair := Literals("x", "y")
	p := &Printer{Aliases: map[Type]string{season: "Season", pair: "Pair", Int: "MyInt"}}
	for _, test := range []struct {
		typ  Type
		want string
	}{
		{season, "Season"},
		{Int, "int"}, // only unions are named
		{List(season), "list[Season]"},
		{Union(season, None), "Season | None"},
		{Union(season, Literal("z")), `Season | Literal["z"]`},
		{Union(season, pair), "Season | Pair"},
		{Literals("spring", "summer"), `Literal["spring", "summer"]`},
		{Dict(Str, Union(season, Int)), "dict[str, int | Season]"},
		{
			NewCallable([]string{"s"}, []Type{season}, 0, 1, []bool{true}, nil, nil, Union(season, None)),
			"<def (s: Season) -> Season | None>",
		},
	} {
		if got := p.String(test.typ); got != test.want {
			t.Errorf("String(%s) = %s, want %s", test.typ, got, test.want)
		}
	}
}

func TestPrinterMaxUnion(t *testing.T) {
	p := &Printer{MaxUnion: 3}
	for _, test := range []struct {
		typ  Type
		want string
	}{
		{Literals("a", "b", "c"), `Literal["a", "b", "c"]`},
		{Literals("a", "b", "c", "d", "e"), `Literal["a", "b", "c", … 2 more]`},
		{Union(Int, Str, None, Bool), `bool | int | str | … 1 more`},
		{List(Literals("a", "b", "c", "d")), `list[Literal["a", "b", "c", … 1 more]]`},
	} {
		if got := p.String(test.typ); got != test.want {
			t.Errorf("String(%s) = %s, want %s", test.typ, got, test.want)
		}
	}
}
