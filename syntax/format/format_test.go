// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package format_test

import (
	"errors"
	"testing"

	"go.starlark.net/syntax"
	"go.starlark.net/syntax/format"
)

var typeOpts = &syntax.FileOptions{TypeSyntax: true}

// check formats src, compares the result with want, and checks that
// the result is a fixed point that parses with opts.
func check(t *testing.T, filename, src, want string, opts *syntax.FileOptions) {
	t.Helper()
	got, err := format.Source(filename, []byte(src), opts)
	if err != nil {
		t.Errorf("Source(%q) failed: %v", src, err)
		return
	}
	if string(got) != want {
		t.Errorf("Source(%q) =\n%s\nwant:\n%s", src, got, want)
	}
	again, err := format.Source(filename, got, opts)
	if err != nil {
		t.Errorf("Source(Source(%q)) failed: %v", src, err)
	} else if string(again) != string(got) {
		t.Errorf("Source is not idempotent on %q:\n%s\nthen:\n%s", src, got, again)
	}
	if opts == nil {
		opts = typeOpts
	}
	if _, err := opts.Parse(filename, got, 0); err != nil {
		t.Errorf("output of Source(%q) does not parse: %v\n%s", src, err, got)
	}
}

func TestSource(t *testing.T) {
	for _, test := range []struct{ src, want string }{
		// Ordinary formatting.
		{"x=1\ndef f(a,b=2):\n  return a+b\n",
			"x = 1\n\ndef f(a, b = 2):\n    return a + b\n"},
		{"s = 'é'\nt = r'\\d'\n",
			"s = \"é\"\nt = r\"\\d\"\n"},
		// String literals in type expressions.
		{"x: Values['image.tag'] = 1\n",
			"x: Values[\"image.tag\"] = 1\n"},
		{"y: T[\"spec.items[]\"]\n",
			"y: T[\"spec.items[]\"]\n"},
		{"z: struct[{'a-b': int, \"c\": Literal['d']}]\n",
			"z: struct[{\"a-b\": int, \"c\": Literal[\"d\"]}]\n"},
		{"x: Literal['x', \"y\"] | None = None\n",
			"x: Literal[\"x\", \"y\"] | None = None\n"},
		{"x: dict[str, list[T['a.b']] | Literal['c']] = {}\n",
			"x: dict[str, list[T[\"a.b\"]] | Literal[\"c\"]] = {}\n"},
		{"def f(a: T['a'], *args: Literal['b'], b: T['c']=None, **kw: T['d']) -> T['e']:\n  pass\n",
			"def f(a: T[\"a\"], *args: Literal[\"b\"], b: T[\"c\"] = None, **kw: T[\"d\"]) -> T[\"e\"]:\n    pass\n"},
		{"type V = T['a'] | Literal['b', 'c']\n",
			"type V = T[\"a\"] | Literal[\"b\", \"c\"]\n"},
		{"type P[K] = dict[K, T['x']]\n",
			"type P[K] = dict[K, T[\"x\"]]\n"},
		{"x = cast(T['a'], y)\n",
			"x = cast(T[\"a\"], y)\n"},
		{"def g(y):\n  if isinstance(y, T['a'] | str):\n    return cast(list[T['b']], y)\n",
			"def g(y):\n    if isinstance(y, T[\"a\"] | str):\n        return cast(list[T[\"b\"]], y)\n"},
		{"x: Literal['''a\nb'''] = 1\ny: Literal['c']\n",
			"x: Literal[\"a\\nb\"] = 1\ny: Literal[\"c\"]\n"},
		// Unicode before a literal on the same line.
		{"s = 'éé'; x: T['é.ü'] = s\n",
			"s = \"éé\"\nx: T[\"é.ü\"] = s\n"},
		{"d = {'ключ': 1}; x: T['a'] = d\n",
			"d = {\"ключ\": 1}\nx: T[\"a\"] = d\n"},
		// CRLF newlines.
		{"x: T['a'] = 1\r\ny: T['b'] = 2\r\n",
			"x: T[\"a\"] = 1\ny: T[\"b\"] = 2\n"},
		// A name like the placeholders.
		{"__starlark_type_arg_0_ = 1\nx: T['a'] = __starlark_type_arg_0_\n",
			"__starlark_type_arg_0_ = 1\nx: T[\"a\"] = __starlark_type_arg_0_\n"},
		// String literals outside type expressions.
		{"x: T['a'] = T['b']\nprint(cast(T['c'], 'd'))\n",
			"x: T[\"a\"] = T[\"b\"]\nprint(cast(T[\"c\"], \"d\"))\n"},
	} {
		check(t, "a.star", test.src, test.want, nil)
	}
}

