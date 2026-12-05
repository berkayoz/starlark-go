// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Sessions and snapshots.
//
// As in gopls, the server's state is a sequence of immutable
// snapshots. Each change (an edit, a change on disk, a reloaded
// project) makes a new snapshot from the previous one; a request runs
// on the snapshot current when it arrived, so it sees a consistent
// state even if edits arrive while it runs.
//
// A snapshot holds the contents of the files open in the editor
// (overlays), and memoizes, lazily, what it reads from disk, the
// project files it finds, and the modules it loads. The expensive
// work, parsing and checking, is cached by content in the session's
// iface.Cache, shared by all snapshots: a module is checked again
// only when its contents, or those of one of its dependencies through
// load statements, change.

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"go.starlark.net/lsp/project"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// A Session holds the state shared by the snapshots of a server.
type Session struct {
	cache *iface.Cache

	mu       sync.Mutex
	snapshot *Snapshot

	infoMu sync.Mutex
	infos  map[*iface.Module]*types.Info

	// latest holds the most recently loaded module of each file,
	// the roots of what the cache retains.
	latestMu sync.Mutex
	latest   map[string]*iface.Module

	// forced, if non-nil, is the project of every file.
	forced *project.File

	// projects caches parsed project files by content hash.
	projMu   sync.Mutex
	projects map[[32]byte]*projectResult
}

// NewSession returns a new session with an empty snapshot.
func NewSession() *Session {
	s := &Session{
		cache:    iface.NewCache(),
		infos:    make(map[*iface.Module]*types.Info),
		latest:   make(map[string]*iface.Module),
		projects: make(map[[32]byte]*projectResult),
	}
	s.snapshot = &Snapshot{
		session:  s,
		overlays: make(map[string]*Overlay),
		disk:     make(map[string]*diskFile),
		memo:     newMemo(),
	}
	return s
}

// Snapshot returns the current snapshot.
func (s *Session) Snapshot() *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot
}

// A Change describes a change to the state of the session.
type Change struct {
	// Overlays to set (non-nil) or remove (nil), by file name.
	Overlays map[string]*Overlay
	// Files changed on disk (created, changed, or deleted).
	Disk []string
	// Folders, if non-nil, replaces the workspace folders.
	Folders []string
	// Everything discards everything read from disk.
	Everything bool
}

// Update makes a new snapshot by applying the change to the current
// one, and returns it.
func (s *Session) Update(c Change) *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.snapshot
	next := &Snapshot{
		session:  s,
		id:       old.id + 1,
		overlays: maps.Clone(old.overlays),
		disk:     maps.Clone(old.disk),
		folders:  old.folders,
		memo:     newMemo(),
	}
	for name, o := range c.Overlays {
		if o == nil {
			delete(next.overlays, name)
		} else {
			next.overlays[name] = o
		}
	}
	for _, name := range c.Disk {
		delete(next.disk, name)
	}
	if c.Everything {
		next.disk = make(map[string]*diskFile)
	}
	if c.Folders != nil {
		next.folders = c.Folders
	}
	s.snapshot = next
	return next
}

// retain drops the cached modules and type information that are not
// used by the latest version of any file: each file's most recently
// loaded module, and its dependencies.
func (s *Session) retain(snap *Snapshot) {
	for _, m := range snap.memo.modules() {
		s.noteLoaded(m)
	}
	s.latestMu.Lock()
	var mods []*iface.Module
	for _, m := range s.latest {
		mods = append(mods, m)
	}
	s.latestMu.Unlock()
	s.cache.Retain(mods...)
	keep := make(map[*iface.Module]bool)
	var visit func(m *iface.Module)
	visit = func(m *iface.Module) {
		if m == nil || keep[m] {
			return
		}
		keep[m] = true
		for _, l := range m.Loads {
			visit(l.Module)
		}
	}
	for _, m := range mods {
		visit(m)
	}
	s.infoMu.Lock()
	for m := range s.infos {
		if !keep[m] {
			delete(s.infos, m)
		}
	}
	s.infoMu.Unlock()
}

// noteLoaded records m as the latest module of its file.
func (s *Session) noteLoaded(m *iface.Module) {
	if m == nil {
		return
	}
	s.latestMu.Lock()
	s.latest[m.Path] = m
	s.latestMu.Unlock()
}

