// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hosttest_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"go.starlark.net/hostapi"
	"go.starlark.net/hostapi/hosttest"
	"go.starlark.net/types"
	"go.starlark.net/types/stubgen"
)

// plantType is a record type of a made-up host, garden, defined in Go.
var plantType = types.NewRecord("Plant").
	AddField(types.RecordField{Name: "name", Type: types.Str, Required: true})

// envModule is the predeclared environment of the host's files.
var envModule = &stubgen.Module{
	Doc: "The predeclared names of a garden.",
	Entries: []stubgen.Entry{
		stubgen.TypeEntry("Plant", plantType),
		stubgen.ValueEntry("plant", types.NewCallable([]string{"name"}, []types.Type{types.Str}, 0, 1, []bool{true}, nil, nil, plantType)),
	},
}

// handle is the host's driver, as passed to hostapi.Main: it writes
// the interface file of envModule into the cache directory, and
// describes the project.
func handle(cache string) func(ctx context.Context, req *hostapi.Request) (*hostapi.Response, error) {
	return func(ctx context.Context, req *hostapi.Request) (*hostapi.Response, error) {
		data, err := stubgen.Write(envModule)
		if err != nil {
			return nil, err
		}
		env := filepath.Join(cache, "env.stari")
		if err := os.WriteFile(env, data, 0o644); err != nil {
			return nil, err
		}
		return &hostapi.Response{
			Packages: []*hostapi.Package{{
				Root:        ".",
				Predeclared: []hostapi.Predeclared{{Files: "**/*.star", Interface: env}},
			}},
			Inputs: []string{"garden.yaml"},
		}, nil
	}
}

// This example tests the editor support of a host: its driver's
// interface file matches the Go types it was generated from, and a
// project's files check against it.
func Example() {
	cache, _ := os.MkdirTemp("", "cache")
	defer os.RemoveAll(cache)
	root, _ := os.MkdirTemp("", "project")
	defer os.RemoveAll(root)
	os.WriteFile(filepath.Join(root, "garden.yaml"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "main.star"), []byte("rose = plant(\"rose\")\nn: int = rose.name\n"), 0o644)

	// Run the driver in process.
	req, err := hosttest.Request(root, "garden.yaml")
	if err != nil {
		panic(err)
	}
	resp, err := handle(cache)(context.Background(), req)
	if err != nil {
		panic(err)
	}

	// The interface file declares the Go types.
	l, err := hosttest.Loader(req, resp)
	if err != nil {
		panic(err)
	}
	m, err := l.Load(filepath.Join(cache, "env.stari"))
	if err != nil {
		panic(err)
	}
	fmt.Println("differences:", stubgen.CompareModule(envModule, m))

	// The project's files check as starlark-lsp check would see them.
	errs, err := hosttest.Check(req, resp)
	if err != nil {
		panic(err)
	}
	for _, e := range errs {
		fmt.Printf("%s:%d: %s\n", filepath.Base(e.Pos.Filename()), e.Pos.Line, e.Msg)
	}
	// Output:
	// differences: []
	// main.star:2: cannot assign type 'str' to 'n' of type 'int'
}