// TestLongUnion checks that a long union in parentheses keeps its
// line breaks, with '|' at the end of each line but the last.
func TestLongUnion(t *testing.T) {
	for _, test := range []struct{ src, want string }{
		{`x: (
    Aaaaaaaaaaaaaaaaaaaa
    | Bbbbbbbbbbbbbbbbbbbb  # b
    | T["c"]
) = None
`, `x: (
    Aaaaaaaaaaaaaaaaaaaa |
    Bbbbbbbbbbbbbbbbbbbb |  # b
    T["c"]
) = None
`},
		{`type Value = (
    int |
    str |
    list[str]
)
`, `type Value = (
    int |
    str |
    list[str]
)
`},
		{`def f(x: (
    Aaaaaaaaaaaaaaaaaaaa |
    Literal["b"]
), y: int) -> (
    Aaaaaaaaaaaaaaaaaaaa
    | None
):
    pass
`, `def f(x: (
    Aaaaaaaaaaaaaaaaaaaa |
    Literal["b"]
), y: int) -> (
    Aaaaaaaaaaaaaaaaaaaa |
    None
):
    pass
`},
		{"x: dict[str, (A |\n B)] = cast(A |\n B, y)\n",
			"x: dict[str, (A |\n              B)] = cast(A |\n                         B, y)\n"},
	} {
		check(t, "a.star", test.src, test.want, nil)
	}
}

func TestInterfaceFile(t *testing.T) {
	opts := &syntax.FileOptions{InterfaceFile: true}
	check(t, "a.stari",
		"load('b.stari', 'B')\ndef f(x: int=..., y: Literal['a']=...) -> str: ...\nx: B\ntype T = list[T['p']]\n",
		"load(\"b.stari\", \"B\")\n\ndef f(x: int = ..., y: Literal[\"a\"] = ...) -> str:\n    ...\n\nx: B\ntype T = list[T[\"p\"]]\n",
		opts)

	for _, test := range []struct{ src, want string }{
		{"x: int\n\nclass A:\n    x: int\n",
			"a.stari:3:1: cannot format class statements: buildtools does not parse them"},
		{"@overload\ndef f(x: int) -> int: ...\n",
			"a.stari:1:1: decorators are permitted only on the methods of a class"},
	} {
		_, err := format.Source("a.stari", []byte(test.src), opts)
		if err == nil || err.Error() != test.want {
			t.Errorf("Source(%q) error = %v, want %s", test.src, err, test.want)
		}
	}
}

func TestErrors(t *testing.T) {
	for _, test := range []struct {
		src  string
		opts *syntax.FileOptions
		want string
	}{
		// A syntax error, after a type string literal.
		{"x: T['a'] = 1\ny = (\n", nil,
			"a.star:3:1: got end of file, want primary expression"},
		// Type syntax disabled.
		{"x: int = 1\n", &syntax.FileOptions{}, "a.star:1:2: type annotations are disallowed"},
	} {
		_, err := format.Source("a.star", []byte(test.src), test.opts)
		var serr syntax.Error
		if !errors.As(err, &serr) {
			t.Errorf("Source(%q) error = %v (%T), want a syntax.Error", test.src, err, err)
			continue
		}
		if err.Error() != test.want {
			t.Errorf("Source(%q) error = %v, want %s", test.src, err, test.want)
		}
	}

	// An error that only buildtools reports (a bytes literal) has its
	// position in the original source, not in the source with
	// placeholders.
	for _, test := range []struct{ src, want string }{
		{"x: T['a'] = 1\ny = b'x'\n", "a.star:2:9: syntax error near 'x'"},
		{"x: T['abcdefé'] = b'x'\n", "a.star:1:23: syntax error near 'x'"},
		{"x: T['''a\nb'''] = 1; y = b'x'\n", "a.star:2:20: syntax error near 'x'"},
	} {
		_, err := format.Source("a.star", []byte(test.src), nil)
		var serr syntax.Error
		if !errors.As(err, &serr) || err.Error() != test.want {
			t.Errorf("Source(%q) error = %v, want %s", test.src, err, test.want)
		}
	}
}
