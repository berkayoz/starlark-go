// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Host views.
//
// A view is the state of a host project, identified by the host's
// name and the project's root (the directory of its marker file): the
// last good description from the host's driver, the error of the last
// query, and the scheduling of queries. The server owns the views;
// snapshots see immutable results (session.ViewResult).
//
// When a snapshot finds a host project for which it has no result, it
// tells the server (through the session's session.HostViewFunc,
// server.useView), which starts the view's first query, and uses the
// default project of the file meanwhile; the diagnostics of such files
// are not published until the query finishes. A finished query makes
// a new snapshot (through session.Session.Update) with the view's
// result, which discards what was read from disk if the query
// succeeded, and diagnostics are computed again.
//
// A view is queried again, after a delay (the hostQueryDelay setting),
// when one of its inputs changes: a file matching its input globs, its
// marker file, the host's manifest file, or the driver program. Only
// one query of a view runs at a time; a change during a query runs
// another after it.

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/ide"
	"go.starlark.net/internal/session"
	"go.starlark.net/internal/workspace"
	"go.starlark.net/lsp/protocol"
)

// A hostView is the server's state of a host view.
type hostView struct {
	key      session.ViewKey
	manifest *hostapi.Manifest
	marker   string // base name of the marker file

	good    *workspace.Project // last good description, or nil
	err     error              // error of the last query, or nil
	queries int                // number of queries finished

	running bool        // a query is running
	again   bool        // the view changed while a query was running
	timer   *time.Timer // a query is scheduled
	driver  string      // file name of the driver program, at the last query

	// stamps are the states of the files whose change invalidates the
	// view, for clients that do not report changes (see
	// checkViews): the driver, the manifest, the marker and the
	// files matching the input globs.
	stamps map[string]session.FileStamp
}

// maxInputStamps bounds the number of files and directories whose
// states are recorded for a view's input globs.
const maxInputStamps = 5000

// useView is the session's [session.HostViewFunc]: it notes conflicting
// markers, and starts the first query of a view the server does not
// have. (A snapshot may have the result of a view that the server
// dropped, because its host or its marker was removed.) It returns
// nil: a snapshot without a result for the view gets one in a later
// snapshot.
func (s *server) useView(loc *workspace.Location, cached *session.ViewResult) *session.ViewResult {
	s.noteConflict(loc)
	key := session.ViewKey{Host: loc.Host.Name, Root: loc.Root}
	s.vmu.Lock()
	defer s.vmu.Unlock()
	if s.closed || s.views[key] != nil {
		return nil
	}
	v := &hostView{key: key, manifest: loc.Host, marker: loc.Marker()}
	s.views[key] = v
	s.startQueryLocked(v)
	return nil
}

// dropView forgets a view, and clears its diagnostics.
func (s *server) dropView(v *hostView) {
	s.vmu.Lock()
	if v.timer != nil {
		v.timer.Stop()
		v.timer = nil
	}
	v.running = false
	if s.views[v.key] == v {
		delete(s.views, v.key)
	}
	s.vcond.Broadcast()
	s.vmu.Unlock()
	s.setExternalDiagnostics("query:"+v.key.String(), nil)
	s.setExternalDiagnostics("driver:"+v.key.String(), nil)
}

// startQueryLocked starts a query of the view. s.vmu is held.
func (s *server) startQueryLocked(v *hostView) {
	if v.timer != nil {
		v.timer.Stop()
		v.timer = nil
	}
	v.running = true
	s.viewWG.Add(1)
	go s.runQuery(v)
}

