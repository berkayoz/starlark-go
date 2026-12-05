// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Load contexts.
//
// A file in a package root resolves its loads with the labels of its
// package. A file outside every package root (a host interface file,
// a dependency, a predeclared environment shipped by the host)
// resolves them with the labels of the package that loaded it. So
// one shipped environment env.stari that does load("@values",
// "Values") gives each package its own Values: environments, and the
// files outside roots that they load, are instantiated per package.
//
// The snapshot keeps one loader per context, a package of a project.
// In a context, a file outside every root belongs to the package of
// the first file that loaded it (see ctxLoader.via), or else to the
// context's package; the interface file of a predeclared environment
// is loaded in the context of the package whose file uses it. Modules
// are cached by content and dependencies (iface.Cache), so the
// contexts share every module whose loads resolve alike.

import (
	"bytes"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"go.starlark.net/lsp/project"
	"go.starlark.net/syntax"
	"go.starlark.net/types/iface"
	"go.starlark.net/types/jsonschema"
)

// A loadCtx is a context in which files are loaded: a package of a
// project (one of proj.Packages).
type loadCtx struct {
	proj *project.Project
	pkg  *project.Package
}

func (c loadCtx) key() string { return fmt.Sprintf("%p/%p", c.proj, c.pkg) }

// A ctxLoader loads files in a context.
type ctxLoader struct {
	s   *snapshot
	ctx loadCtx
	l   *iface.Loader

	mu    sync.Mutex
	loads map[string]*loadOnce
	// via maps a file outside every package root, without its
	// extension, to the package of the first file that loaded it.
	via map[string]*project.Package
}

// topCtx returns the context of a file opened or analyzed for itself:
// its package, if it is in a package root; or else the context of the
// first file that loaded it; or else the package that maps a label
// directory containing it, or whose predeclared environment is beside
// it.
func (s *snapshot) topCtx(name string) loadCtx {
	proj := s.Project(name)
	if p := proj.RootPackage(name); p != nil {
		return loadCtx{proj, p}
	}
	s.memo.mu.Lock()
	hint, ok := s.memo.loadedBy[trimStarlarkExt(name)]
	s.memo.mu.Unlock()
	if ok && hint.proj == proj {
		return hint
	}
	if _, ok := proj.SchemaModule(name); ok && len(proj.Packages) > 0 {
		return loadCtx{proj, proj.Packages[0]}
	}
	if p := proj.LabelPackage(name); p != nil {
		return loadCtx{proj, p}
	}
	if p := envPackage(proj, name); p != nil {
		return loadCtx{proj, p}
	}
	if len(proj.Packages) > 0 {
		return loadCtx{proj, proj.Packages[0]}
	}
	def := s.defaultProject(filepath.Dir(name))
	return loadCtx{def, def.Packages[0]}
}

// loaderFor returns the loader of a context, the same one throughout
// the snapshot.
func (s *snapshot) loaderFor(c loadCtx) *ctxLoader {
	key := c.key()
	s.memo.mu.Lock()
	defer s.memo.mu.Unlock()
	if cl := s.memo.loaders[key]; cl != nil {
		return cl
	}
	cl := &ctxLoader{s: s, ctx: c, loads: make(map[string]*loadOnce), via: make(map[string]*project.Package)}
	cl.l = &iface.Loader{
		Resolve:  cl.resolve,
		ReadFile: s.ReadFile,
		Env:      cl.env,
		Options: func(name string) *syntax.FileOptions {
			pkg, _ := cl.packageOf(name)
			return pkg.Options()
		},
		Cache: s.session.cache,
	}
	s.memo.loaders[key] = cl
	return cl
}

// packageOf returns the package of the named file in the context, and
// the package of the project that it derives from (see
// [project.Package.Outside]).
func (cl *ctxLoader) packageOf(name string) (view, origin *project.Package) {
	proj := cl.ctx.proj
	if p := proj.RootPackage(name); p != nil {
		if _, ok := proj.SchemaModule(name); !ok {
			return p, p
		}
	}
	origin = cl.ctx.pkg
	cl.mu.Lock()
	if p := cl.via[trimStarlarkExt(name)]; p != nil {
		origin = p
	}
	cl.mu.Unlock()
	if _, ok := proj.SchemaModule(name); ok {
		// A schema-backed module resolves the labels of its
		// vendor keywords as the package that loads it.
		return origin, origin
	}
	return origin.Outside(name), origin
}

func (cl *ctxLoader) resolve(from, module string) (string, error) {
	pkg, origin := cl.packageOf(from)
	name, err := pkg.Resolve(from, module)
	if err != nil {
		return "", err
	}
	if outsideRoots(cl.ctx.proj, name) {
		cl.noteVia(name, origin)
	}
	return name, nil
}

// env returns the predeclared environment of the named file, loaded
// in the context of its package.
func (cl *ctxLoader) env(name string) (*iface.Env, error) {
	if strings.HasSuffix(name, iface.Ext) {
		// Interface files load what they need.
		return nil, nil
	}
	pkg, _ := cl.packageOf(name)
	ifile := pkg.Interface(name)
	if ifile == "" {
		return nil, nil
	}
	m, err := cl.s.loaderFor(loadCtx{cl.ctx.proj, pkg}).load(ifile)
	if err != nil {
		return nil, fmt.Errorf("cannot load predeclared environment %s: %v", ifile, err)
	}
	if m.File == nil {
		return nil, fmt.Errorf("cannot load predeclared environment %s: %v", ifile, m.Err())
	}
	return iface.NewEnv(m), nil
}

