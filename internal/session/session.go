// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package session holds the state of a Starlark language server as a
// sequence of immutable snapshots: the files open in the editor, what
// was read from disk, the projects of the files, and the modules
// loaded. It knows nothing of the Language Server Protocol: package
// internal/ide computes the features of the server over a snapshot,
// and package lsp serves them.
//
// As in gopls, each change (an edit, a change on disk, a reloaded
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
//
// # Contexts
//
// A request is about a root file, such as the file being edited. The
// root file's project is found by discovery (see [Snapshot.Project]),
// and every file loaded on behalf of the root file, transitively, and
// the interface files of their predeclared environments, are
// interpreted in that project: the package that the project gives a
// loaded file decides how its labels resolve, its environment, and
// its dialect. Only a file that the project knows nothing about (no
// package root or label directory of the project contains it) gets
// the package of its own project, found by discovery from its own
// location. As gopls type-checks a dependency in the view of the
// package that imports it, a file may thus be loaded in two contexts:
// as a dependency of a file of project A, and as a root file of its
// own project B. The two are distinct modules if their interpretations
// differ, so that the types of a dependency are those that its
// dependent sees.
//
// The files of the default project (of a file outside any project)
// have no context of their own: each loaded file gets the package of
// its own project.
package session // import "go.starlark.net/internal/session"

