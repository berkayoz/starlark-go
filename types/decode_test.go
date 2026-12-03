// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

import (
	"encoding/binary"
	"strings"
	"testing"

	"go.starlark.net/types"
)

// varint returns the encoding of x as used by the type encoder.
func varint(x int) string { return string(binary.AppendVarint(nil, int64(x))) }

// str returns the encoding of s as used by the type encoder.
func str(s string) string { return varint(len(s)) + s }

func TestDecodeTypeMalformed(t *testing.T) {
	for _, test := range []struct {
		name, data, want string
	}{
		{"empty", "", "unexpected end of data"},
		{"trailing data", "AA", "1 bytes of trailing data"},
		{"bad tag", "?", "invalid type tag"},
		{"negative count", "P" + varint(-1), "invalid element count -1"},
		{"count exceeds data", "P" + varint(1000) + "A", "invalid element count 1000"},
		{"dict with one type", "D\x00" + varint(1) + "A", "got 1 types, want 2"},
		{"mapping with three types", "M" + varint(3) + "AAA", "got 3 types, want 2"},
		{"bad string length", "R\x00" + varint(1) + varint(99) + "x", "invalid string length 99"},
		{"positional-only exceeds positional",
			"G" + varint(0) + "\x00" + varint(1) + varint(0) + "000", "invalid parameter counts 1, 0"},
		{"positional exceeds params",
			"G" + varint(0) + "\x00" + varint(0) + varint(1) + "000", "invalid parameter counts 0, 1"},
		{"callable without result",
			"G" + varint(0) + "\x00" + varint(0) + varint(0) + "000", "has no result type"},
		{"Callable[...] with params", "K\x01" + varint(1) + "AA", "has parameters"},
		{"excessive nesting", strings.Repeat("L\x00", 20000) + "A", "excessive nesting"},
	} {
		t.Run(test.name, func(t *testing.T) {
			typ, err := types.DecodeType([]byte(test.data))
			if err == nil {
				t.Fatalf("DecodeType succeeded with %s, want error", typ)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("DecodeType error = %q, want substring %q", err, test.want)
			}
		})
	}
}

func TestDecodeConstructorMalformed(t *testing.T) {
	generic := func(arity int, root string) string { return "x" + str("T") + varint(arity) + root }
	for _, test := range []struct {
		name, data, want string
	}{
		{"bad tag", "?", "invalid constructor tag"},
		{"unknown built-in", "z" + str("nope"), "unknown type constructor nope"},
		{"negative arity", generic(-1, "tA"), "invalid arity -1"},
		{"huge arity", generic(1<<30, "tA"), "invalid arity"},
		{"type variable out of range", generic(1, "v"+str("U")+varint(1)), "has index 1"},
		{"negative type variable", generic(1, "v"+str("U")+varint(-1)), "has index -1"},
		{"type variable outside alias", "w" + str("T") + "A" + "v", "trailing data"},
		{"bad term tag", generic(1, "?"), "invalid term tag"},
		{"root is not a type", generic(1, "l"+varint(1)+"v"+str("U")+varint(0)), "does not evaluate to a type"},
		{"closed union", generic(1, "utAti"), "has no type variables"},
		{"union of non-type", generic(1, "u"+"v"+str("U")+varint(0)+"e"), "operand of union is not a type"},
		{"closed application", generic(1, "a"+"z"+str("list")+varint(1)+"ti"), "has no type variables"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, err := types.DecodeConstructor([]byte(test.data))
			if err == nil {
				t.Fatalf("DecodeConstructor succeeded with %s, want error", c)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("DecodeConstructor error = %q, want substring %q", err, test.want)
			}
		})
	}
}

// FuzzDecode checks that decoding arbitrary data never panics, and
// that whatever decodes successfully is usable and round-trips.
func FuzzDecode(f *testing.F) {
	for _, s := range []string{
		"int",
		"list[int] | dict[str, float] | set[bytes] | None",
		"tuple[int, str] | tuple[()] | tuple[bool, ...]",
		"Collection[int] | Sequence[str] | Mapping[str, Any]",
		"Callable | Callable[[int], str] | Callable[..., None]",
	} {
		typ, err := types.ParseType(s, nil)
		if err != nil {
			f.Fatal(err)
		}
		data, err := types.EncodeType(typ)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	sig, err := types.ParseSignature("(x: int, /, y: str = ..., *args: Any, k: bool, **kwargs: Any) -> bool", nil)
	if err != nil {
		f.Fatal(err)
	}
	data, err := types.EncodeType(sig)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(data)
	f.Add([]byte(generic1))

	f.Fuzz(func(t *testing.T, data []byte) {
		if typ, err := types.DecodeType(data); err == nil {
			_ = typ.String()
			_ = types.AssignableFrom(typ, typ, nil)
			data2, err := types.EncodeType(typ)
			if err != nil {
				t.Fatalf("EncodeType(%s) of decoded type: %v", typ, err)
			}
			typ2, err := types.DecodeType(data2)
			if err != nil {
				t.Fatalf("DecodeType of re-encoded %s: %v", typ, err)
			}
			if typ2 != typ {
				t.Fatalf("round trip of %s yielded %s", typ, typ2)
			}
		}
		if c, err := types.DecodeConstructor(data); err == nil {
			_ = c.String()
			if typ, err := c.Apply(nil); err == nil {
				_ = typ.String()
			}
			if typ, err := c.Apply([]types.Term{types.Int, types.Str}); err == nil {
				_ = typ.String()
			}
		}
	})
}

func TestDecodeGenericConstructor(t *testing.T) {
	c, err := types.DecodeConstructor([]byte(generic1))
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Apply([]types.Term{types.Int})
	if err != nil {
		t.Fatal(err)
	}
	if want := types.Union(types.List(types.Int), types.None); got != want {
		t.Errorf("T[int] = %s, want %s", got, want)
	}
	if _, err := c.Apply([]types.Term{types.Int, types.Str}); err == nil {
		t.Errorf("T[int, str] succeeded, want arity error")
	}
}

// generic1 encodes the constructor of "type T[U] = list[U] | None".
var generic1 = "x" + str("T") + varint(1) +
	"u" + "a" + "z" + str("list") + varint(1) + "v" + str("U") + varint(0) + "tn"
