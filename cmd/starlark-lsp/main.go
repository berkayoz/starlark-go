// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// The starlark-lsp command is a language server for Starlark.
//
// Usage:
//
//	starlark-lsp [serve] [-log file]
//	starlark-lsp check [-project file] [path ...]
//
// With no subcommand, or with serve, it serves the Language Server
// Protocol over its standard input and output.
//
// The check subcommand reports the parse, resolve, load, and type
// errors of the named files and directories (by default, the current
// directory), using the project file (starlark-project.json) found
// by walking up from each, as the server does. It exits with status 1
// if there are errors. It is meant for continuous integration.
//
// See doc/lsp.md for the documentation of the server and its project
// file.
package main // import "go.starlark.net/cmd/starlark-lsp"

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"go.starlark.net/lsp"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := "serve"
	if len(args) > 0 && (args[0] == "serve" || args[0] == "check") {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "check":
		fs := flag.NewFlagSet("check", flag.ContinueOnError)
		fs.SetOutput(stderr)
		projectFile := fs.String("project", "", "use this project `file` for all files")
		if err := fs.Parse(args); err != nil {
			return 2
		}
		errs, err := lsp.Check(fs.Args(), &lsp.CheckOptions{Project: *projectFile})
		if err != nil {
			fmt.Fprintf(stderr, "starlark-lsp check: %v\n", err)
			return 2
		}
		for _, e := range errs {
			fmt.Fprintln(stdout, e)
		}
		if len(errs) > 0 {
			return 1
		}
		return 0
	default:
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		fs.SetOutput(stderr)
		logFile := fs.String("log", "", "write the server's log to `file`")
		fs.Bool("stdio", true, "serve over standard input and output (the default; accepted for compatibility with clients)")
		if err := fs.Parse(args); err != nil {
			return 2
		}
		opts := &lsp.Options{}
		if *logFile != "" {
			f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				fmt.Fprintf(stderr, "starlark-lsp: %v\n", err)
				return 2
			}
			defer f.Close()
			opts.Log = f
		}
		if err := lsp.Serve(context.Background(), stdin, stdout, opts); err != nil {
			fmt.Fprintf(stderr, "starlark-lsp: %v\n", err)
			return 1
		}
		return 0
	}
}
