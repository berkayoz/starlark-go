// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

// Tests of the type model: assignability, interning, and printing.

import (
	"fmt"
	"strings"
	"testing"

	"go.starlark.net/types"
)

// A relation is an expected assignability relation among types.
type relation struct {
	kind  relationKind
	types []types.Type
}

type relationKind int

const (
	assignableKind         relationKind = iota // types[0] is assignable to types[1]
	notAssignableKind                          // types[0] is not assignable to types[1]
	strictlyAssignableKind                     // each type is assignable to later ones, but not conversely
	mutuallyAssignableKind                     // every two types are assignable to each other
	incomparableKind                           // no two types are assignable to each other
)

func assignable(from, to types.Type) relation {
	return relation{assignableKind, []types.Type{from, to}}
}
func notAssignable(from, to types.Type) relation {
	return relation{notAssignableKind, []types.Type{from, to}}
}
func strictlyAssignable(ts ...types.Type) relation { return relation{strictlyAssignableKind, ts} }
func mutuallyAssignable(ts ...types.Type) relation { return relation{mutuallyAssignableKind, ts} }
func incomparable(ts ...types.Type) relation       { return relation{incomparableKind, ts} }

func (r relation) String() string {
	sep := map[relationKind]string{
		assignableKind:         " <= ",
		notAssignableKind:      " !<= ",
		strictlyAssignableKind: " < ",
		mutuallyAssignableKind: " == ",
		incomparableKind:       " <> ",
	}[r.kind]
	strs := make([]string, len(r.types))
	for i, t := range r.types {
		strs[i] = t.String()
	}
	return strings.Join(strs, sep)
}

// check reports whether each pair of types in the relation has
// the expected assignability.
func (r relation) check(t *testing.T) {
	t.Helper()
	switch r.kind {
	case assignableKind:
		checkAssignable(t, r.types[0], r.types[1], true)
	case notAssignableKind:
		checkAssignable(t, r.types[0], r.types[1], false)
	default:
		for i, ti := range r.types {
			for _, tj := range r.types[i+1:] {
				checkAssignable(t, ti, tj, r.kind != incomparableKind)
				checkAssignable(t, tj, ti, r.kind == mutuallyAssignableKind)
			}
		}
	}
}

func checkAssignable(t *testing.T, from, to types.Type, want bool) {
	t.Helper()
	if got := types.AssignableFrom(to, from, nil); got != want {
		t.Errorf("AssignableFrom(%s, %s) = %t, want %t", to, from, got, want)
	}
}

// testAssignability checks each relation in a subtest.
func testAssignability(t *testing.T, relations []relation) {
	t.Helper()
	for _, r := range relations {
		t.Run(r.String(), r.check)
	}
}

// newCallable is like types.NewCallable, but it takes the names of the
// mandatory parameters instead of a parallel []bool.
func newCallable(names []string, paramTypes []types.Type, numPosOnly, numPositional int, mandatory []string, varargs, kwargs, result types.Type) *types.GeneralCallable {
	set := make(map[string]bool)
	for _, m := range mandatory {
		set[m] = true
	}
	flags := make([]bool, len(names))
	for i, n := range names {
		flags[i] = set[n]
	}
	return types.NewCallable(names, paramTypes, numPosOnly, numPositional, flags, varargs, kwargs, result)
}

// Shorthands.
type typeList = []types.Type
type strList = []string
type typeMap = map[string]types.Type

func TestAssignabilityReflexivity(t *testing.T) {
	testAssignability(t, []relation{
		assignable(types.Int, types.Int),
		assignable(types.Any, types.Any),
		assignable(types.Object, types.Object),
	})
}

func TestAssignabilityAnyPassesEitherDirection(t *testing.T) {
	testAssignability(t, []relation{
		mutuallyAssignable(types.Int, types.Any),
	})
}

func TestAssignabilityObjectIsTop(t *testing.T) {
	testAssignability(t, []relation{
		strictlyAssignable(types.Int, types.Object),
		mutuallyAssignable(types.Any, types.Object),
	})
}

