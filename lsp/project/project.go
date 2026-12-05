// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package project reads starlark-project.json, the project file of
// the Starlark language server, which says how the load labels of a
// set of Starlark files resolve, which interface files declare their
// predeclared names, and which dialect they use. See doc/lsp.md for
// its documentation, and starlark-project.schema.json in this
// directory for its JSON Schema.
//
// A program that embeds Starlark writes a project file for its users'
// files (or lets them write one); the server and its check command
// read it. The same types can be used to write one from Go.
package project // import "go.starlark.net/lsp/project"

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.starlark.net/syntax"
)

// FileName is the name of a project file.
const FileName = "starlark-project.json"

// Version is the current version of the project file format.
const Version = 1

// A File is a project file.
type File struct {
	// Version is the format version; it must be 1.
	Version int `json:"version"`
	// Packages are the packages of the project: separate label
	// namespaces, each with a root directory.
	Packages []*Package `json:"packages"`
	// Rebuild optionally names a command that rewrites the project
	// file or interface files when certain files change.
	Rebuild *Rebuild `json:"rebuild,omitempty"`

	// Watch are glob patterns of the files whose changes call for
	// asking the host again (see package go.starlark.net/lsp/host):
	// relative to Dir (they may begin with "../" segments), or
	// absolute.
	Watch []string `json:"-"`

	// Path is the absolute name of the project file, or, for the
	// default project of a file outside any project, "".
	Path string `json:"-"`
	// Host reports whether the project is a host's answer (see
	// package go.starlark.net/lsp/host).
	Host bool `json:"-"`
	// Dir is the directory of the project file (or the default
	// project's root). Relative paths in the file are relative to it.
	Dir string `json:"-"`
}

// A Package is a label namespace: the Starlark files under its root.
type Package struct {
	// Name identifies the package in messages, for example "//".
	Name string `json:"name,omitempty"`
	// Root is the directory of the package's files.
	Root string `json:"root"`
	// Include and Exclude are glob patterns, relative to Root, that
	// select the files of the package for project-wide operations
	// (workspace symbols, references, the check command). The default
	// Include is ["**/*.star"].
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
	// Labels maps the repository part of a load label ("//" or
	// "@name") to a directory. The default "//" is Root.
	Labels map[string]string `json:"labels,omitempty"`
	// RepoDefault, if set, is the file that a label naming only a
	// repository, "@name", loads: a slash-separated path relative to
	// the repository's directory, such as "lib.star". (Bazel resolves
	// @repo to @repo//:repo; the default file differs between hosts.)
	// Without it, "@name" is an invalid label.
	RepoDefault string `json:"repoDefault,omitempty"`
	// Predeclared gives the predeclared environment of the files of
	// the package: the first entry whose glob matches a file applies.
	Predeclared []Predeclared `json:"predeclared,omitempty"`
	// Dialect gives the Starlark dialect of the package's files.
	Dialect *Dialect `json:"dialect,omitempty"`

	// Schemas maps a label "@name" to a schema-backed module: the
	// name of a module whose types a host computes from JSON
	// Schemas (see package go.starlark.net/lsp/host). In JSON, such
	// a label is an entry of labels whose value is
	// {"schema": "module"} instead of a directory.
	Schemas map[string]string `json:"-"`

	// schemaDir is the directory of the (virtual) interface files of
	// schema-backed modules.
	schemaDir string
}

// packageJSON is the JSON form of a Package, whose labels may map
// to schema-backed modules.
type packageJSON struct {
	Name        string                     `json:"name,omitempty"`
	Root        string                     `json:"root"`
	Include     []string                   `json:"include,omitempty"`
	Exclude     []string                   `json:"exclude,omitempty"`
	Labels      map[string]json.RawMessage `json:"labels,omitempty"`
	RepoDefault string                     `json:"repoDefault,omitempty"`
	Predeclared []Predeclared              `json:"predeclared,omitempty"`
	Dialect     *Dialect                   `json:"dialect,omitempty"`
}

// A schemaLabel is the JSON value of a label that names a
// schema-backed module.
type schemaLabel struct {
	Schema string `json:"schema"`
}

