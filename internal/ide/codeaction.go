// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"go.starlark.net/internal/session"
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/syntax/format"
	"go.starlark.net/types/iface"
)

// CodeAction returns the code actions of the range: quick fixes of
// the diagnostics with spelling suggestions, and organizing the load
// statements.
func CodeAction(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.CodeActionParams) ([]protocol.Or_Command_CodeAction, error) {
	a, m, err := open(snap, p.TextDocument.URI, opts.UTF8)
	out := []protocol.Or_Command_CodeAction{}
	if err != nil {
		return out, nil
	}
	want := func(kind protocol.CodeActionKind) bool {
		if len(p.Context.Only) == 0 {
			return true
		}
		for _, k := range p.Context.Only {
			if k == kind || strings.HasPrefix(string(kind), string(k)+".") {
				return true
			}
		}
		return false
	}
	if want(protocol.CodeActionKindQuickFix) {
		for _, d := range p.Context.Diagnostics {
			if action := spellingFix(a, m, p.TextDocument.URI, d); action != nil {
				out = append(out, protocol.Or_Command_CodeAction{Value: *action})
			}
		}
	}
	if want(protocol.CodeActionKindSourceOrganizeImports) && len(p.Context.Diagnostics) == 0 || len(p.Context.Only) > 0 && want(protocol.CodeActionKindSourceOrganizeImports) {
		if edits := organizeLoads(a, m); edits != nil {
			out = append(out, protocol.Or_Command_CodeAction{Value: protocol.CodeAction{
				Title: "Organize loads",
				Kind:  protocol.CodeActionKindSourceOrganizeImports,
				Edit:  &protocol.WorkspaceEdit{Changes: map[protocol.DocumentURI][]protocol.TextEdit{p.TextDocument.URI: edits}},
			}})
		}
	}
	return out, nil
}

var pathFieldRE = regexp.MustCompile(`has no field "((?:[^"\\]|\\.)*)" in path "((?:[^"\\]|\\.)*)"`)

// spellingFix returns the quick fix of a diagnostic with a spelling
// suggestion, or nil.
func spellingFix(a *analysis, m *Mapper, uri protocol.DocumentURI, d protocol.Diagnostic) *protocol.CodeAction {
	data, ok := d.Data.(map[string]any)
	if !ok {
		return nil
	}
	sug, _ := data["suggestion"].(string)
	if sug == "" {
		return nil
	}
	if len(sug) >= 2 && sug[0] == '"' {
		if v, err := unquote(sug); err == nil {
			sug = v
		}
	}
	start := m.Offset(d.Range.Start.Line, d.Range.Start.Character)
	end := m.Offset(d.Range.End.Line, d.Range.End.Character)
	if start >= end || end > len(a.content) {
		return nil
	}
	token := string(a.content[start:end])
	newText := sug
	if token[0] == '.' {
		newText = "." + sug
	} else if token[0] == '"' || token[0] == '\'' {
		newText = syntax.Quote(sug, false)
		// A field of a path: replace the segment.
		if mm := pathFieldRE.FindStringSubmatch(d.Message); mm != nil {
			field, _ := unquote(`"` + mm[1] + `"`)
			path, _ := unquote(`"` + mm[2] + `"`)
			newText = syntax.Quote(replaceSegment(path, field, sug), false)
		}
	}
	if newText == token {
		return nil
	}
	return &protocol.CodeAction{
		Title:       fmt.Sprintf("Change to %s", sug),
		Kind:        protocol.CodeActionKindQuickFix,
		Diagnostics: []protocol.Diagnostic{d},
		IsPreferred: true,
		Edit: &protocol.WorkspaceEdit{Changes: map[protocol.DocumentURI][]protocol.TextEdit{
			uri: {{Range: d.Range, NewText: newText}},
		}},
	}
}

// replaceSegment replaces the field name of the first segment of a
// path that names it.
func replaceSegment(path, old, new string) string {
	segs := strings.Split(path, ".")
	for i, seg := range segs {
		if strings.TrimRight(seg, "[]") == old {
			segs[i] = new + seg[len(old):]
			break
		}
	}
	return strings.Join(segs, ".")
}

func unquote(s string) (string, error) {
	f, err := syntax.LegacyFileOptions().Parse("", s, 0)
	if err == nil {
		if es, ok := f.Stmts[0].(*syntax.ExprStmt); ok {
			if v, ok := stringValue(es.X); ok {
				return v, nil
			}
		}
	}
	return "", fmt.Errorf("not a string: %s", s)
}

// A loadArg is a loaded name: load(module, to=from).
type loadArg struct {
	to, from string
}