func TestAssignabilityPrimitiveTypesAreIncompatible(t *testing.T) {
	testAssignability(t, []relation{
		incomparable(types.Int, types.Str),
		incomparable(types.Int, types.Float), // unlike Python
		incomparable(types.Str, types.Float),
		incomparable(types.Bool, types.Int), // unlike Python
		incomparable(types.None, types.Str),
	})
}

func TestAssignabilityUnion(t *testing.T) {
	intOrStr := types.Union(types.Int, types.Str)
	intOrFloatOrStr := types.Union(types.Int, types.Float, types.Str)
	floatOrStr := types.Union(types.Float, types.Str)
	testAssignability(t, []relation{
		// Assignability of a primitive type to a union
		assignable(types.Int, intOrStr),
		assignable(types.Str, intOrStr),
		assignable(types.Any, intOrStr),
		notAssignable(types.Float, intOrStr),
		notAssignable(types.Object, intOrStr),

		// Assignability of a union to a primitive type
		assignable(intOrStr, types.Any),
		assignable(intOrStr, types.Object),
		notAssignable(intOrStr, types.Int),
		notAssignable(intOrStr, types.Str),

		// Assignability between unions
		assignable(intOrStr, intOrStr),
		assignable(intOrStr, intOrFloatOrStr),
		notAssignable(intOrFloatOrStr, intOrStr),
		notAssignable(intOrStr, floatOrStr),
		notAssignable(floatOrStr, intOrStr),
	})
}

// customSequence and customMapping are application-defined types.
// (An application type cannot be a collection, since the collection
// interfaces are unexported.) Tests use them to check that list and
// dict rvalues are not assignable to or from unknown types.
type customSequence struct{ types.Base }

func (*customSequence) String() string { return "CustomSequence" }

type customMapping struct{ types.Base }

func (*customMapping) String() string { return "CustomMapping" }

func TestAssignabilityCollectionSubtypes(t *testing.T) {
	intOrStr := types.Union(types.Int, types.Str)

	testAssignability(t, []relation{
		strictlyAssignable(types.ListRvalue(types.Never), // empty list literal
			types.List(types.Int),
			types.Sequence(types.Int),
			types.Collection(types.Int)),

		// List rvalues are assignable to any compatible list (and supertypes)
		strictlyAssignable(types.ListRvalue(types.Int),
			types.List(intOrStr),
			types.Sequence(intOrStr),
			types.Collection(intOrStr)),
		// ... but not to incompatible collection types (e.g. mappings, dicts, sets, or
		// application-defined collection types).
		incomparable(types.ListRvalue(types.Any), types.Mapping(types.Any, types.Any)),
		incomparable(types.ListRvalue(types.Any), types.Dict(types.Any, types.Any)),
		incomparable(types.ListRvalue(types.Any), types.HomogeneousTuple(types.Any)),
		incomparable(types.ListRvalue(types.Any), types.Set(types.Any)),
		incomparable(types.ListRvalue(types.Any), new(customSequence)),
		incomparable(types.ListRvalue(types.Any), new(customMapping)),

		strictlyAssignable(types.Tuple(types.Int, types.Str, types.Int, types.Str),
			types.HomogeneousTuple(intOrStr),
			types.Sequence(intOrStr),
			types.Collection(intOrStr)),

		// An empty tuple is assignable to any homogeneous tuple type.
		strictlyAssignable(types.EmptyTuple,
			types.HomogeneousTuple(types.Any),
			types.Sequence(types.Any),
			types.Collection(types.Any)),

		strictlyAssignable(types.Set(types.Str), types.Collection(types.Str)),
		incomparable(types.Set(types.Str), types.Sequence(types.Str)),

		// Set rvalues (the types of frozen sets) are covariant,
		// like list and dict rvalues.
		strictlyAssignable(types.SetRvalue(types.Never), // empty frozen set
			types.Set(types.Int),
			types.Collection(types.Int)),
		strictlyAssignable(types.SetRvalue(types.Int),
			types.Set(intOrStr),
			types.Collection(intOrStr)),
		incomparable(types.SetRvalue(types.Any), types.List(types.Any)),
		incomparable(types.SetRvalue(types.Any), types.Sequence(types.Any)),
		incomparable(types.SetRvalue(types.Any), types.Dict(types.Any, types.Any)),
		incomparable(types.SetRvalue(types.Any), new(customSequence)),

		strictlyAssignable(types.DictRvalue(types.Never, types.Never), // empty dict literal
			types.Dict(types.Str, types.Int),
			types.Mapping(types.Str, types.Int),
			types.Collection(types.Str)),
		incomparable(types.Dict(types.Str, types.Int), types.Sequence(types.Str)),

		// Dict rvalues are assignable to any compatible dict (and supertypes)
		strictlyAssignable(types.DictRvalue(types.Str, types.Int),
			types.Dict(intOrStr, intOrStr),
			types.Mapping(intOrStr, intOrStr),
			types.Collection(intOrStr)),
		// ... but not to incompatible collection types (e.g. sequences, lists, sets, or
		// application-defined collection types).
		incomparable(types.DictRvalue(types.Any, types.Any), types.Sequence(types.Any)),
		incomparable(types.DictRvalue(types.Any, types.Any), types.List(types.Any)),
		incomparable(types.DictRvalue(types.Any, types.Any), types.HomogeneousTuple(types.Any)),
		incomparable(types.DictRvalue(types.Any, types.Any), types.Set(types.Any)),
		incomparable(types.DictRvalue(types.Any, types.Any), new(customSequence)),
		incomparable(types.DictRvalue(types.Any, types.Any), new(customMapping)),

		// Works with unions too.
		strictlyAssignable(types.Union(types.Dict(types.Str, types.Int), types.List(types.Str)),
			types.Union(types.Collection(types.Str), types.Collection(types.Bool))),
	})
}

