// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package host defines the host query of the Starlark language
// server: how the server asks the program that embeds Starlark (the
// host) about its users' files, and the JSON answer it gets.
//
// Starlark leaves the meaning of load() module strings to the host,
// so only the host knows what its labels mean, which names its files
// predeclare, and which types it derives from its users' data. The
// server runs a host command (see [Config]) in the directory of a
// marker file, such as the host's own configuration file; the command
// prints an [Answer] as JSON, which reports only facts, in standard
// formats:
//
//   - the package model: the label mapping, the dialect, and the
//     predeclared environments (interface files that the host ships);
//   - the JSON Schemas behind schema-backed labels, from which the
//     server computes types (package go.starlark.net/types/jsonschema);
//   - the JSON Schemas of non-Starlark data files;
//   - the files whose changes call for asking again.
//
// Nothing is generated or stored per project. pyright asks the
// configured Python interpreter for sys.path by running a script in
// it, and starpls (a Starlark language server for Bazel) runs bazel
// mod dump_repo_mapping to learn what @repo labels mean; both then do
// the type work themselves, as the server does here. See doc/lsp.md,
// "The host query".
//
// A host's own tests can check its users' files in process, with
// [Config.Func], and go.starlark.net/lsp.Check.
package host // import "go.starlark.net/lsp/host"

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.starlark.net/lsp/project"
	"go.starlark.net/types/jsonschema"
)

// Version is the version of the answer format.
const Version = 1

// Config says how to ask a host. It is the "host" setting of the
// language server, and the Host option of
// [go.starlark.net/lsp.CheckOptions].
type Config struct {
	// Command is the program and its arguments. The argument "{dir}"
	// (anywhere in an argument) is replaced by the directory of the
	// marker. It is run directly, not by a shell, in that
	// directory, and must print one JSON [Answer] on its standard
	// output and exit.
	Command []string `json:"command,omitempty"`

	// Markers are the names of the files that mark the directory of
	// a host's project, such as the host's configuration file. The
	// directory of a file is the nearest directory, walking up from
	// the file, that contains one of them.
	Markers []string `json:"markers,omitempty"`

	// Func, if non-nil, answers the query in process, instead of
	// Command, for the directory of a marker.
	Func func(ctx context.Context, dir string) (*Answer, error) `json:"-"`
}

// Enabled reports whether the configuration names a host.
func (c *Config) Enabled() bool {
	return c != nil && len(c.Markers) > 0 && (len(c.Command) > 0 || c.Func != nil)
}

// FindMarker returns the directory of the marker nearest to dir:
// dir, or the first of its ancestors, up to and including stop (if
// stop is "" or does not contain dir, up to the root), that contains
// one of the markers. It returns "" if there is none.
func (c *Config) FindMarker(dir, stop string, exists func(name string) bool) string {
	if !c.Enabled() {
		return ""
	}
	if stop != "" && !within(dir, stop) {
		stop = ""
	}
	for d := dir; ; {
		for _, m := range c.Markers {
			if exists(filepath.Join(d, m)) {
				return d
			}
		}
		parent := filepath.Dir(d)
		if parent == d || d == stop {
			return ""
		}
		d = parent
	}
}

