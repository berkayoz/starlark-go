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
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.starlark.net/lsp/project"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// An lspSession holds the state shared by the snapshots of a server.
type lspSession struct {
	cache *iface.Cache

	mu  sync.Mutex
	cur *snapshot

	infoMu   sync.Mutex
	infos    map[*iface.Module]*types.Info
	printers map[*iface.Module]*types.Printer

	// latest holds the most recently loaded module of each file,
	// the roots of what the cache retains.
	latestMu sync.Mutex
	latest   map[string]*iface.Module

	// lastGood holds the last contents of each open file that
	// parsed, to locate the statements to repair (see repair.go).
	goodMu   sync.Mutex
	lastGood map[string][]byte

	// dirReads counts the directories read (for tests).
	dirReads atomic.Int64

	// forced, if non-nil, is the project of every file.
	forced *project.File

	// projects caches parsed project files by content hash.
	projMu   sync.Mutex
	projects map[[32]byte]*projectResult
	// known holds the names of the project files found so far (see
	// snapshot.labelProject).
	known map[string]bool
}

// newSession returns a new session with an empty snapshot.
func newSession() *lspSession {
	s := &lspSession{
		cache:    iface.NewCache(),
		infos:    make(map[*iface.Module]*types.Info),
		printers: make(map[*iface.Module]*types.Printer),
		latest:   make(map[string]*iface.Module),
		lastGood: make(map[string][]byte),
		projects: make(map[[32]byte]*projectResult),
		known:    make(map[string]bool),
	}
	s.cur = &snapshot{
		session:  s,
		overlays: make(map[string]*overlay),
		disk:     make(map[string]*diskFile),
		dirs:     make(map[string]*dirListing),
		memo:     newMemo(),
	}
	return s
}

// snapshot returns the current snapshot.
func (s *lspSession) snapshot() *snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

// A change describes a change to the state of the session.
type change struct {
	// Overlays to set (non-nil) or remove (nil), by file name.
	Overlays map[string]*overlay
	// Files changed on disk (created, changed, or deleted).
	Disk []string
	// Directories whose listings changed (see index.go).
	Dirs []string
	// Folders, if non-nil, replaces the workspace folders.
	Folders []string
	// Everything discards everything read from disk.
	Everything bool
}

// Update makes a new snapshot by applying the change to the current
// one, and returns it.
func (s *lspSession) Update(c change) *snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cur
	// Requests on the old snapshot may still read files into it.
	old.diskMu.Lock()
	disk := maps.Clone(old.disk)
	dirs := maps.Clone(old.dirs)
	old.diskMu.Unlock()
	next := &snapshot{
		session:  s,
		id:       old.id + 1,
		overlays: maps.Clone(old.overlays),
		disk:     disk,
		dirs:     dirs,
		folders:  old.folders,
		memo:     newMemo(),
	}
	for name, o := range c.Overlays {
		if o == nil {
			delete(next.overlays, name)
			s.goodMu.Lock()
			delete(s.lastGood, name)
			s.goodMu.Unlock()
		} else {
			next.overlays[name] = o
		}
	}
	for _, name := range c.Disk {
		delete(next.disk, name)
	}
	for _, name := range c.Dirs {
		delete(next.dirs, name)
	}
	if c.Everything {
		next.disk = make(map[string]*diskFile)
		next.dirs = make(map[string]*dirListing)
	}
	if c.Folders != nil {
		next.folders = c.Folders
	}
	s.cur = next
	return next
}

// retain drops the cached modules and type information that are not
// used by the latest version of any file: each file's most recently
// loaded module, and its dependencies.
func (s *lspSession) retain(snap *snapshot) {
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
	for m := range s.printers {
		if !keep[m] {
			delete(s.printers, m)
		}
	}
	s.infoMu.Unlock()
}

// forget drops the latest modules of files that no longer exist (on
// disk or in the editor), so that the cache does not retain them.
func (s *lspSession) forget(names ...string) {
	s.latestMu.Lock()
	defer s.latestMu.Unlock()
	for _, name := range names {
		delete(s.latest, name)
	}
}

// noteLoaded records m as the latest module of its file.
func (s *lspSession) noteLoaded(m *iface.Module) {
	if m == nil {
		return
	}
	s.latestMu.Lock()
	s.latest[m.Path] = m
	s.latestMu.Unlock()
}

// goodContent returns the last contents of the open file that
// parsed, or nil.
func (s *lspSession) goodContent(name string) []byte {
	s.goodMu.Lock()
	defer s.goodMu.Unlock()
	return s.lastGood[name]
}