func TestAssignabilityHomogeneousCollectionsCovariance(t *testing.T) {
	// Immutable and rvalue collections: covariant in element type
	immutable := []struct {
		name string
		f    func(types.Type) types.Type
	}{
		{"Collection", func(e types.Type) types.Type { return types.Collection(e) }},
		{"Sequence", func(e types.Type) types.Type { return types.Sequence(e) }},
		{"HomogeneousTuple", func(e types.Type) types.Type { return types.HomogeneousTuple(e) }},
		{"ListRvalue", func(e types.Type) types.Type { return types.ListRvalue(e) }},
	}
	for _, ctor := range immutable {
		t.Run(ctor.name, func(t *testing.T) {
			testAssignability(t, []relation{
				mutuallyAssignable(ctor.f(types.Int), ctor.f(types.Any)),
				incomparable(ctor.f(types.Int), ctor.f(types.Float)),
				strictlyAssignable(
					ctor.f(types.Never),
					ctor.f(types.Int),
					ctor.f(types.Numeric),
					ctor.f(types.Object)),
			})
		})
	}

	// Mutable collections: invariant in element type.
	mutable := []struct {
		name string
		f    func(types.Type) types.Type
	}{
		{"List", func(e types.Type) types.Type { return types.List(e) }},
		{"Set", func(e types.Type) types.Type { return types.Set(e) }},
	}
	for _, ctor := range mutable {
		t.Run(ctor.name, func(t *testing.T) {
			testAssignability(t, []relation{
				mutuallyAssignable(ctor.f(types.Int), ctor.f(types.Any)),
				incomparable(
					ctor.f(types.Int),
					ctor.f(types.Float),
					ctor.f(types.Numeric),
					ctor.f(types.Object)),
			})
		})
	}
}

func TestAssignabilityFixedLengthTupleCovariance(t *testing.T) {
	testAssignability(t, []relation{
		// Covariant in element types; element count must match exactly.
		mutuallyAssignable(types.Tuple(types.Int, types.Str), types.Tuple(types.Any, types.Any)),
		incomparable(types.Tuple(types.Int, types.Str), types.Tuple(types.Any)),
		incomparable(types.Tuple(types.Int, types.Str), types.Tuple(types.Any, types.Any, types.Any)),

		incomparable(types.Tuple(types.Int, types.Str), types.Tuple(types.Float, types.Str)),
		incomparable(types.Tuple(types.Int, types.Str), types.Tuple(types.Int, types.Bool)),
		incomparable(types.Tuple(types.Int, types.Str), types.Tuple(types.Str, types.Int)),
		incomparable(types.Tuple(types.Int, types.Str), types.Tuple(types.Int)),
		incomparable(types.Tuple(types.Int, types.Str), types.Tuple(types.Int, types.Str, types.Bool)),

		strictlyAssignable(types.Tuple(types.Int, types.Str),
			types.Tuple(types.Numeric, types.Str),
			types.Tuple(types.Object, types.Object)),
	})
}

