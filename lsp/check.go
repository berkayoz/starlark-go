// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"go.starlark.net/lsp/project"
	"go.starlark.net/types/iface"
)

// CheckOptions configures [Check].
type CheckOptions struct {
	// Project, if set, is the project file to use for all files,
	// instead of the one found by walking up from each file.
	Project string
}

// Check reports the parse, resolve, load, and type errors of the
// named files and directories, as the language server would: a
// directory stands for the files of the project it belongs to that
// are under it (or, outside any project, the .star files under it).
// It returns the errors, sorted by position, and an error only if
// something could not be read.
func Check(paths []string, opts *CheckOptions) ([]iface.Error, error) {
	sess := NewSession()
	if opts != nil && opts.Project != "" {
		p, err := project.Load(opts.Project)
		if err != nil {
			return nil, err
		}
		sess.forced = p
	}
	snap := sess.Snapshot()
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
		proj, err := snap.projectOfDir(abs)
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
