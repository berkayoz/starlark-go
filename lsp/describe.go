// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"fmt"
	"strings"

	"go.starlark.net/lsp/protocol"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// signature returns the Python-style signature of a callable named
// name: "def name(a: int, *, b: str = ...) -> bool".
func signature(name string, c types.CallableType) string {
	return "def " + name + paramList(c, -1) + " -> " + typeString(c.ResultType())
}

// paramList returns the parenthesized parameter list of a callable.
// If labels is non-nil... (see params).
func paramList(c types.CallableType, _ int) string {
	return "(" + strings.Join(params(c), ", ") + ")"
}

// params returns the parameters of a callable, in Python syntax,
// including the "/" and "*" separators.
func params(c types.CallableType) []string {
	var out []string
	names := c.ParamNames()
	param := func(i int) string {
		s := names[i]
		if t := c.ParamType(i); t != nil && t != types.Any {
			s += ": " + typeString(t)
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
			s += ": " + typeString(v)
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
			s += ": " + typeString(k)
		}
		out = append(out, s)
	}
	return out
}

// typeString returns the string form of a type.
func typeString(t types.Type) string {
	if t == nil {
		return "Any"
	}
	if c, ok := t.(types.CallableType); ok {
		if _, ok := t.(*types.ClassType); !ok {
			if d, ok := t.(*types.DocumentedCallable); ok {
				c = d.Callable()
			}
			if g, ok := c.(*types.GeneralCallable); ok {
				return "def" + paramList(g, -1) + " -> " + typeString(g.ResultType())
			}
		}
	}
	return t.String()
}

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

// link returns a Markdown link to a declaration position.
func link(text string, p syntax.Position) string {
	if !p.IsValid() {
		return "`" + text + "`"
	}
	return fmt.Sprintf("[`%s`](%s#L%d)", text, pathToURI(p.Filename()), p.Line)
}

// typeLinks returns the "Type: [T](...)" line for the named types
// within t, or "".
func typeLinks(t types.Type) string {
	var links []string
	for _, nt := range namedTypes(t) {
		name := typeName(nt)
		if name == "" {
			name = nt.String()
		}
		links = append(links, link(name, posOf(nt)))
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