// UnmarshalJSON decodes a package, in which a label maps to a
// directory, "dir", or to a schema-backed module, {"schema": "name"}.
func (p *Package) UnmarshalJSON(data []byte) error {
	var j packageJSON
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return err
	}
	*p = Package{
		Name:        j.Name,
		Root:        j.Root,
		Include:     j.Include,
		Exclude:     j.Exclude,
		RepoDefault: j.RepoDefault,
		Predeclared: j.Predeclared,
		Dialect:     j.Dialect,
	}
	for k, v := range j.Labels {
		var dir string
		if err := json.Unmarshal(v, &dir); err == nil {
			if p.Labels == nil {
				p.Labels = make(map[string]string)
			}
			p.Labels[k] = dir
			continue
		}
		var sl schemaLabel
		d := json.NewDecoder(bytes.NewReader(v))
		d.DisallowUnknownFields()
		if err := d.Decode(&sl); err != nil || sl.Schema == "" {
			return fmt.Errorf("label %s: want a directory or {\"schema\": \"module\"}", k)
		}
		if p.Schemas == nil {
			p.Schemas = make(map[string]string)
		}
		p.Schemas[k] = sl.Schema
	}
	return nil
}

// MarshalJSON encodes a package, with its schema-backed labels among
// its labels.
func (p *Package) MarshalJSON() ([]byte, error) {
	j := packageJSON{
		Name:        p.Name,
		Root:        p.Root,
		Include:     p.Include,
		Exclude:     p.Exclude,
		RepoDefault: p.RepoDefault,
		Predeclared: p.Predeclared,
		Dialect:     p.Dialect,
	}
	if len(p.Labels)+len(p.Schemas) > 0 {
		j.Labels = make(map[string]json.RawMessage)
	}
	for k, v := range p.Labels {
		j.Labels[k], _ = json.Marshal(v)
	}
	for k, v := range p.Schemas {
		j.Labels[k], _ = json.Marshal(schemaLabel{v})
	}
	return json.Marshal(j)
}

// SchemaFile returns the name of the interface file of the
// schema-backed module named by label, or "" if there is none. The
// file exists only for the language server, which computes its
// contents from the module's schemas.
func (p *Package) SchemaFile(label string) string {
	module, ok := p.Schemas[label]
	if !ok || p.schemaDir == "" {
		return ""
	}
	return SchemaFile(p.schemaDir, module)
}

// SchemaFile returns the name of the (virtual) interface file of the
// schema-backed module in the directory dir.
func SchemaFile(dir, module string) string {
	return filepath.Join(dir, url.PathEscape(module)+".stari")
}

// SchemaDir returns the directory of the (virtual) interface files of
// the schema-backed modules of the project: a directory ".starlark-schema"
// in the project directory.
func (f *File) SchemaDir() string { return filepath.Join(f.Dir, ".starlark-schema") }

// SchemaModule returns the schema-backed module whose interface file
// is the named file, if any.
func (f *File) SchemaModule(name string) (string, bool) {
	if filepath.Dir(name) != f.SchemaDir() || !strings.HasSuffix(name, ".stari") {
		return "", false
	}
	m, err := url.PathUnescape(strings.TrimSuffix(filepath.Base(name), ".stari"))
	return m, err == nil
}

// SchemaLabels returns the labels of the package that name
// schema-backed modules, sorted.
func (p *Package) SchemaLabels() []string {
	var labels []string
	for k := range p.Schemas {
		labels = append(labels, k)
	}
	sort.Strings(labels)
	return labels
}

// A Predeclared entry says that the names declared by an interface
// file are predeclared in the files that match a glob pattern
// (relative to the package root).
type Predeclared struct {
	Files     string `json:"files"`
	Interface string `json:"interface"`
}

// A Dialect selects [syntax.FileOptions]. A missing field has its
// default value: typeSyntax and staticTypeCheck are true, and the
// rest are false.
type Dialect struct {
	Set                  *bool `json:"set,omitempty"`
	While                *bool `json:"while,omitempty"`
	TopLevelControl      *bool `json:"topLevelControl,omitempty"`
	GlobalReassign       *bool `json:"globalReassign,omitempty"`
	Recursion            *bool `json:"recursion,omitempty"`
	TypeSyntax           *bool `json:"typeSyntax,omitempty"`
	TolerateInvalidTypes *bool `json:"tolerateInvalidTypes,omitempty"`
	StaticTypeCheck      *bool `json:"staticTypeCheck,omitempty"`
	DynamicTypeCheck     *bool `json:"dynamicTypeCheck,omitempty"`
	CheckUntypedCalls    *bool `json:"checkUntypedCalls,omitempty"`
}