// info returns the type information of a module (nil if it has no
// type table), computed once per module.
func (s *Session) info(m *iface.Module) *types.Info {
	if m == nil || m.Table == nil || m.File == nil || m.IsInterface() {
		return nil
	}
	s.infoMu.Lock()
	info, ok := s.infos[m]
	s.infoMu.Unlock()
	if ok {
		return info
	}
	env := m.Env
	if env == nil {
		env = iface.NewEnv(nil)
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				info = nil
			}
		}()
		info = types.Infer(m.File, m.Table, env)
	}()
	s.infoMu.Lock()
	if prev, ok := s.infos[m]; ok {
		info = prev
	} else {
		s.infos[m] = info
	}
	s.infoMu.Unlock()
	return info
}

// An Overlay is the content of a file open in the editor.
type Overlay struct {
	Content []byte
	Version int32
}

// A diskFile is the memoized result of reading a file.
type diskFile struct {
	content []byte
	err     error
}

type projectResult struct {
	file *project.File
	err  error
}

// A Snapshot is an immutable view of the state of the session.
type Snapshot struct {
	session  *Session
	id       uint64
	overlays map[string]*Overlay
	folders  []string

	diskMu sync.Mutex
	disk   map[string]*diskFile // shared with other snapshots: entries are immutable

	memo *memo
}

// memo memoizes the work of a snapshot.
type memo struct {
	mu       sync.Mutex
	loads    map[string]*loadOnce
	projects map[string]*projectLookup // by directory
	loader   *iface.Loader
}

type loadOnce struct {
	once sync.Once
	m    *iface.Module
	err  error
}

type projectLookup struct {
	once sync.Once
	path string // project file name, or ""
	file *project.File
	err  error
}

func newMemo() *memo {
	return &memo{
		loads:    make(map[string]*loadOnce),
		projects: make(map[string]*projectLookup),
	}
}

func (m *memo) modules() []*iface.Module {
	m.mu.Lock()
	defer m.mu.Unlock()
	var mods []*iface.Module
	for _, l := range m.loads {
		if l.m != nil {
			mods = append(mods, l.m)
		}
	}
	return mods
}

// ID returns the snapshot's sequence number.
func (s *Snapshot) ID() uint64 { return s.id }

// Folders returns the workspace folders.
func (s *Snapshot) Folders() []string { return s.folders }

// Overlay returns the overlay of the named file, or nil.
func (s *Snapshot) Overlay(name string) *Overlay { return s.overlays[name] }