// invalidate schedules a query of the view, after the delay of the
// hostQueryDelay setting, or after the running query.
func (s *server) invalidate(v *hostView) {
	s.mu.Lock()
	delay := s.opts.HostQueryDelay
	s.mu.Unlock()
	s.vmu.Lock()
	defer s.vmu.Unlock()
	if s.closed || s.views[v.key] != v {
		return
	}
	if v.running {
		v.again = true
		return
	}
	if v.timer != nil {
		v.timer.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(delay, func() {
		s.vmu.Lock()
		defer s.vmu.Unlock()
		if v.timer != t || s.closed {
			return
		}
		v.timer = nil
		s.startQueryLocked(v)
	})
	v.timer = t
}

// runQuery runs a query of the view, and publishes its result.
func (s *server) runQuery(v *hostView) {
	defer s.viewWG.Done()
	s.vmu.Lock()
	m, root, marker := v.manifest, v.key.Root, v.marker
	s.vmu.Unlock()
	// The marker may have changed among the host's markers, or be
	// gone, and the view with it.
	found := false
	for _, mk := range m.Markers {
		if session.Stat(filepath.Join(root, mk)).Exists {
			marker, found = mk, true
			break
		}
	}
	if !found {
		s.dropView(v)
		return
	}
	driver, _ := workspace.DriverPath(m)
	stamps := make(map[string]session.FileStamp)
	for _, name := range []string{driver, m.Path, filepath.Join(root, marker)} {
		if name != "" {
			stamps[name] = session.Stat(name)
		}
	}

	var proj *workspace.Project
	var err error
	s.withProgress("Querying "+m.Name, func(func(string, uint32)) {
		ctx, cancel := context.WithTimeout(s.viewCtx, workspace.QueryTimeout)
		defer cancel()
		proj, err = workspace.Query(ctx, m, root, marker)
	})
	if err == nil {
		inputStamps(proj, stamps)
	}

	s.vmu.Lock()
	if s.closed || s.views[v.key] != v {
		v.running = false
		s.vcond.Broadcast()
		s.vmu.Unlock()
		return
	}
	prevErr := v.err
	if err != nil {
		// Keep the states of the inputs of the last good description.
		for name, st := range v.stamps {
			if _, ok := stamps[name]; !ok {
				stamps[name] = st
			}
		}
	}
	v.marker, v.driver, v.stamps = marker, driver, stamps
	if err == nil {
		v.good, v.err = proj, nil
	} else {
		v.err = err
	}
	s.session.Update(session.Change{
		Views:      map[session.ViewKey]*session.ViewResult{v.key: {Project: v.good, Err: v.err}},
		Everything: err == nil, // stubs may have changed
	})
	v.queries++
	v.running = false
	if v.again {
		v.again = false
		s.startQueryLocked(v)
	}
	s.vcond.Broadcast()
	s.vmu.Unlock()

	markerFile := filepath.Join(root, marker)
	if err != nil {
		s.logf("%v", err)
		s.setExternalDiagnostics("query:"+v.key.String(), map[string][]externalDiagnostic{
			markerFile: {{Severity: protocol.DiagnosticSeverityError, Source: "starlark-lsp", Message: err.Error()}},
		})
		if prevErr == nil || prevErr.Error() != err.Error() {
			s.showMessage(protocol.MessageTypeError, err.Error())
		}
	} else {
		s.setExternalDiagnostics("query:"+v.key.String(), nil)
		byFile := make(map[string][]externalDiagnostic)
		for _, d := range proj.Diagnostics {
			byFile[d.File] = append(byFile[d.File], externalDiagnostic{
				Line:     d.Line,
				Col:      d.Col,
				Severity: ide.DriverSeverity(d.Severity),
				Source:   m.Name,
				Message:  d.Message,
			})
		}
		s.setExternalDiagnostics("driver:"+v.key.String(), byFile)
		s.mu.Lock()
		delete(s.loaded, proj.Key)
		s.mu.Unlock()
		go s.loadWorkspace()
	}
	s.changed()
}

// inputStamps adds to stamps the states of the files that match the
// input globs of the project, and of the directories that may hold
// them, up to maxInputStamps.
func inputStamps(p *workspace.Project, stamps map[string]session.FileStamp) {
	n := 0
	for _, w := range p.WatchPatterns() {
		depth := -1 // unlimited
		if !strings.Contains(w.Pattern, "**") {
			depth = strings.Count(w.Pattern, "/") + 1
		}
		stamps[w.Base] = session.Stat(w.Base)
		filepath.WalkDir(w.Base, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if n >= maxInputStamps {
				return filepath.SkipAll
			}
			if d.IsDir() {
				if name != w.Base {
					rel, _ := filepath.Rel(w.Base, name)
					if depth >= 0 && strings.Count(filepath.ToSlash(rel), "/")+1 >= depth {
						return filepath.SkipDir
					}
				}
				stamps[name] = session.Stat(name)
				n++
				return nil
			}
			if p.MatchWatch(name) {
				stamps[name] = session.Stat(name)
				n++
			}
			return nil
		})
	}
}