func TestAssignabilityMappingCovariance(t *testing.T) {
	// Invariant in key type (but allowing Any); covariant in value type.

	testAssignability(t, []relation{
		// keys
		mutuallyAssignable(types.Mapping(types.Str, types.Int), types.Mapping(types.Any, types.Int)),
		incomparable(types.Mapping(types.Str, types.Int),
			types.Mapping(types.Object, types.Int),
			types.Mapping(types.Int, types.Int),
			types.Mapping(types.Numeric, types.Int)),

		// values
		mutuallyAssignable(types.Mapping(types.Str, types.Int), types.Mapping(types.Str, types.Any)),
		strictlyAssignable(types.Mapping(types.Str, types.Int),
			types.Mapping(types.Str, types.Numeric),
			types.Mapping(types.Str, types.Object)),
	})
}

func TestAssignabilityDictInvariance(t *testing.T) {
	// Invariant in key and value types.

	testAssignability(t, []relation{
		// keys
		mutuallyAssignable(types.Dict(types.Str, types.Int), types.Dict(types.Any, types.Int)),
		incomparable(types.Dict(types.Str, types.Int),
			types.Dict(types.Object, types.Int),
			types.Dict(types.Int, types.Int),
			types.Dict(types.Numeric, types.Int)),

		// values
		mutuallyAssignable(types.Dict(types.Str, types.Int), types.Dict(types.Str, types.Any)),
		incomparable(types.Dict(types.Str, types.Int),
			types.Dict(types.Str, types.Float),
			types.Dict(types.Str, types.Numeric),
			types.Dict(types.Str, types.Object)),
	})
}

func TestAssignabilityStruct(t *testing.T) {
	testAssignability(t, []relation{
		mutuallyAssignable(types.Struct(typeMap{"f": types.Int}),
			types.Struct(typeMap{"f": types.Any})),
		mutuallyAssignable(types.PartialStruct(typeMap{"f": types.Int}),
			types.Struct(typeMap{"f": types.Int})),

		// Order of fields is irrelevant. (Go maps are unordered anyway.)
		mutuallyAssignable(types.Struct(typeMap{"f": types.Int, "g": types.Bool}),
			types.Struct(typeMap{"g": types.Bool, "f": types.Int}),
			types.PartialStruct(typeMap{"f": types.Int, "g": types.Bool}),
			types.PartialStruct(typeMap{"g": types.Bool, "f": types.Int})),

		// Partially overlapping sets of explicitly-specified fields
		incomparable(types.Struct(typeMap{"f": types.Int, "g": types.Int}),
			types.Struct(typeMap{"f": types.Int, "h": types.Int})),
		assignable(types.PartialStruct(typeMap{"f": types.Int, "g": types.Int}),
			types.Struct(typeMap{"f": types.Int, "h": types.Int})),

		// AnyStruct is assignable to and from any other struct type.
		mutuallyAssignable(types.AnyStruct, types.Struct(typeMap{})),
		mutuallyAssignable(types.AnyStruct, types.Struct(typeMap{"f": types.Int})),
		mutuallyAssignable(types.AnyStruct, types.PartialStruct(typeMap{})),
		mutuallyAssignable(types.AnyStruct, types.PartialStruct(typeMap{"f": types.Float})),

		mutuallyAssignable(types.PartialStruct(typeMap{}),
			types.PartialStruct(typeMap{"f": types.Any}),
			types.PartialStruct(typeMap{"f": types.Int}),
			types.PartialStruct(typeMap{"f": types.Int, "g": types.Int}),
			types.PartialStruct(typeMap{"f": types.Int, "h": types.Int})),
		incomparable(types.PartialStruct(typeMap{"f": types.Int}),
			types.PartialStruct(typeMap{"f": types.Float})),

		strictlyAssignable(types.Struct(typeMap{"f": types.Int, "g": types.Str, "h": types.Bool}),
			types.Struct(typeMap{"f": types.Int, "h": types.Any}),
			types.Struct(typeMap{"f": types.Union(types.Int, types.Float)}),
			types.EmptyStruct),
	})
}

