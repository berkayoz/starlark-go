// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.starlark.net/lsp/project"
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/syntax"
	"go.starlark.net/types/iface"
)

// isStarlark reports whether the file is a Starlark or interface file.
func isStarlark(name string) bool {
	return strings.HasSuffix(name, ".star") || strings.HasSuffix(name, iface.Ext)
}

// diagnose computes and publishes (or asks the client to pull) the
// diagnostics of the open files.
func (s *server) diagnose() {
	defer func() {
		if r := recover(); r != nil {
			s.logf("panic computing diagnostics: %v", r)
		}
	}()
	snap := s.session.snapshot()
	caps := s.capabilities()
	if caps.pullDiagnostics {
		if caps.diagnosticRefresh {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			s.conn.Call(ctx, protocol.MethodWorkspaceDiagnosticRefresh, nil, nil)
			cancel()
		}
	} else {
		for _, name := range snap.OpenFiles() {
			if !isStarlark(name) {
				continue
			}
			diags := s.fileDiagnostics(snap, name, caps.utf8)
			s.publish(name, snap.overlay(name).Version, diags)
		}
	}
	s.publishRebuildErrors(snap, caps)
	s.session.retain(snap)
}

// publishRebuildErrors publishes the rebuild errors of the files that
// are not open, which the client neither pulls diagnostics for nor
// receives them for as open files, even in pull mode, and clears
// those it published before that are gone or whose files are now
// open (whose diagnostics then include them).
func (s *server) publishRebuildErrors(snap *snapshot, caps clientCaps) {
	errs := s.rebuild.diagnostics()
	s.mu.Lock()
	shown := s.rebuildShown
	s.rebuildShown = make(map[string]bool)
	s.mu.Unlock()
	for name, diags := range errs {
		if snap.overlay(name) == nil {
			s.publish(name, 0, s.rebuildDiagnostics(snap, name, diags, caps.utf8))
			s.mu.Lock()
			s.rebuildShown[name] = true
			s.mu.Unlock()
		}
	}
	for name := range shown {
		if _, ok := errs[name]; ok && snap.overlay(name) == nil {
			continue
		}
		if snap.overlay(name) == nil || caps.pullDiagnostics {
			s.publish(name, 0, nil)
		}
	}
}

// publish publishes diagnostics if they changed.
func (s *server) publish(name string, version int32, diags []protocol.Diagnostic) {
	if diags == nil {
		diags = []protocol.Diagnostic{}
	}
	data, _ := json.Marshal(diags)
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	s.mu.Lock()
	same := s.published[name] == hash
	s.published[name] = hash
	s.mu.Unlock()
	if same {
		return
	}
	s.conn.Notify(protocol.MethodTextDocumentPublishDiagnostics, &protocol.PublishDiagnosticsParams{
		URI:         pathToURI(name),
		Version:     version,
		Diagnostics: diags,
	})
}

func (s *server) clearDiagnostics(name string) {
	if s.capabilities().pullDiagnostics {
		return
	}
	if _, ok := s.rebuild.diagnostics()[name]; ok {
		return
	}
	s.publish(name, 0, nil)
}

func (s *server) pullDiagnostics(ctx context.Context, snap *snapshot, p *protocol.DocumentDiagnosticParams) (any, error) {
	name := uriToPath(p.TextDocument.URI)
	var items []protocol.Diagnostic
	if name != "" && isStarlark(name) {
		items = s.fileDiagnostics(snap, name, s.utf8())
	}
	if items == nil {
		items = []protocol.Diagnostic{}
	}
	return &protocol.RelatedFullDocumentDiagnosticReport{
		FullDocumentDiagnosticReport: protocol.FullDocumentDiagnosticReport{Kind: "full", Items: items},
	}, nil
}

// suggestionRE matches the spelling suggestion of an error message.
var suggestionRE = regexp.MustCompile(`\(did you mean (.+)\?\)$`)

// suggestion returns the spelling suggestion of an error message.
func suggestion(msg string) (string, bool) {
	m := suggestionRE.FindStringSubmatch(msg)
	if m == nil {
		return "", false
	}
	s := m[1]
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		s = s[1 : len(s)-1]
	}
	s = strings.TrimPrefix(s, ".")
	return s, true
}

// diagnosticData is the data of a diagnostic with a suggestion.
type diagnosticData struct {
	Suggestion string `json:"suggestion,omitempty"`
}

