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

	"go.starlark.net/lsp/host"
	"go.starlark.net/lsp/project"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
	"go.starlark.net/types/jsonschema"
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

	// schemas parses schema sources and memoizes schema-backed
	// modules (see context.go).
	schemas *jsonschema.Cache
	// virtual holds the latest schema-backed module of each of
	// their (virtual) interface files, for links.
	virtual sync.Map // file name => *jsonschema.Module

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
		schemas:  jsonschema.NewCache(),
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
	// HostConfig, if non-nil, replaces the host configuration, and
	// discards the hosts' answers.
	HostConfig *host.Config
	// Hosts sets (or, if nil, removes) hosts' answers, by the
	// directory of the marker.
	Hosts map[string]*hostAnswer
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
		session:    s,
		id:         old.id + 1,
		overlays:   maps.Clone(old.overlays),
		disk:       disk,
		dirs:       dirs,
		folders:    old.folders,
		hostConfig: old.hostConfig,
		hosts:      maps.Clone(old.hosts),
		memo:       newMemo(),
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
	if c.HostConfig != nil {
		next.hostConfig = c.HostConfig
		next.hosts = nil
	}
	for dir, h := range c.Hosts {
		if next.hosts == nil {
			next.hosts = make(map[string]*hostAnswer)
		}
		if h == nil {
			delete(next.hosts, dir)
		} else {
			next.hosts[dir] = h
		}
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

	// hostConfig says how to ask hosts (see package lsp/host), and
	// hosts holds their answers, by the directory of the marker.
	hostConfig *host.Config
	hosts      map[string]*hostAnswer

	diskMu sync.Mutex
	disk   map[string]*diskFile   // shared with other snapshots: entries are immutable
	dirs   map[string]*dirListing // likewise (see index.go)

	memo *memo
}

// A hostAnswer is a host's answer for the directory of a marker. It is
// immutable.
type hostAnswer struct {
	dir    string
	answer *host.Answer  // nil if no query has succeeded
	proj   *project.File // the package model of answer, or nil
	data   []byte        // the answer, as JSON, to detect changes
}

// memo memoizes the work of a snapshot.
type memo struct {
	mu       sync.Mutex
	loaders  map[string]*ctxLoader     // by context (see context.go)
	repairs  map[string]*loadOnce      // modules of repaired files (see repair.go)
	projects map[string]*projectLookup // by directory
	markers  map[string]string         // directory => directory of its marker, or ""
	defaults map[string]*project.File  // default projects, by directory
	schemas  map[string]*schemaOnce    // schema-backed modules, by file name
	// loadedBy maps a file name, without its extension, to the
	// context of the first file that loaded it (see context.go).
	loadedBy map[string]loadCtx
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
		loaders:  make(map[string]*ctxLoader),
		repairs:  make(map[string]*loadOnce),
		projects: make(map[string]*projectLookup),
		markers:  make(map[string]string),
		defaults: make(map[string]*project.File),
		schemas:  make(map[string]*schemaOnce),
		loadedBy: make(map[string]loadCtx),
	}
}

