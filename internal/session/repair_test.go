// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package session

import (
	"strings"
	"testing"

	"go.starlark.net/syntax"
)

func TestChunks(t *testing.T) {
	src := `load("x.star", "y")

foo(
    a = 1,
)

# comment
def f():
    """Doc.

not a statement
"""
    if x:
        pass
if y:
    pass
else:
    pass
`
	var got []string
	for _, c := range chunks([]byte(src)) {
		first, _, _ := strings.Cut(src[c.start:c.end], "\n")
		got = append(got, first)
	}
	want := []string{`load("x.star", "y")`, "foo(", "def f():", "if y:"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("chunks: got %q, want %q", got, want)
	}
}

func TestRepair(t *testing.T) {
	opts := &syntax.FileOptions{}
	for _, test := range []struct {
		name          string
		src, lastGood string
		keep          int // offset of the "‸" in src, if any
		want          string
	}{
		{
			name: "error",
			src:  "a = 1\nb = (\nc = 3\n",
			want: "a = 1\n     \nc = 3\n",
		},
		{
			// The parser reports the error at "def"; the statement
			// before it is to blame.
			name: "unclosed",
			src:  "a = f(1,\n\ndef g():\n    pass\n",
			want: "        \n\ndef g():\n    pass\n",
		},
		{
			// Without a last good version, the error at the end of
			// the file blames the last statement; with one, the
			// edited statement is blanked first.
			name:     "edited",
			src:      "a = [1,\nb = 2\nc = 3\n",
			lastGood: "a = [1]\nb = 2\nc = 3\n",
			want:     "       \nb = 2\nc = 3\n",
		},
		{
			name: "keep",
			src:  "a = f(‸)\nb = (\n",
			want: "a = f()\n     \n",
		},
		{
			name: "multibyte",
			src:  "a = 'é'\nb = (\n",
			want: "a = 'é'\n     \n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			keep := strings.Index(test.src, "‸")
			src := strings.Replace(test.src, "‸", "", 1)
			var good []byte
			if test.lastGood != "" {
				good = []byte(test.lastGood)
			}
			got := repair("x.star", []byte(src), good, keep, opts)
			if string(got) != test.want {
				t.Errorf("repair(%q) = %q, want %q", src, got, test.want)
			}
		})
	}
}