func TestAssignabilityCallable(t *testing.T) {
	gc := newCallable
	type L = typeList
	type S = strList
	var none types.Type // no *args or **kwargs

	testAssignability(t, []relation{
		// AnyCallable is assignable to and from any other callable type.
		mutuallyAssignable(types.AnyCallable,
			types.SimpleCallable(L{types.Int, types.Str}, false, types.Bool)),
		mutuallyAssignable(types.AnyCallable,
			gc(S{"x", "y"}, L{types.Int, types.Str}, 1, 1, S{"x"}, types.Int, types.Str, types.Bool)),

		// Covariant in the return type
		strictlyAssignable(types.SimpleCallable(L{}, false, types.Int),
			gc(S{}, L{}, 0, 0, S{}, none, none, types.Numeric),
			types.SimpleCallable(L{}, false, types.Object)),

		// Contravariant in positional parameter types
		strictlyAssignable(types.SimpleCallable(L{types.Object, types.Object}, false, types.Any),
			gc(S{"x", "y"}, L{types.Numeric, types.Numeric}, 2, 2, S{"x", "y"}, none, none, types.Any),
			types.SimpleCallable(L{types.Float, types.Int}, false, types.Any)),
		strictlyAssignable(gc(S{"x", "y"}, L{types.Numeric, types.Numeric}, 2, 2, S{}, none, none, types.Any),
			gc(S{"x", "y"}, L{types.Int, types.Float}, 2, 2, S{}, none, none, types.Any)),

		// Contravariant in keyword parameter types
		strictlyAssignable(gc(S{"kw"}, L{types.Numeric}, 0, 0, S{}, none, none, types.Any),
			gc(S{"kw"}, L{types.Int}, 0, 0, S{}, none, none, types.Any)),

		// Contravariant in varargs and kwargs; and a callable which has varargs/kwargs is assignable to
		// one that doesn't, but not vice versa.
		strictlyAssignable(gc(S{"x"}, L{types.Str}, 0, 0, S{}, types.Numeric, none, types.Any),
			gc(S{"x"}, L{types.Str}, 0, 0, S{}, types.Float, none, types.Any),
			gc(S{"x"}, L{types.Str}, 0, 0, S{}, none, none, types.Any)),
		strictlyAssignable(gc(S{"x"}, L{types.Str}, 0, 0, S{}, none, types.Numeric, types.Any),
			gc(S{"x"}, L{types.Str}, 0, 0, S{}, none, types.Float, types.Any),
			gc(S{"x"}, L{types.Str}, 0, 0, S{}, none, none, types.Any)),

		// Residue positional parameters fall through to varargs (which must be contravariant).
		strictlyAssignable(types.SimpleCallable(L{}, true, types.Any),
			types.SimpleCallable(L{types.Str}, false, types.Any)),
		strictlyAssignable(gc(S{"x"}, L{types.Str}, 1, 1, S{}, types.Numeric, none, types.Any),
			gc(S{"x", "y"}, L{types.Str, types.Int}, 2, 2, S{}, none, none, types.Any)),

		// Residue keyword parameters fall through to kwargs (which must be contravariant).
		strictlyAssignable(gc(S{"kw"}, L{types.Str}, 1, 1, S{}, none, types.Numeric, types.Any),
			gc(S{"kw", "kww"}, L{types.Str, types.Int}, 1, 1, S{}, none, none, types.Any)),

		// Incompatible mandatory positionals.
		incomparable(types.SimpleCallable(L{types.Int}, false, types.Any),
			types.SimpleCallable(L{types.Int, types.Int}, false, types.Any)),
		// A callable with an optional positional is assignable to one with a mandatory positional in
		// the same place, but not vice versa.
		strictlyAssignable(gc(S{"x"}, L{types.Int}, 1, 1, S{}, none, none, types.Any),
			types.SimpleCallable(L{types.Int}, false, types.Any)),
		// A callable with an optional keyword is assignable to one with a mandatory keyword of the same
		// name, but not vice versa.
		strictlyAssignable(gc(S{"kw"}, L{types.Int}, 0, 0, S{}, none, types.Int, types.Any),
			gc(S{"kw"}, L{types.Int}, 0, 0, S{"kw"}, none, none, types.Any)),

		// Names of positional-only parameters don't matter
		mutuallyAssignable(types.SimpleCallable(L{types.Int}, false, types.Any),
			gc(S{"x"}, L{types.Int}, 1, 1, S{"x"}, none, none, types.Any),
			gc(S{"y"}, L{types.Int}, 1, 1, S{"y"}, none, none, types.Any)),

		// But names of ordinary positional parameters do matter, since they may be used by keyword.
		strictlyAssignable(gc(S{"x"}, L{types.Int}, 0, 1, S{"x"}, none, none, types.Any),
			types.SimpleCallable(L{types.Int}, false, types.Any)),
		incomparable(gc(S{"x"}, L{types.Int}, 0, 1, S{}, none, none, types.Any),
			gc(S{"y"}, L{types.Int}, 0, 1, S{}, none, none, types.Any)),
	})
}

