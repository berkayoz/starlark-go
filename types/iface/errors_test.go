// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package iface_test

import (
	"io/fs"
	"strings"
	"testing"

	"go.starlark.net/internal/chunkedfile"
	"go.starlark.net/types/iface"
)

// memLoader returns a loader of the files in memory, whose labels
// //x are the names x.
func memLoader(files map[string]string) *iface.Loader {
	return &iface.Loader{
		Resolve: func(from, module string) (string, error) {
			return strings.TrimPrefix(module, "//"), nil
		},
		ReadFile: func(name string) ([]byte, error) {
			if s, ok := files[name]; ok {
				return []byte(s), nil
			}
			return nil, fs.ErrNotExist
		},
	}
}

const depStari = `
class Dep:
    x: int
DepDict = TypedDict("DepDict", {"a": int})
type DepAlias = int
x: int
`

func TestInterfaceErrors(t *testing.T) {
	const filename = "testdata/errors.stari"
	for _, chunk := range chunkedfile.Read(filename, t) {
		files := map[string]string{
			"dep.stari":    depStari,
			"cycle1.stari": `load("//cycle2.stari", "x")`,
			"cycle2.stari": `load("//cycle1.stari", "x")`,
			"errors.stari": chunk.Source,
		}
		m, err := memLoader(files).Load("errors.stari")
		if err != nil {
			t.Fatal(err)
		}
		for _, err := range m.Errors() {
			chunk.GotError(int(err.Pos.Line), err.Msg)
		}
		chunk.Done()
	}
}
