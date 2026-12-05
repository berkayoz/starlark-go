// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Marker tests.
//
// Each archive in testdata/*.txtar is a fixture project: source
// files, interface files, and static descriptions (starlark.json). In
// a file, the character ‸ marks a cursor (it is removed from the
// file), and comments of the form "#@ directive" state what the
// server must answer at the most recent cursor of the file. A
// directive comment is either on the line of the cursor, after it, or
// on a following line of its own (necessary when the cursor is inside
// an unterminated string).
//
// Directives (locations are path:line:col, with the path relative to
// the archive root and the column in runes, 1-based, or path:line):
//
//	diag: SUBSTR          a diagnostic starts at the cursor and contains SUBSTR
//	                      (every diagnostic of an opened file must be expected)
//	anydiags: yes         the diagnostics of the file are not checked
//	hover: SUBSTR         the hover text contains SUBSTR ("none": no hover)
//	hover!: SUBSTR        the hover text does not contain SUBSTR
//	def: LOC, ...         the definitions ("none": no definition)
//	typedef: LOC, ...     the type definitions
//	complete: A, B        the completion labels include A and B
//	complete!: A, B       ... exclude A and B
//	detail(A): TEXT       the detail of the completion A is TEXT
//	doc(A): SUBSTR        the documentation of A contains SUBSTR
//	insert(A): TEXT       the text inserted by A is TEXT
//	import(A): SUBSTR     an additional edit of A inserts text containing SUBSTR
//	sig: SUBSTR           the signature help label contains SUBSTR
//	param: TEXT           the active parameter's label is TEXT
//	refs: LOC, ...        the references, including the declaration (exactly)
//	highlight: LOC, ...   the highlights (exactly; a "w" suffix means a write)
//	rename(NEW): LOC, ... the edits of a rename to NEW, by start (exactly)
//	possible: LOC, ...    the edits of the rename annotated as possible references
//	norename: SUBSTR      prepareRename fails with an error containing SUBSTR
//	incoming: NAME, ...   the callers (call hierarchy) of the function
//	outgoing: NAME, ...   the callees
//	fix: TITLE            a quick fix titled TITLE exists for the diagnostic at the cursor
//	symbols: OUTLINE      the document symbols of the file, as "name:kind{children}"
//	wsymbols(Q): N@P, ... workspace symbols for query Q include N in file P
//
// Sections named want-format/PATH and want-organize/PATH (not
// written to disk) give the expected result of formatting PATH and of
// organizing its loads.
//
// Each archive runs with both position encodings, UTF-16 and UTF-8.

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"go.starlark.net/internal/ide"
	"go.starlark.net/lsp/protocol"
)

const cursor = "‸"

// A marker is a cursor and its directives.
type marker struct {
	file       string // archive-relative path
	off        int    // byte offset in the file (after removing markers)
	line, col  int    // 1-based line and rune column
	directives []directive
}

type directive struct {
	name string // e.g. "hover", "complete!", "detail"
	arg  string // the parenthesized argument, if any
	want string
	line int // line of the directive, for messages
}

var directiveRE = regexp.MustCompile(`^([a-z]+!?)(?:\(([^)]*)\))?:\s?(.*)$`)

// extractMarkers removes the cursors from the files and collects
// them with their directives.
func extractMarkers(t *testing.T, files []archiveFile) ([]archiveFile, []*marker) {
	var out []archiveFile
	var markers []*marker
	for _, f := range files {
		if strings.HasPrefix(f.name, "want-") {
			out = append(out, f)
			continue
		}
		var b strings.Builder
		var last *marker
		lines := strings.SplitAfter(f.data, "\n")
		for i, line := range lines {
			// Cursors.
			for {
				j := strings.Index(line, cursor)
				if j < 0 {
					break
				}
				before := b.String() + line[:j]
				lineStart := strings.LastIndex(before, "\n") + 1
				m := &marker{
					file: f.name,
					off:  len(before),
					line: i + 1,
					col:  utf8.RuneCountInString(before[lineStart:]) + 1,
				}
				markers = append(markers, m)
				last = m
				line = line[:j] + line[j+len(cursor):]
			}
			// Directives.
			for _, seg := range strings.Split(line, "#@")[1:] {
				seg = strings.TrimSpace(seg)
				mm := directiveRE.FindStringSubmatch(seg)
				if mm == nil {
					t.Fatalf("%s:%d: invalid directive %q", f.name, i+1, seg)
				}
				if last == nil {
					t.Fatalf("%s:%d: directive without a cursor", f.name, i+1)
				}
				last.directives = append(last.directives, directive{name: mm[1], arg: mm[2], want: strings.TrimSpace(mm[3]), line: i + 1})
			}
			b.WriteString(line)
		}
		out = append(out, archiveFile{f.name, b.String()})
	}
	return out, markers
}

