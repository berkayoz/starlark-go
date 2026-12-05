// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// The directory index.
//
// Requests about the whole workspace (references, rename, workspace
// symbols, auto-import completion) need the lists of files of the
// projects' packages and label directories. Instead of walking the
// directory trees on each request, a snapshot memoizes each directory
// it reads, like the files it reads, and shares the listings with
// later snapshots until the directory changes.
//
// A directory changes when a file is created in it or removed from
// it, which changes its modification time. Before requests about the
// whole workspace, and when a file is opened or saved, the server
// compares the modification times of the directories read with those
// recorded, and drops the listings of the directories that changed
// (see staleDirs), so that only those are read again. The client's
// reports of created and deleted files drop the listings of their
// directories too.

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A dirListing is the memoized listing of a directory.
type dirListing struct {
	files   []string // names of the regular files (and symlinks), sorted
	dirs    []string // names of the subdirectories, sorted
	err     error
	stamp   fileStamp
	scanned time.Time
}

// readDir returns the listing of a directory, read once and shared
// with later snapshots until it changes.
func (s *snapshot) readDir(dir string) *dirListing {
	s.diskMu.Lock()
	l := s.dirs[dir]
	s.diskMu.Unlock()
	if l != nil {
		return l
	}
	l = &dirListing{stamp: statFile(dir), scanned: time.Now()}
	s.session.dirReads.Add(1)
	entries, err := os.ReadDir(dir)
	l.err = err
	for _, e := range entries {
		if e.IsDir() {
			l.dirs = append(l.dirs, e.Name())
		} else {
			l.files = append(l.files, e.Name())
		}
	}
	s.diskMu.Lock()
	if prev := s.dirs[dir]; prev != nil {
		l = prev
	} else {
		s.dirs[dir] = l
	}
	s.diskMu.Unlock()
	return l
}

// maxDirs bounds the number of directories of a tree listing.
const maxDirs = 20000

// listTree returns the names of the files in the directory tree rooted
// at root, from the index, skipping directories whose names begin
// with "." and those for which skip returns true. Files open in the
// editor but not yet saved are included. It returns an error only if
// root cannot be read.
func (s *snapshot) listTree(root string, skip func(dir string) bool) ([]string, error) {
	if l := s.readDir(root); l.err != nil {
		return nil, l.err
	}
	var files []string
	ndirs := 0
	var walk func(dir string)
	walk = func(dir string) {
		ndirs++
		l := s.readDir(dir)
		for _, f := range l.files {
			files = append(files, filepath.Join(dir, f))
		}
		for _, d := range l.dirs {
			if strings.HasPrefix(d, ".") || ndirs >= maxDirs {
				continue
			}
			sub := filepath.Join(dir, d)
			if skip != nil && skip(sub) {
				continue
			}
			walk(sub)
		}
	}
	walk(root)
	// Add the open files that are not on disk.
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		seen[f] = true
	}
	for name := range s.overlays {
		if !seen[name] && within(name, root) && !hiddenWithin(name, root) {
			files = append(files, name)
		}
	}
	sort.Strings(files)
	return files, nil
}

// hiddenWithin reports whether a file is within a directory whose
// name begins with "." below root.
func hiddenWithin(name, root string) bool {
	rel, err := filepath.Rel(root, filepath.Dir(name))
	if err != nil || rel == "." {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// staleDirs returns the directories read whose listings may be out of
// date: those whose modification time changed, and those read so soon
// after they last changed that a change in the same tick of a coarse
// file system clock would not be noticed.
func (s *snapshot) staleDirs() []string {
	s.diskMu.Lock()
	dirs := make(map[string]*dirListing, len(s.dirs))
	for k, v := range s.dirs {
		dirs[k] = v
	}
	s.diskMu.Unlock()
	var names []string
	for dir, l := range dirs {
		if statFile(dir).changed(l.stamp) || l.stamp.exists && l.scanned.Sub(l.stamp.mod) < 2*time.Second {
			names = append(names, dir)
		}
	}
	sort.Strings(names)
	return names
}

// lister lists the files of a directory tree from the index, for
// [project.Project.ListFiles].
func (s *snapshot) lister(root string) ([]string, error) {
	return s.listTree(root, nil)
}
