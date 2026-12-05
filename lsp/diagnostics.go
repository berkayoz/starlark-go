// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"

	"go.starlark.net/internal/ide"
	"go.starlark.net/internal/session"
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/syntax"
)

// diagnose computes and publishes the diagnostics of the open files,
// and the external diagnostics of the files that are not open.
//
// Diagnostics are pushed (textDocument/publishDiagnostics), as by most
// language servers; the server does not offer pull diagnostics.
func (s *server) diagnose() {
	defer func() {
		if r := recover(); r != nil {
			s.logf("panic computing diagnostics: %v", r)
		}
	}()
	snap := s.session.Snapshot()
	utf8 := s.utf8()
	for _, name := range snap.OpenFiles() {
		if !ide.IsStarlark(name) {
			continue
		}
		if snap.Pending(name) {
			// The file's host project is being queried: its
			// diagnostics are computed when the query finishes.
			continue
		}
		diags := ide.Diagnostics(snap, name, utf8, s.externalDiagnostics(snap, name, utf8))
		s.publish(name, snap.Overlay(name).Version, diags)
	}
	// Files with external diagnostics that are not open Starlark
	// files (an open Starlark file's diagnostics include them), such
	// as a host's marker file.
	external := func(name string) bool { return snap.Overlay(name) == nil || !ide.IsStarlark(name) }
	version := func(name string) int32 {
		if o := snap.Overlay(name); o != nil {
			return o.Version
		}
		return 0
	}
	ext := s.externalFiles()
	for name := range ext {
		if external(name) {
			s.publish(name, version(name), s.externalDiagnostics(snap, name, utf8))
		}
	}
	// Clear those published before whose diagnostics are gone.
	s.mu.Lock()
	shown := s.externalShown
	s.externalShown = make(map[string]bool)
	for name := range ext {
		if external(name) {
			s.externalShown[name] = true
		}
	}
	s.mu.Unlock()
	for name := range shown {
		if !ext[name] && external(name) {
			s.publish(name, version(name), nil)
		}
	}
	s.session.Retain(snap)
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
		URI:         ide.PathToURI(name),
		Version:     version,
		Diagnostics: diags,
	})
}

// clearDiagnostics clears the diagnostics of a closed file, unless it
// has external diagnostics, which the next round of diagnostics
// publishes.
func (s *server) clearDiagnostics(name string) {
	if s.externalFiles()[name] {
		return
	}
	s.publish(name, 0, nil)
}

// An externalDiagnostic is a diagnostic that comes from outside the
// checker, such as a problem reported by a host, about a file that
// may or may not be open.
type externalDiagnostic struct {
	Line     int // 1-based; 0 means the whole file
	Col      int // 1-based, in Unicode code points; 0 means the whole line
	Severity protocol.DiagnosticSeverity
	Source   string
	Message  string
}

// setExternalDiagnostics replaces the external diagnostics of an
// origin (such as a project), by file name, and schedules their
// publication: an open file's diagnostics include them, and they are
// published for files that are not open too. Setting none clears
// them.
func (s *server) setExternalDiagnostics(origin string, byFile map[string][]externalDiagnostic) {
	s.mu.Lock()
	if len(byFile) == 0 {
		delete(s.external, origin)
	} else {
		s.external[origin] = byFile
	}
	s.mu.Unlock()
	s.changed()
}

// externalFiles returns the names of the files with external
// diagnostics.
func (s *server) externalFiles() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make(map[string]bool)
	for _, byFile := range s.external {
		for name, diags := range byFile {
			if len(diags) > 0 {
				names[name] = true
			}
		}
	}
	return names
}

// externalDiagnostics returns the external diagnostics of the named
// file, in order of their origins.
func (s *server) externalDiagnostics(snap *session.Snapshot, name string, utf8 bool) []protocol.Diagnostic {
	s.mu.Lock()
	var origins []string
	for origin, byFile := range s.external {
		if len(byFile[name]) > 0 {
			origins = append(origins, origin)
		}
	}
	sort.Strings(origins)
	var ext []externalDiagnostic
	for _, origin := range origins {
		ext = append(ext, s.external[origin][name]...)
	}
	s.mu.Unlock()
	if len(ext) == 0 {
		return nil
	}
	var m *ide.Mapper
	if content, err := snap.ReadFile(name); err == nil {
		m = ide.NewMapper(content, utf8)
	}
	var diags []protocol.Diagnostic
	for _, e := range ext {
		var rng protocol.Range
		if e.Line > 0 {
			if m != nil {
				rng = m.TokenRange(syntax.MakePosition(&name, int32(e.Line), int32(e.Col)))
			} else {
				rng.Start.Line, rng.End.Line = uint32(e.Line-1), uint32(e.Line-1)
			}
		}
		sev := e.Severity
		if sev == 0 {
			sev = protocol.DiagnosticSeverityError
		}
		diags = append(diags, protocol.Diagnostic{
			Range:    rng,
			Severity: sev,
			Source:   e.Source,
			Message:  e.Message,
		})
	}
	return diags
}