// within reports whether name is dir or is inside it.
func within(name, dir string) bool {
	rel, err := filepath.Rel(dir, name)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// An Answer is the host's answer for the directory of a marker. Relative
// file names in it are relative to that directory.
type Answer struct {
	// Version must be 1.
	Version int `json:"version"`

	// Packages are the packages of the project: label namespaces,
	// each with a root, include and exclude globs, labels, a
	// repository default, predeclared environments, and a dialect
	// (see package go.starlark.net/lsp/project). A label maps to a
	// directory of source or interface files, or to a schema-backed
	// module: {"schema": "name"}, a key of Schemas.Modules.
	Packages []*project.Package `json:"packages"`

	// Schemas are the schema-backed modules.
	Schemas *Schemas `json:"schemas,omitempty"`

	// DataSchemas give the JSON Schemas of non-Starlark data files,
	// such as YAML files that the host reads, for editors that
	// validate them.
	DataSchemas []*DataSchema `json:"dataSchemas,omitempty"`

	// Watch are globs of the files whose changes call for asking
	// the host again: relative to the directory (they may begin
	// with "../"), or absolute.
	Watch []string `json:"watch,omitempty"`
}

// Schemas are the schema-backed modules of an answer.
type Schemas struct {
	// Modules are the schema-backed modules, by name.
	Modules map[string]*SchemaModule `json:"modules,omitempty"`

	// Rewrites map a host's vendor keyword to a schema fragment
	// (see [jsonschema.Options.Rewrites]), for all the modules and
	// data schemas.
	Rewrites map[string]json.RawMessage `json:"rewrites,omitempty"`
}

// A SchemaModule is a module whose types are computed from JSON
// Schemas, by package go.starlark.net/types/jsonschema.
type SchemaModule struct {
	// Doc is the module's documentation.
	Doc string `json:"doc,omitempty"`
	// Exports map the names the module exports to their schemas.
	Exports map[string]*SchemaRef `json:"exports"`
}

// A SchemaRef refers to a schema: in a file, or inline.
type SchemaRef struct {
	// File is a JSON or YAML file of schemas.
	File string `json:"file,omitempty"`
	// Document is the index of the YAML document within File.
	Document int `json:"document,omitempty"`
	// Pointer is a JSON pointer within the document, such as
	// "/components/schemas/Bed"; "" means the whole document.
	Pointer string `json:"pointer,omitempty"`

	// Schema is an inline schema, instead of File.
	Schema json.RawMessage `json:"schema,omitempty"`
	// Location is where the host defines an inline schema, for
	// go to definition and links.
	Location *Location `json:"location,omitempty"`

	// Dialect is the schema dialect: "2020-12" (the default),
	// "openapi-3.0" or "openapi-3.1".
	Dialect string `json:"dialect,omitempty"`
	// Patch is a JSON Merge Patch (RFC 7386) applied to the schema.
	Patch json.RawMessage `json:"patch,omitempty"`
}

// A Location is a line of a file.
type Location struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
}

// A DataSchema gives the schema of data files.
type DataSchema struct {
	// Files is a glob of the files, relative to the directory.
	Files string `json:"files"`
	// Schema is their schema.
	Schema *SchemaRef `json:"schema"`
}

