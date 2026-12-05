// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// The starlark-lsp command is a language server for Starlark.
//
// Usage:
//
//	starlark-lsp [serve] [-log file]
//	starlark-lsp check [--host-command command] [--host-marker name ...] [path ...]
//
// With no subcommand, or with serve, it serves the Language Server
// Protocol over its standard input and output.
//
// The check subcommand reports the parse, resolve, load, and type
// errors of the named files and directories (by default, the current
// directory), as the server does. It exits with status 1 if there are
// errors, and 2 if something could not be read or a host query failed.
// It is meant for continuous integration.
//
// With --host-command and --host-marker (which may be repeated), it
// asks the host of each file about its project, as the server's "host"
// setting does: in the nearest directory above the file that contains
// a marker, it runs the command, split into words as a shell would
// (with quotes and backslashes, but no expansions), with "{dir}"
// replaced by that directory.
//
// See doc/lsp.md for the documentation of the server.
package main // import "go.starlark.net/cmd/starlark-lsp"

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"go.starlark.net/lsp"
	"go.starlark.net/lsp/host"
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
		command := fs.String("host-command", "", "ask the host with this `command` (\"{dir}\" is the marker's directory)")
		var markers stringList
		fs.Var(&markers, "host-marker", "a file `name` that marks the directory of a host's project (repeatable)")
		if err := fs.Parse(args); err != nil {
			return 2
		}
		opts := &lsp.CheckOptions{}
		if *command != "" || len(markers) > 0 {
			words, err := splitWords(*command)
			if err != nil || len(words) == 0 || len(markers) == 0 {
				fmt.Fprintf(stderr, "starlark-lsp check: --host-command and --host-marker go together\n")
				if err != nil {
					fmt.Fprintf(stderr, "starlark-lsp check: --host-command: %v\n", err)
				}
				return 2
			}
			opts.Host = &host.Config{Command: words, Markers: markers}
		}
		errs, err := lsp.Check(fs.Args(), opts)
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

// A stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(s string) error { *l = append(*l, s); return nil }

// splitWords splits a command line into words as a shell does, with
// single and double quotes and backslashes, but no expansions.
func splitWords(s string) ([]string, error) {
	var words []string
	var b strings.Builder
	inWord := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
			inWord = true
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, fmt.Errorf("unterminated quote")
			}
			b.WriteString(s[i+1 : i+1+j])
			i += j + 1
			inWord = true
		case c == '"':
			i++
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte(`"\\$`+"`", s[i+1]) >= 0 {
					i++
				}
				b.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, fmt.Errorf("unterminated quote")
			}
			inWord = true
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				words = append(words, b.String())
				b.Reset()
				inWord = false
			}
		default:
			b.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, b.String())
	}
	return words, nil
}
