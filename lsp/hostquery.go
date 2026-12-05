// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// The host query (see package lsp/host).
//
// When a file is opened, or a workspace folder added, the server
// finds the nearest host marker above it, and asks the host about
// the marker's directory: it runs the host command (or calls the
// in-process function), which prints the answer as JSON. When a
// watched file changes, it asks again, after a pause in changes
// (the query delay), with work-done progress "Updating project".
// Queries of a directory run one at a time.
//
// A failed query (a non-zero exit, invalid JSON, or a run longer than
// five minutes) is reported through window/showMessage and as a
// diagnostic at the top of the file that triggered it, and the last
// good answer is kept.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"go.starlark.net/lsp/host"
	"go.starlark.net/lsp/protocol"
)

// queryTimeout bounds a run of the host command.
const queryTimeout = 5 * time.Minute

// A hostRunner runs host queries.
type hostRunner struct {
	s *server

	mu       sync.Mutex
	states   map[string]*queryState       // by marker directory
	errs     map[string]map[string]string // errors of the triggering files, by marker directory and file
	gen      int                          // incremented when the configuration changes
	stopped  bool
	runs     int // completed runs (for tests)
	runsCond *sync.Cond
}

// A queryState is the state of the queries of a marker directory.
type queryState struct {
	running  bool
	again    bool     // run again when the current run ends
	triggers []string // files that triggered the next run
	timer    *time.Timer
}

func newHostRunner(s *server) *hostRunner {
	h := &hostRunner{s: s, states: make(map[string]*queryState), errs: make(map[string]map[string]string)}
	h.runsCond = sync.NewCond(&h.mu)
	return h
}

func (h *hostRunner) stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = true
	for _, st := range h.states {
		if st.timer != nil {
			st.timer.Stop()
		}
	}
}

// reset forgets the queries, after a change of configuration.
func (h *hostRunner) reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gen++
	for _, st := range h.states {
		if st.timer != nil {
			st.timer.Stop()
		}
	}
	h.states = make(map[string]*queryState)
	h.errs = make(map[string]map[string]string)
}

// discover asks the hosts of the open files and workspace folders
// that have not been asked yet.
func (h *hostRunner) discover(snap *snapshot) {
	if !snap.hostConfig.Enabled() {
		return
	}
	for _, name := range snap.OpenFiles() {
		if d := snap.markerDir(filepath.Dir(name)); d != "" {
			h.ensure(d, name)
		}
	}
	for _, f := range snap.Folders() {
		if d := snap.markerDir(f); d != "" {
			h.ensure(d, h.markerFile(snap, d))
		}
	}
}

// markerFile returns the marker file of a marker directory.
func (h *hostRunner) markerFile(snap *snapshot, dir string) string {
	for _, m := range snap.hostConfig.Markers {
		if name := filepath.Join(dir, m); statFile(name).exists {
			return name
		}
	}
	return dir
}

// ensure asks the host about dir, unless it has been asked.
func (h *hostRunner) ensure(dir, trigger string) {
	h.mu.Lock()
	if h.stopped || h.states[dir] != nil {
		h.mu.Unlock()
		return
	}
	st := &queryState{triggers: []string{trigger}}
	h.states[dir] = st
	h.mu.Unlock()
	h.start(dir)
}

// trigger asks the host about dir again, after the query delay,
// because the named file changed.
func (h *hostRunner) trigger(dir, name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	st := h.states[dir]
	if st == nil {
		st = new(queryState)
		h.states[dir] = st
	}
	st.triggers = append(st.triggers, name)
	if st.timer != nil {
		st.timer.Stop()
	}
	h.s.mu.Lock()
	delay := h.s.opts.QueryDelay
	h.s.mu.Unlock()
	st.timer = time.AfterFunc(delay, func() { h.start(dir) })
}

// start runs the query of dir, or, if one is running, runs it again
// after it.
func (h *hostRunner) start(dir string) {
	h.mu.Lock()
	st := h.states[dir]
	if st == nil || h.stopped {
		h.mu.Unlock()
		return
	}
	if st.running {
		st.again = true
		h.mu.Unlock()
		return
	}
	st.running = true
	h.mu.Unlock()
	go h.loop(dir, st)
}