// fileDiagnostics returns the diagnostics of a file.
func (s *server) fileDiagnostics(snap *snapshot, name string, utf8 bool) []protocol.Diagnostic {
	content, err := snap.ReadFile(name)
	if err != nil {
		return nil
	}
	m := newMapper(content, utf8)
	var diags []protocol.Diagnostic
	if _, err := snap.Project(name); err != nil {
		diags = append(diags, protocol.Diagnostic{
			Range:    protocol.Range{},
			Severity: protocol.DiagnosticSeverityError,
			Source:   "starlark",
			Message:  fmt.Sprintf("invalid project file: %v", err),
		})
	}
	mod, err := snap.Load(name)
	if err != nil {
		return diags
	}
	for _, e := range mod.Errors() {
		if e.Pos.IsValid() && e.Pos.Filename() != name {
			continue
		}
		d := protocol.Diagnostic{
			Range:    tokenRange(m, e.Pos),
			Severity: protocol.DiagnosticSeverityError,
			Source:   "starlark",
			Message:  e.Msg,
		}
		if sug, ok := suggestion(e.Msg); ok {
			d.Data = diagnosticData{Suggestion: sug}
		}
		diags = append(diags, d)
	}
	diags = append(diags, s.rebuildDiagnostics(snap, name, s.rebuild.diagnostics()[name], utf8)...)
	return diags
}

func (s *server) rebuildDiagnostics(snap *snapshot, name string, msgs []string, utf8 bool) []protocol.Diagnostic {
	var diags []protocol.Diagnostic
	for _, msg := range msgs {
		diags = append(diags, protocol.Diagnostic{
			Severity: protocol.DiagnosticSeverityError,
			Source:   "starlark rebuild",
			Message:  msg,
		})
	}
	return diags
}

// tokenRange returns the range of the token at a syntax position: an
// identifier, a number, or a string literal; or the rest of the line
// if the column is unknown.
func tokenRange(m *mapper, p syntax.Position) protocol.Range {
	if !p.IsValid() || p.Line < 1 {
		return protocol.Range{}
	}
	if p.Col < 1 {
		p.Col = 1
		start := m.syntaxOffset(p)
		if start < 0 {
			return protocol.Range{}
		}
		end := start
		for end < len(m.content) && m.content[end] != '\n' && m.content[end] != '\r' {
			end++
		}
		return m.rangeOf(start, end)
	}
	start := m.syntaxOffset(p)
	if start < 0 {
		return protocol.Range{}
	}
	end := tokenEnd(m.content, start)
	// x.f: the error of a field is at the dot; include the name.
	if end == start+1 && m.content[start] == '.' {
		if e := tokenEnd(m.content, end); e > end && isWordByte(m.content[end]) {
			end = e
		}
	}
	return m.rangeOf(start, end)
}

// tokenEnd returns the end of the token starting at offset start.
func tokenEnd(content []byte, start int) int {
	if start >= len(content) {
		return start
	}
	r, size := utf8.DecodeRune(content[start:])
	switch {
	case r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
		end := start
		for end < len(content) {
			r, size := utf8.DecodeRune(content[end:])
			if !(r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
				break
			}
			end += size
		}
		// A string with a prefix (b"...", r"...").
		if end < len(content) && (content[end] == '"' || content[end] == '\'') && end-start <= 2 {
			return stringEnd(content, end)
		}
		return end
	case r == '"' || r == '\'':
		return stringEnd(content, start)
	case r == '\n' || r == '\r':
		return start
	}
	return start + size
}

// stringEnd returns the end of the string literal starting at a quote.
func stringEnd(content []byte, start int) int {
	q := content[start]
	triple := start+2 < len(content) && content[start+1] == q && content[start+2] == q
	i := start + 1
	if triple {
		i = start + 3
	}
	for i < len(content) {
		c := content[i]
		switch {
		case c == '\\':
			i += 2
			continue
		case c == q:
			if !triple {
				return i + 1
			}
			if i+2 < len(content) && content[i+1] == q && content[i+2] == q {
				return i + 3
			}
		case c == '\n' && !triple:
			return i
		}
		i++
	}
	return len(content)
}

// rangeOf returns the LSP range of a byte range.
func (m *mapper) rangeOf(start, end int) protocol.Range {
	sl, sc := m.position(start)
	el, ec := m.position(end)
	return protocol.Range{Start: protocol.Position{Line: sl, Character: sc}, End: protocol.Position{Line: el, Character: ec}}
}

// rangeOfLoc returns the LSP range of a location in the mapper's file.
func (m *mapper) rangeOfLoc(l location) protocol.Range {
	start := m.syntaxOffset(l.start)
	end := m.syntaxOffset(l.end)
	if start < 0 {
		return protocol.Range{}
	}
	if end < start {
		end = start
	}
	return m.rangeOf(start, end)
}

// findProjectFiles returns the project files in a directory tree,
// skipping hidden directories and node_modules.
func findProjectFiles(snap *snapshot, dir string) []string {
	files, _ := snap.listTree(dir, func(d string) bool { return filepath.Base(d) == "node_modules" })
	var names []string
	for _, name := range files {
		if filepath.Base(name) == project.FileName {
			names = append(names, name)
		}
	}
	return names
}
