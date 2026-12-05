// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/session"
	"go.starlark.net/internal/workspace"
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/syntax"
	"go.starlark.net/types/iface"
)

// CheckOptions configures [Check].
type CheckOptions struct {
	// Hosts are manifests to use before those found in the manifest
	// directories (see [hostapi.ManifestDirs]).
	Hosts []*hostapi.Manifest
	// Warnings, if non-nil, receives warnings: manifests that cannot
	// be loaded, and markers of hosts that another host overrides.
	Warnings io.Writer

	// Registry, if non-nil, is the registry of the hosts to use,
	// instead of Hosts and the manifests of the manifest directories.
	Registry *workspace.Registry
	// Query, if non-nil, gives the project of a host view instead of
	// running the host's driver (see [workspace.Query]).
	Query func(loc *workspace.Location) (*workspace.Project, error)
	// Folders are the workspace folders, whose projects are known
	// from the start (see [session.Snapshot.Project]).
	Folders []string
}

// Check reports the parse, resolve, load, and type errors of the
// named files and directories, as the language server would: a
// directory stands for the files of the project it belongs to that
// are under it (or, outside any project, the .star files under it).
//
// Projects are found as by the server, and the driver of each host
// project used is run once, synchronously. The diagnostics of a
// driver whose severity is "error" are reported as errors.
//
// Check returns the errors, sorted by position, and an error if
// something could not be read, a static description is invalid, or
// a driver failed.
func Check(paths []string, opts *CheckOptions) ([]iface.Error, error) {
	if opts == nil {
		opts = new(CheckOptions)
	}
	reg := opts.Registry
	if reg == nil {
		reg = workspace.LoadRegistry(opts.Hosts)
	}
	query := opts.Query
	if query == nil {
		query = func(loc *workspace.Location) (*workspace.Project, error) {
			ctx, cancel := context.WithTimeout(context.Background(), workspace.QueryTimeout)
			defer cancel()
			return workspace.Query(ctx, loc.Host, loc.Root, loc.Marker())
		}
	}
	if opts.Warnings != nil {
		for _, err := range reg.Errors {
			fmt.Fprintf(opts.Warnings, "warning: %v\n", err)
		}
	}
	var (
		mu       sync.Mutex
		results  = make(map[session.ViewKey]*session.ViewResult)
		order    []session.ViewKey
		failures []error
		warned   = make(map[string]bool)
	)
	// The view of a host project is queried once, synchronously, when
	// a snapshot first needs it.
	sess := session.New(func(loc *workspace.Location, cached *session.ViewResult) *session.ViewResult {
		mu.Lock()
		defer mu.Unlock()
		if msg := loc.Conflict(); msg != "" && opts.Warnings != nil && !warned[msg] {
			warned[msg] = true
			fmt.Fprintf(opts.Warnings, "warning: %s\n", msg)
		}
		key := session.ViewKey{Host: loc.Host.Name, Root: loc.Root}
		if r := results[key]; r != nil {
			return r
		}
		proj, err := query(loc)
		if err != nil {
			failures = append(failures, err)
		}
		r := &session.ViewResult{Project: proj, Err: err}
		results[key] = r
		order = append(order, key)
		return r
	})
	var folders []string
	for _, f := range opts.Folders {
		abs, err := filepath.Abs(f)
		if err != nil {
			return nil, err
		}
		folders = append(folders, abs)
	}
	snap := sess.Update(session.Change{Registry: reg, Folders: folders})
	if len(paths) == 0 {
		paths = []string{"."}
	}
	var files []string
	seen := make(map[string]bool)
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			files = append(files, name)
		}
	}
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, err
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			add(abs)
			continue
		}
		proj, err := snap.ProjectOfDir(abs)
		if err != nil {
			return nil, err
		}
		all, err := proj.Files()
		if err != nil {
			return nil, err
		}
		for _, f := range all {
			if within(f, abs) {
				add(f)
			}
		}
	}
	var errs []iface.Error
	for _, name := range files {
		if _, err := snap.Project(name); err != nil {
			return nil, err
		}
		m, err := snap.Load(name)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", name, err)
		}
		for _, e := range m.Errors() {
			if !e.Pos.IsValid() || e.Pos.Filename() == name {
				errs = append(errs, e)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(failures) > 0 {
		return nil, errors.Join(failures...)
	}
	// The diagnostics of the drivers.
	for _, key := range order {
		for _, d := range results[key].Project.Diagnostics {
			if DriverSeverity(d.Severity) != protocol.DiagnosticSeverityError {
				continue
			}
			file := d.File
			errs = append(errs, iface.Error{Pos: syntax.MakePosition(&file, int32(d.Line), int32(d.Col)), Msg: d.Message})
		}
	}
	sort.SliceStable(errs, func(i, j int) bool {
		a, b := errs[i].Pos, errs[j].Pos
		if a.Filename() != b.Filename() {
			return a.Filename() < b.Filename()
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Col < b.Col
	})
	return errs, nil
}