func TestCallableToSignatureString(t *testing.T) {
	gc := newCallable
	type L = typeList
	type S = strList
	var none types.Type
	for _, test := range []struct {
		c    types.CallableType
		want string
	}{
		// ordinary only
		{gc(S{"a"}, L{types.Int}, 0, 1, S{"a"}, none, none, types.Bool), "(a: int) -> bool"},
		// kwonly only
		{gc(S{"a"}, L{types.Int}, 0, 0, S{"a"}, none, none, types.Bool), "(*, a: int) -> bool"},
		// positional-only only
		{gc(S{"x"}, L{types.Int}, 1, 1, S{}, none, none, types.Bool), "([int], /) -> bool"},
		// no params
		{gc(S{}, L{}, 0, 0, S{}, none, none, types.Bool), "() -> bool"},
		// all kinds of params
		{gc(S{"x", "a", "b", "c", "d"},
			L{types.Bool, types.Int, types.Float, types.None, types.Any},
			1, 3, S{"a", "c", "x"}, types.Int, types.Int, types.Bool),
			"(bool, /, a: int, b: [float], *args: int, c: None, d: [Any], **kwargs: int) -> bool"},
	} {
		if got := types.Signature(test.c); got != test.want {
			t.Errorf("Signature = %q, want %q", got, test.want)
		}
	}
}

func TestFactoriesInternTypes(t *testing.T) {
	type L = typeList
	type M = typeMap
	check := func(what string, x, y types.Type) {
		t.Helper()
		if x != y {
			t.Errorf("%s: %s (%p) and %s (%p) are not the same instance", what, x, x, y, y)
		}
	}
	check("union numeric", types.Union(types.Int, types.Float), types.Numeric)
	check("union", types.Union(types.Int, types.Str), types.Union(types.Str, types.Int))
	check("list", types.List(types.Int), types.List(types.Int))
	check("listRvalue", types.ListRvalue(types.Int), types.ListRvalue(types.Int))
	check("dict", types.Dict(types.Str, types.Int), types.Dict(types.Str, types.Int))
	check("dictRvalue", types.DictRvalue(types.Str, types.Int), types.DictRvalue(types.Str, types.Int))
	check("set", types.Set(types.Str), types.Set(types.Str))
	check("empty tuple", types.Tuple(), types.EmptyTuple)
	check("tuple", types.Tuple(types.Int, types.Str), types.Tuple(types.Int, types.Str))
	check("homogeneousTuple any", types.HomogeneousTuple(types.Any), types.HomogeneousTuple(types.Any))
	check("homogeneousTuple", types.HomogeneousTuple(types.Int), types.HomogeneousTuple(types.Int))
	check("collection any", types.Collection(types.Any), types.Collection(types.Any))
	check("collection", types.Collection(types.Int), types.Collection(types.Int))
	check("sequence", types.Sequence(types.Int), types.Sequence(types.Int))
	check("mapping", types.Mapping(types.Str, types.Int), types.Mapping(types.Str, types.Int))
	check("partialStruct empty", types.PartialStruct(M{}), types.AnyStruct)
	check("partialStruct",
		types.PartialStruct(M{"b": types.Int, "a": types.Str}),
		types.PartialStruct(M{"a": types.Str, "b": types.Int}))
	check("struct empty", types.Struct(M{}), types.EmptyStruct)
	check("struct",
		types.Struct(M{"b": types.Int, "a": types.Str}),
		types.Struct(M{"a": types.Str, "b": types.Int}))
	check("no-params callable",
		types.NewCallable(nil, nil, 0, 0, nil, nil, nil, types.Any),
		types.NewCallable([]string{}, L{}, 0, 0, []bool{}, nil, nil, types.Any))
	check("simpleCallable",
		types.SimpleCallable(L{types.Int}, false, types.Str),
		types.SimpleCallable(L{types.Int}, false, types.Str))
}

