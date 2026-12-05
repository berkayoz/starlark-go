// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package iface

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// A Loader loads interface files and Starlark source files as
// [Module] values, statically: it parses, resolves, and type-checks
// them, and their dependencies through load statements, but executes
// nothing. Results are cached by content (see [Cache]).
//
// A Loader must not be modified after its first use. Its methods may
// be called concurrently.
type Loader struct {
	// Resolve returns the file name of the module named by a load
	// statement of the file from. The loader then looks for the
	// module's file as follows, preferring interface files, as Python
	// type checkers prefer .pyi files to .py files:
	//
	//   - x.stari: just x.stari;
	//   - x.star: x.stari if it exists, else x.star;
	//   - x, without an extension: x.stari, else x.star, else x.
	//
	// An error is reported at the load statement.
	Resolve func(from, module string) (string, error)

	// ReadFile returns the contents of the named file. If nil,
	// os.ReadFile is used. Its errors that satisfy
	// errors.Is(err, fs.ErrNotExist) mean that the file does not
	// exist. A language server provides the contents of files open in
	// the editor this way.
	ReadFile func(name string) ([]byte, error)

	// Env returns the predeclared environment of the named file. If
	// Env is nil or returns nil, only the universal names are
	// predeclared. It typically returns [NewEnv] of a module loaded
	// from an interface file by this loader.
	Env func(name string) (*Env, error)

	// Options returns the file options of the named Starlark source
	// file. (Interface files always use [FileOptions].) If nil, the
	// options are [DefaultOptions].
	Options func(name string) *syntax.FileOptions

	// Strict causes a load statement to fail if the loaded module
	// has any errors. Otherwise a module with type errors may be
	// loaded, and only one that cannot be parsed or resolved fails.
	Strict bool

	// Cache holds the loaded modules. If nil, the loader uses a
	// private cache.
	Cache *Cache

	once  sync.Once
	cache *Cache
}

// DefaultOptions returns the default file options of Starlark source
// files loaded by a [Loader]: the type syntax, with static checking of
// annotated code.
func DefaultOptions() *syntax.FileOptions {
	return &syntax.FileOptions{TypeSyntax: true, StaticTypeCheck: true}
}

func (l *Loader) getCache() *Cache {
	l.once.Do(func() {
		l.cache = l.Cache
		if l.cache == nil {
			l.cache = NewCache()
		}
	})
	return l.cache
}

func (l *Loader) readFile(name string) ([]byte, error) {
	if l.ReadFile != nil {
		return l.ReadFile(name)
	}
	return os.ReadFile(name)
}

func (l *Loader) options(name string) *syntax.FileOptions {
	if strings.HasSuffix(name, Ext) {
		return FileOptions()
	}
	if l.Options != nil {
		if opts := l.Options(name); opts != nil {
			return opts
		}
	}
	return DefaultOptions()
}

// Candidates returns the file names that the loader tries, in order,
// for the result of [Loader.Resolve]; see that field.
func Candidates(name string) []string {
	switch filepath.Ext(name) {
	case Ext:
		return []string{name}
	case ".star":
		return []string{name + "i", name}
	case "":
		return []string{name + Ext, name + ".star", name}
	}
	return []string{name}
}

// Load loads the named file (an interface file if its name ends with
// [Ext]), and its dependencies. It returns an error only if the file
// cannot be read; other errors are recorded in the module (see
// [Module.Errors]).
func (l *Loader) Load(name string) (*Module, error) {
	return l.load(name, nil)
}

// For returns a [types.Loader] for the load statements of the named
// file, for use by [Check] or [starlark.FileProgramLoader].
func (l *Loader) For(from string) types.Loader {
	return func(module string) (types.LoadableModule, error) {
		res := l.loadModule(from, module, nil)
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Module, nil
	}
}

// A loadStack is the stack of files being loaded, for cycle detection.
type loadStack struct {
	name string
	next *loadStack
}

func (s *loadStack) contains(name string) bool {
	for ; s != nil; s = s.next {
		if s.name == name {
			return true
		}
	}
	return false
}