// viewsAffected returns the views that a change to the named file
// invalidates: its marker, a file matching its inputs, its host's
// manifest, or its driver.
func (s *server) viewsAffected(names []string) []*hostView {
	s.vmu.Lock()
	defer s.vmu.Unlock()
	var out []*hostView
	for _, v := range s.sortedViewsLocked() {
		for _, name := range names {
			if s.affects(v, name) {
				out = append(out, v)
				break
			}
		}
	}
	return out
}

// affects reports whether a change to the named file invalidates the
// view. s.vmu is held.
func (s *server) affects(v *hostView, name string) bool {
	if filepath.Dir(name) == v.key.Root && slices.Contains(v.manifest.Markers, filepath.Base(name)) {
		return true
	}
	if name == v.manifest.Path || name == v.driver {
		return true
	}
	return v.good != nil && v.good.MatchWatch(name)
}

func (s *server) sortedViewsLocked() []*hostView {
	var out []*hostView
	for _, v := range s.views {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key.String() < out[j].key.String() })
	return out
}

// checkViews invalidates the views whose files have changed since
// their last query, by their states on disk: the driver, the
// manifest and the marker always (a client does not watch the
// driver), and the files matching the inputs if the client does not
// report changes.
func (s *server) checkViews(watching bool) {
	s.vmu.Lock()
	var check []*hostView
	var stamps []map[string]session.FileStamp
	for _, v := range s.sortedViewsLocked() {
		if !v.running && v.timer == nil && v.stamps != nil {
			check = append(check, v)
			stamps = append(stamps, v.stamps)
		}
	}
	s.vmu.Unlock()
	for i, v := range check {
		fixed := map[string]bool{v.driver: true, v.manifest.Path: true, filepath.Join(v.key.Root, v.marker): true}
		for name, st := range stamps[i] {
			if watching && !fixed[name] {
				continue
			}
			if session.Stat(name).Changed(st) {
				s.invalidate(v)
				break
			}
		}
	}
}

// noteConflict publishes a warning on the markers that a host
// location's host overrides, and reports it once.
func (s *server) noteConflict(loc *workspace.Location) {
	msg := loc.Conflict()
	s.vmu.Lock()
	prev, ok := s.conflicts[loc.Root]
	if ok && prev == msg || !ok && msg == "" {
		s.vmu.Unlock()
		return
	}
	s.conflicts[loc.Root] = msg
	s.vmu.Unlock()
	if msg == "" {
		s.setExternalDiagnostics("conflict:"+loc.Root, nil)
		return
	}
	byFile := make(map[string][]externalDiagnostic)
	for _, ig := range loc.Ignored {
		byFile[ig.File] = append(byFile[ig.File], externalDiagnostic{Severity: protocol.DiagnosticSeverityWarning, Source: "starlark-lsp", Message: msg})
	}
	s.setExternalDiagnostics("conflict:"+loc.Root, byFile)
	s.reportOnce(protocol.MessageTypeWarning, msg)
}

// reportOnce logs a message and shows it to the user, once per
// session.
func (s *server) reportOnce(typ protocol.MessageType, msg string) {
	s.mu.Lock()
	done := s.reported[msg]
	s.reported[msg] = true
	s.mu.Unlock()
	if done {
		return
	}
	s.logf("%s", msg)
	s.showMessage(typ, msg)
}

// closeViews stops the queries of the views, and waits for those
// running to finish.
func (s *server) closeViews() {
	s.vmu.Lock()
	s.closed = true
	for _, v := range s.views {
		if v.timer != nil {
			v.timer.Stop()
			v.timer = nil
		}
	}
	s.vcond.Broadcast()
	s.vmu.Unlock()
	s.cancelViews()
	s.viewWG.Wait()
}