// Rebuild describes the command that regenerates the project's
// derived files (its project file and interface files) when a watched
// file changes.
type Rebuild struct {
	// Command is the program and its arguments.
	Command []string `json:"command"`
	// Cwd is the command's working directory; by default, the
	// directory of the project file.
	Cwd string `json:"cwd,omitempty"`
	// Watch are glob patterns of the files whose changes trigger the
	// command: relative to the directory of the project file (they
	// may begin with "../" segments), or absolute.
	Watch []string `json:"watch,omitempty"`
}

// Options returns the file options of the dialect.
func (d *Dialect) Options() *syntax.FileOptions {
	get := func(p *bool, def bool) bool {
		if d == nil || p == nil {
			return def
		}
		return *p
	}
	if d == nil {
		d = new(Dialect)
	}
	return &syntax.FileOptions{
		Set:                  get(d.Set, false),
		While:                get(d.While, false),
		TopLevelControl:      get(d.TopLevelControl, false),
		GlobalReassign:       get(d.GlobalReassign, false),
		Recursion:            get(d.Recursion, false),
		TypeSyntax:           get(d.TypeSyntax, true),
		TolerateInvalidTypes: get(d.TolerateInvalidTypes, false),
		StaticTypeCheck:      get(d.StaticTypeCheck, true),
		DynamicTypeCheck:     get(d.DynamicTypeCheck, false),
		CheckUntypedCalls:    get(d.CheckUntypedCalls, false),
	}
}