func TestMarkers(t *testing.T) {
	archives, err := filepath.Glob("testdata/*.txtar")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range archives {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		ar := parseArchive(string(data))
		for _, enc := range []string{"utf16", "utf8"} {
			t.Run(strings.TrimSuffix(filepath.Base(name), ".txtar")+"/"+enc, func(t *testing.T) {
				t.Parallel()
				runMarkers(t, ar, enc == "utf8")
			})
		}
	}
}

// runMarkers runs the marker tests of an archive.
func runMarkers(t *testing.T, ar *archive, utf8 bool) {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	files, markers := extractMarkers(t, ar.files)
	var disk []archiveFile
	contents := make(map[string]string)
	for _, f := range files {
		if !strings.HasPrefix(f.name, "want-") {
			disk = append(disk, f)
			contents[f.name] = f.data
		}
	}
	writeFiles(t, root, disk)
	c := newClient(t, root, clientOptions{utf8: utf8})
	r := &runner{t: t, c: c, root: root, contents: contents, utf8: utf8}

	// Open the files that have markers.
	opened := make(map[string]bool)
	for _, m := range markers {
		if !opened[m.file] {
			opened[m.file] = true
			c.open(r.abs(m.file), contents[m.file])
		}
	}
	// Diagnostics of opened files.
	for _, file := range slices.Sorted(maps.Keys(opened)) {
		if !hasDirective(markers, file, "anydiags") {
			r.checkDiagnostics(file, markers)
		}
	}
	for _, m := range markers {
		for _, d := range m.directives {
			r.run(m, d)
		}
	}
	// Golden sections.
	for _, f := range files {
		switch {
		case strings.HasPrefix(f.name, "want-format/"):
			r.checkFormat(strings.TrimPrefix(f.name, "want-format/"), f.data)
		case strings.HasPrefix(f.name, "want-organize/"):
			r.checkOrganize(strings.TrimPrefix(f.name, "want-organize/"), f.data)
		}
	}
}

type runner struct {
	t        *testing.T
	c        *client
	root     string
	contents map[string]string // by archive path
	utf8     bool
}

func (r *runner) abs(name string) string { return filepath.Join(r.root, filepath.FromSlash(name)) }

func (r *runner) rel(name string) string {
	rel, err := filepath.Rel(r.root, name)
	if err != nil || strings.HasPrefix(rel, "..") {
		return name
	}
	return filepath.ToSlash(rel)
}

// pos returns the LSP position of a marker.
func (r *runner) pos(m *marker) protocol.Position {
	return lspPosition(r.contents[m.file], m.off, r.utf8)
}

// locString formats an LSP location as path:line:col.
func (r *runner) locString(uri protocol.DocumentURI, p protocol.Position) string {
	name := r.rel(ide.URIToPath(uri))
	content, ok := r.contents[name]
	if !ok {
		data, _ := os.ReadFile(ide.URIToPath(uri))
		content = string(data)
	}
	off := ide.NewMapper([]byte(content), r.utf8).Offset(p.Line, p.Character)
	before := content[:off]
	line := strings.Count(before, "\n") + 1
	col := utf8.RuneCountInString(before[strings.LastIndex(before, "\n")+1:]) + 1
	return fmt.Sprintf("%s:%d:%d", name, line, col)
}

func (r *runner) errorf(m *marker, d directive, format string, args ...any) {
	r.t.Helper()
	r.t.Errorf("%s:%d: %s: %s", m.file, d.line, d.name, fmt.Sprintf(format, args...))
}

