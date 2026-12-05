// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// The starlark-lsp command is a language server for Starlark.
//
// Usage:
//
//	starlark-lsp [serve] [-log file]
//	starlark-lsp check [-host manifest.json]... [path ...]
//	starlark-lsp hosts [-host manifest.json]... [dir]
//
// With no subcommand, or with serve, it serves the Language Server
// Protocol over its standard input and output.
//
// The check subcommand reports the parse, resolve, load, and type
// errors of the named files and directories (by default, the current
// directory), finding the project of each as the server does: by
// walking up to a static description (starlark.json) or to the marker
// file of a registered host, whose driver it runs. It exits with
// status 1 if there are errors, and 2 if something could not be read
// or a driver failed. It is meant for continuous integration.
//
// The hosts subcommand lists the host manifests found, and reports
// those that cannot be loaded and the drivers that cannot be started. With a directory, it prints the project
// found for it and, for a host project, the response of the host's
// driver. It is a debugging aid.
//
// The -host flag, which may be repeated, names a manifest file to use
// before those of the manifest directories.
//
// See doc/lsp.md for the documentation of the server, its project
// descriptions, and host manifests.
package main // import "go.starlark.net/cmd/starlark-lsp"

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/ide"
	"go.starlark.net/internal/workspace"
	"go.starlark.net/lsp"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// hostFlags is a repeatable -host flag.
type hostFlags []string

func (h *hostFlags) String() string     { return strings.Join(*h, ",") }
func (h *hostFlags) Set(v string) error { *h = append(*h, v); return nil }

// loadHosts reads the manifest files of -host flags.
func loadHosts(files []string) ([]*hostapi.Manifest, error) {
	var out []*hostapi.Manifest
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		abs, err := filepath.Abs(name)
		if err != nil {
			return nil, err
		}
		m, err := hostapi.ParseManifest(abs, data)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := "serve"
	if len(args) > 0 && (args[0] == "serve" || args[0] == "check" || args[0] == "hosts") {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "check":
		fs := flag.NewFlagSet("check", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var hostFiles hostFlags
		fs.Var(&hostFiles, "host", "use the host manifest `file` (repeatable)")
		fs.Usage = func() {
			fmt.Fprintf(stderr, "usage: starlark-lsp check [-host manifest.json]... [path ...]\n")
			fs.PrintDefaults()
		}
		if err := fs.Parse(args); err != nil {
			return 2
		}
		hosts, err := loadHosts(hostFiles)
		if err != nil {
			fmt.Fprintf(stderr, "starlark-lsp check: %v\n", err)
			return 2
		}
		errs, err := ide.Check(fs.Args(), &ide.CheckOptions{Hosts: hosts, Warnings: stderr})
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
	case "hosts":
		fs := flag.NewFlagSet("hosts", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var hostFiles hostFlags
		fs.Var(&hostFiles, "host", "use the host manifest `file` (repeatable)")
		fs.Usage = func() {
			fmt.Fprintf(stderr, "usage: starlark-lsp hosts [-host manifest.json]... [dir]\n")
			fs.PrintDefaults()
		}
		if err := fs.Parse(args); err != nil || fs.NArg() > 1 {
			if err == nil {
				fs.Usage()
			}
			return 2
		}
		hosts, err := loadHosts(hostFiles)
		if err != nil {
			fmt.Fprintf(stderr, "starlark-lsp hosts: %v\n", err)
			return 2
		}
		return runHosts(hosts, fs.Arg(0), stdout, stderr)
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

// runHosts implements the hosts subcommand. With no directory, it
// lists the manifests in use and the problems found loading them or
// their drivers, exiting with status 1 if there are problems. With a directory, it
// prints the project found for it and, for a host project, the
// driver's response, exiting with status 2 if the driver fails.
func runHosts(explicit []*hostapi.Manifest, dir string, stdout, stderr io.Writer) int {
	reg := workspace.LoadRegistry(explicit)
	if dir == "" {
		fmt.Fprintln(stdout, "manifest directories:")
		for _, d := range reg.Dirs {
			fmt.Fprintf(stdout, "\t%s\n", d)
		}
		fmt.Fprintln(stdout, "hosts:")
		for _, m := range reg.Hosts {
			file := m.Path
			if file == "" {
				file = "(explicit)"
			}
			fmt.Fprintf(stdout, "\t%s\n\t\tmarkers: %s\n\t\tcommand: %s\n\t\tfile: %s\n",
				m.Name, strings.Join(m.Markers, " "), strings.Join(m.Command, " "), file)
		}
		problems := reg.Errors
		for _, m := range reg.Hosts {
			if _, err := workspace.DriverPath(m); err != nil {
				problems = append(problems, err)
			}
		}
		for _, err := range problems {
			fmt.Fprintf(stderr, "starlark-lsp hosts: %v\n", err)
		}
		if len(problems) > 0 {
			return 1
		}
		return 0
	}
	for _, err := range reg.Errors {
		fmt.Fprintf(stderr, "warning: %v\n", err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		fmt.Fprintf(stderr, "starlark-lsp hosts: %v\n", err)
		return 2
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		if err == nil {
			err = fmt.Errorf("%s is not a directory", dir)
		}
		fmt.Fprintf(stderr, "starlark-lsp hosts: %v\n", err)
		return 2
	}
	loc := reg.Find(abs, nil)
	switch loc.Kind {
	case workspace.KindDefault:
		fmt.Fprintf(stdout, "default project: %s\n", loc.Root)
		return 0
	case workspace.KindStatic:
		fmt.Fprintf(stdout, "static project: %s\n", loc.File)
		if _, err := workspace.LoadStatic(loc.File); err != nil {
			fmt.Fprintf(stderr, "starlark-lsp hosts: %v\n", err)
			return 2
		}
		return 0
	}
	if msg := loc.Conflict(); msg != "" {
		fmt.Fprintf(stderr, "warning: %s\n", msg)
	}
	fmt.Fprintf(stdout, "host project: %s (host %s, marker %s)\n", loc.Root, loc.Host.Name, loc.Marker())
	fmt.Fprintf(stdout, "command: %s\n", strings.Join(loc.Host.Command, " "))
	ctx, cancel := context.WithTimeout(context.Background(), workspace.QueryTimeout)
	defer cancel()
	_, resp, err := workspace.RunDriver(ctx, loc.Host, loc.Root, loc.Marker())
	if err != nil {
		fmt.Fprintf(stderr, "starlark-lsp hosts: %v\n", err)
		return 2
	}
	data, err := json.MarshalIndent(resp, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "starlark-lsp hosts: %v\n", err)
		return 2
	}
	fmt.Fprintf(stdout, "%s\n", data)
	return 0
}
