// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package hosttest helps a host test its editor support in process:
// that the project description its driver returns is valid, that the
// interface files it names load, and that the Starlark files of an
// example project check against them, exactly as the language server
// and its check command (starlark-lsp check) would see them.
//
// A host's test calls its driver's handler (the function it passes to
// [hostapi.Main]) with a request made by [Request], and passes the
// response to [Check], to check example files, or to [Loader], to
// load a generated interface file and compare it with the Go types it
// was generated from (see [go.starlark.net/types/stubgen.CompareModule]).
// No driver program is run, and no host manifest is read.
//
// [CheckStatic] and [StaticLoader] do the same for a project with a
// static description (hostapi.StaticFileName).
package hosttest // import "go.starlark.net/hostapi/hosttest"

import (
	"fmt"
	"path/filepath"
	"slices"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/ide"
	"go.starlark.net/internal/session"
	"go.starlark.net/internal/workspace"
	"go.starlark.net/types/iface"
)

// Request returns the request that the language server sends to a
// host's driver for the project whose root directory root contains the
// marker file named marker (a base name). The root is made absolute.
func Request(root, marker string) (*hostapi.Request, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &hostapi.Request{
		Version:           hostapi.Version,
		Root:              abs,
		Marker:            marker,
		InterfaceVersions: slices.Clone(workspace.InterfaceVersions),
	}, nil
}

// hostName is the name of the host in the results: the source of the
// diagnostics of its response.
const hostName = "host"

// project returns the project that the response describes, as the
// language server reads it: a Version or InterfaceVersion of 0 is
// taken to be the current one, as [hostapi.Serve] does.
func project(req *hostapi.Request, resp *hostapi.Response) (*workspace.Project, error) {
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("invalid request: %v", err)
	}
	if !filepath.IsAbs(req.Root) {
		return nil, fmt.Errorf("invalid request: root %s is not absolute", req.Root)
	}
	r := *resp
	if r.Version == 0 {
		r.Version = hostapi.Version
	}
	if r.InterfaceVersion == 0 {
		r.InterfaceVersion = hostapi.InterfaceVersion
	}
	if !slices.Contains(workspace.InterfaceVersions, r.InterfaceVersion) {
		return nil, fmt.Errorf("response has interface version %d; this package reads %v", r.InterfaceVersion, workspace.InterfaceVersions)
	}
	return workspace.Host(hostName, req, &r)
}

// hostOptions returns the options of ide.Check for the host project
// that the response describes.
func hostOptions(req *hostapi.Request, resp *hostapi.Response) (*ide.CheckOptions, error) {
	proj, err := project(req, resp)
	if err != nil {
		return nil, err
	}
	m := &hostapi.Manifest{Version: hostapi.Version, Name: hostName, Markers: []string{req.Marker}, Command: []string{"hosttest"}}
	root := proj.Root
	return &ide.CheckOptions{
		Registry: workspace.NewRegistry([]*hostapi.Manifest{m}, nil),
		Query: func(loc *workspace.Location) (*workspace.Project, error) {
			if loc.Root != root {
				return nil, fmt.Errorf("%s is the root of another project of the host (with marker %s), which has no description here", loc.Root, loc.Marker())
			}
			return proj, nil
		},
		Folders: []string{root},
	}, nil
}

// Check reports the parse, resolve, load and type errors of the named
// files and directories (by default, the request's root), and the
// diagnostics of the response whose severity is "error", as
// starlark-lsp check reports them for a host project whose driver
// answers resp to req.
//
// The project of each file is found as by the language server: by
// walking up to a static description or to a file named req.Marker. A
// file in req.Root gets the project of the response; a file in another
// directory that contains a marker is an error; and a file with no
// project above it gets the response's project if one of its package
// roots or label directories contains it, as do the files loaded by a
// file of the project (see doc/lsp.md). The hosts installed on the
// machine are not consulted.
//
// Check returns the errors, sorted by position, and an error if the
// request or response is invalid or something could not be read.
func Check(req *hostapi.Request, resp *hostapi.Response, paths ...string) ([]iface.Error, error) {
	opts, err := hostOptions(req, resp)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		paths = []string{req.Root}
	}
	return ide.Check(paths, opts)
}

// Loader returns a loader of the files of the host project whose
// driver answers resp to req, as the language server loads them for
// a file of that project: labels resolve, and predeclared
// environments and dialects apply, as the response says. Its Load
// method loads a Starlark file or an interface file by name (such as
// a generated interface file in the host's cache directory).
//
// The loader reads each file once; to see later changes, make another.
func Loader(req *hostapi.Request, resp *hostapi.Response) (*iface.Loader, error) {
	opts, err := hostOptions(req, resp)
	if err != nil {
		return nil, err
	}
	return loader(opts, filepath.Join(req.Root, req.Marker))
}

// loader returns the loader of the files loaded on behalf of the root
// file root, in a session made with the options.
func loader(opts *ide.CheckOptions, root string) (*iface.Loader, error) {
	sess := session.New(func(loc *workspace.Location, cached *session.ViewResult) *session.ViewResult {
		proj, err := opts.Query(loc)
		return &session.ViewResult{Project: proj, Err: err}
	})
	snap := sess.Update(session.Change{Registry: opts.Registry, Folders: opts.Folders})
	if _, err := snap.Project(root); err != nil {
		return nil, err
	}
	return snap.Loader(root), nil
}

// staticOptions returns the options of ide.Check for the static
// project of the named description file.
func staticOptions(file string) (*ide.CheckOptions, *workspace.Project, error) {
	proj, err := workspace.LoadStatic(file)
	if err != nil {
		return nil, nil, err
	}
	return &ide.CheckOptions{
		Registry: workspace.NewRegistry(nil, nil),
		Query: func(loc *workspace.Location) (*workspace.Project, error) {
			return nil, fmt.Errorf("no host %s", loc.Host.Name) // unreachable: there are no hosts
		},
		Folders: []string{proj.Root},
	}, proj, nil
}

// CheckStatic is like [Check], for the project of the named static
// description file (hostapi.StaticFileName). By default it checks the
// files of the file's directory.
func CheckStatic(file string, paths ...string) ([]iface.Error, error) {
	opts, proj, err := staticOptions(file)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		paths = []string{proj.Root}
	}
	return ide.Check(paths, opts)
}

// StaticLoader is like [Loader], for the project of the named static
// description file.
func StaticLoader(file string) (*iface.Loader, error) {
	opts, proj, err := staticOptions(file)
	if err != nil {
		return nil, err
	}
	return loader(opts, proj.File)
}