// Find returns the name of the project file that applies to the
// named file or directory: the nearest starlark-project.json in its
// directory or an ancestor. It returns "" if there is none.
func Find(name string) string {
	dir := name
	if fi, err := os.Stat(name); err != nil || !fi.IsDir() {
		dir = filepath.Dir(name)
	}
	for {
		p := filepath.Join(dir, FileName)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// Load reads and parses the named project file.
func Load(name string) (*File, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return Parse(name, data)
}

// Parse parses the contents of the named project file. It makes the
// paths of the file absolute, and checks them.
func Parse(name string, data []byte) (*File, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	f := new(File)
	if err := dec.Decode(f); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	f.Path, f.Dir = abs, filepath.Dir(abs)
	if err := f.init(); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	return f, nil
}

// Default returns the default project of a file that is not in any
// project, whose root is the directory dir: "//" maps to dir, only
// the universal names are predeclared, and the dialect has its
// defaults (see [Dialect]).
func Default(dir string) *File {
	f := &File{Version: Version, Dir: dir, Packages: []*Package{{Name: "//", Root: dir}}}
	if err := f.init(); err != nil {
		panic(err) // can't happen
	}
	return f
}

// New returns the project of a set of packages, whose relative
// paths are relative to the directory dir, with the watch globs (see
// [File.Watch]). It makes the paths absolute, and checks them.
func New(dir string, packages []*Package, watch []string) (*File, error) {
	f := &File{Version: Version, Dir: dir, Packages: packages, Watch: watch, Host: true}
	if err := f.init(); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *File) init() error {
	if f.Version != Version {
		return fmt.Errorf("unsupported version %d (want %d)", f.Version, Version)
	}
	abs := func(p string) string {
		if p == "" {
			return ""
		}
		p = filepath.FromSlash(p)
		if !filepath.IsAbs(p) {
			p = filepath.Join(f.Dir, p)
		}
		return filepath.Clean(p)
	}
	if len(f.Packages) == 0 {
		return fmt.Errorf("no packages")
	}
	for i, p := range f.Packages {
		if p.Root == "" {
			return fmt.Errorf("packages[%d]: missing root", i)
		}
		p.Root = abs(p.Root)
		if p.Name == "" {
			p.Name = filepath.ToSlash(p.Root)
		}
		labels := make(map[string]string, len(p.Labels)+1)
		for k, v := range p.Labels {
			if k != "//" && !validRepo(k) {
				return fmt.Errorf("packages[%d]: invalid label key %q (want \"//\" or \"@name\")", i, k)
			}
			labels[k] = abs(v)
		}
		if labels["//"] == "" {
			labels["//"] = p.Root
		}
		p.Labels = labels
		for k, m := range p.Schemas {
			if !validRepo(k) {
				return fmt.Errorf("packages[%d]: invalid label key %q of a schema-backed module (want \"@name\")", i, k)
			}
			if _, ok := labels[k]; ok {
				return fmt.Errorf("packages[%d]: label %s is both a directory and a schema-backed module", i, k)
			}
			if m == "" {
				return fmt.Errorf("packages[%d]: label %s: empty module name", i, k)
			}
		}
		p.schemaDir = f.SchemaDir()
		if p.RepoDefault != "" && !validRelPath(p.RepoDefault) {
			return fmt.Errorf("packages[%d]: invalid repoDefault %q (want a relative path such as \"lib.star\")", i, p.RepoDefault)
		}
		for j := range p.Predeclared {
			e := &p.Predeclared[j]
			if e.Files == "" || e.Interface == "" {
				return fmt.Errorf("packages[%d].predeclared[%d]: want files and interface", i, j)
			}
			if !validGlob(e.Files) {
				return fmt.Errorf("packages[%d].predeclared[%d]: invalid glob %q", i, j, e.Files)
			}
			e.Interface = abs(e.Interface)
		}
		for _, g := range append(append([]string(nil), p.Include...), p.Exclude...) {
			if !validGlob(g) {
				return fmt.Errorf("packages[%d]: invalid glob %q", i, g)
			}
		}
	}
	for _, g := range f.Watch {
		if !validWatchGlob(g) {
			return fmt.Errorf("watch: invalid glob %q", g)
		}
	}
	if r := f.Rebuild; r != nil {
		if len(r.Command) == 0 {
			return fmt.Errorf("rebuild: missing command")
		}
		if r.Cwd == "" {
			r.Cwd = f.Dir
		}
		r.Cwd = abs(r.Cwd)
		for _, g := range r.Watch {
			if !validWatchGlob(g) {
				return fmt.Errorf("rebuild: invalid glob %q", g)
			}
		}
	}
	return nil
}

// validRelPath reports whether p is a slash-separated relative path
// without empty, "." or ".." segments.
func validRelPath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, `\:`) {
			return false
		}
	}
	return true
}

func validRepo(k string) bool {
	if !strings.HasPrefix(k, "@") || len(k) == 1 {
		return false
	}
	for _, r := range k[1:] {
		if !(r == '_' || r == '-' || r == '.' || r == '+' || r == '~' ||
			'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9') {
			return false
		}
	}
	return true
}

