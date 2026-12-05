// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// The garden-query command is the host query of the made-up garden
// planner of the language server's tests (package gardenhost):
//
//	garden-query dir
//
// prints the answer for the directory of a garden.yaml as JSON, or
// fails with the error on standard error.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"go.starlark.net/lsp/internal/gardenhost"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: garden-query dir")
		os.Exit(2)
	}
	a, err := gardenhost.Answer(context.Background(), os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	json.NewEncoder(os.Stdout).Encode(a)
}