func (h *hostRunner) loop(dir string, st *queryState) {
	for {
		h.mu.Lock()
		triggers := uniq(st.triggers)
		st.triggers, st.again = nil, false
		gen := h.gen
		h.mu.Unlock()

		h.run(dir, triggers, gen)

		h.mu.Lock()
		if !st.again || h.stopped || h.states[dir] != st {
			st.running = false
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()
	}
}

// run asks the host about dir once.
func (h *hostRunner) run(dir string, triggers []string, gen int) {
	s := h.s
	cfg := s.session.snapshot().hostConfig
	var answer *host.Answer
	var err error
	s.withProgress("Updating project", func(report func(string, uint32)) {
		report(dir, 0)
		ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
		defer cancel()
		answer, err = cfg.Query(ctx, dir)
	})
	h.mu.Lock()
	if h.gen != gen || h.stopped {
		// The configuration changed meanwhile.
		h.mu.Unlock()
		return
	}
	// The errors of earlier runs are cleared by a successful run, or
	// replaced by this one's.
	delete(h.errs, dir)
	if err != nil {
		msg := err.Error()
		h.errs[dir] = make(map[string]string)
		for _, name := range triggers {
			h.errs[dir][name] = msg
		}
		h.mu.Unlock()
		s.logf("%s", msg)
		s.showMessage(protocol.MessageTypeError, msg)
		// Keep the last good answer; without one, use the
		// defaults.
		if s.session.snapshot().hosts[dir] == nil {
			s.session.Update(change{Hosts: map[string]*hostAnswer{dir: {dir: dir}}})
		}
		h.done()
		s.changed()
		return
	}
	h.mu.Unlock()
	data, _ := json.Marshal(answer)
	prev := s.session.snapshot().hosts[dir]
	if prev == nil || prev.answer == nil || !bytes.Equal(prev.data, data) {
		proj, perr := answer.Project(dir)
		if perr != nil { // checked by Query
			s.logf("host answer for %s: %v", dir, perr)
			h.done()
			return
		}
		s.session.Update(change{Hosts: map[string]*hostAnswer{dir: {dir: dir, answer: answer, proj: proj, data: data}}})
		s.mu.Lock()
		delete(s.loaded, "host:"+dir)
		s.mu.Unlock()
		h.done()
		s.conn.Notify(methodDataSchemasChanged, struct{}{})
		s.loadWorkspace()
		return
	}
	h.done()
	s.changed()
}

// done counts a completed run.
func (h *hostRunner) done() {
	h.mu.Lock()
	h.runs++
	h.runsCond.Broadcast()
	h.mu.Unlock()
}

// diagnostics returns the query errors by file name.
func (h *hostRunner) diagnostics() map[string][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := make(map[string][]string)
	for _, files := range h.errs {
		for name, msg := range files {
			m[name] = append(m[name], msg)
		}
	}
	return m
}

// filesChanged asks again the hosts that watch the changed files (or
// whose markers changed).
func (h *hostRunner) filesChanged(snap *snapshot, names []string) {
	for _, a := range snap.answers() {
		for _, name := range names {
			if a.proj.MatchWatch(name) || filepath.Dir(name) == a.dir && h.isMarker(snap, name) {
				h.trigger(a.dir, name)
				break
			}
		}
	}
	// Failed first queries, and new markers.
	for _, name := range names {
		if h.isMarker(snap, name) {
			dir := filepath.Dir(name)
			h.mu.Lock()
			_, asked := h.states[dir]
			h.mu.Unlock()
			if a := snap.hosts[dir]; asked && (a == nil || a.answer == nil) {
				h.trigger(dir, name)
			}
		}
	}
	h.discover(snap)
}

func (h *hostRunner) isMarker(snap *snapshot, name string) bool {
	if !snap.hostConfig.Enabled() {
		return false
	}
	for _, m := range snap.hostConfig.Markers {
		if filepath.Base(name) == m {
			return true
		}
	}
	return false
}

// watchPatterns returns the patterns of the files that the host
// answers depend on: their watch globs, their markers, and their
// schema files.
func (h *hostRunner) watchPatterns(snap *snapshot) []watchPattern {
	var out []watchPattern
	if !snap.hostConfig.Enabled() {
		return nil
	}
	for _, m := range snap.hostConfig.Markers {
		out = append(out, watchPattern{"", "**/" + m})
	}
	for _, a := range snap.answers() {
		for _, w := range a.proj.WatchPatterns() {
			out = append(out, watchPattern{w.Base, w.Pattern})
		}
		for _, f := range a.answer.Files() {
			out = append(out, watchPattern{filepath.Dir(f), filepath.Base(f)})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].base != out[j].base {
			return out[i].base < out[j].base
		}
		return out[i].pattern < out[j].pattern
	})
	return out
}