func (s *loadStack) cycle(name string) string {
	var names []string
	for ; s != nil; s = s.next {
		names = append(names, filepath.Base(s.name))
		if s.name == name {
			break
		}
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	return strings.Join(append(names, filepath.Base(name)), " -> ")
}

// loadModule resolves and loads the module of a load statement.
func (l *Loader) loadModule(from, module string, stack *loadStack) *LoadResult {
	res := new(LoadResult)
	if l.Resolve == nil {
		res.Err = fmt.Errorf("cannot load %s: no resolver", module)
		return res
	}
	name, err := l.Resolve(from, module)
	if err != nil {
		res.Err = err
		return res
	}
	var content []byte
	for _, cand := range Candidates(name) {
		content, err = l.readFile(cand)
		if err == nil {
			name = cand
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			res.Err = fmt.Errorf("cannot load %s: %v", module, err)
			return res
		}
	}
	if err != nil {
		res.Err = fmt.Errorf("cannot load %s: file not found", module)
		return res
	}
	res.Path = name
	if stack.contains(name) {
		res.Err = fmt.Errorf("cannot load %s: %w", module, cycleError(stack.cycle(name)))
		return res
	}
	m := l.loadContent(name, content, stack)
	res.Module = m
	if m.File == nil || m.unresolved || l.Strict && len(m.errors) > 0 {
		res.Err = fmt.Errorf("cannot load %s: %v", module, m.Err())
	}
	// A module in a cycle is incomplete.
	for _, dep := range m.Loads {
		var cycle cycleError
		if errors.As(dep.Err, &cycle) {
			res.Err = fmt.Errorf("cannot load %s: %w", module, cycle)
			break
		}
	}
	return res
}

// A cycleError reports a cycle of load statements.
type cycleError string

func (e cycleError) Error() string { return "cycle in load graph: " + string(e) }

func (l *Loader) load(name string, stack *loadStack) (*Module, error) {
	content, err := l.readFile(name)
	if err != nil {
		return nil, err
	}
	return l.loadContent(name, content, stack), nil
}

// loadContent returns the module for the specified file contents,
// from the cache if possible.
func (l *Loader) loadContent(name string, content []byte, stack *loadStack) *Module {
	cache := l.getCache()
	stack = &loadStack{name, stack}
	opts := l.options(name)

	// The key of the module depends on its file name (which appears
	// in positions), its contents, its options, its environment (or
	// the error loading it), and the keys of its dependencies, or the
	// errors resolving them.
	h := sha256.New()
	fmt.Fprintf(h, "%q\n%x\n%s\n", name, sha256.Sum256(content), optionsKey(opts))

	// Find the module names of the load statements, from the cache
	// if possible, to avoid parsing the file when the module is
	// cached.
	fileKey := fmt.Sprintf("%x", h.Sum(nil))
	f, parseErr, loads := cache.parse(fileKey, name, content, opts)

	var env *Env
	var envErr error
	if l.Env != nil {
		env, envErr = l.Env(name)
	}
	if env != nil {
		fmt.Fprintf(h, "env %s\n", env.key)
	}
	if envErr != nil {
		// The error is reported in the module, so loaders whose
		// environments differ only by an error must not share it.
		fmt.Fprintf(h, "env error %q\n", envErr)
	}
	results := make([]*LoadResult, len(loads))
	for i, module := range loads {
		res := l.loadModule(name, module, stack)
		results[i] = res
		switch {
		case res.Module != nil:
			fmt.Fprintf(h, "load %q %s\n", module, res.Module.Key)
		default:
			fmt.Fprintf(h, "load %q error %q\n", module, res.Err)
		}
	}
	key := hex.EncodeToString(h.Sum(nil))
	if m := cache.get(key); m != nil {
		return m
	}

	if f == nil && parseErr == nil {
		// The parse result was cached; parse again (resolving
		// mutates the tree, so it cannot be shared).
		f, parseErr = opts.Parse(name, content, syntax.RetainComments)
	}
	var errs []Error
	if envErr != nil {
		errs = append(errs, Error{syntax.MakePosition(&name, 1, 1), envErr.Error()})
	}
	if parseErr != nil {
		errs = appendErrors(errs, parseErr, syntax.MakePosition(&name, 1, 1))
		m := newModule(name, nil, nil, env)
		m.Key, m.errors = key, errs
		return cache.put(key, m)
	}

	// The loader for the file's load statements, which were loaded above.
	byStmt := make(map[*syntax.LoadStmt]*LoadResult)
	i := 0
	for _, stmt := range f.Stmts {
		if load, ok := stmt.(*syntax.LoadStmt); ok {
			results[i].Stmt = load
			byStmt[load] = results[i]
			i++
		}
	}
	next := 0
	loader := func(module string) (types.LoadableModule, error) {
		// Tag calls the loader once per load statement, in order.
		res := results[next]
		next++
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Module, nil
	}
	table, checkErrs, unresolved := check(f, env, loader)
	errs = append(errs, checkErrs...)
	if table == nil && !unresolved {
		// Types are not resolved, so the loader was not called:
		// report load errors here.
		for _, res := range results {
			if res.Err != nil {
				errs = append(errs, Error{res.Stmt.Load, res.Err.Error()})
			}
		}
	}
	m := newModule(name, f, table, env)
	m.Key, m.Loads, m.errors, m.unresolved = key, results, errs, unresolved
	return cache.put(key, m)
}

// optionsKey returns a string that identifies the file options.
func optionsKey(opts *syntax.FileOptions) string {
	return fmt.Sprintf("%+v", *opts)
}

// loadNames returns the module names of the load statements of a file.
func loadNames(f *syntax.File) []string {
	var names []string
	for _, stmt := range f.Stmts {
		if load, ok := stmt.(*syntax.LoadStmt); ok {
			names = append(names, load.ModuleName())
		}
	}
	return names
}

// A Cache holds loaded modules, keyed by their contents and those of
// their dependencies, so that a module is parsed and checked again
// only when it or one of its dependencies changes. A Cache may be
// shared by several loaders, and used concurrently.
//
// Because types such as records are compared by identity, all the
// modules that refer to a given version of a module must use the
// same [Module], so a program should share one cache among all the
// loaders whose modules are used together.
type Cache struct {
	mu      sync.Mutex
	modules map[string]*Module // by module key
	files   map[string]*parsed // by file key
}

// A parsed records the load statements of a file version.
type parsed struct {
	loads []string
	err   error
}

// NewCache returns a new, empty cache.
func NewCache() *Cache {
	return &Cache{
		modules: make(map[string]*Module),
		files:   make(map[string]*parsed),
	}
}

// parse returns the load statements of the file with the specified
// key and contents. If it parses the file, it also returns the syntax
// tree, or the error.
func (c *Cache) parse(key, name string, content []byte, opts *syntax.FileOptions) (*syntax.File, error, []string) {
	c.mu.Lock()
	p := c.files[key]
	c.mu.Unlock()
	if p != nil {
		return nil, p.err, p.loads
	}
	f, err := opts.Parse(name, content, syntax.RetainComments)
	p = &parsed{err: err}
	if err == nil {
		p.loads = loadNames(f)
	}
	c.mu.Lock()
	c.files[key] = p
	c.mu.Unlock()
	return f, err, p.loads
}

func (c *Cache) get(key string) *Module {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.modules[key]
}

// put adds the module to the cache, unless another module of the same
// key was added concurrently, in which case it returns that one.
func (c *Cache) put(key string, m *Module) *Module {
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev := c.modules[key]; prev != nil {
		return prev
	}
	c.modules[key] = m
	return m
}

// Len returns the number of modules in the cache.
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.modules)
}

// Retain removes from the cache every module not
// reachable through load statements from the specified modules, so
// that a long-running program, such as a language server, can drop
// old versions of files.
func (c *Cache) Retain(roots ...*Module) {
	keep := make(map[string]bool)
	var visit func(m *Module)
	visit = func(m *Module) {
		if m == nil || keep[m.Key] {
			return
		}
		keep[m.Key] = true
		for _, res := range m.Loads {
			visit(res.Module)
		}
		if m.Env != nil {
			if pm, ok := m.Env.predeclared.(*Module); ok {
				visit(pm)
			}
		}
	}
	for _, m := range roots {
		visit(m)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.modules {
		if !keep[key] {
			delete(c.modules, key)
		}
	}
	// The load statements of parsed files are cheap to recompute.
	c.files = make(map[string]*parsed)
}