// info returns the type information of a module (nil if it has no
// type table), computed once per module.
func (s *lspSession) info(m *iface.Module) *types.Info {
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

// An overlay is the content of a file open in the editor.
type overlay struct {
	Content []byte
	Version int32
}

// A diskFile is the memoized result of reading a file.
type diskFile struct {
	content []byte
	err     error
	stamp   fileStamp // the file's state when it was read
}

// A fileStamp identifies a version of a file on disk.
type fileStamp struct {
	exists bool
	size   int64
	mod    time.Time
}

// changed reports whether a file's stamp differs from an earlier one.
func (st fileStamp) changed(old fileStamp) bool {
	return st.exists != old.exists || st.size != old.size || !st.mod.Equal(old.mod)
}

func statFile(name string) fileStamp {
	fi, err := os.Stat(name)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{exists: true, size: fi.Size(), mod: fi.ModTime()}
}

type projectResult struct {
	file *project.File
	err  error
}

// A snapshot is an immutable view of the state of the session.
type snapshot struct {
	session  *lspSession
	id       uint64
	overlays map[string]*overlay
	folders  []string

	diskMu sync.Mutex
	disk   map[string]*diskFile   // shared with other snapshots: entries are immutable
	dirs   map[string]*dirListing // likewise (see index.go)

	memo *memo
}

// memo memoizes the work of a snapshot.
type memo struct {
	mu       sync.Mutex
	loads    map[string]*loadOnce
	repairs  map[string]*loadOnce      // modules of repaired files (see repair.go)
	projects map[string]*projectLookup // by directory
	loader   *iface.Loader
	// loadedBy maps a file name, without its extension, to the name
	// of the project file of a file that loaded it.
	loadedBy map[string]string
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
		repairs:  make(map[string]*loadOnce),
		projects: make(map[string]*projectLookup),
		loadedBy: make(map[string]string),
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
func (s *snapshot) ID() uint64 { return s.id }

// Folders returns the workspace folders.
func (s *snapshot) Folders() []string { return s.folders }

// Overlay returns the overlay of the named file, or nil.
func (s *snapshot) overlay(name string) *overlay { return s.overlays[name] }

// OpenFiles returns the names of the files open in the editor, sorted.
func (s *snapshot) OpenFiles() []string {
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
func (s *snapshot) ReadFile(name string) ([]byte, error) {
	if o := s.overlays[name]; o != nil {
		return o.Content, nil
	}
	s.diskMu.Lock()
	f := s.disk[name]
	s.diskMu.Unlock()
	if f == nil {
		// Stat first: if the file changes while it is read, the
		// stamp is out of date and staleDisk reports it.
		stamp := statFile(name)
		data, err := os.ReadFile(name)
		if err == nil {
			if fi, serr := os.Stat(name); serr == nil && fi.IsDir() {
				data, err = nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
			}
		}
		f = &diskFile{data, err, stamp}
		s.diskMu.Lock()
		s.disk[name] = f
		s.diskMu.Unlock()
	}
	return f.content, f.err
}

// staleDisk returns the names of the files read from disk that have
// changed since (by size, modification time, or existence).
func (s *snapshot) staleDisk() []string {
	s.diskMu.Lock()
	files := maps.Clone(s.disk)
	s.diskMu.Unlock()
	var names []string
	for name, f := range files {
		if statFile(name).changed(f.stamp) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (s *snapshot) exists(name string) bool {
	_, err := s.ReadFile(name)
	return err == nil
}

// Project returns the project of the named file: the project file
// found by walking up from its directory, or the default project of
// its directory if there is none. If the project file is invalid, it
// returns the default project and the error.
//
// A file with no project file above it that lies in a package root
// or label directory of a known project (such as generated interface
// files in a cache directory) belongs to that project; see
// [snapshot.labelProject].
func (s *snapshot) Project(name string) (*project.File, error) {
	f, err := s.projectOfDir(filepath.Dir(name))
	if f.Path == "" && err == nil {
		if p := s.labelProject(name); p != nil {
			return p, nil
		}
	}
	return f, err
}

// labelProject returns the project of a file that has no project
// file above it, but that lies in a directory of a package of a
// project the session knows: a package root or a label directory
// (see [project.File.PackageOf]). It prefers the project of a file
// that loaded it, then the known projects in order of their names. It
// returns nil if no project applies.
//
// The known projects are those found by walking up from some file or
// workspace folder, in this snapshot or an earlier one (read again
// through this snapshot).
func (s *snapshot) labelProject(name string) *project.File {
	try := func(path string) *project.File {
		f, err := s.projectOfDir(filepath.Dir(path))
		if err == nil && f.Path == path && f.PackageOf(name) != nil {
			return f
		}
		return nil
	}
	s.memo.mu.Lock()
	hint := s.memo.loadedBy[trimStarlarkExt(name)]
	s.memo.mu.Unlock()
	if hint != "" {
		if f := try(hint); f != nil {
			return f
		}
	}
	for _, folder := range s.folders {
		s.projectOfDir(folder) // (notes the folder's project, if any)
	}
	s.session.projMu.Lock()
	known := slices.Sorted(maps.Keys(s.session.known))
	s.session.projMu.Unlock()
	for _, path := range known {
		if path == hint {
			continue
		}
		if f := try(path); f != nil {
			return f
		}
	}
	return nil
}

// noteLoadedBy records that the file from loads the file name (a
// resolved label, perhaps without an extension), so that the project
// of from applies to name if name has none of its own (see
// [snapshot.labelProject]).
func (s *snapshot) noteLoadedBy(from, name string) {
	proj, _ := s.Project(from)
	if proj.Path == "" {
		return
	}
	key := trimStarlarkExt(name)
	s.memo.mu.Lock()
	if _, ok := s.memo.loadedBy[key]; !ok {
		s.memo.loadedBy[key] = proj.Path
	}
	s.memo.mu.Unlock()
}

// trimStarlarkExt returns name without a .star or .stari extension.
func trimStarlarkExt(name string) string {
	for _, ext := range []string{iface.Ext, ".star"} {
		if strings.HasSuffix(name, ext) {
			return strings.TrimSuffix(name, ext)
		}
	}
	return name
}

func (s *snapshot) projectOfDir(dir string) (*project.File, error) {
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
				if l.err == nil {
					s.session.projMu.Lock()
					s.session.known[p] = true
					s.session.projMu.Unlock()
				}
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

func (s *lspSession) parseProject(name string, data []byte) (*project.File, error) {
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
func (s *snapshot) Package(name string) (*project.File, *project.Package) {
	proj, _ := s.Project(name)
	if p := proj.PackageOf(name); p != nil {
		return proj, p
	}
	def := project.Default(filepath.Dir(name))
	return def, def.Packages[0]
}

// Loader returns the snapshot's loader.
func (s *snapshot) Loader() *iface.Loader {
	s.memo.mu.Lock()
	defer s.memo.mu.Unlock()
	if s.memo.loader == nil {
		s.memo.loader = &iface.Loader{
			Resolve: func(from, module string) (string, error) {
				_, pkg := s.Package(from)
				name, err := pkg.Resolve(from, module)
				if err == nil {
					s.noteLoadedBy(from, name)
				}
				return name, err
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
func (s *snapshot) env(name string) (*iface.Env, error) {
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
func (s *snapshot) Load(name string) (*iface.Module, error) {
	s.memo.mu.Lock()
	l := s.memo.loads[name]
	if l == nil {
		l = new(loadOnce)
		s.memo.loads[name] = l
	}
	s.memo.mu.Unlock()
	l.once.Do(func() {
		m, err := s.loadModule(name)
		// memo.modules reads l.m under the lock.
		s.memo.mu.Lock()
		l.m, l.err = m, err
		s.memo.mu.Unlock()
		s.session.noteLoaded(m)
		if o := s.overlays[name]; o != nil && m != nil && m.File != nil {
			s.session.goodMu.Lock()
			s.session.lastGood[name] = o.Content
			s.session.goodMu.Unlock()
		}
	})
	return l.m, l.err
}

// loadModule loads the named file.
func (s *snapshot) loadModule(name string) (m *iface.Module, err error) {
	defer func() {
		// A bug in the checker must not bring down the server.
		if r := recover(); r != nil {
			m, err = nil, fmt.Errorf("internal error loading %s: %v", name, r)
		}
	}()
	return s.Loader().Load(name)
}

// module returns the module of the named file for analysis: the
// module of its repaired version if it is open and does not parse
// (see repair.go). The second result reports whether it was repaired.
func (s *snapshot) module(name string) (*iface.Module, bool, error) {
	m, err := s.Load(name)
	if err != nil || m.File != nil {
		return m, false, err
	}
	o := s.overlays[name]
	if o == nil {
		return m, false, nil
	}
	s.memo.mu.Lock()
	l := s.memo.repairs[name]
	if l == nil {
		l = new(loadOnce)
		s.memo.repairs[name] = l
	}
	s.memo.mu.Unlock()
	l.once.Do(func() {
		good := s.session.goodContent(name)
		_, pkg := s.Package(name)
		if v := repair(name, o.Content, good, -1, pkg.Options()); v != nil {
			l.m, l.err = s.LoadContent(name, v)
		}
	})
	if l.err != nil || l.m == nil || l.m.File == nil {
		return m, false, nil
	}
	return l.m, true, nil
}

// LoadContent returns the module of the named file with the
// specified contents instead of its own, for example to analyze an
// edited copy of a file. The result is not memoized.
func (s *snapshot) LoadContent(name string, content []byte) (m *iface.Module, err error) {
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
