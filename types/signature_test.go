// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

import (
	"testing"

	"go.starlark.net/types"
)

func TestParseType(t *testing.T) {
	for _, test := range []struct{ in, want string }{
		{"int", "int"},
		{"dict[str, None | int]", "dict[str, int | None]"}, // unions are canonicalized
		{"tuple[int, ...]", "tuple[int, ...]"},
		{"Callable[[int], str]", "Callable[[int], str]"},
	} {
		if got := mustParseType(t, test.in).String(); got != test.want {
			t.Errorf("ParseType(%q) = %s, want %s", test.in, got, test.want)
		}
	}
}

func TestParseSignature(t *testing.T) {
	const sig = "(x: int, /, y: str = ..., *args: Any, k: bool, **kwargs: Any) -> bool"
	c, err := types.ParseSignature(sig, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.String(), "<def (int, /, y: [str], *args: Any, k: bool, **kwargs: Any) -> bool>"; got != want {
		t.Errorf("ParseSignature(%q) = %s, want %s", sig, got, want)
	}
}