func (r *runner) textDoc(m *marker) map[string]any {
	return map[string]any{"textDocument": map[string]any{"uri": ide.PathToURI(r.abs(m.file))}, "position": r.pos(m)}
}

func splitList(s string) []string {
	if s == "" || s == "none" {
		return nil
	}
	var out []string
	for _, x := range strings.Split(s, ", ") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// matchLocs compares locations, where a wanted location may omit the column.
func matchLocs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	sort.Strings(got)
	sort.Strings(want)
	used := make([]bool, len(got))
	for _, w := range want {
		found := false
		for i, g := range got {
			if used[i] {
				continue
			}
			if g == w || strings.Count(w, ":") == 1 && strings.HasPrefix(g, w+":") {
				used[i] = true
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (r *runner) checkDiagnostics(file string, markers []*marker) {
	r.t.Helper()
	var report struct{ Items []protocol.Diagnostic }
	report.Items = r.c.pushedDiagnostics(r.abs(file))
	type want struct {
		m *marker
		d directive
	}
	var wants []want
	for _, m := range markers {
		if m.file != file {
			continue
		}
		for _, d := range m.directives {
			if d.name == "diag" {
				wants = append(wants, want{m, d})
			}
		}
	}
	matched := make([]bool, len(report.Items))
	for _, w := range wants {
		p := r.pos(w.m)
		found := false
		for i, d := range report.Items {
			if !matched[i] && d.Range.Start == p && strings.Contains(d.Message, w.d.want) {
				matched[i] = true
				found = true
				break
			}
		}
		if !found {
			var got []string
			for _, d := range report.Items {
				got = append(got, fmt.Sprintf("%s: %s", r.locString(ide.PathToURI(r.abs(file)), d.Range.Start), d.Message))
			}
			r.errorf(w.m, w.d, "no diagnostic %q at %d:%d; got:\n\t%s", w.d.want, w.m.line, w.m.col, strings.Join(got, "\n\t"))
		}
	}
	for i, d := range report.Items {
		if !matched[i] {
			r.t.Errorf("%s: unexpected diagnostic: %s", r.locString(ide.PathToURI(r.abs(file)), d.Range.Start), d.Message)
		}
	}
}

func (r *runner) run(m *marker, d directive) {
	r.t.Helper()
	switch d.name {
	case "diag", "anydiags":
		// checked by checkDiagnostics
	case "hover", "hover!":
		var h *protocol.Hover
		r.c.call(protocol.MethodTextDocumentHover, r.textDoc(m), &h)
		text := ""
		if h != nil {
			if mc, ok := h.Contents.Value.(protocol.MarkupContent); ok {
				text = mc.Value
			}
		}
		switch {
		case d.name == "hover" && d.want == "none":
			if text != "" {
				r.errorf(m, d, "got hover %q, want none", text)
			}
		case d.name == "hover" && !strings.Contains(text, d.want):
			r.errorf(m, d, "hover does not contain %q:\n%s", d.want, text)
		case d.name == "hover!" && strings.Contains(text, d.want):
			r.errorf(m, d, "hover contains %q:\n%s", d.want, text)
		}
	case "def", "typedef":
		method := protocol.MethodTextDocumentDefinition
		if d.name == "typedef" {
			method = protocol.MethodTextDocumentTypeDefinition
		}
		var locs []protocol.Location
		r.c.call(method, r.textDoc(m), &locs)
		var got []string
		for _, l := range locs {
			got = append(got, r.locString(l.URI, l.Range.Start))
		}
		if !matchLocs(got, splitList(d.want)) {
			r.errorf(m, d, "got %v, want %s", got, d.want)
		}
	case "complete", "complete!", "detail", "doc", "insert", "import":
		items := r.complete(m)
		byLabel := make(map[string]protocol.CompletionItem)
		var labels []string
		for _, it := range items {
			byLabel[it.Label] = it
			labels = append(labels, it.Label)
		}
		switch d.name {
		case "complete":
			for _, l := range splitList(d.want) {
				if _, ok := byLabel[l]; !ok {
					r.errorf(m, d, "no completion %q in %v", l, abbrev(labels))
				}
			}
		case "complete!":
			for _, l := range splitList(d.want) {
				if _, ok := byLabel[l]; ok {
					r.errorf(m, d, "unexpected completion %q", l)
				}
			}
		default:
			it, ok := byLabel[d.arg]
			if !ok {
				r.errorf(m, d, "no completion %q in %v", d.arg, abbrev(labels))
				return
			}
			switch d.name {
			case "detail":
				if it.Detail != d.want {
					r.errorf(m, d, "detail of %q is %q, want %q", d.arg, it.Detail, d.want)
				}
			case "doc":
				doc := ""
				if mc, ok := it.Documentation.Value.(protocol.MarkupContent); ok {
					doc = mc.Value
				}
				if !strings.Contains(doc, d.want) {
					r.errorf(m, d, "doc of %q is %q, want it to contain %q", d.arg, doc, d.want)
				}
			case "insert":
				te, _ := it.TextEdit.Value.(protocol.TextEdit)
				if strings.TrimSpace(te.NewText) != d.want {
					r.errorf(m, d, "%q inserts %q, want %q", d.arg, te.NewText, d.want)
				}
			case "import":
				found := false
				var texts []string
				for _, e := range it.AdditionalTextEdits {
					texts = append(texts, e.NewText)
					if strings.Contains(e.NewText, d.want) {
						found = true
					}
				}
				if !found {
					r.errorf(m, d, "additional edits of %q are %q, want one containing %q", d.arg, texts, d.want)
				}
			}
		}
	case "sig", "param":
		var sh *protocol.SignatureHelp
		r.c.call(protocol.MethodTextDocumentSignatureHelp, r.textDoc(m), &sh)
		if sh == nil || len(sh.Signatures) == 0 {
			r.errorf(m, d, "no signature help")
			return
		}
		sig := sh.Signatures[0]
		if d.name == "sig" {
			if !strings.Contains(sig.Label, d.want) {
				r.errorf(m, d, "signature %q does not contain %q", sig.Label, d.want)
			}
			return
		}
		active := -1
		if sh.ActiveParameter != nil {
			active = int(*sh.ActiveParameter)
		}
		got := ""
		if active >= 0 && active < len(sig.Parameters) {
			got = paramLabel(sig.Label, sig.Parameters[active])
		}
		if got != d.want {
			r.errorf(m, d, "active parameter is %q, want %q (signature %q)", got, d.want, sig.Label)
		}
	case "refs":
		var locs []protocol.Location
		p := r.textDoc(m)
		p["context"] = map[string]any{"includeDeclaration": true}
		r.c.call(protocol.MethodTextDocumentReferences, p, &locs)
		var got []string
		for _, l := range locs {
			got = append(got, r.locString(l.URI, l.Range.Start))
		}
		if !matchLocs(got, splitList(d.want)) {
			r.errorf(m, d, "got %v, want %s", got, d.want)
		}
	case "highlight":
		var hs []protocol.DocumentHighlight
		r.c.call(protocol.MethodTextDocumentDocumentHighlight, r.textDoc(m), &hs)
		var got []string
		uri := ide.PathToURI(r.abs(m.file))
		for _, h := range hs {
			s := r.locString(uri, h.Range.Start)
			s = s[strings.Index(s, ":")+1:]
			if h.Kind == protocol.DocumentHighlightKindWrite {
				s += "w"
			}
			got = append(got, s)
		}
		want := splitList(d.want)
		sort.Strings(got)
		sort.Strings(want)
		if strings.Join(got, ", ") != strings.Join(want, ", ") {
			r.errorf(m, d, "got %v, want %v", got, want)
		}
	case "rename", "possible":
		var we *protocol.WorkspaceEdit
		p := r.textDoc(m)
		p["newName"] = d.arg
		if d.name == "possible" {
			p["newName"] = "renamed"
		}
		if err := r.c.tryCall(protocol.MethodTextDocumentRename, p, &we); err != nil {
			r.errorf(m, d, "%v", err)
			return
		}
		var sure, possible []string
		for _, dc := range we.DocumentChanges {
			tde, ok := dc.Value.(protocol.TextDocumentEdit)
			if !ok {
				continue
			}
			for _, e := range tde.Edits {
				switch e := e.Value.(type) {
				case protocol.TextEdit:
					sure = append(sure, r.locString(tde.TextDocument.URI, e.Range.Start))
				case protocol.AnnotatedTextEdit:
					possible = append(possible, r.locString(tde.TextDocument.URI, e.Range.Start))
				}
			}
		}
		for uri, edits := range we.Changes {
			for _, e := range edits {
				sure = append(sure, r.locString(uri, e.Range.Start))
			}
		}
		got := sure
		if d.name == "possible" {
			got = possible
			if len(possible) > 0 && we.ChangeAnnotations["possible"].NeedsConfirmation != true {
				r.errorf(m, d, "possible references do not need confirmation")
			}
		}
		if !matchLocs(got, splitList(d.want)) {
			r.errorf(m, d, "got %v, want %s", got, d.want)
		}
	case "norename":
		var res json.RawMessage
		err := r.c.tryCall(protocol.MethodTextDocumentPrepareRename, r.textDoc(m), &res)
		if err == nil || !strings.Contains(err.Error(), d.want) {
			r.errorf(m, d, "prepareRename: got %v (%s), want error containing %q", err, res, d.want)
		}
	case "incoming", "outgoing":
		var items []protocol.CallHierarchyItem
		r.c.call(protocol.MethodTextDocumentPrepareCallHierarchy, r.textDoc(m), &items)
		if len(items) != 1 {
			r.errorf(m, d, "prepareCallHierarchy returned %d items", len(items))
			return
		}
		var got []string
		if d.name == "incoming" {
			var calls []protocol.CallHierarchyIncomingCall
			r.c.call(protocol.MethodCallHierarchyIncomingCalls, map[string]any{"item": items[0]}, &calls)
			for _, c := range calls {
				got = append(got, c.From.Name)
			}
		} else {
			var calls []protocol.CallHierarchyOutgoingCall
			r.c.call(protocol.MethodCallHierarchyOutgoingCalls, map[string]any{"item": items[0]}, &calls)
			for _, c := range calls {
				got = append(got, c.To.Name)
			}
		}
		sort.Strings(got)
		want := splitList(d.want)
		sort.Strings(want)
		if strings.Join(got, ", ") != strings.Join(want, ", ") {
			r.errorf(m, d, "got %v, want %v", got, want)
		}
	case "fix":
		var diags []protocol.Diagnostic
		for _, diag := range r.c.pushedDiagnostics(r.abs(m.file)) {
			if diag.Range.Start == r.pos(m) {
				diags = append(diags, diag)
			}
		}
		if len(diags) == 0 {
			r.errorf(m, d, "no diagnostic at the cursor")
			return
		}
		var actions []protocol.CodeAction
		r.c.call(protocol.MethodTextDocumentCodeAction, map[string]any{
			"textDocument": map[string]any{"uri": ide.PathToURI(r.abs(m.file))},
			"range":        diags[0].Range,
			"context":      map[string]any{"diagnostics": diags, "only": []string{"quickfix"}},
		}, &actions)
		var titles []string
		for _, a := range actions {
			titles = append(titles, a.Title)
			if a.Title == d.want {
				return
			}
		}
		r.errorf(m, d, "no quick fix %q; got %q", d.want, titles)
	case "symbols":
		var syms []protocol.DocumentSymbol
		r.c.call(protocol.MethodTextDocumentDocumentSymbol, map[string]any{"textDocument": map[string]any{"uri": ide.PathToURI(r.abs(m.file))}}, &syms)
		if got := outline(syms); got != d.want {
			r.errorf(m, d, "got\n\t%s\nwant\n\t%s", got, d.want)
		}
	case "wsymbols":
		var syms []protocol.SymbolInformation
		r.c.call(protocol.MethodWorkspaceSymbol, map[string]any{"query": d.arg}, &syms)
		have := make(map[string]bool)
		for _, s := range syms {
			have[s.Name+"@"+r.rel(ide.URIToPath(s.Location.URI))] = true
		}
		for _, w := range splitList(d.want) {
			if !have[w] {
				r.errorf(m, d, "no workspace symbol %s in %v", w, slices.Sorted(maps.Keys(have)))
			}
		}
	default:
		r.errorf(m, d, "unknown directive")
	}
}

func hasDirective(markers []*marker, file, name string) bool {
	for _, m := range markers {
		if m.file == file {
			for _, d := range m.directives {
				if d.name == name {
					return true
				}
			}
		}
	}
	return false
}

func abbrev(labels []string) []string {
	if len(labels) > 40 {
		return append(labels[:40:40], "...")
	}
	return labels
}

func (r *runner) complete(m *marker) []protocol.CompletionItem {
	var list protocol.CompletionList
	r.c.call(protocol.MethodTextDocumentCompletion, r.textDoc(m), &list)
	return list.Items
}

// paramLabel returns the label of a parameter of a signature.
func paramLabel(sig string, p protocol.ParameterInformation) string {
	switch l := p.Label.Value.(type) {
	case string:
		return l
	case [2]uint32:
		u := []rune(sig)
		// Offsets are in UTF-16 code units; the labels in tests are ASCII
		// before any parameter of interest, so treat them as runes.
		if int(l[1]) <= len(u) {
			return string(u[l[0]:l[1]])
		}
	}
	return ""
}

var kindNames = map[protocol.SymbolKind]string{
	protocol.SymbolKindFunction:  "func",
	protocol.SymbolKindMethod:    "method",
	protocol.SymbolKindProperty:  "property",
	protocol.SymbolKindClass:     "class",
	protocol.SymbolKindInterface: "type",
	protocol.SymbolKindVariable:  "var",
	protocol.SymbolKindConstant:  "const",
	protocol.SymbolKindField:     "field",
}

// outline formats document symbols.
func outline(syms []protocol.DocumentSymbol) string {
	var parts []string
	for _, s := range syms {
		k := kindNames[s.Kind]
		if k == "" {
			k = strconv.Itoa(int(s.Kind))
		}
		p := s.Name + ":" + k
		if len(s.Children) > 0 {
			p += "{" + outline(s.Children) + "}"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " ")
}

// apply applies text edits to content.
func apply(content string, edits []protocol.TextEdit, utf8 bool) string {
	m := ide.NewMapper([]byte(content), utf8)
	type span struct {
		start, end int
		text       string
	}
	var spans []span
	for _, e := range edits {
		spans = append(spans, span{m.Offset(e.Range.Start.Line, e.Range.Start.Character), m.Offset(e.Range.End.Line, e.Range.End.Character), e.NewText})
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].start > spans[j].start })
	for _, s := range spans {
		content = content[:s.start] + s.text + content[s.end:]
	}
	return content
}

func (r *runner) checkFormat(file, want string) {
	var edits []protocol.TextEdit
	r.c.call(protocol.MethodTextDocumentFormatting, map[string]any{
		"textDocument": map[string]any{"uri": ide.PathToURI(r.abs(file))},
		"options":      map[string]any{"tabSize": 4, "insertSpaces": true},
	}, &edits)
	if got := apply(r.contents[file], edits, r.utf8); got != want {
		r.t.Errorf("formatting %s: got\n%s\nwant\n%s", file, got, want)
	}
}

func (r *runner) checkOrganize(file, want string) {
	var actions []protocol.CodeAction
	r.c.call(protocol.MethodTextDocumentCodeAction, map[string]any{
		"textDocument": map[string]any{"uri": ide.PathToURI(r.abs(file))},
		"range":        protocol.Range{},
		"context":      map[string]any{"diagnostics": []any{}, "only": []string{"source.organizeImports"}},
	}, &actions)
	got := r.contents[file]
	for _, a := range actions {
		if a.Kind == protocol.CodeActionKindSourceOrganizeImports && a.Edit != nil {
			got = apply(got, a.Edit.Changes[ide.PathToURI(r.abs(file))], r.utf8)
		}
	}
	if got != want {
		r.t.Errorf("organizing loads of %s: got\n%s\nwant\n%s", file, got, want)
	}
}

// lspPosition returns the LSP position of a byte offset of content, in
// UTF-8 bytes or UTF-16 code units.
func lspPosition(content string, off int, utf8 bool) protocol.Position {
	before := content[:off]
	line := strings.Count(before, "\n")
	rest := before[strings.LastIndex(before, "\n")+1:]
	char := len(rest)
	if !utf8 {
		char = len(utf16.Encode([]rune(rest)))
	}
	return protocol.Position{Line: uint32(line), Character: uint32(char)}
}