// OpenFiles returns the names of the files open in the editor, sorted.
func (s *Snapshot) OpenFiles() []string {
	names := make([]string, 0, len(s.overlays))
	for name := range s.overlays {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ReadFile returns the contents of the named file: its overlay if it
// is open, or its contents on disk, read once per snapshot (and shared
// with later snapshots until the file changes).
func (s *Snapshot) ReadFile(name string) ([]byte, error) {
	if o := s.overlays[name]; o != nil {
		return o.Content, nil
	}
	s.diskMu.Lock()
	f := s.disk[name]
	s.diskMu.Unlock()
	if f == nil {
		data, err := os.ReadFile(name)
		if err == nil {
			if fi, serr := os.Stat(name); serr == nil && fi.IsDir() {
				data, err = nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
			}
		}
		f = &diskFile{data, err}
		s.diskMu.Lock()
		s.disk[name] = f
		s.diskMu.Unlock()
	}
	return f.content, f.err
}

func (s *Snapshot) exists(name string) bool {
	_, err := s.ReadFile(name)
	return err == nil
}

// Project returns the project of the named file: the project file
// found by walking up from its directory, or the default project of
// its directory if there is none. If the project file is invalid, it
// returns the default project and the error.
func (s *Snapshot) Project(name string) (*project.File, error) {
	return s.projectOfDir(filepath.Dir(name))
}

func (s *Snapshot) projectOfDir(dir string) (*project.File, error) {
	s.memo.mu.Lock()
	l := s.memo.projects[dir]
	if l == nil {
		l = new(projectLookup)
		s.memo.projects[dir] = l
	}
	s.memo.mu.Unlock()
	l.once.Do(func() {
		if f := s.session.forced; f != nil {
			l.file, l.path = f, f.Path
			return
		}
		for d := dir; ; {
			p := filepath.Join(d, project.FileName)
			if data, err := s.ReadFile(p); err == nil {
				l.path = p
				l.file, l.err = s.session.parseProject(p, data)
				break
			}
			parent := filepath.Dir(d)
			if parent == d {
				break
			}
			d = parent
		}
		if l.file == nil {
			l.file = project.Default(dir)
		}
	})
	return l.file, l.err
}

func (s *Session) parseProject(name string, data []byte) (*project.File, error) {
	key := sha256.Sum256(append([]byte(name+"\x00"), data...))
	s.projMu.Lock()
	r := s.projects[key]
	s.projMu.Unlock()
	if r == nil {
		f, err := project.Parse(name, data)
		r = &projectResult{f, err}
		s.projMu.Lock()
		s.projects[key] = r
		s.projMu.Unlock()
	}
	return r.file, r.err
}

// Package returns the package of the named file (never nil).
func (s *Snapshot) Package(name string) (*project.File, *project.Package) {
	proj, _ := s.Project(name)
	if p := proj.PackageOf(name); p != nil {
		return proj, p
	}
	def := project.Default(filepath.Dir(name))
	return def, def.Packages[0]
}

// Loader returns the snapshot's loader.
func (s *Snapshot) Loader() *iface.Loader {
	s.memo.mu.Lock()
	defer s.memo.mu.Unlock()
	if s.memo.loader == nil {
		s.memo.loader = &iface.Loader{
			Resolve: func(from, module string) (string, error) {
				_, pkg := s.Package(from)
				return pkg.Resolve(from, module)
			},
			ReadFile: s.ReadFile,
			Env:      s.env,
			Options: func(name string) *syntax.FileOptions {
				_, pkg := s.Package(name)
				return pkg.Options()
			},
			Cache: s.session.cache,
		}
	}
	return s.memo.loader
}

// env returns the predeclared environment of the named file.
func (s *Snapshot) env(name string) (*iface.Env, error) {
	if strings.HasSuffix(name, iface.Ext) {
		// Interface files load what they need.
		return nil, nil
	}
	_, pkg := s.Package(name)
	ifile := pkg.Interface(name)
	if ifile == "" {
		return nil, nil
	}
	m, err := s.Load(ifile)
	if err != nil {
		return nil, fmt.Errorf("cannot load predeclared environment %s: %v", ifile, err)
	}
	if m.File == nil {
		return nil, fmt.Errorf("cannot load predeclared environment %s: %v", ifile, m.Err())
	}
	return iface.NewEnv(m), nil
}

// Load returns the module of the named file, loading it once per
// snapshot.
func (s *Snapshot) Load(name string) (*iface.Module, error) {
	s.memo.mu.Lock()
	l := s.memo.loads[name]
	if l == nil {
		l = new(loadOnce)
		s.memo.loads[name] = l
	}
	s.memo.mu.Unlock()
	l.once.Do(func() {
		defer func() {
			// A bug in the checker must not bring down the server.
			if r := recover(); r != nil {
				l.m, l.err = nil, fmt.Errorf("internal error loading %s: %v", name, r)
			}
		}()
		l.m, l.err = s.Loader().Load(name)
		s.session.noteLoaded(l.m)
	})
	return l.m, l.err
}

// LoadContent returns the module of the named file with the
// specified contents instead of its own, for example to analyze an
// edited copy of a file. The result is not memoized.
func (s *Snapshot) LoadContent(name string, content []byte) (m *iface.Module, err error) {
	defer func() {
		if r := recover(); r != nil {
			m, err = nil, fmt.Errorf("internal error loading %s: %v", name, r)
		}
	}()
	base := s.Loader()
	l := &iface.Loader{
		Resolve: base.Resolve,
		ReadFile: func(n string) ([]byte, error) {
			if n == name {
				return content, nil
			}
			return s.ReadFile(n)
		},
		Env:     base.Env,
		Options: base.Options,
		Cache:   s.session.cache,
	}
	return l.Load(name)
}

// isNotExist reports whether err means that a file does not exist.
func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