// within reports whether name is dir or is inside it.
func within(name, dir string) bool {
	rel, err := filepath.Rel(dir, name)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// PackageOf returns the package of the named file (an absolute
// name): the package with the innermost root that contains it.
//
// A file outside every package root but inside a directory to which
// a package maps a label (for example, a directory of interface files
// mapped to "@host") belongs to that package, except that "//" means
// the label's directory: so such files load each other with labels
// relative to their own root.
//
// It returns nil if no package applies.
func (f *File) PackageOf(name string) *Package {
	if p := f.RootPackage(name); p != nil {
		return p
	}
	if p := f.LabelPackage(name); p != nil {
		return p.Outside(name)
	}
	return nil
}

// RootPackage returns the package with the innermost root that
// contains the named file, or nil.
func (f *File) RootPackage(name string) *Package {
	var best *Package
	for _, p := range f.Packages {
		if within(name, p.Root) && (best == nil || len(p.Root) > len(best.Root)) {
			best = p
		}
	}
	return best
}

// LabelPackage returns the package that maps a label to the innermost
// directory that contains the named file, or nil.
func (f *File) LabelPackage(name string) *Package {
	var best *Package
	var bestDir string
	for _, p := range f.Packages {
		for _, dir := range p.Labels {
			if within(name, dir) && (best == nil || len(dir) > len(bestDir)) {
				best, bestDir = p, dir
			}
		}
	}
	return best
}

// Outside returns the package of a file outside every package root
// that belongs to p, because p maps a label to a directory that
// contains it, or because a file of p loads it: p, except that "//"
// means the innermost such label directory (or, if there is none, the
// file's own directory), and that it has no predeclared environment.
// So such files load each other with labels relative to their own
// root, and their other labels mean what they mean in p.
func (p *Package) Outside(name string) *Package {
	bestDir := ""
	for _, dir := range p.Labels {
		if within(name, dir) && len(dir) > len(bestDir) {
			bestDir = dir
		}
	}
	if bestDir == "" {
		bestDir = filepath.Dir(name)
	}
	q := *p
	q.Root = bestDir
	q.Labels = make(map[string]string, len(p.Labels))
	for k, v := range p.Labels {
		q.Labels[k] = v
	}
	q.Labels["//"] = bestDir
	q.Predeclared = nil
	return &q
}

// Options returns the file options of the package's Starlark files.
func (p *Package) Options() *syntax.FileOptions { return p.Dialect.Options() }

// Interface returns the interface file that declares the predeclared
// names of the named file, or "" if only the universal names are
// predeclared.
func (p *Package) Interface(name string) string {
	rel, ok := p.rel(name)
	if !ok {
		return ""
	}
	for _, e := range p.Predeclared {
		if Match(e.Files, rel) {
			return e.Interface
		}
	}
	return ""
}

// Contains reports whether the named file is selected by the
// package's include and exclude patterns.
func (p *Package) Contains(name string) bool {
	rel, ok := p.rel(name)
	if !ok {
		return false
	}
	include := p.Include
	if len(include) == 0 {
		include = []string{"**/*.star"}
	}
	in := false
	for _, g := range include {
		if Match(g, rel) {
			in = true
			break
		}
	}
	if !in {
		return false
	}
	for _, g := range p.Exclude {
		if Match(g, rel) {
			return false
		}
	}
	return true
}

// rel returns the slash-separated name of the file relative to the root.
func (p *Package) rel(name string) (string, bool) {
	rel, err := filepath.Rel(p.Root, name)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// Resolve returns the file name denoted by the load label module of
// the file from (an absolute name). The result has the extension of
// the label, if any; see [go.starlark.net/types/iface.Candidates] for
// the files tried for it.
//
// Labels have the following forms:
//
//	//path/to/x.star       relative to the package's "//" directory
//	//path/to:x.star       the same (Bazel style)
//	@name//path/to/x.star  relative to the directory of "@name"
//	@name//path/to:x.star  the same
//	:x.star, x.star, a/x   relative to the directory of the file from
//	@name                  the file RepoDefault of the directory of "@name"
//
// The last form, a label naming only a repository, is valid only if
// the package has a RepoDefault.
//
// A label may omit the extension. Paths use "/", and may not contain
// "." or ".." segments, or escape the directory they are relative to.
func (p *Package) Resolve(from, module string) (string, error) {
	var base, rest string
	switch {
	case strings.HasPrefix(module, "//"):
		base, rest = p.Labels["//"], module[2:]
	case strings.HasPrefix(module, "@"):
		repo, r, ok := strings.Cut(module, "//")
		if _, schema := p.Schemas[repo]; schema {
			if ok {
				return "", fmt.Errorf("invalid label %q: %s is a schema-backed module; load it as %q", module, repo, repo)
			}
			return p.SchemaFile(repo), nil
		}
		if !ok {
			if p.RepoDefault == "" || !validRepo(module) {
				return "", fmt.Errorf("invalid label %q: want @name//path", module)
			}
			// A repository's default file.
			dir, ok := p.Labels[module]
			if !ok {
				return "", fmt.Errorf("unknown repository %s in label %q", module, module)
			}
			return filepath.Join(dir, filepath.FromSlash(p.RepoDefault)), nil
		}
		if repo == "@" {
			repo = "//"
		}
		dir, ok := p.Labels[repo]
		if !ok {
			return "", fmt.Errorf("unknown repository %s in label %q", repo, module)
		}
		base, rest = dir, r
	default:
		base, rest = filepath.Dir(from), strings.TrimPrefix(module, ":")
	}
	if base == "" {
		return "", fmt.Errorf("cannot resolve label %q", module)
	}
	// "pkg:name" means "pkg/name".
	if i := strings.LastIndex(rest, ":"); i >= 0 {
		if i == 0 {
			rest = rest[1:]
		} else {
			rest = rest[:i] + "/" + rest[i+1:]
		}
	}
	if rest == "" || strings.HasSuffix(rest, "/") {
		return "", fmt.Errorf("invalid label %q: no file name", module)
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, `\`) {
			return "", fmt.Errorf("invalid label %q", module)
		}
	}
	return filepath.Join(base, filepath.FromSlash(rest)), nil
}

// Repos returns the label repositories of the package ("//" and the
// "@name" keys), in order.
func (p *Package) Repos() []string {
	var repos []string
	for k := range p.Labels {
		repos = append(repos, k)
	}
	sort.Strings(repos)
	return repos
}

// Label returns the label by which a file of the package (from) may
// load the named file: a label relative to "//" or to a repository,
// preferring the shortest, or a label naming only a repository,
// "@name", if it resolves to exactly that file (see
// [Package.RepoDefault]). It returns "" if no label applies.
//
// Label does not consult the file system, and keeps the extension of
// name: given x.star it writes x.star, and given x.stari it writes
// x.stari. A caller that does consult the file system chooses which
// file to name: the editor names the source file x.star of a module,
// and drops the extension of an interface file x.stari that has no
// x.star beside it (see [go.starlark.net/types/iface.Candidates]). It
// may also replace the label by "@name" when that loads the same file
// (see [Package.RepoLabel]).
func (p *Package) Label(from, name string) string {
	for _, label := range p.SchemaLabels() {
		if p.SchemaFile(label) == name {
			return label
		}
	}
	if repo := p.RepoLabel(from, name); repo != "" {
		return repo
	}
	best := ""
	for _, repo := range p.Repos() {
		dir := p.Labels[repo]
		rel, err := filepath.Rel(dir, name)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		prefix := repo
		if repo != "//" {
			prefix += "//"
		}
		label := prefix + filepath.ToSlash(rel)
		if best == "" || len(label) < len(best) || repo == "//" && len(label) == len(best) {
			best = label
		}
	}
	return best
}

// RepoLabel returns the label "@name" naming only a repository that
// resolves to exactly the named file (see [Package.RepoDefault]), or
// "".
func (p *Package) RepoLabel(from, name string) string {
	if p.RepoDefault == "" {
		return ""
	}
	for _, repo := range p.Repos() {
		if repo == "//" {
			continue
		}
		if target, err := p.Resolve(from, repo); err == nil && target == name {
			return repo
		}
	}
	return ""
}

// Match reports whether the slash-separated relative name matches the
// glob pattern, in which "**" matches any number of path segments,
// and "*", "?" and "[...]" match within a segment, as in [path.Match].
func Match(pattern, name string) bool {
	return matchSegs(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegs(pat, name []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			pat = pat[1:]
			if len(pat) == 0 {
				return true
			}
			for i := 0; i <= len(name); i++ {
				if matchSegs(pat, name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, err := path.Match(pat[0], name[0]); err != nil || !ok {
			return false
		}
		pat, name = pat[1:], name[1:]
	}
	return len(name) == 0
}

func validGlob(g string) bool {
	if g == "" || strings.HasPrefix(g, "/") {
		return false
	}
	for _, seg := range strings.Split(g, "/") {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return false
		}
	}
	return true
}

// isAbsGlob reports whether a watch glob is an absolute path.
func isAbsGlob(g string) bool {
	return strings.HasPrefix(g, "/") || filepath.IsAbs(filepath.FromSlash(g))
}

// splitParents returns the number of leading ".." segments of a
// slash-separated path, and the rest.
func splitParents(p string) (int, string) {
	n := 0
	for p == ".." || strings.HasPrefix(p, "../") {
		n++
		p = strings.TrimPrefix(strings.TrimPrefix(p, ".."), "/")
	}
	return n, p
}

// validWatchGlob reports whether g is a valid watch glob: a glob
// relative to the project directory, which may begin with "../"
// segments, or an absolute one. Other segments may not be "." or "..".
func validWatchGlob(g string) bool {
	rest := g
	if isAbsGlob(g) {
		rest = strings.TrimLeft(filepath.ToSlash(g), "/")
		if vol := filepath.VolumeName(filepath.FromSlash(g)); vol != "" {
			rest = strings.TrimLeft(strings.TrimPrefix(filepath.ToSlash(g), filepath.ToSlash(vol)), "/")
		}
	} else {
		_, rest = splitParents(g)
	}
	if rest == "" || !validGlob(rest) {
		return false
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == "." || seg == ".." || seg == "" {
			return false
		}
	}
	return true
}

// MatchWatch reports whether the named file (absolute) matches one of
// the rebuild command's watch patterns. A relative pattern is matched
// against the file's name relative to the project directory, which
// begins with as many "../" segments as the pattern does; an absolute
// pattern, against its absolute name.
func (f *File) MatchWatch(name string) bool {
	globs := f.watchGlobs()
	if len(globs) == 0 {
		return false
	}
	rel, err := filepath.Rel(f.Dir, name)
	if err != nil || filepath.IsAbs(rel) {
		rel = ""
	}
	relUp, relRest := splitParents(filepath.ToSlash(rel))
	abs := filepath.ToSlash(name)
	for _, g := range globs {
		if isAbsGlob(g) {
			if Match(filepath.ToSlash(g), abs) {
				return true
			}
			continue
		}
		if rel == "" {
			continue
		}
		up, rest := splitParents(g)
		if up == relUp && Match(rest, relRest) {
			return true
		}
	}
	return false
}

// watchGlobs returns the watch globs of the project.
func (f *File) watchGlobs() []string {
	globs := append([]string(nil), f.Watch...)
	if f.Rebuild != nil {
		globs = append(globs, f.Rebuild.Watch...)
	}
	return globs
}

// A WatchPattern is a watch glob of the rebuild command, split into an
// absolute base directory and a glob relative to it, for clients that
// watch files by relative patterns (such as LSP's RelativePattern).
type WatchPattern struct {
	Base    string // an absolute directory
	Pattern string // a slash-separated glob, relative to Base
}

// WatchPatterns returns the rebuild command's watch globs, each split
// into its leading directory segments without glob characters, made
// absolute (resolving "../" segments against the project directory),
// and the rest of the glob. So "../dep/schema/**" becomes the base
// directory dep/schema, beside the project directory, and the glob
// "**".
func (f *File) WatchPatterns() []WatchPattern {
	var out []WatchPattern
	for _, g := range f.watchGlobs() {
		g = filepath.ToSlash(g)
		segs := strings.Split(g, "/")
		i := 0
		for i < len(segs)-1 && !strings.ContainsAny(segs[i], "*?[{") {
			i++
		}
		prefix := strings.Join(segs[:i], "/")
		var base string
		if isAbsGlob(g) {
			if prefix == "" {
				prefix = "/"
			}
			base = filepath.Clean(filepath.FromSlash(prefix))
		} else {
			base = filepath.Clean(filepath.Join(f.Dir, filepath.FromSlash(prefix)))
		}
		out = append(out, WatchPattern{Base: base, Pattern: strings.Join(segs[i:], "/")})
	}
	return out
}

// Files returns the files of the project's packages (see
// [Package.Contains]), each in its innermost package, sorted.
// Directories whose names begin with "." are skipped.
func (f *File) Files() ([]string, error) {
	return f.ListFiles(WalkFiles)
}

// ListFiles is like [File.Files], but lists the files under each
// package root using the list function, which returns the names of
// the regular files in a directory tree (such as [WalkFiles]).
func (f *File) ListFiles(list func(root string) ([]string, error)) ([]string, error) {
	seen := make(map[string]bool)
	var files []string
	for _, p := range f.Packages {
		names, err := list(p.Root)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if seen[name] || f.PackageOf(name) != p || !p.Contains(name) {
				continue
			}
			seen[name] = true
			files = append(files, name)
		}
	}
	sort.Strings(files)
	return files, nil
}

// WalkFiles returns the names of the regular files in the directory
// tree rooted at root, skipping directories whose names begin with
// ".".
func WalkFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if name == root {
				return err
			}
			return nil
		}
		if d.IsDir() {
			if name != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, name)
		return nil
	})
	return files, err
}