// Parse parses an answer for the directory dir, makes its file names
// absolute, and checks it.
func Parse(data []byte, dir string) (*Answer, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	a := new(Answer)
	if err := dec.Decode(a); err != nil {
		return nil, fmt.Errorf("invalid answer: %v", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("invalid answer: more than one JSON value")
	}
	if err := a.Check(dir); err != nil {
		return nil, err
	}
	return a, nil
}

// Check makes the file names of an answer for the directory dir
// absolute, and checks it. It is called by [Parse], and on answers
// returned by [Config.Func].
func (a *Answer) Check(dir string) error {
	if a.Version != Version {
		return fmt.Errorf("invalid answer: unsupported version %d (want %d)", a.Version, Version)
	}
	abs := func(p string) string {
		if p == "" {
			return ""
		}
		p = filepath.FromSlash(p)
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		return filepath.Clean(p)
	}
	checkRef := func(what string, r *SchemaRef) error {
		if r == nil {
			return fmt.Errorf("%s: missing schema", what)
		}
		if (r.File == "") == (len(r.Schema) == 0) {
			return fmt.Errorf("%s: want either file or schema", what)
		}
		if _, err := jsonschema.ParseDialect(r.Dialect); err != nil {
			return fmt.Errorf("%s: %v", what, err)
		}
		r.File = abs(r.File)
		if r.Location != nil {
			r.Location.File = abs(r.Location.File)
		}
		return nil
	}
	if a.Schemas != nil {
		for name, m := range a.Schemas.Modules {
			if m == nil || len(m.Exports) == 0 {
				return fmt.Errorf("invalid answer: schema module %q has no exports", name)
			}
			for e, r := range m.Exports {
				if err := checkRef(fmt.Sprintf("invalid answer: schema module %q, export %s", name, e), r); err != nil {
					return err
				}
			}
		}
	}
	for _, p := range a.Packages {
		if p == nil {
			return fmt.Errorf("invalid answer: null package")
		}
		for label, m := range p.Schemas {
			if a.Schemas == nil || a.Schemas.Modules[m] == nil {
				return fmt.Errorf("invalid answer: package %s: label %s names unknown schema module %q", p.Name, label, m)
			}
		}
	}
	for i, d := range a.DataSchemas {
		if d == nil || d.Files == "" {
			return fmt.Errorf("invalid answer: dataSchemas[%d]: missing files", i)
		}
		if _, err := path.Match(d.Files, ""); err != nil {
			return fmt.Errorf("invalid answer: dataSchemas[%d]: invalid glob %q", i, d.Files)
		}
		if err := checkRef(fmt.Sprintf("invalid answer: dataSchemas[%d]", i), d.Schema); err != nil {
			return err
		}
	}
	if _, err := project.New(dir, clonePackages(a.Packages), a.Watch); err != nil {
		return fmt.Errorf("invalid answer: %v", err)
	}
	return nil
}

// Project returns the package model of an answer for the directory
// dir.
func (a *Answer) Project(dir string) (*project.Project, error) {
	return project.New(dir, clonePackages(a.Packages), a.Watch)
}

// clonePackages returns copies of the packages, which project.New
// modifies.
func clonePackages(pkgs []*project.Package) []*project.Package {
	out := make([]*project.Package, len(pkgs))
	for i, p := range pkgs {
		q := *p
		out[i] = &q
	}
	return out
}

// DataSchemaFor returns the data schema of the named file (absolute)
// in an answer for the directory dir: the first entry whose glob
// matches the file's name relative to dir. It returns nil if none
// does.
func (a *Answer) DataSchemaFor(dir, name string) *DataSchema {
	rel, err := filepath.Rel(dir, name)
	if err != nil || !within(name, dir) {
		return nil
	}
	rel = filepath.ToSlash(rel)
	for _, d := range a.DataSchemas {
		if project.Match(d.Files, rel) {
			return d
		}
	}
	return nil
}

// Files returns the schema files that the answer refers to, sorted.
func (a *Answer) Files() []string {
	seen := make(map[string]bool)
	add := func(r *SchemaRef) {
		if r != nil && r.File != "" {
			seen[r.File] = true
		}
	}
	if a.Schemas != nil {
		for _, m := range a.Schemas.Modules {
			for _, r := range m.Exports {
				add(r)
			}
		}
	}
	for _, d := range a.DataSchemas {
		add(d.Schema)
	}
	var files []string
	for f := range seen {
		files = append(files, f)
	}
	sort.Strings(files)
	return files
}

// Query asks the host about the directory dir of a marker: it calls
// Func, or runs Command in dir, with "{dir}" replaced by dir. The
// error of a failed command includes its standard error.
func (c *Config) Query(ctx context.Context, dir string) (*Answer, error) {
	if c.Func != nil {
		a, err := c.Func(ctx, dir)
		if err != nil {
			return nil, err
		}
		if a == nil {
			return nil, fmt.Errorf("host query: no answer")
		}
		if err := a.Check(dir); err != nil {
			return nil, err
		}
		return a, nil
	}
	if len(c.Command) == 0 {
		return nil, fmt.Errorf("host query: no command")
	}
	args := make([]string, len(c.Command))
	for i, arg := range c.Command {
		args[i] = strings.ReplaceAll(arg, "{dir}", dir)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("timed out")
		}
	}
	if err != nil {
		msg := fmt.Sprintf("host query %q failed: %v", strings.Join(args, " "), err)
		if out := strings.TrimSpace(stderr.String()); out != "" {
			msg += "\n" + out
		}
		return nil, errors.New(msg)
	}
	a, err := Parse(stdout.Bytes(), dir)
	if err != nil {
		msg := fmt.Sprintf("host query %q: %v", strings.Join(args, " "), err)
		if out := strings.TrimSpace(stderr.String()); out != "" {
			msg += "\n" + out
		}
		return nil, errors.New(msg)
	}
	return a, nil
}

