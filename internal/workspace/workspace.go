// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package workspace is the resolved project model of the Starlark
// language server: projects whose paths are absolute, made from a
// static description (hostapi.StaticFileName), from the response of a
// host's driver, or by default for a file outside any project; and,
// for a project, the package of a file, how its load labels resolve,
// its predeclared environment and dialect, and its files.
//
// It holds no editor or protocol state.
package workspace // import "go.starlark.net/internal/workspace"

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.starlark.net/hostapi"
	"go.starlark.net/syntax"
)

// A Kind is the origin of a project.
type Kind int

const (
	// KindDefault is the default project of a file outside any
	// project (see [Default]).
	KindDefault Kind = iota
	// KindStatic is a project described by a static description
	// file, hostapi.StaticFileName.
	KindStatic
	// KindHost is a project described by the driver of a host, for
	// the root directory that contains one of its markers.
	KindHost
)

func (k Kind) String() string {
	switch k {
	case KindDefault:
		return "default"
	case KindStatic:
		return "static"
	case KindHost:
		return "host"
	}
	return fmt.Sprintf("Kind(%d)", int(k))
}

// A Project is a set of packages of Starlark files, with absolute
// paths.
type Project struct {
	// Kind is the origin of the project.
	Kind Kind
	// Key identifies the project among the projects of a session: for
	// a static project, its description file; for a host project,
	// "host:" + the host name + ":" + the root; for the default
	// project, "default:" + its root.
	Key string
	// Root is the directory against which the relative paths of the
	// description were resolved: the directory of the static
	// description file, the root of a host project (the directory of
	// its marker), or the directory of the default project.
	Root string
	// File is the file that defines the project: the static
	// description file, or the marker file of a host project. It is
	// "" for the default project. Errors in the project's description
	// are reported on it.
	File string
	// Host is the name of the host of a host project, or "".
	Host string
	// Packages are the packages of the project, with absolute paths.
	Packages []*Package
	// Inputs are the globs of the files on which the description of a
	// host project depends (see [Project.MatchWatch]): relative to
	// Root, beginning perhaps with "../" segments, or absolute; as
	// the driver wrote them, with "/" as the separator.
	Inputs []string
	// Diagnostics are the diagnostics of a host project's driver,
	// whose File is absolute.
	Diagnostics []hostapi.Diagnostic
}

// A Package is a label namespace: the Starlark files under its root.
// It is a [hostapi.Package] whose paths are absolute, and whose
// labels always map "//".
type Package struct {
	// Name identifies the package in messages. By default, it is the
	// root, with "/" separators.
	Name string
	// Root is the directory of the package's files.
	Root string
	// Include and Exclude are glob patterns, relative to Root, that
	// select the files of the package (see [Package.Contains]).
	Include []string
	Exclude []string
	// Labels maps the repository part of a load label ("//" or
	// "@name") to a directory. It always maps "//".
	Labels map[string]string
	// RepoDefault is the file that a label naming only a repository
	// loads, relative to the repository's directory, or "" (see
	// [hostapi.Package]).
	RepoDefault string
	// Predeclared gives the predeclared environments of the package's
	// files; each Interface is absolute.
	Predeclared []hostapi.Predeclared
	// Dialect gives the Starlark dialect of the package's files.
	Dialect *hostapi.Dialect
}