// waitView waits until the view of the host at root has finished n
// queries and is idle, or the server is closed. It is for tests.
func (s *server) waitView(host, root string, n int, timeout time.Duration) bool {
	key := session.ViewKey{Host: host, Root: root}
	timer := time.AfterFunc(timeout, func() {
		s.vmu.Lock()
		s.vcond.Broadcast()
		s.vmu.Unlock()
	})
	defer timer.Stop()
	deadline := time.Now().Add(timeout)
	s.vmu.Lock()
	defer s.vmu.Unlock()
	for {
		v := s.views[key]
		if v != nil && v.queries >= n && !v.running && v.timer == nil {
			return true
		}
		if s.closed || time.Now().After(deadline) {
			return false
		}
		s.vcond.Wait()
	}
}

// Registry.

// reloadRegistry loads the manifests in use again: the explicit ones
// given by the client, and those in the manifest directories. It makes
// a new snapshot if they changed, schedules queries of the views whose
// host's manifest changed, and reports the problems found.
func (s *server) reloadRegistry() {
	s.mu.Lock()
	explicit := slices.Concat(s.initHosts, s.configHosts)
	s.mu.Unlock()
	reg := workspace.LoadRegistry(explicit)
	stamps := make(map[string]session.FileStamp)
	for _, dir := range reg.Dirs {
		stamps[dir] = session.Stat(dir)
	}
	for _, m := range reg.Hosts {
		if m.Path != "" {
			stamps[m.Path] = session.Stat(m.Path)
		}
	}
	s.mu.Lock()
	s.registryStamps = stamps
	s.mu.Unlock()

	old := s.session.Snapshot().Registry()
	if !sameRegistry(old, reg) {
		s.session.Update(session.Change{Registry: reg})
		s.vmu.Lock()
		var changed []*hostView
		for _, v := range s.sortedViewsLocked() {
			m := reg.Host(v.key.Host)
			if m == nil {
				// The host is gone: so is its view.
				s.vmu.Unlock()
				s.dropView(v)
				s.vmu.Lock()
				continue
			}
			if !sameManifest(m, v.manifest) {
				v.manifest = m
				changed = append(changed, v)
			}
		}
		s.vmu.Unlock()
		for _, v := range changed {
			s.invalidate(v)
		}
		s.changed()
	}
	for _, err := range reg.Errors {
		s.reportOnce(protocol.MessageTypeWarning, "starlark-lsp: "+err.Error())
	}
}

// checkRegistry reloads the registry if a manifest directory or file
// changed on disk.
func (s *server) checkRegistry() {
	s.mu.Lock()
	stamps := s.registryStamps
	s.mu.Unlock()
	for name, st := range stamps {
		if session.Stat(name).Changed(st) {
			s.reloadRegistry()
			return
		}
	}
}

func sameRegistry(a, b *workspace.Registry) bool {
	if a == nil || b == nil {
		return a == b
	}
	if !slices.Equal(a.Dirs, b.Dirs) || len(a.Hosts) != len(b.Hosts) {
		return false
	}
	for i := range a.Hosts {
		if !sameManifest(a.Hosts[i], b.Hosts[i]) {
			return false
		}
	}
	return true
}

func sameManifest(a, b *hostapi.Manifest) bool {
	return a.Name == b.Name && a.Path == b.Path && slices.Equal(a.Markers, b.Markers) && slices.Equal(a.Command, b.Command)
}

// inManifestDir reports whether the named file is a manifest file in
// one of the registry's directories.
func inManifestDir(reg *workspace.Registry, name string) bool {
	if reg == nil || !strings.HasSuffix(name, ".json") {
		return false
	}
	return slices.Contains(reg.Dirs, filepath.Dir(name))
}

// parseHosts parses the explicit manifests of a setting, an array of
// manifest objects. It reports the invalid ones.
func (s *server) parseHosts(origin string, raw []json.RawMessage) []*hostapi.Manifest {
	var out []*hostapi.Manifest
	for i, r := range raw {
		m, err := hostapi.ParseManifest(fmt.Sprintf("%s[%d]", origin, i), r)
		if err != nil {
			s.reportOnce(protocol.MessageTypeWarning, "starlark-lsp: invalid host: "+err.Error())
			continue
		}
		m.Path = ""
		out = append(out, m)
	}
	return out
}