// organizeLoads returns the edits that organize the file's load
// statements: sorted by label, each with its names sorted, duplicate
// loads of a module merged, and unused names removed. It returns nil
// if the loads are already organized, or the file cannot be analyzed.
func organizeLoads(a *analysis, m *Mapper) []protocol.TextEdit {
	f := a.file()
	if f == nil {
		return nil
	}
	// Count the uses of each binding.
	uses := make(map[*resolve.Binding]int)
	syntax.Walk(f, func(n syntax.Node) bool {
		if _, ok := n.(*syntax.LoadStmt); ok {
			return false
		}
		if id, ok := n.(*syntax.Ident); ok {
			if b := bindingOf(id); b != nil {
				uses[canonical(b)]++
			}
		}
		return true
	})
	var loads []*syntax.LoadStmt
	for _, stmt := range f.Stmts {
		if load, ok := stmt.(*syntax.LoadStmt); ok {
			loads = append(loads, load)
		}
	}
	if len(loads) == 0 {
		return nil
	}
	byModule := make(map[string]map[loadArg]bool)
	var modules []string
	for _, load := range loads {
		mod := load.ModuleName()
		if byModule[mod] == nil {
			byModule[mod] = make(map[loadArg]bool)
			modules = append(modules, mod)
		}
		for i, to := range load.To {
			b := bindingOf(to)
			// A name is unused if nothing refers to it.
			if b != nil && uses[canonical(b)] == 0 {
				continue
			}
			byModule[mod][loadArg{to.Name, load.From[i].Name}] = true
		}
	}
	sort.Strings(modules)
	var b strings.Builder
	for _, mod := range modules {
		args := make([]loadArg, 0, len(byModule[mod]))
		for arg := range byModule[mod] {
			args = append(args, arg)
		}
		if len(args) == 0 {
			continue
		}
		sort.Slice(args, func(i, j int) bool {
			if args[i].to != args[j].to {
				return args[i].to < args[j].to
			}
			return args[i].from < args[j].from
		})
		b.WriteString(formatLoad(mod, args))
	}
	text := b.String()

	// The current text of the loads, as they would be replaced: if
	// the loads are one block of lines, compare the block.
	first := m.syntaxOffset(startPos(loads[0]))
	lineStart := first
	for lineStart > 0 && a.content[lineStart-1] != '\n' {
		lineStart--
	}
	var edits []protocol.TextEdit
	var cur strings.Builder
	for i, load := range loads {
		s := m.syntaxOffset(startPos(load))
		for s > 0 && a.content[s-1] != '\n' {
			s--
		}
		e := lineAfter(a.content, m.syntaxOffset(endPos(load)))
		cur.Write(a.content[s:e])
		if i == 0 {
			edits = append(edits, protocol.TextEdit{Range: m.rangeOf(s, e), NewText: text})
		} else {
			edits = append(edits, protocol.TextEdit{Range: m.rangeOf(s, e), NewText: ""})
		}
	}
	if normalizeSpace(cur.String()) == normalizeSpace(text) {
		return nil
	}
	return edits
}

func normalizeSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// formatLoad formats a load statement as the formatter does.
func formatLoad(mod string, args []loadArg) string {
	parts := []string{syntax.Quote(mod, false)}
	for _, arg := range args {
		if arg.to == arg.from {
			parts = append(parts, syntax.Quote(arg.from, false))
		} else {
			parts = append(parts, arg.to+" = "+syntax.Quote(arg.from, false))
		}
	}
	line := "load(" + strings.Join(parts, ", ") + ")\n"
	if len(line) <= 80 {
		return line
	}
	return "load(\n    " + strings.Join(parts, ",\n    ") + ",\n)\n"
}

// Formatting returns the edit that formats the file.
func Formatting(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.DocumentFormattingParams) ([]protocol.TextEdit, error) {
	name := URIToPath(p.TextDocument.URI)
	content, err := snap.ReadFile(name)
	if err != nil {
		return nil, err
	}
	fopts := snap.Loader(name).Options(name)
	if strings.HasSuffix(name, iface.Ext) {
		fopts = iface.FileOptions()
	}
	out, err := format.Source(name, content, fopts)
	if err != nil {
		return nil, fmt.Errorf("cannot format %s: %v", name, err)
	}
	if string(out) == string(content) {
		return []protocol.TextEdit{}, nil
	}
	m := NewMapper(content, opts.UTF8)
	return []protocol.TextEdit{{Range: m.rangeOf(0, len(content)), NewText: string(out)}}, nil
}
