// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types_test

import (
	"fmt"
	"testing"

	"go.starlark.net/types"
)

func TestCleanDocstring(t *testing.T) {
	for _, test := range []struct{ doc, want string }{
		{"", ""},
		{"  One line.  ", "One line."},
		{"Summary.\n\n    Details,\n      indented.\n    ", "Summary.\n\nDetails,\n  indented."},
		{"\n    Summary.\n\n    Details.\n", "Summary.\n\nDetails."},
		{"Summary.\n\nArgs:\n    x: y", "Summary.\n\nArgs:\n    x: y"},
		{"Summary.\n\ttabbed", "Summary.\ntabbed"},
	} {
		if got := types.CleanDocstring(test.doc); got != test.want {
			t.Errorf("CleanDocstring(%q) = %q, want %q", test.doc, got, test.want)
		}
	}
}

func TestDocstringParams(t *testing.T) {
	doc := `Summary.

Args:
    x: The x,
        continued.
    y (int): The y.
    *args: The rest.

    **kwargs: Options.
    not a param
Returns:
    z: not a param.
`
	got := fmt.Sprint(types.DocstringParams(doc))
	want := "map[args:The rest. kwargs:Options. x:The x, continued. y:The y.]"
	if got != want {
		t.Errorf("DocstringParams = %s, want %s", got, want)
	}
	if got := types.DocstringParams("No args."); got != nil {
		t.Errorf("DocstringParams(no args) = %v", got)
	}
}
