// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package hostapi is the contract between the Starlark language server
// (starlark-lsp) and the programs that embed Starlark, its hosts.
//
// A host registers itself with a [Manifest], installed outside any
// project, which names the marker files of its projects (such as
// "piri.yaml") and a driver command. For a file in a directory that
// contains a marker, the server runs the driver one-shot: it writes a
// [Request] to the driver's standard input and reads a [Response] from
// its standard output, which describes the project's Starlark files:
// their packages, how their load labels resolve, which interface files
// (.stari) declare their predeclared names, and their dialect. A
// driver implements this with [Main].
//
// A project with no host may instead have a hand-written static
// description, [StaticFileName], at its root: a [Description], which
// has the same packages as a response but names no command, so that
// opening a repository runs nothing it controls.
//
// The types of this package are the wire format: paths are as
// written. In a static description, relative paths are relative to
// the directory of the file; in a response, to [Request.Root].
// Absolute paths are allowed everywhere. Unknown JSON fields are
// errors everywhere.
//
// The JSON Schemas of the manifest, the static description, and the
// response are manifest.schema.json, description.schema.json and
// response.schema.json in this directory.
//
// A host tests its driver in process, and checks example projects
// against its description, with package
// go.starlark.net/hostapi/hosttest.
//
// See doc/lsp.md for the documentation of the server.
package hostapi // import "go.starlark.net/hostapi"

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.starlark.net/syntax"
)

// Version is the version of the manifest, request, response and
// description formats.
const Version = 1

// InterfaceVersion is the version of the language of interface files
// (.stari) that this package's users write, through
// go.starlark.net/types/stubgen.
const InterfaceVersion = 1

// StaticFileName is the name of the hand-written static description
// at a project root.
const StaticFileName = "starlark.json"

// A Description describes the Starlark files of a project. It is the
// content of a static description file, [StaticFileName].
type Description struct {
	// Version is the format version; it must be 1.
	Version int `json:"version"`
	// Packages are the packages of the project: separate label
	// namespaces, each with a root directory.
	Packages []*Package `json:"packages"`
}

// A Package is a label namespace: the Starlark files under its root.
type Package struct {
	// Name identifies the package in messages, for example "//". By
	// default, it is the root.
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

// Options returns the file options of the dialect. A nil dialect has
// the defaults.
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

// DialectOf returns the dialect of the file options, with only the
// options that differ from their defaults set, so that
// DialectOf(opts).Options() equals *opts in the fields that a Dialect
// selects. A host uses it to describe the options with which it
// executes its users' files. DialectOf(nil) is nil.
func DialectOf(opts *syntax.FileOptions) *Dialect {
	if opts == nil {
		return nil
	}
	d := new(Dialect)
	set := func(p **bool, v, def bool) {
		if v != def {
			v := v
			*p = &v
		}
	}
	set(&d.Set, opts.Set, false)
	set(&d.While, opts.While, false)
	set(&d.TopLevelControl, opts.TopLevelControl, false)
	set(&d.GlobalReassign, opts.GlobalReassign, false)
	set(&d.Recursion, opts.Recursion, false)
	set(&d.TypeSyntax, opts.TypeSyntax, true)
	set(&d.TolerateInvalidTypes, opts.TolerateInvalidTypes, false)
	set(&d.StaticTypeCheck, opts.StaticTypeCheck, true)
	set(&d.DynamicTypeCheck, opts.DynamicTypeCheck, false)
	set(&d.CheckUntypedCalls, opts.CheckUntypedCalls, false)
	return d
}

// ParseDescription parses and validates the contents of the named
// static description file (see [Description.Validate]). The paths of
// the result are as written.
func ParseDescription(name string, data []byte) (*Description, error) {
	d := new(Description)
	if err := decodeStrict(data, d); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	if err := d.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	return d, nil
}

// Validate checks the description: its version, and the fields of
// its packages (see [Package.Validate]). It does not consult the file
// system.
func (d *Description) Validate() error {
	if d.Version != Version {
		return fmt.Errorf("unsupported version %d (want %d)", d.Version, Version)
	}
	return validatePackages(d.Packages)
}

func validatePackages(pkgs []*Package) error {
	if len(pkgs) == 0 {
		return fmt.Errorf("no packages")
	}
	for i, p := range pkgs {
		if p == nil {
			return fmt.Errorf("packages[%d]: null", i)
		}
		if err := p.Validate(); err != nil {
			return fmt.Errorf("packages[%d]: %v", i, err)
		}
	}
	return nil
}

// Validate checks the fields of the package: a root is present, the
// label keys are "//" or "@name", repoDefault is a relative path, the
// predeclared entries have files and interface, and the globs are
// valid. It does not consult the file system.
func (p *Package) Validate() error {
	if p.Root == "" {
		return fmt.Errorf("missing root")
	}
	for _, k := range slices.Sorted(maps.Keys(p.Labels)) {
		v := p.Labels[k]
		if k != "//" && !validRepo(k) {
			return fmt.Errorf("invalid label key %q (want \"//\" or \"@name\")", k)
		}
		if v == "" {
			return fmt.Errorf("empty directory for label %q", k)
		}
	}
	if p.RepoDefault != "" && !validRelPath(p.RepoDefault) {
		return fmt.Errorf("invalid repoDefault %q (want a relative path such as \"lib.star\")", p.RepoDefault)
	}
	for j, e := range p.Predeclared {
		if e.Files == "" || e.Interface == "" {
			return fmt.Errorf("predeclared[%d]: want files and interface", j)
		}
		if !validGlob(e.Files) {
			return fmt.Errorf("predeclared[%d]: invalid glob %q", j, e.Files)
		}
	}
	for _, g := range p.Include {
		if !validGlob(g) {
			return fmt.Errorf("include: invalid glob %q", g)
		}
	}
	for _, g := range p.Exclude {
		if !validGlob(g) {
			return fmt.Errorf("exclude: invalid glob %q", g)
		}
	}
	return nil
}

// validRepo reports whether k is a valid repository of a load label:
// "@" followed by one or more letters, digits, or "_-.+~".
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

// validGlob reports whether g is a valid relative glob: slash-separated
// segments, each "**" or a pattern of [path.Match].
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

// validInputGlob reports whether g is a valid input glob: a glob
// relative to the project root, which may begin with "../" segments,
// or an absolute one. Other segments may not be empty, "." or "..".
func validInputGlob(g string) bool {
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

// decodeStrict decodes a single JSON value into v, rejecting unknown
// fields and trailing data.
func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("unexpected data after the JSON value")
	}
	return nil
}
