// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hostapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
)

// A Request asks a driver to describe the project at a root. The
// server writes it to the driver's standard input.
type Request struct {
	// Version is the format version; it is 1.
	Version int `json:"version"`
	// Root is the absolute directory that contains the marker file.
	// The driver runs in it.
	Root string `json:"root"`
	// Marker is the base name of the marker file found in Root.
	Marker string `json:"marker"`
	// InterfaceVersions are the versions of the interface-file
	// language (see [InterfaceVersion]) that the server can read.
	InterfaceVersions []int `json:"interfaceVersions"`
}

// A Response describes the project at the root of a [Request]. The
// driver writes it to its standard output.
//
// Relative paths (package roots, label directories, interface files,
// inputs, and the files of diagnostics) are relative to the request's
// Root. Absolute paths are allowed everywhere; interface files
// generated into a cache directory are usually absolute.
type Response struct {
	// Version is the format version; it must be 1.
	Version int `json:"version"`
	// InterfaceVersion is the version of the interface-file language
	// of the interface files that the response names; it must be one
	// of the request's InterfaceVersions.
	InterfaceVersion int `json:"interfaceVersion"`
	// Packages are the packages of the project (see [Description]).
	Packages []*Package `json:"packages"`
	// Inputs are glob patterns of the files on which the response
	// depends: a change to a matching file makes the server ask
	// again. In a glob, "**" matches any number of path segments, and
	// "*", "?" and "[...]" match within a segment. A relative glob may
	// begin with "../" segments; a glob may also be absolute.
	Inputs []string `json:"inputs,omitempty"`
	// Diagnostics are problems the host found in its project's files
	// while describing it, such as an invalid marker file.
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// A Diagnostic is a problem reported by a driver.
type Diagnostic struct {
	// File is the file of the problem: relative to the request's Root,
	// or absolute. The default, "", is the marker file.
	File string `json:"file,omitempty"`
	// Line is the 1-based line of the problem; 0 means the whole file.
	Line int `json:"line,omitempty"`
	// Col is the 1-based column of the problem, counted in Unicode
	// code points as in [go.starlark.net/syntax.Position]; 0 means
	// the whole line.
	Col int `json:"col,omitempty"`
	// Severity is "error" (the default, ""), "warning" or "info".
	Severity string `json:"severity,omitempty"`
	// Message describes the problem.
	Message string `json:"message"`
}

// ParseRequest parses and validates a request.
func ParseRequest(data []byte) (*Request, error) {
	req := new(Request)
	if err := decodeStrict(data, req); err != nil {
		return nil, fmt.Errorf("invalid request: %v", err)
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("invalid request: %v", err)
	}
	return req, nil
}

// Validate checks the request's version and fields.
func (req *Request) Validate() error {
	if req.Version != Version {
		return fmt.Errorf("unsupported version %d (want %d)", req.Version, Version)
	}
	if req.Root == "" {
		return fmt.Errorf("missing root")
	}
	if req.Marker == "" {
		return fmt.Errorf("missing marker")
	}
	return nil
}

// ParseResponse parses and validates a response (see
// [Response.Validate]). The paths of the result are as written.
func ParseResponse(data []byte) (*Response, error) {
	resp := new(Response)
	if err := decodeStrict(data, resp); err != nil {
		return nil, fmt.Errorf("invalid response: %v", err)
	}
	if err := resp.Validate(); err != nil {
		return nil, fmt.Errorf("invalid response: %v", err)
	}
	return resp, nil
}

// Validate checks the response: its version, that it has an
// interface version, its packages (see [Package.Validate]), its
// inputs globs, and its diagnostics. It does not check that the
// interface version is one the server reads, which is up to the
// server.
func (resp *Response) Validate() error {
	if resp.Version != Version {
		return fmt.Errorf("unsupported version %d (want %d)", resp.Version, Version)
	}
	if resp.InterfaceVersion <= 0 {
		return fmt.Errorf("missing interfaceVersion")
	}
	if err := validatePackages(resp.Packages); err != nil {
		return err
	}
	for _, g := range resp.Inputs {
		if !validInputGlob(g) {
			return fmt.Errorf("inputs: invalid glob %q", g)
		}
	}
	for i, d := range resp.Diagnostics {
		switch {
		case d.Message == "":
			return fmt.Errorf("diagnostics[%d]: missing message", i)
		case d.Line < 0 || d.Col < 0:
			return fmt.Errorf("diagnostics[%d]: negative position", i)
		case d.Col > 0 && d.Line == 0:
			return fmt.Errorf("diagnostics[%d]: column without line", i)
		}
		switch d.Severity {
		case "", "error", "warning", "info":
		default:
			return fmt.Errorf("diagnostics[%d]: invalid severity %q (want \"error\", \"warning\" or \"info\")", i, d.Severity)
		}
	}
	return nil
}

// Serve is the testable core of [Main]. It reads a request from
// stdin, checks that the server reads interface files of version
// [InterfaceVersion], calls handle, and writes its response to
// stdout. If the response's Version or InterfaceVersion is 0, it is
// set to [Version] or [InterfaceVersion]. Serve validates the
// response before writing it, and writes nothing if it returns an
// error.
func Serve(ctx context.Context, stdin io.Reader, stdout io.Writer, handle func(ctx context.Context, req *Request) (*Response, error)) error {
	data, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("reading request: %v", err)
	}
	req, err := ParseRequest(data)
	if err != nil {
		return err
	}
	if !slices.Contains(req.InterfaceVersions, InterfaceVersion) {
		return fmt.Errorf("this host writes interface version %d, and the language server reads only versions %v: upgrade the language server",
			InterfaceVersion, req.InterfaceVersions)
	}
	resp, err := handle(ctx, req)
	if err != nil {
		return err
	}
	if resp == nil {
		return fmt.Errorf("no response")
	}
	if resp.Version == 0 {
		resp.Version = Version
	}
	if resp.InterfaceVersion == 0 {
		resp.InterfaceVersion = InterfaceVersion
	}
	if err := resp.Validate(); err != nil {
		return fmt.Errorf("invalid response: %v", err)
	}
	out, err := json.MarshalIndent(resp, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if _, err := stdout.Write(out); err != nil {
		return fmt.Errorf("writing response: %v", err)
	}
	return nil
}

// Main implements a driver's main function: it reads a [Request] from
// standard input, calls handle, and writes the [Response] to standard
// output (see [Serve]). On error it prints the error to standard error
// and exits with status 1. The context is cancelled on an interrupt or
// termination signal. A host calls Main from its driver subcommand.
func Main(handle func(ctx context.Context, req *Request) (*Response, error)) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := Serve(ctx, os.Stdin, os.Stdout, handle)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
