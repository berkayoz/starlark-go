// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jsonschema

// Writing the interface file.

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// A writer writes the lines of an interface file, recording the
// schema location of each declaration line.
type writer struct {
	b     strings.Builder
	line  int
	lines map[int]Location
	names map[string]string // placeholder => final name
}

var placeholderRE = regexp.MustCompile("\x00[0-9]+[DA]?\x00")

func (w *writer) expr(s string) string {
	return placeholderRE.ReplaceAllStringFunc(s, func(p string) string { return w.names[p] })
}

// emit writes a line, located at loc if its file is known.
func (w *writer) emit(text string, loc *Location) {
	w.line++
	if loc != nil && loc.File != "" {
		w.lines[w.line] = *loc
	}
	w.b.WriteString(w.expr(text))
	w.b.WriteByte('\n')
}

func (w *writer) blank() { w.emit("", nil) }

func quote(s string) string { return syntax.Quote(s, false) }

// write assigns the final names of the declarations and writes the
// interface file.
func (g *generator) write(exports []string) (*Module, error) {
	taken := make(map[string]bool)
	reserved := func(name string) bool {
		_, loaded := g.loads[name]
		return taken[name] || loaded || iface.IsUniversal(iface.FileOptions(), name) || !types.IsIdentifier(name)
	}
	w := &writer{lines: make(map[int]Location), names: make(map[string]string)}
	var typeNames []string
	claim := func(name string) {
		taken[name] = true
		typeNames = append(typeNames, name)
	}
	// Exports first, with their own names.
	for pass := 0; pass < 2; pass++ {
		for _, d := range g.decls {
			switch d := d.(type) {
			case *record:
				if d.forced != (pass == 0) {
					continue
				}
				name := d.want
				if d.forced {
					if reserved(name) || reserved(name+"Dict") {
						return nil, fmt.Errorf("export %s: the name %s or %sDict is already used", name, name, name)
					}
				} else {
					name = identName(name)
					if name == "" {
						name = "Object"
					}
					base := name
					for i := 2; reserved(name) || reserved(name+"Dict"); i++ {
						name = base + strconv.Itoa(i)
					}
				}
				d.name = name
				claim(name)
				claim(name + "Dict")
				w.names[d.ref()] = name
				w.names[d.dictRef()] = name + "Dict"
				for _, a := range d.alias {
					if reserved(a) || reserved(a+"Dict") {
						return nil, fmt.Errorf("export %s: the name %s or %sDict is already used", a, a, a)
					}
					claim(a)
					claim(a + "Dict")
				}
			case *alias:
				if d.forced != (pass == 0) {
					continue
				}
				name := d.want
				if d.forced {
					if reserved(name) {
						return nil, fmt.Errorf("export %s: the name is already used", name)
					}
				} else {
					name = identName(name)
					base := name
					for i := 2; reserved(name); i++ {
						name = base + strconv.Itoa(i)
					}
				}
				d.name = name
				claim(name)
				w.names[d.ref()] = name
			}
		}
	}

	// The module docstring.
	doc := g.opts.Doc
	if doc == "" {
		var names []string
		for s := range g.sources {
			names = append(names, s.name)
		}
		sort.Strings(names)
		doc = "Types from " + strings.Join(names, ", ") + "."
	}
	w.emit(quote(doc), nil)

	// Loads, by label.
	byLabel := make(map[string][]string)
	for local, ls := range g.loads {
		arg := quote(ls[1])
		if local != ls[1] {
			arg = local + " = " + quote(ls[1])
		}
		byLabel[ls[0]] = append(byLabel[ls[0]], arg)
	}
	var labels []string
	for l := range byLabel {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	if len(labels) > 0 {
		w.blank()
	}
	for _, l := range labels {
		args := byLabel[l]
		sort.Strings(args)
		w.emit("load("+quote(l)+", "+strings.Join(args, ", ")+")", nil)
	}

	for _, d := range g.decls {
		w.blank()
		switch d := d.(type) {
		case *record:
			g.writeRecord(w, d)
		case *alias:
			loc := d.loc
			w.emit("type "+d.name+" = "+d.expr.String(), &loc)
			if d.doc != "" {
				w.emit(quote(d.doc), &loc)
			}
		}
	}

	var srcs []*Source
	for s := range g.sources {
		srcs = append(srcs, s)
	}
	sort.Slice(srcs, func(i, j int) bool { return srcs[i].key < srcs[j].key })
	sort.Strings(typeNames)
	name := g.opts.Name
	if name == "" {
		name = "schema.stari"
	}
	return &Module{
		Name:     name,
		Source:   []byte(w.b.String()),
		Exports:  exports,
		Types:    typeNames,
		Loads:    labels,
		Warnings: g.warnings,
		lines:    w.lines,
		sources:  srcs,
	}, nil
}

func (g *generator) writeRecord(w *writer, r *record) {
	loc := r.nd.loc()
	base := r.base
	if base == "" {
		for _, f := range r.fields {
			if !types.IsIdentifier(f.name) {
				// Fields that are not identifiers are keys.
				base = "Mapping[str, Any]"
				break
			}
		}
	}
	head := "class " + r.name
	if base != "" {
		head += "(" + base + ")"
	}
	w.emit(head+":", &loc)
	body := false
	if r.doc != "" {
		w.emit("    "+quote(r.doc), &loc)
		body = true
	}
	for _, f := range r.fields {
		if body {
			w.blank()
		}
		body = true
		floc := f.loc
		g.writeField(w, f, &floc)
	}
	if r.extra != nil {
		if body {
			w.blank()
		}
		body = true
		w.emit("    def __getattr__(self, name: str) -> "+r.extra.read.String()+": ...", &loc)
		if !r.readOnly && !r.extra.readOnly {
			w.emit("    def __setattr__(self, name: str, value: "+r.extra.assign.String()+") -> None: ...", &loc)
		}
	}
	if !body {
		w.emit("    ...", &loc)
	}
	for _, a := range r.alias {
		w.blank()
		w.emit(a+" = "+r.ref(), &loc)
	}

	// The dict shape.
	w.blank()
	dictName := r.name + "Dict"
	extra := ""
	if r.extra != nil {
		extra = ", extra_items=" + r.extra.shape().String()
	}
	dictDoc := "The dict form of " + r.name + "."
	functional := false
	for _, f := range r.fields {
		if !types.IsIdentifier(f.name) {
			functional = true
		}
	}
	if functional {
		var keys []string
		for _, f := range r.fields {
			keys = append(keys, quote(f.name)+": "+required(f.shape, f.required))
		}
		w.emit(dictName+" = TypedDict("+quote(dictName)+", {"+strings.Join(keys, ", ")+"}, total=False"+extra+")", &loc)
		w.emit(quote(dictDoc), &loc)
	} else {
		w.emit("class "+dictName+"(TypedDict, total=False"+extra+"):", &loc)
		w.emit("    "+quote(dictDoc), &loc)
		for _, f := range r.fields {
			w.blank()
			floc := f.loc
			w.emit("    "+f.name+": "+required(f.shape, f.required), &floc)
			if f.doc != "" {
				w.emit("    "+quote(f.doc), &floc)
			}
		}
	}
	for _, a := range r.alias {
		w.blank()
		w.emit(a+"Dict = "+r.dictRef(), &loc)
	}
}

func required(u union, req bool) string {
	if req {
		return "Required[" + u.String() + "]"
	}
	return u.String()
}

func (g *generator) writeField(w *writer, f *field, loc *Location) {
	docLine := func(indent string) {
		if f.doc != "" {
			w.emit(indent+quote(f.doc), loc)
		}
	}
	if !types.IsIdentifier(f.name) {
		key := "Literal[" + quote(f.name) + "]"
		w.emit("    @overload", loc)
		if f.doc != "" {
			w.emit("    def __getitem__(self, key: "+key+") -> "+f.read.String()+":", loc)
			docLine("        ")
		} else {
			w.emit("    def __getitem__(self, key: "+key+") -> "+f.read.String()+": ...", loc)
		}
		if f.assign != nil {
			w.emit("    @overload", loc)
			w.emit("    def __setitem__(self, key: "+key+", value: "+f.assign.String()+") -> None: ...", loc)
		}
		return
	}
	if f.assign != nil && f.assign.String() == f.read.String() {
		w.emit("    "+f.name+": "+required(f.read, f.required), loc)
		docLine("    ")
		return
	}
	w.emit("    @property", loc)
	if f.doc != "" {
		w.emit("    def "+f.name+"(self) -> "+required(f.read, f.required)+":", loc)
		docLine("        ")
	} else {
		w.emit("    def "+f.name+"(self) -> "+required(f.read, f.required)+": ...", loc)
	}
	if f.assign != nil {
		w.emit("    @"+f.name+".setter", loc)
		w.emit("    def "+f.name+"(self, value: "+f.assign.String()+") -> None: ...", loc)
	}
}

// Load loads the module's interface file with the loader, as if it
// were the file m.Name, so that a host checks its users' values with
// the same types as the editor. The loader resolves the labels of
// the module's loads (see [Module.Loads]).
func (m *Module) Load(l *iface.Loader) (*iface.Module, error) {
	if l == nil {
		l = new(iface.Loader)
	}
	read := l.ReadFile
	l2 := &iface.Loader{
		Resolve: l.Resolve,
		ReadFile: func(name string) ([]byte, error) {
			if name == m.Name {
				return m.Source, nil
			}
			if read == nil {
				return os.ReadFile(name)
			}
			return read(name)
		},
		Env:     l.Env,
		Options: l.Options,
		Strict:  l.Strict,
		Cache:   l.Cache,
	}
	mod, err := l2.Load(m.Name)
	if err != nil {
		return nil, err
	}
	if len(mod.Errors()) > 0 {
		return mod, mod.Err()
	}
	return mod, nil
}
