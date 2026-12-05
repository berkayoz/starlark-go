// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.starlark.net/internal/session"
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/syntax"
	"go.starlark.net/types/iface"
)

// IsStarlark reports whether the file is a Starlark or interface file.
func IsStarlark(name string) bool {
	return strings.HasSuffix(name, ".star") || strings.HasSuffix(name, iface.Ext)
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

// Diagnostics returns the diagnostics of the named file: an invalid
// description of its project, and the errors of its module (parse,
// resolve, load, and type errors), followed by the external
// diagnostics if the file could be loaded. If utf8 is set, the
// ranges are in UTF-8 bytes; otherwise in UTF-16 code units.
func Diagnostics(snap *session.Snapshot, name string, utf8 bool, external []protocol.Diagnostic) []protocol.Diagnostic {
	content, err := snap.ReadFile(name)
	if err != nil {
		return nil
	}
	m := NewMapper(content, utf8)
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
			Range:    m.TokenRange(e.Pos),
			Severity: protocol.DiagnosticSeverityError,
			Source:   "starlark",
			Message:  e.Msg,
		}
		if sug, ok := suggestion(e.Msg); ok {
			d.Data = diagnosticData{Suggestion: sug}
		}
		diags = append(diags, d)
	}
	diags = append(diags, external...)
	return diags
}

// DriverSeverity returns the protocol severity of the severity of a
// host driver's diagnostic (see [hostapi.Diagnostic]).
func DriverSeverity(sev string) protocol.DiagnosticSeverity {
	switch sev {
	case "warning":
		return protocol.DiagnosticSeverityWarning
	case "info":
		return protocol.DiagnosticSeverityInformation
	}
	return protocol.DiagnosticSeverityError
}

// TokenRange returns the range of the token at a syntax position: an
// identifier, a number, or a string literal; or the rest of the line
// if the column is unknown.
func (m *Mapper) TokenRange(p syntax.Position) protocol.Range {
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
func (m *Mapper) rangeOf(start, end int) protocol.Range {
	sl, sc := m.position(start)
	el, ec := m.position(end)
	return protocol.Range{Start: protocol.Position{Line: sl, Character: sc}, End: protocol.Position{Line: el, Character: ec}}
}

// rangeOfLoc returns the LSP range of a location in the mapper's file.
func (m *Mapper) rangeOfLoc(l location) protocol.Range {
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