// Exists reports whether a file exists, for [Config.FindMarker].
func Exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

// Ref returns the [jsonschema.Ref] of a schema reference, reading its
// file with read (os.ReadFile if nil) and parsing it with the cache
// (which may be nil).
func (r *SchemaRef) Ref(cache *jsonschema.Cache, read func(string) ([]byte, error)) (jsonschema.Ref, error) {
	dialect, err := jsonschema.ParseDialect(r.Dialect)
	if err != nil {
		return jsonschema.Ref{}, err
	}
	var src *jsonschema.Source
	if r.File == "" {
		var loc *jsonschema.Location
		if r.Location != nil {
			loc = &jsonschema.Location{File: r.Location.File, Line: r.Location.Line}
		}
		if cache != nil {
			src, err = cache.Inline(r.Schema, dialect, loc)
		} else {
			src, err = jsonschema.Inline(r.Schema, dialect, loc)
		}
	} else {
		if read == nil {
			read = os.ReadFile
		}
		data, rerr := read(r.File)
		if rerr != nil {
			return jsonschema.Ref{}, rerr
		}
		if cache != nil {
			src, err = cache.Load(r.File, data, dialect)
		} else {
			src, err = jsonschema.Load(r.File, data, dialect)
		}
	}
	if err != nil {
		return jsonschema.Ref{}, err
	}
	ref := jsonschema.Ref{Source: src, Document: r.Document, Pointer: r.Pointer}
	if len(r.Patch) > 0 {
		ref.Patch = r.Patch
	}
	return ref, nil
}

// Options returns the options of the schema-backed module of the
// answer for its (virtual) interface file name.
func (a *Answer) options(module, name string) *jsonschema.Options {
	opts := &jsonschema.Options{Name: name}
	if a.Schemas != nil {
		opts.Rewrites = a.Schemas.Rewrites
		if m := a.Schemas.Modules[module]; m != nil {
			opts.Doc = m.Doc
		}
	}
	return opts
}

// Module computes the schema-backed module of the answer as an
// interface file named name (see [jsonschema.Generate]), reading
// schema files with read (os.ReadFile if nil) and parsing them with
// the cache (which may be nil).
func (a *Answer) Module(module, name string, cache *jsonschema.Cache, read func(string) ([]byte, error)) (*jsonschema.Module, error) {
	if a.Schemas == nil || a.Schemas.Modules[module] == nil {
		return nil, fmt.Errorf("no schema module %q", module)
	}
	exports := make(map[string]jsonschema.Ref)
	for e, r := range a.Schemas.Modules[module].Exports {
		ref, err := r.Ref(cache, read)
		if err != nil {
			return nil, fmt.Errorf("schema module %q, export %s: %v", module, e, err)
		}
		exports[e] = ref
	}
	opts := a.options(module, name)
	if cache != nil {
		return cache.Generate(exports, opts)
	}
	return jsonschema.Generate(exports, opts)
}

// DataSchemaJSON returns the data schema as a standalone JSON Schema
// (see [jsonschema.DataSchema]), with its merge patch and the
// answer's keyword rewrites applied.
func (a *Answer) DataSchemaJSON(d *DataSchema, cache *jsonschema.Cache, read func(string) ([]byte, error)) ([]byte, error) {
	ref, err := d.Schema.Ref(cache, read)
	if err != nil {
		return nil, err
	}
	return jsonschema.DataSchema(ref, a.options("", ""))
}
