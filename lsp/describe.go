// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"fmt"
	"strings"

	"go.starlark.net/lsp/protocol"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// signature returns the Python-style signature of a callable named
// name: "def name(a: int, *, b: str = ...) -> bool".
func signature(p *types.Printer, name string, c types.CallableType) string {
	return "def " + name + paramList(p, c) + " -> " + typeString(p, c.ResultType())
}

// paramList returns the parenthesized parameter list of a callable.
func paramList(p *types.Printer, c types.CallableType) string {
	return "(" + strings.Join(params(p, c), ", ") + ")"
}

// params returns the parameters of a callable, in Python syntax,
// including the "/" and "*" separators.
func params(p *types.Printer, c types.CallableType) []string {
	var out []string
	names := c.ParamNames()
	param := func(i int) string {
		s := names[i]
		if t := c.ParamType(i); t != nil && t != types.Any {
			s += ": " + typeString(p, t)
		}
		if !c.IsMandatory(i) {
			s += " = ..."
		}
		return s
	}
	npos := c.NumPositionalParams()
	for i := 0; i < npos; i++ {
		out = append(out, param(i))
		if i+1 == c.NumPositionalOnlyParams() {
			out = append(out, "/")
		}
	}
	if v := c.VarargsType(); v != nil {
		s := "*args"
		if v != types.Any {
			s += ": " + typeString(p, v)
		}
		out = append(out, s)
	} else if c.NumNonResidualParams() > npos {
		out = append(out, "*")
	}
	for i := npos; i < c.NumNonResidualParams(); i++ {
		out = append(out, param(i))
	}
	if k := c.KwargsType(); k != nil {
		s := "**kwargs"
		if k != types.Any {
			s += ": " + typeString(p, k)
		}
		out = append(out, s)
	}
	return out
}

// typeString returns the string form of a type, printed by p (which
// may be nil).
func typeString(p *types.Printer, t types.Type) string {
	if t == nil {
		return "Any"
	}
	if c, ok := t.(types.CallableType); ok {
		if _, ok := t.(*types.ClassType); !ok {
			if d, ok := t.(*types.DocumentedCallable); ok {
				c = d.Callable()
			}
			if g, ok := c.(*types.GeneralCallable); ok {
				return "def" + paramList(p, g) + " -> " + typeString(p, g.ResultType())
			}
		}
	}
	return p.String(t)
}

// maxUnion is the number of elements of a union shown in hovers and
// completion details.
const maxUnion = 12

// printer returns the type printer of a module: it names the unions
// that are type aliases visible from the module, preferring its own
// names (global, or loaded), then those of its environment, then
// those exported by the modules it depends on.
func (s *lspSession) printer(m *iface.Module) *types.Printer {
	if m == nil {
		return &types.Printer{MaxUnion: maxUnion}
	}
	s.infoMu.Lock()
	p := s.printers[m]
	s.infoMu.Unlock()
	if p != nil {
		return p
	}
	aliases := make(map[types.Type]string)
	add := func(name string, c types.Constructor) {
		if t, ok := types.AliasType(c); ok {
			if _, dup := aliases[t]; !dup {
				aliases[t] = name
			}
		}
	}
	if rm, ok := fileModule(m); ok && m.Table != nil {
		for _, bs := range [][]*resolve.Binding{rm.Globals, rm.Locals} {
			for _, b := range bs {
				if b.First != nil {
					add(b.First.Name, m.Table.Constructor(b))
				}
			}
		}
	}
	for _, name := range m.Env.Names() {
		add(name, m.Env.TypeConstructor(resolve.Predeclared, name))
	}
	seen := map[*iface.Module]bool{m: true}
	queue := []*iface.Module{m}
	if em, ok := m.Env.Predeclared().(*iface.Module); ok {
		queue = append(queue, em)
	}
	for len(queue) > 0 {
		dep := queue[0]
		queue = queue[1:]
		if dep != m {
			for _, name := range dep.Exports() {
				add(name, dep.ExportConstructor(name))
			}
		}
		for _, l := range dep.Loads {
			if l.Module != nil && !seen[l.Module] {
				seen[l.Module] = true
				queue = append(queue, l.Module)
			}
		}
	}
	p = &types.Printer{Aliases: aliases, MaxUnion: maxUnion}
	s.infoMu.Lock()
	if prev := s.printers[m]; prev != nil {
		p = prev
	} else {
		s.printers[m] = p
	}
	s.infoMu.Unlock()
	return p
}

func fileModule(m *iface.Module) (*resolve.Module, bool) {
	if m.File == nil {
		return nil, false
	}
	rm, ok := m.File.Module.(*resolve.Module)
	return rm, ok
}

// pr returns the type printer of the analyzed file.
func (a *analysis) pr() *types.Printer { return a.snap.session.printer(a.mod) }

// markdown builds hover contents.
type markdown struct {
	strings.Builder
}

func (m *markdown) code(s string) {
	m.sep()
	m.WriteString("```starlark\n" + s + "\n```")
}

func (m *markdown) text(s string) {
	if s = strings.TrimSpace(s); s == "" {
		return
	}
	m.sep()
	m.WriteString(s)
}

func (m *markdown) sep() {
	if m.Len() > 0 {
		m.WriteString("\n\n")
	}
}

// link returns a Markdown link to a declaration position: for a
// declaration of a schema-backed module, to its schema.
func (a *analysis) link(text string, p syntax.Position) string {
	if !p.IsValid() {
		return "`" + text + "`"
	}
	if loc, ok := a.snap.session.schemaLocation(p.Filename(), int(p.Line)); ok {
		if loc.File == "" {
			return "`" + text + "`"
		}
		return fmt.Sprintf("[`%s`](%s#L%d)", text, pathToURI(loc.File), max(loc.Line, 1))
	}
	return fmt.Sprintf("[`%s`](%s#L%d)", text, pathToURI(p.Filename()), p.Line)
}

// typeLinks returns the "Type: [T](...)" line for the named types
// within t, or "".
func (a *analysis) typeLinks(t types.Type) string {
	var links []string
	for _, nt := range namedTypes(t) {
		name := typeName(nt)
		if name == "" {
			name = nt.String()
		}
		links = append(links, a.link(name, posOf(nt)))
	}
	if len(links) == 0 {
		return ""
	}
	return "Type: " + strings.Join(links, ", ")
}

// docText formats a doc string for Markdown: as preformatted text
// unless it looks like Markdown already. Starlark docstrings are
// usually plain text, so this keeps their line breaks.
func docText(doc string) string {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return ""
	}
	// Keep paragraphs; join nothing. Escape nothing: docstrings in
	// Starlark are conventionally Markdown-compatible text.
	lines := strings.Split(doc, "\n")
	for i, l := range lines {
		// Preserve indentation of "Args:" sections as hard breaks.
		if strings.HasPrefix(l, "  ") {
			lines[i] = "&nbsp;&nbsp;" + strings.TrimLeft(l, " ")
		}
	}
	return strings.Join(lines, "  \n")
}

// markup returns Markdown content, or plain text if the client does
// not support Markdown.
func markup(md bool, s string) protocol.MarkupContent {
	if md {
		return protocol.MarkupContent{Kind: protocol.MarkupKindMarkdown, Value: s}
	}
	return protocol.MarkupContent{Kind: protocol.MarkupKindPlainText, Value: s}
}
