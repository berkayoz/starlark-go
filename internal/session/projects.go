// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package session

import (
	"path/filepath"
	"slices"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/workspace"
)

// WorkspaceProjects returns the projects of the workspace folders
// (those whose static description or marker files are in the folders,
// and those of the folders themselves) and of the open files, in
// order. A host project whose first query has not finished is left
// out.
func (s *Snapshot) WorkspaceProjects() []*workspace.Project {
	seen := make(map[string]bool)
	var projs []*workspace.Project
	add := func(p *workspace.Project) {
		if p == nil {
			return
		}
		if !seen[p.Key] {
			seen[p.Key] = true
			projs = append(projs, p)
		}
	}
	addDir := func(dir string) {
		if l := s.lookupDir(dir); l.err == nil && !l.pending {
			add(l.proj)
		}
	}
	for _, dir := range s.Folders() {
		for _, name := range s.findProjectFiles(dir) {
			addDir(filepath.Dir(name))
		}
		addDir(dir)
	}
	for _, name := range s.OpenFiles() {
		if p, err := s.Project(name); err == nil && p.Kind != workspace.KindDefault {
			add(p)
		}
	}
	return projs
}

// findProjectFiles returns the static description files and host
// marker files in a directory tree, skipping hidden directories and
// node_modules.
func (s *Snapshot) findProjectFiles(dir string) []string {
	files, _ := s.ListTree(dir, func(d string) bool { return filepath.Base(d) == "node_modules" })
	markers := s.registry.Markers()
	var names []string
	for _, name := range files {
		if base := filepath.Base(name); base == hostapi.StaticFileName || slices.Contains(markers, base) {
			names = append(names, name)
		}
	}
	return names
}