// FindStatic returns the static description file that applies to the
// files of the directory dir: the nearest file named
// hostapi.StaticFileName in dir or an ancestor. It returns "" if there
// is none. The exists function reports whether a file exists; if it is
// nil, FindStatic consults the file system.
func FindStatic(dir string, exists func(name string) bool) string {
	if exists == nil {
		exists = func(name string) bool {
			fi, err := os.Stat(name)
			return err == nil && !fi.IsDir()
		}
	}
	for {
		p := filepath.Join(dir, hostapi.StaticFileName)
		if exists(p) {
			return p
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// LoadStatic reads and resolves the named static description file.
func LoadStatic(name string) (*Project, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return ParseStatic(name, data)
}

// ParseStatic parses the contents of the named static description
// file, and resolves its paths relative to the file's directory.
func ParseStatic(name string, data []byte) (*Project, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	d, err := hostapi.ParseDescription(name, data)
	if err != nil {
		return nil, err
	}
	return Static(abs, d)
}

// Static returns the project of a static description, read from the
// named file (an absolute name). Relative paths are relative to the
// directory of the file.
func Static(file string, d *hostapi.Description) (*Project, error) {
	if err := d.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %v", file, err)
	}
	p := &Project{Kind: KindStatic, Key: file, Root: filepath.Dir(file), File: file}
	p.Packages = resolvePackages(p.Root, d.Packages)
	return p, nil
}

// Host returns the project of a host's driver response to a request.
// Relative paths are relative to the request's root. It does not check
// the response's interface version.
func Host(host string, req *hostapi.Request, resp *hostapi.Response) (*Project, error) {
	if err := resp.Validate(); err != nil {
		return nil, fmt.Errorf("host %s: invalid response: %v", host, err)
	}
	root := filepath.Clean(req.Root)
	marker := filepath.Join(root, req.Marker)
	p := &Project{
		Kind:   KindHost,
		Key:    "host:" + host + ":" + root,
		Root:   root,
		File:   marker,
		Host:   host,
		Inputs: append([]string(nil), resp.Inputs...),
	}
	p.Packages = resolvePackages(root, resp.Packages)
	for _, d := range resp.Diagnostics {
		if d.File == "" {
			d.File = marker
		} else {
			d.File = absPath(root, d.File)
		}
		p.Diagnostics = append(p.Diagnostics, d)
	}
	return p, nil
}

// Default returns the default project of a file that is not in any
// project, whose root is the directory dir: "//" maps to dir, only
// the universal names are predeclared, and the dialect has its
// defaults (see [hostapi.Dialect]).
func Default(dir string) *Project {
	return &Project{
		Kind:     KindDefault,
		Key:      "default:" + dir,
		Root:     dir,
		Packages: resolvePackages(dir, []*hostapi.Package{{Name: "//", Root: dir}}),
	}
}

// absPath returns the absolute, clean name of the path p (with "/" or
// the OS separator), relative to dir unless it is absolute.
func absPath(dir, p string) string {
	if p == "" {
		return ""
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return filepath.Clean(p)
}

// resolvePackages returns the packages of a validated description,
// with their paths made absolute relative to dir.
func resolvePackages(dir string, pkgs []*hostapi.Package) []*Package {
	out := make([]*Package, 0, len(pkgs))
	for _, hp := range pkgs {
		p := &Package{
			Name:        hp.Name,
			Root:        absPath(dir, hp.Root),
			Include:     append([]string(nil), hp.Include...),
			Exclude:     append([]string(nil), hp.Exclude...),
			RepoDefault: hp.RepoDefault,
			Dialect:     hp.Dialect,
		}
		if p.Name == "" {
			p.Name = filepath.ToSlash(p.Root)
		}
		p.Labels = make(map[string]string, len(hp.Labels)+1)
		for k, v := range hp.Labels {
			p.Labels[k] = absPath(dir, v)
		}
		if p.Labels["//"] == "" {
			p.Labels["//"] = p.Root
		}
		for _, e := range hp.Predeclared {
			p.Predeclared = append(p.Predeclared, hostapi.Predeclared{Files: e.Files, Interface: absPath(dir, e.Interface)})
		}
		out = append(out, p)
	}
	return out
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
func (p *Project) PackageOf(name string) *Package {
	var best *Package
	for _, pkg := range p.Packages {
		if within(name, pkg.Root) && (best == nil || len(pkg.Root) > len(best.Root)) {
			best = pkg
		}
	}
	if best != nil {
		return best
	}
	var bestDir string
	for _, pkg := range p.Packages {
		for _, dir := range pkg.Labels {
			if within(name, dir) && (best == nil || len(dir) > len(bestDir)) {
				best, bestDir = pkg, dir
			}
		}
	}
	if best == nil {
		return nil
	}
	q := *best
	q.Root = bestDir
	q.Labels = make(map[string]string, len(best.Labels))
	for k, v := range best.Labels {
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

// isAbsGlob reports whether an input glob is an absolute path.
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

// MatchWatch reports whether the named file (absolute) matches one of
// the project's input globs (see [Project.Inputs]). A relative glob is
// matched against the file's name relative to the project root, which
// begins with as many "../" segments as the glob does; an absolute
// glob, against its absolute name.
func (p *Project) MatchWatch(name string) bool {
	if len(p.Inputs) == 0 {
		return false
	}
	rel, err := filepath.Rel(p.Root, name)
	if err != nil || filepath.IsAbs(rel) {
		rel = ""
	}
	relUp, relRest := splitParents(filepath.ToSlash(rel))
	abs := filepath.ToSlash(name)
	for _, g := range p.Inputs {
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

// A WatchPattern is an input glob of a project, split into an absolute
// base directory and a glob relative to it, for clients that watch
// files by relative patterns (such as LSP's RelativePattern).
type WatchPattern struct {
	Base    string // an absolute directory
	Pattern string // a slash-separated glob, relative to Base
}

// WatchPatterns returns the project's input globs, each split into its
// leading directory segments without glob characters, made absolute
// (resolving "../" segments against the project root), and the rest of
// the glob. So "../dep/schema/**" becomes the base directory
// dep/schema, beside the project root, and the glob "**".
func (p *Project) WatchPatterns() []WatchPattern {
	var out []WatchPattern
	for _, g := range p.Inputs {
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
			base = filepath.Clean(filepath.Join(p.Root, filepath.FromSlash(prefix)))
		}
		out = append(out, WatchPattern{Base: base, Pattern: strings.Join(segs[i:], "/")})
	}
	return out
}

// Files returns the files of the project's packages (see
// [Package.Contains]), each in its innermost package, sorted.
// Directories whose names begin with "." are skipped.
func (p *Project) Files() ([]string, error) {
	return p.ListFiles(WalkFiles)
}

// ListFiles is like [Project.Files], but lists the files under each
// package root using the list function, which returns the names of
// the regular files in a directory tree (such as [WalkFiles]).
func (p *Project) ListFiles(list func(root string) ([]string, error)) ([]string, error) {
	seen := make(map[string]bool)
	var files []string
	for _, pkg := range p.Packages {
		names, err := list(pkg.Root)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if seen[name] || p.PackageOf(name) != pkg || !pkg.Contains(name) {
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