func (m *memo) modules() []*iface.Module {
	m.mu.Lock()
	loaders := make([]*ctxLoader, 0, len(m.loaders))
	for _, l := range m.loaders {
		loaders = append(loaders, l)
	}
	m.mu.Unlock()
	var mods []*iface.Module
	for _, cl := range loaders {
		cl.mu.Lock()
		for _, l := range cl.loads {
			if l.m != nil {
				mods = append(mods, l.m)
			}
		}
		cl.mu.Unlock()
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
// with later snapshots until the file changes). The interface file of
// a schema-backed module is computed from its schemas.
func (s *snapshot) ReadFile(name string) ([]byte, error) {
	if o := s.overlays[name]; o != nil {
		return o.Content, nil
	}
	if m, err, ok := s.schemaModule(name); ok {
		if err != nil {
			return nil, err
		}
		return m.Source, nil
	}
	return s.readDisk(name)
}

// readDisk returns the contents of the named file on disk, read once
// per snapshot.
func (s *snapshot) readDisk(name string) ([]byte, error) {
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

// Project returns the project of the named file:
//
//   - the host's answer for the nearest marker above it (see
//     package lsp/host), if there is one;
//   - else the project file found by walking up from its directory;
//   - else, for a file outside every package root but in a directory
//     of a package of a known project (such as host interface files
//     in a cache directory), that project (see [snapshot.labelProject]);
//   - else the default project of its directory.
//
// If the project file is invalid, it returns the default project and
// the error.
func (s *snapshot) Project(name string) (*project.File, error) {
	if h := s.hostOf(name); h != nil {
		if h.proj != nil {
			return h.proj, nil
		}
		// The host has not answered: the defaults.
		return s.defaultProject(filepath.Dir(name)), nil
	}
	f, err := s.projectOfDir(filepath.Dir(name))
	if f.Path == "" && err == nil {
		if p := s.labelProject(name); p != nil {
			return p, nil
		}
	}
	return f, err
}

// defaultProject returns the default project of a directory, the same
// one throughout the snapshot.
func (s *snapshot) defaultProject(dir string) *project.File {
	s.memo.mu.Lock()
	defer s.memo.mu.Unlock()
	f := s.memo.defaults[dir]
	if f == nil {
		f = project.Default(dir)
		s.memo.defaults[dir] = f
	}
	return f
}

// markerDir returns the directory of the host marker nearest to dir
// (see [host.Config.FindMarker]), walking up no further than the
// workspace folder that contains dir, or "".
func (s *snapshot) markerDir(dir string) string {
	if !s.hostConfig.Enabled() {
		return ""
	}
	s.memo.mu.Lock()
	d, ok := s.memo.markers[dir]
	s.memo.mu.Unlock()
	if ok {
		return d
	}
	stop := ""
	for _, f := range s.folders {
		if within(dir, f) && len(f) > len(stop) {
			stop = f
		}
	}
	d = s.hostConfig.FindMarker(dir, stop, func(name string) bool { return statFile(name).exists })
	s.memo.mu.Lock()
	s.memo.markers[dir] = d
	s.memo.mu.Unlock()
	return d
}

// hostOf returns the host's answer for the marker nearest to the
// named file, or nil if there is no marker. Its proj is nil if the
// host has not answered.
func (s *snapshot) hostOf(name string) *hostAnswer {
	// The interface file of a schema-backed module belongs to its
	// answer.
	for _, h := range s.hosts {
		if h.proj != nil {
			if _, ok := h.proj.SchemaModule(name); ok {
				return h
			}
		}
	}
	d := s.markerDir(filepath.Dir(name))
	if d == "" {
		return nil
	}
	if h := s.hosts[d]; h != nil {
		return h
	}
	return &hostAnswer{dir: d}
}

// hostPending reports whether the named file has a marker whose host
// has not answered yet.
func (s *snapshot) hostPending(name string) bool {
	d := s.markerDir(filepath.Dir(name))
	return d != "" && s.hosts[d] == nil
}

// answers returns the host answers of the snapshot, by marker
// directory, in order.
func (s *snapshot) answers() []*hostAnswer {
	var out []*hostAnswer
	for _, d := range slices.Sorted(maps.Keys(s.hosts)) {
		if h := s.hosts[d]; h.proj != nil {
			out = append(out, h)
		}
	}
	return out
}

// labelProject returns the project of a file that has no marker or
// project file above it, but that lies in a directory of a package of
// a project the session knows: a package root, a label directory, or
// the directory of a predeclared environment (see
// [project.File.PackageOf]). This is how files outside every package
// root (dependency directories, host interface directories) belong to
// the package that loaded them. It prefers the project of a file that
// loaded it, then the host answers in order of their directories,
// then the known project files in order of their names. It returns
// nil if no project applies.
func (s *snapshot) labelProject(name string) *project.File {
	s.memo.mu.Lock()
	hint, ok := s.memo.loadedBy[trimStarlarkExt(name)]
	s.memo.mu.Unlock()
	if ok {
		return hint.proj
	}
	for _, h := range s.answers() {
		if ownsFile(h.proj, name) {
			return h.proj
		}
	}
	try := func(path string) *project.File {
		f, err := s.projectOfDir(filepath.Dir(path))
		if err == nil && f.Path == path && ownsFile(f, name) {
			return f
		}
		return nil
	}
	for _, folder := range s.folders {
		s.projectOfDir(folder) // (notes the folder's project, if any)
	}
	s.session.projMu.Lock()
	known := slices.Sorted(maps.Keys(s.session.known))
	s.session.projMu.Unlock()
	for _, path := range known {
		if f := try(path); f != nil {
			return f
		}
	}
	return nil
}

// ownsFile reports whether a file is in a package root or label
// directory of the project, or in the directory of one of its
// predeclared environments.
func ownsFile(f *project.File, name string) bool {
	if f.PackageOf(name) != nil {
		return true
	}
	return envPackage(f, name) != nil
}

// envPackage returns the first package of the project with a
// predeclared environment in the directory of the named file, or nil.
func envPackage(f *project.File, name string) *project.Package {
	for _, p := range f.Packages {
		for _, e := range p.Predeclared {
			if within(name, filepath.Dir(e.Interface)) {
				return p
			}
		}
	}
	return nil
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
			l.file = s.defaultProject(dir)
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

// Package returns the project and the package of the named file
// (never nil).
func (s *snapshot) Package(name string) (*project.File, *project.Package) {
	cl := s.loaderFor(s.topCtx(name))
	pkg, _ := cl.packageOf(name)
	return cl.ctx.proj, pkg
}

// Loader returns the loader of the named file: the loader of its
// context (see context.go).
func (s *snapshot) Loader(name string) *iface.Loader {
	return s.loaderFor(s.topCtx(name)).l
}

// Load returns the module of the named file, loading it once per
// snapshot, in its context (see context.go).
func (s *snapshot) Load(name string) (*iface.Module, error) {
	return s.loaderFor(s.topCtx(name)).load(name)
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
	base := s.Loader(name)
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