func TestUnionTypeReprCanonicalOrder(t *testing.T) {
	for _, test := range []struct {
		t    types.Type
		want string
	}{
		{types.Union(types.Str, types.Int), "int | str"},
		{types.Union(types.List(types.Str), types.List(types.Int)), "list[int] | list[str]"},
		{types.Union(types.None, types.Str, types.Set(types.Int)), "set[int] | str | None"},
	} {
		if got := test.t.String(); got != test.want {
			t.Errorf("got %q, want %q", got, test.want)
		}
	}
}

func TestStructTypeReprCanonicalOrder(t *testing.T) {
	type M = typeMap
	if got, want := types.Struct(M{"b": types.Int, "a": types.Str}).String(), `struct[{"a": str, "b": int}]`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := types.PartialStruct(M{"b": types.Int, "a": types.Str}).String(), `struct[{"a": str, "b": int}, ...]`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestGeneralCallableAllAnyParamTypes(t *testing.T) {
	type L = typeList
	type S = strList
	c1 := newCallable(S{"a", "b"}, L{types.Any, types.Any}, 0, 2, S{"a"}, nil, nil, types.Any)
	c2 := newCallable(S{"x", "y"}, L{types.Any, types.Any}, 0, 2, S{"x"}, nil, nil, types.Any)
	// A callable whose parameters are all Any reports no parameter types.
	if c1.HasParamTypes() {
		t.Errorf("c1.HasParamTypes() = true, want false")
	}
	if c2.HasParamTypes() {
		t.Errorf("c2.HasParamTypes() = true, want false")
	}
	if got := c1.ParamType(0); got != types.Any {
		t.Errorf("c1.ParamType(0) = %s, want Any", got)
	}
	if got := c1.ParamType(1); got != types.Any {
		t.Errorf("c1.ParamType(1) = %s, want Any", got)
	}
}

func TestGeneralCallableManyMandatoryParameters(t *testing.T) {
	var names []string
	var ts []types.Type
	for i := 0; i < 70; i++ {
		names = append(names, fmt.Sprintf("p%d", i))
		ts = append(ts, types.Int)
	}
	c := newCallable(names, ts, 0, 70, strList{"p0", "p63", "p64", "p69"}, nil, nil, types.None)
	if got := c.NumMandatoryParams(); got != 4 {
		t.Errorf("NumMandatoryParams = %d, want 4", got)
	}
	for _, test := range []struct {
		i    int
		want bool
	}{{0, true}, {1, false}, {63, true}, {64, true}, {65, false}, {69, true}} {
		if got := c.IsMandatory(test.i); got != test.want {
			t.Errorf("IsMandatory(%d) = %t, want %t", test.i, got, test.want)
		}
	}
	got := mandatoryParamNames(c)
	if want := "[p0 p63 p64 p69]"; fmt.Sprint(got) != want {
		t.Errorf("mandatory params = %v, want %s", got, want)
	}
}