// load returns the module of the named file in the context, loading
// it once.
func (cl *ctxLoader) load(name string) (*iface.Module, error) {
	s := cl.s
	cl.mu.Lock()
	l := cl.loads[name]
	if l == nil {
		l = new(loadOnce)
		cl.loads[name] = l
	}
	cl.mu.Unlock()
	l.once.Do(func() {
		m, err := cl.loadModule(name)
		// memo.modules reads l.m under the lock.
		cl.mu.Lock()
		l.m, l.err = m, err
		cl.mu.Unlock()
		s.session.noteLoaded(m)
		if o := s.overlays[name]; o != nil && m != nil && m.File != nil {
			s.session.goodMu.Lock()
			s.session.lastGood[name] = o.Content
			s.session.goodMu.Unlock()
		}
	})
	return l.m, l.err
}

func (cl *ctxLoader) loadModule(name string) (m *iface.Module, err error) {
	defer func() {
		// A bug in the checker must not bring down the server.
		if r := recover(); r != nil {
			m, err = nil, fmt.Errorf("internal error loading %s: %v", name, r)
		}
	}()
	return cl.l.Load(name)
}

// LoadFrom returns the module of the named file loaded by the file
// from: in the context of from.
func (s *snapshot) LoadFrom(from, name string) (*iface.Module, error) {
	cl := s.loaderFor(s.topCtx(from))
	if outsideRoots(cl.ctx.proj, name) {
		_, origin := cl.packageOf(from)
		cl.noteVia(name, origin)
	}
	return cl.load(name)
}

// outsideRoots reports whether a file is outside every package root
// of a project; the interface file of a schema-backed module is.
func outsideRoots(proj *project.Project, name string) bool {
	if _, ok := proj.SchemaModule(name); ok {
		return true
	}
	return proj.RootPackage(name) == nil
}

// noteVia records that a file of the package origin loads the named
// file, outside every package root, unless another did first.
func (cl *ctxLoader) noteVia(name string, origin *project.Package) {
	key := trimStarlarkExt(name)
	cl.mu.Lock()
	if _, ok := cl.via[key]; !ok {
		cl.via[key] = origin
	}
	cl.mu.Unlock()
	cl.s.memo.mu.Lock()
	if _, ok := cl.s.memo.loadedBy[key]; !ok {
		cl.s.memo.loadedBy[key] = loadCtx{cl.ctx.proj, origin}
	}
	cl.s.memo.mu.Unlock()
}

// Schema-backed modules.

type schemaOnce struct {
	once sync.Once
	mod  *jsonschema.Module
	err  error
}

// schemaModule returns the schema-backed module whose (virtual)
// interface file is the named file, computed once per snapshot from
// its schemas. The last result reports whether the file is such a
// module.
func (s *snapshot) schemaModule(name string) (*jsonschema.Module, error, bool) {
	var h *hostAnswer
	var module string
	for _, a := range s.hosts {
		if a.proj == nil {
			continue
		}
		if m, ok := a.proj.SchemaModule(name); ok {
			h, module = a, m
			break
		}
	}
	if h == nil {
		return nil, nil, false
	}
	if h.answer.Schemas == nil || h.answer.Schemas.Modules[module] == nil {
		return nil, fmt.Errorf("no schema module %q: %w", module, fs.ErrNotExist), true
	}
	s.memo.mu.Lock()
	o := s.memo.schemas[name]
	if o == nil {
		o = new(schemaOnce)
		s.memo.schemas[name] = o
	}
	s.memo.mu.Unlock()
	o.once.Do(func() {
		o.mod, o.err = h.answer.Module(module, name, s.session.schemas, s.ReadFile)
		if o.mod != nil {
			s.session.virtual.Store(name, o.mod)
		}
	})
	return o.mod, o.err, true
}

// schemaFileLocation returns the location of the first declaration of
// a schema-backed module, computing it if necessary.
func (s *snapshot) schemaFileLocation(name string) (jsonschema.Location, bool) {
	if _, err, ok := s.schemaModule(name); !ok || err != nil {
		return jsonschema.Location{}, false
	}
	return s.session.schemaLocation(name, 1)
}

// schemaLocation returns the schema location of a line of the
// interface file of a schema-backed module.
func (s *lspSession) schemaLocation(name string, line int) (jsonschema.Location, bool) {
	v, ok := s.virtual.Load(name)
	if !ok {
		return jsonschema.Location{}, false
	}
	// A line without a declaration (the module docstring, a load,
	// a blank line) means the next declaration.
	m := v.(*jsonschema.Module)
	n := bytes.Count(m.Source, []byte("\n"))
	for l := max(line, 1); l <= n; l++ {
		if loc, ok := m.Location(l); ok {
			return loc, true
		}
	}
	return jsonschema.Location{}, true
}

// moduleName returns the name to show for the file of a module: its
// base name, or, for a schema-backed module, that of its schema.
func (a *analysis) moduleName(name string) string {
	if loc, ok := a.snap.session.schemaLocation(name, 1); ok && loc.File != "" {
		return filepath.Base(loc.File)
	}
	return filepath.Base(name)
}
