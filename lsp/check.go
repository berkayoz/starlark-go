// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"go.starlark.net/lsp/host"
	"go.starlark.net/types/iface"
)

// CheckOptions configures [Check].
type CheckOptions struct {
	// Host, if non-nil, says how to ask the hosts of the files (see
	// package go.starlark.net/lsp/host): a command and markers, as
	// in the server's "host" setting, or markers and an in-process
	// function, with which a host's own tests check its users'
	// packages with nothing written and no process. Files with no
	// marker above them have the defaults.
	Host *host.Config
}

// Check reports the parse, resolve, load, and type errors of the
// named files and directories, as the language server would: a
// directory stands for the files of the project it belongs to that
// are under it (or, outside any host's project, the .star files under
// it). It returns the errors, sorted by position, and an error only
// if something could not be read, or a host query failed.
func Check(paths []string, opts *CheckOptions) ([]iface.Error, error) {
	sess := newSession()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	type target struct {
		name string // absolute
		dir  bool
	}
	var targets []target
	for _, p := range paths {
		a, err := filepath.Abs(p)
		if err != nil {
			return nil, err
		}
		fi, err := os.Stat(a)
		if err != nil {
			return nil, err
		}
		targets = append(targets, target{a, fi.IsDir()})
	}
	if opts != nil && opts.Host.Enabled() {
		// Ask the hosts of the paths, once per marker.
		snap := sess.Update(change{HostConfig: opts.Host})
		answers := make(map[string]*hostAnswer)
		for _, t := range targets {
			dir := t.name
			if !t.dir {
				dir = filepath.Dir(dir)
			}
			dir = snap.markerDir(dir)
			if dir == "" || answers[dir] != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
			answer, err := opts.Host.Query(ctx, dir)
			cancel()
			if err != nil {
				return nil, err
			}
			proj, err := answer.Project(dir)
			if err != nil {
				return nil, err
			}
			answers[dir] = &hostAnswer{dir: dir, answer: answer, proj: proj}
		}
		sess.Update(change{Hosts: answers})
	}
	snap := sess.snapshot()
	var files []string
	seen := make(map[string]bool)
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			files = append(files, name)
		}
	}
	for _, t := range targets {
		if !t.dir {
			add(t.name)
			continue
		}
		// The project of a file in the directory.
		all, err := snap.Project(filepath.Join(t.name, "x.star")).ListFiles(snap.lister)
		if err != nil {
			return nil, err
		}
		for _, f := range all {
			if within(f, t.name) {
				add(f)
			}
		}
	}
	var errs []iface.Error
	for _, name := range files {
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