// A watchPattern is a glob, relative to base (or, if base is "",
// anywhere).
type watchPattern struct{ base, pattern string }

// waitRuns waits until n queries have completed (for tests).
func (h *hostRunner) waitRuns(n int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	h.mu.Lock()
	defer h.mu.Unlock()
	for h.runs < n {
		if time.Now().After(deadline) {
			return false
		}
		go func() {
			time.Sleep(10 * time.Millisecond)
			h.mu.Lock()
			h.runsCond.Broadcast()
			h.mu.Unlock()
		}()
		h.runsCond.Wait()
	}
	return true
}

// runCount returns the number of completed runs (for tests).
func (h *hostRunner) runCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.runs
}

func uniq(xs []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// idle reports whether no query is running or scheduled (for tests).
func (h *hostRunner) idle() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, st := range h.states {
		if st.running || len(st.triggers) > 0 {
			return false
		}
	}
	return true
}

// Data-file schemas.

// methodDataSchemaFor is the request for the data schema of a file:
// params {"uri": string}; result null or {"id": string, "name":
// string, "content": string}, where content is a standalone JSON
// Schema (see jsonschema.DataSchema) and id identifies it.
const methodDataSchemaFor = "starlark/dataSchemaFor"

// methodDataSchemasChanged is the notification, from the server, that
// the data schemas may have changed, after a new answer.
const methodDataSchemasChanged = "starlark/dataSchemasChanged"

type dataSchemaParams struct {
	URI protocol.DocumentURI `json:"uri"`
}

type dataSchemaResult struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

// dataSchemaFor answers starlark/dataSchemaFor, waiting (up to a
// minute) for the first answer of the file's host.
func (s *server) dataSchemaFor(ctx context.Context, snap *snapshot, p *dataSchemaParams) (any, error) {
	name := uriToPath(p.URI)
	if name == "" {
		return nil, nil
	}
	dir := snap.markerDir(filepath.Dir(name))
	if dir == "" {
		return nil, nil
	}
	if snap.hosts[dir] == nil {
		s.hosts.ensure(dir, s.hosts.markerFile(snap, dir))
		deadline := time.Now().Add(time.Minute)
		for snap.hosts[dir] == nil {
			if time.Now().After(deadline) || ctx.Err() != nil {
				return nil, ctx.Err()
			}
			time.Sleep(20 * time.Millisecond)
			snap = s.session.snapshot()
		}
	}
	a := snap.hosts[dir]
	if a.answer == nil {
		return nil, nil
	}
	d := a.answer.DataSchemaFor(dir, name)
	if d == nil {
		return nil, nil
	}
	data, err := a.answer.DataSchemaJSON(d, s.session.schemas, snap.ReadFile)
	if err != nil {
		return nil, err
	}
	label := d.Files
	if d.Schema.File != "" {
		label = filepath.Base(d.Schema.File)
	}
	return &dataSchemaResult{ID: fmt.Sprintf("%x", sha256.Sum256(data))[:16], Name: label, Content: string(data)}, nil
}