import (
	"crypto/sha256"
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

	"go.starlark.net/internal/workspace"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// A Session holds the state shared by the snapshots of a server, or
// of a check.
type Session struct {
	cache *iface.Cache

	mu  sync.Mutex
	cur *Snapshot

	infoMu   sync.Mutex
	infos    map[*iface.Module]*types.Info
	printers map[*iface.Module]*types.Printer

	// latest holds the most recently loaded module of each file in
	// its own context (as a root file), the roots of what the cache
	// retains, with the modules of the current snapshot.
	latestMu sync.Mutex
	latest   map[string]*iface.Module

	// lastGood holds the last contents of each open file that
	// parsed, to locate the statements to repair (see repair.go).
	goodMu   sync.Mutex
	lastGood map[string][]byte

	// dirReads counts the directories read (for tests).
	dirReads atomic.Int64

	// projects caches parsed static description files (starlark.json)
	// by name and content hash.
	projMu   sync.Mutex
	projects map[[32]byte]*projectResult
	// known holds the names of the static description files and
	// marker files of the projects found so far (see
	// Snapshot.knownProject).
	known map[string]bool

	hostView HostViewFunc // may be nil
}

// A HostViewFunc is how a snapshot obtains the description of a host
// project: it is the seam between a session and whoever runs the
// hosts' drivers.
//
// A snapshot calls it, once, when it finds the root of a host project
// at loc, with the snapshot's result for that view (nil if it has
// none; see [Change].Views). If the snapshot has none, the function
// returns the result to use, or nil if the view's first query has not
// finished, in which case the snapshot uses the default project of
// the files for now (see [Snapshot.Pending]).
//
// The language server schedules the query and returns nil, and a
// later snapshot gets the result through [Session.Update]; the check
// command runs the query and returns its result. The function may be
// called concurrently, and must not call [Session.Update].
type HostViewFunc func(loc *workspace.Location, cached *ViewResult) *ViewResult

// New returns a new session with an empty snapshot. hostView, if
// non-nil, provides the results of host views (see [HostViewFunc]);
// without it, the files of host projects get the default project.
func New(hostView HostViewFunc) *Session {
	s := &Session{
		cache:    iface.NewCache(),
		infos:    make(map[*iface.Module]*types.Info),
		printers: make(map[*iface.Module]*types.Printer),
		latest:   make(map[string]*iface.Module),
		lastGood: make(map[string][]byte),
		projects: make(map[[32]byte]*projectResult),
		known:    make(map[string]bool),
		hostView: hostView,
	}
	s.cur = &Snapshot{
		session:  s,
		overlays: make(map[string]*Overlay),
		disk:     make(map[string]*diskFile),
		dirs:     make(map[string]*dirListing),
		memo:     newMemo(),
	}
	return s
}

// Snapshot returns the current snapshot.
func (s *Session) Snapshot() *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

// A Change describes a change to the state of the session.
type Change struct {
	// Overlays to set (non-nil) or remove (nil), by file name.
	Overlays map[string]*Overlay
	// Files changed on disk (created, changed, or deleted).
	Disk []string
	// Directories whose listings changed (see index.go).
	Dirs []string
	// Folders, if non-nil, replaces the workspace folders.
	Folders []string
	// Everything discards everything read from disk.
	Everything bool
	// Registry, if non-nil, replaces the hosts in use.
	Registry *workspace.Registry
	// Views sets the results of host views.
	Views map[ViewKey]*ViewResult
}

// Update makes a new snapshot by applying the change to the current
// one, and returns it.
func (s *Session) Update(c Change) *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cur
	// Requests on the old snapshot may still read files into it.
	old.diskMu.Lock()
	disk := maps.Clone(old.disk)
	dirs := maps.Clone(old.dirs)
	old.diskMu.Unlock()
	next := &Snapshot{
		session:  s,
		overlays: maps.Clone(old.overlays),
		disk:     disk,
		dirs:     dirs,
		folders:  old.folders,
		registry: old.registry,
		views:    old.views,
		memo:     newMemo(),
	}
	if c.Registry != nil {
		next.registry = c.Registry
	}
	if len(c.Views) > 0 {
		next.views = maps.Clone(old.views)
		if next.views == nil {
			next.views = make(map[ViewKey]*ViewResult)
		}
		for k, v := range c.Views {
			next.views[k] = v
		}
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

// Retain drops the cached modules and type information that are not
// used by the latest version of any file: each file's most recently
// loaded module as a root file (in its own context, including those
// loaded by snap), the modules loaded by snap in any context, and
// their dependencies.
func (s *Session) Retain(snap *Snapshot) {
	loaded := snap.memo.modules()
	for _, l := range loaded {
		if l.own {
			s.noteLoaded(l.m)
		}
	}
	s.latestMu.Lock()
	mods := make([]*iface.Module, 0, len(s.latest)+len(loaded))
	for _, m := range s.latest {
		mods = append(mods, m)
	}
	s.latestMu.Unlock()
	for _, l := range loaded {
		mods = append(mods, l.m)
	}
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
		if em, ok := m.Env.Predeclared().(*iface.Module); ok {
			visit(em)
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

// Forget drops the latest modules of files that no longer exist (on
// disk or in the editor), so that the cache does not retain them.
func (s *Session) Forget(names ...string) {
	s.latestMu.Lock()
	defer s.latestMu.Unlock()
	for _, name := range names {
		delete(s.latest, name)
	}
}

// Retained reports whether the session retains a loaded module of
// the named file (see [Session.Forget]). It is for tests.
func (s *Session) Retained(name string) bool {
	s.latestMu.Lock()
	defer s.latestMu.Unlock()
	return s.latest[name] != nil
}

// CachedModules returns the number of modules in the session's cache.
// It is for tests.
func (s *Session) CachedModules() int { return s.cache.Len() }

// DirReads returns the number of directory listings read from disk
// so far (see index.go). It is for tests.
func (s *Session) DirReads() int64 { return s.dirReads.Load() }

// noteLoaded records m as the latest module of its file.
func (s *Session) noteLoaded(m *iface.Module) {
	if m == nil {
		return
	}
	s.latestMu.Lock()
	s.latest[m.Path] = m
	s.latestMu.Unlock()
}

// goodContent returns the last contents of the open file that
// parsed, or nil.
func (s *Session) goodContent(name string) []byte {
	s.goodMu.Lock()
	defer s.goodMu.Unlock()
	return s.lastGood[name]
}

// Info returns the type information of a module (nil if it has no
// type table), computed once per module.
func (s *Snapshot) Info(m *iface.Module) *types.Info { return s.session.info(m) }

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
	stamp   FileStamp // the file's state when it was read
}

// A FileStamp identifies a version of a file on disk: its existence,
// size and modification time.
type FileStamp struct {
	Exists bool
	size   int64
	mod    time.Time
}

// Changed reports whether a file's stamp differs from an earlier one.
func (st FileStamp) Changed(old FileStamp) bool {
	return st.Exists != old.Exists || st.size != old.size || !st.mod.Equal(old.mod)
}

// Stat returns the stamp of the named file (or directory).
func Stat(name string) FileStamp {
	fi, err := os.Stat(name)
	if err != nil {
		return FileStamp{}
	}
	return FileStamp{Exists: true, size: fi.Size(), mod: fi.ModTime()}
}

type projectResult struct {
	proj *workspace.Project
	err  error
}

// A ViewKey identifies the view of a host project: the host's name
// and the project's root directory.
type ViewKey struct{ Host, Root string }

func (k ViewKey) String() string { return k.Host + ":" + k.Root }

// A ViewResult is the outcome of the queries of a host view, as a
// snapshot sees it. It is immutable.
type ViewResult struct {
	Project *workspace.Project // the last good description, or nil
	Err     error              // the error of the last query, or nil
}

// A Snapshot is an immutable view of the state of the session.
type Snapshot struct {
	session  *Session
	overlays map[string]*Overlay
	folders  []string
	registry *workspace.Registry     // the hosts in use (nil: none)
	views    map[ViewKey]*ViewResult // results of host views, by key

	diskMu sync.Mutex
	disk   map[string]*diskFile   // shared with other snapshots: entries are immutable
	dirs   map[string]*dirListing // likewise (see index.go)

	memo *memo
}

// memo memoizes the work of a snapshot.
type memo struct {
	mu       sync.Mutex
	contexts map[string]*loadContext   // by key (see Snapshot.context)
	projects map[string]*projectLookup // by directory
}

// A loadContext holds the modules loaded on behalf of the root files
// of a project, in which they are interpreted (see "Contexts" in the
// package documentation).
type loadContext struct {
	// key identifies the context: the key of the project, or "" for
	// the discovery context, in which each file gets the package of
	// its own project.
	key  string
	proj *workspace.Project // nil for the discovery context

	loader  *iface.Loader
	loads   map[string]*loadOnce // by file name
	repairs map[string]*loadOnce // modules of repaired files (see repair.go)
}

type loadOnce struct {
	once sync.Once
	m    *iface.Module
	err  error
	// own reports that the module was loaded as a root file, in
	// its own context (see Session.latest).
	own bool
}

type projectLookup struct {
	once sync.Once
	loc  *workspace.Location
	proj *workspace.Project
	err  error
	// pending reports that the directory is in a host project whose
	// first query has not finished: proj is the default project.
	pending bool
}

func newMemo() *memo {
	return &memo{
		contexts: make(map[string]*loadContext),
		projects: make(map[string]*projectLookup),
	}
}

// A loadedModule is a module loaded by a snapshot.
type loadedModule struct {
	m   *iface.Module
	own bool // loaded as a root file, in its own context
}

// modules returns the modules loaded by the snapshot, in every
// context.
func (m *memo) modules() []loadedModule {
	m.mu.Lock()
	defer m.mu.Unlock()
	var mods []loadedModule
	for _, c := range m.contexts {
		for _, l := range c.loads {
			if l.m != nil {
				mods = append(mods, loadedModule{l.m, l.own})
			}
		}
	}
	return mods
}

// Folders returns the workspace folders.
func (s *Snapshot) Folders() []string { return s.folders }

// Registry returns the hosts in use, or nil if none were set.
func (s *Snapshot) Registry() *workspace.Registry { return s.registry }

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
		// Stat first: if the file changes while it is read, the
		// stamp is out of date and StaleDisk reports it.
		stamp := Stat(name)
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

// StaleDisk returns the names of the files read from disk that have
// changed since (by size, modification time, or existence).
func (s *Snapshot) StaleDisk() []string {
	s.diskMu.Lock()
	files := maps.Clone(s.disk)
	s.diskMu.Unlock()
	var names []string
	for name, f := range files {
		if Stat(name).Changed(f.stamp) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// Exists reports whether the named file can be read (see
// [Snapshot.ReadFile]).
func (s *Snapshot) Exists(name string) bool {
	_, err := s.ReadFile(name)
	return err == nil
}

// Project returns the project of the named file, found by walking up
// from its directory (see [workspace.Registry.Find]): the project of a
// static description file (starlark.json), or of a host's marker
// file, or the default project of its directory if there is none. If
// the description file is invalid, it returns the default project and
// the error.
//
// For a host project, it returns the description of the snapshot's
// view (the last good one). While the view's first query has not
// finished, or if no query has succeeded, it returns the default
// project of the file's directory (see [Snapshot.Pending]).
//
// A file with no project above it that lies in a package root or
// label directory of a known project (such as generated interface
// files in a cache directory, opened in the editor) belongs to that
// project; see [Snapshot.knownProject].
//
// This is the project of the file as a root file. A file loaded on
// behalf of another file is interpreted in the project of that file
// instead, if it knows the file (see [Snapshot.PackageIn]).
func (s *Snapshot) Project(name string) (*workspace.Project, error) {
	l := s.lookupDir(filepath.Dir(name))
	if l.loc.Kind == workspace.KindDefault {
		if p := s.knownProject(name); p != nil {
			return p, nil
		}
	}
	return l.proj, l.err
}

// Pending reports whether the named file is in a host project whose
// first query has not finished, so that [Snapshot.Project] returns
// the default project for now.
func (s *Snapshot) Pending(name string) bool {
	return s.lookupDir(filepath.Dir(name)).pending
}

// knownProject returns the project of a file that has no description
// file above it, but that lies in a directory of a package of a
// project the session knows: a package root or a label directory
// (see [workspace.Project.PackageOf]). If several apply, it returns
// the first in the order of their keys. It returns nil if none
// applies.
//
// The known projects are those found by walking up from some file or
// workspace folder, in this snapshot or an earlier one (read again
// through this snapshot): static projects, and host projects with a
// description.
//
// Such a file, typically an interface file in a host's cache
// directory, is usually reached by loading it from a file of the
// project, and then interpreted in that project regardless (see
// [Snapshot.PackageIn]); this applies when it is opened directly.
func (s *Snapshot) knownProject(name string) *workspace.Project {
	for _, folder := range s.folders {
		s.ProjectOfDir(folder) // (notes the folder's project, if any)
	}
	s.session.projMu.Lock()
	known := slices.Sorted(maps.Keys(s.session.known))
	s.session.projMu.Unlock()
	for _, path := range known {
		f, err := s.ProjectOfDir(filepath.Dir(path))
		if err == nil && f.File == path && f.PackageOf(name) != nil {
			return f
		}
	}
	return nil
}

// ProjectOfDir returns the project of the files of the directory dir
// (see [Snapshot.Project]), without regard to label directories.
func (s *Snapshot) ProjectOfDir(dir string) (*workspace.Project, error) {
	l := s.lookupDir(dir)
	return l.proj, l.err
}

// lookupDir finds the project of the files of the directory dir, once
// per snapshot: that of the nearest static description file or host
// marker file in dir or an ancestor, or the default project of dir.
func (s *Snapshot) lookupDir(dir string) *projectLookup {
	s.memo.mu.Lock()
	l := s.memo.projects[dir]
	if l == nil {
		l = new(projectLookup)
		s.memo.projects[dir] = l
	}
	s.memo.mu.Unlock()
	l.once.Do(func() {
		l.loc = s.registry.Find(dir, s.Exists)
		switch l.loc.Kind {
		case workspace.KindStatic:
			data, _ := s.ReadFile(l.loc.File)
			l.proj, l.err = s.session.parseProject(l.loc.File, data)
			if l.err == nil {
				s.session.noteKnown(l.loc.File)
			}
		case workspace.KindHost:
			key := ViewKey{l.loc.Host.Name, l.loc.Root}
			r := s.views[key]
			if s.session.hostView != nil {
				if r2 := s.session.hostView(l.loc, r); r == nil {
					r = r2
				}
			}
			if r != nil && r.Project != nil {
				l.proj = r.Project
				s.session.noteKnown(l.loc.File)
			}
			l.pending = r == nil
		}
		if l.proj == nil {
			l.proj = workspace.Default(dir)
		}
	})
	return l
}

// noteKnown records the description or marker file of a project found
// (see [Snapshot.knownProject]).
func (s *Session) noteKnown(file string) {
	s.projMu.Lock()
	s.known[file] = true
	s.projMu.Unlock()
}

func (s *Session) parseProject(name string, data []byte) (*workspace.Project, error) {
	key := sha256.Sum256(append([]byte(name+"\x00"), data...))
	s.projMu.Lock()
	r := s.projects[key]
	s.projMu.Unlock()
	if r == nil {
		p, err := workspace.ParseStatic(name, data)
		r = &projectResult{p, err}
		s.projMu.Lock()
		s.projects[key] = r
		s.projMu.Unlock()
	}
	return r.proj, r.err
}

// Package returns the package of the named file (never nil) as a
// root file, and its project (see [Snapshot.Project]).
func (s *Snapshot) Package(name string) (*workspace.Project, *workspace.Package) {
	proj, _ := s.Project(name)
	if p := proj.PackageOf(name); p != nil {
		return proj, p
	}
	def := workspace.Default(filepath.Dir(name))
	return def, def.Packages[0]
}

// PackageIn returns the package of the named file (never nil) when it
// is loaded on behalf of the root file root, and its project: the
// package that the project of root gives it, if any, or else its
// package as a root file (see [Snapshot.Package]).
func (s *Snapshot) PackageIn(root, name string) (*workspace.Project, *workspace.Package) {
	return s.context(root).pkg(s, name)
}

// pkg returns the package of the named file in the context.
func (c *loadContext) pkg(s *Snapshot, name string) (*workspace.Project, *workspace.Package) {
	if c.proj != nil {
		if p := c.proj.PackageOf(name); p != nil {
			return c.proj, p
		}
	}
	return s.Package(name)
}

// contextKey returns the key of the context of the root file root:
// the key of its project, or "" if it is the default project.
func (s *Snapshot) contextKey(root string) (string, *workspace.Project) {
	proj, _ := s.Project(root)
	if proj.Kind == workspace.KindDefault {
		return "", nil
	}
	return proj.Key, proj
}

// context returns the context of the root file root (see "Contexts"
// in the package documentation).
func (s *Snapshot) context(root string) *loadContext {
	key, proj := s.contextKey(root)
	s.memo.mu.Lock()
	defer s.memo.mu.Unlock()
	c := s.memo.contexts[key]
	if c == nil {
		c = &loadContext{
			key:     key,
			proj:    proj,
			loads:   make(map[string]*loadOnce),
			repairs: make(map[string]*loadOnce),
		}
		c.loader = &iface.Loader{
			Resolve: func(from, module string) (string, error) {
				_, pkg := c.pkg(s, from)
				return pkg.Resolve(from, module)
			},
			ReadFile: s.ReadFile,
			Env: func(name string) (*iface.Env, error) {
				return s.env(c, name)
			},
			Options: func(name string) *syntax.FileOptions {
				_, pkg := c.pkg(s, name)
				return pkg.Options()
			},
			Cache: s.session.cache,
		}
		s.memo.contexts[key] = c
	}
	return c
}

// Loader returns the loader of the files loaded on behalf of the root
// file root (see "Contexts" in the package documentation).
func (s *Snapshot) Loader(root string) *iface.Loader {
	return s.context(root).loader
}

// env returns the predeclared environment of the named file in the
// context.
func (s *Snapshot) env(c *loadContext, name string) (*iface.Env, error) {
	if strings.HasSuffix(name, iface.Ext) {
		// Interface files load what they need.
		return nil, nil
	}
	_, pkg := c.pkg(s, name)
	ifile := pkg.Interface(name)
	if ifile == "" {
		return nil, nil
	}
	m, err := s.load(c, ifile)
	if err != nil {
		return nil, fmt.Errorf("cannot load predeclared environment %s: %v", ifile, err)
	}
	if m.File == nil {
		return nil, fmt.Errorf("cannot load predeclared environment %s: %v", ifile, m.Err())
	}
	return iface.NewEnv(m), nil
}

// Load returns the module of the named file as a root file, loading
// it once per snapshot.
func (s *Snapshot) Load(name string) (*iface.Module, error) {
	return s.LoadIn(name, name)
}

// LoadIn returns the module of the named file loaded on behalf of the
// root file root (see "Contexts" in the package documentation),
// loading it once per snapshot.
func (s *Snapshot) LoadIn(root, name string) (*iface.Module, error) {
	l := s.loadEntry(s.context(root), name)
	if root == name {
		// The module of a root file in its own context.
		s.memo.mu.Lock()
		own := l.own
		l.own = true
		s.memo.mu.Unlock()
		if !own {
			s.session.noteLoaded(l.m)
		}
	}
	return l.m, l.err
}

// load returns the module of the named file loaded in the context,
// loading it once per snapshot.
func (s *Snapshot) load(c *loadContext, name string) (*iface.Module, error) {
	l := s.loadEntry(c, name)
	return l.m, l.err
}

func (s *Snapshot) loadEntry(c *loadContext, name string) *loadOnce {
	s.memo.mu.Lock()
	l := c.loads[name]
	if l == nil {
		l = new(loadOnce)
		c.loads[name] = l
	}
	s.memo.mu.Unlock()
	l.once.Do(func() {
		m, err := s.loadModule(c, name)
		// memo.modules reads l.m under the lock.
		s.memo.mu.Lock()
		l.m, l.err = m, err
		s.memo.mu.Unlock()
		if o := s.overlays[name]; o != nil && m != nil && m.File != nil {
			s.session.goodMu.Lock()
			s.session.lastGood[name] = o.Content
			s.session.goodMu.Unlock()
		}
	})
	return l
}

// loadModule loads the named file in the context.
func (s *Snapshot) loadModule(c *loadContext, name string) (m *iface.Module, err error) {
	defer func() {
		// A bug in the checker must not bring down the server.
		if r := recover(); r != nil {
			m, err = nil, fmt.Errorf("internal error loading %s: %v", name, r)
		}
	}()
	return c.loader.Load(name)
}

// Module returns the module of the named file as a root file, for
// analysis: the module of its repaired version if it is open and does
// not parse (see repair.go). The second result reports whether it was
// repaired.
func (s *Snapshot) Module(name string) (*iface.Module, bool, error) {
	return s.ModuleIn(name, name)
}

// ModuleIn is like [Snapshot.Module], for the named file loaded on
// behalf of the root file root (see [Snapshot.LoadIn]).
func (s *Snapshot) ModuleIn(root, name string) (*iface.Module, bool, error) {
	c := s.context(root)
	m, err := s.LoadIn(root, name)
	if err != nil || m.File != nil {
		return m, false, err
	}
	o := s.overlays[name]
	if o == nil {
		return m, false, nil
	}
	s.memo.mu.Lock()
	l := c.repairs[name]
	if l == nil {
		l = new(loadOnce)
		c.repairs[name] = l
	}
	s.memo.mu.Unlock()
	l.once.Do(func() {
		_, pkg := c.pkg(s, name)
		if v := s.repairWith(name, o.Content, -1, pkg.Options()); v != nil {
			l.m, l.err = s.loadContent(c, name, v)
		}
	})
	if l.err != nil || l.m == nil || l.m.File == nil {
		return m, false, nil
	}
	return l.m, true, nil
}

// LoadContent returns the module of the named file, as a root file,
// with the specified contents instead of its own, for example to
// analyze an edited copy of a file. The result is not memoized.
func (s *Snapshot) LoadContent(name string, content []byte) (m *iface.Module, err error) {
	return s.loadContent(s.context(name), name, content)
}

func (s *Snapshot) loadContent(c *loadContext, name string, content []byte) (m *iface.Module, err error) {
	defer func() {
		if r := recover(); r != nil {
			m, err = nil, fmt.Errorf("internal error loading %s: %v", name, r)
		}
	}()
	base := c.loader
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
