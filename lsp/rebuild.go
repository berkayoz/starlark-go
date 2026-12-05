// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"go.starlark.net/lsp/project"
	"go.starlark.net/lsp/protocol"
)

// A rebuilder runs the rebuild commands of projects when their
// watched files change: debounced, one at a time, with progress.
// After a successful run it reloads everything read from disk; after
// a failure it keeps the last good state and reports the command's
// output.
type rebuilder struct {
	s *Server

	mu       sync.Mutex
	pending  map[string]*rebuildReq // by project file
	timer    *time.Timer
	running  bool
	stopped  bool
	errs     map[string][]string // diagnostics of triggering files, by file name
	runs     int                 // number of completed runs (for tests)
	runsCond *sync.Cond
}

type rebuildReq struct {
	proj     *project.File
	triggers []string
}

func newRebuilder(s *Server) *rebuilder {
	r := &rebuilder{s: s, pending: make(map[string]*rebuildReq), errs: make(map[string][]string)}
	r.runsCond = sync.NewCond(&r.mu)
	return r
}

func (r *rebuilder) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	if r.timer != nil {
		r.timer.Stop()
	}
}

// trigger schedules the rebuild command of the project, because the
// named file changed.
func (r *rebuilder) trigger(p *project.File, name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return
	}
	req := r.pending[p.Path]
	if req == nil {
		req = &rebuildReq{proj: p}
		r.pending[p.Path] = req
	}
	req.proj = p
	req.triggers = append(req.triggers, name)
	if r.timer != nil {
		r.timer.Stop()
	}
	r.s.mu.Lock()
	delay := r.s.opts.RebuildDelay
	r.s.mu.Unlock()
	r.timer = time.AfterFunc(delay, r.runPending)
}

// runPending runs the pending commands, one at a time.
func (r *rebuilder) runPending() {
	r.mu.Lock()
	if r.running || r.stopped {
		r.mu.Unlock()
		return
	}
	r.running = true
	for len(r.pending) > 0 && !r.stopped {
		var req *rebuildReq
		for k, v := range r.pending {
			req = v
			delete(r.pending, k)
			break
		}
		r.mu.Unlock()
		r.run(req)
		r.mu.Lock()
	}
	r.running = false
	r.mu.Unlock()
}

func (r *rebuilder) run(req *rebuildReq) {
	cmdline := req.proj.Rebuild.Command
	var stderr bytes.Buffer
	var err error
	r.s.withProgress("Rebuilding "+displayName(req.proj), func(report func(string, uint32)) {
		report(strings.Join(cmdline, " "), 0)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, cmdline[0], cmdline[1:]...)
		cmd.Dir = req.proj.Rebuild.Cwd
		cmd.Stderr = &stderr
		err = cmd.Run()
	})
	r.mu.Lock()
	// Clear the errors of previous runs of this project.
	for _, name := range req.triggers {
		delete(r.errs, name)
	}
	if err != nil {
		msg := fmt.Sprintf("rebuild command %q failed: %v", strings.Join(cmdline, " "), err)
		if out := strings.TrimSpace(stderr.String()); out != "" {
			msg += "\n" + out
		}
		for _, name := range uniq(req.triggers) {
			r.errs[name] = []string{msg}
		}
		r.runs++
		r.runsCond.Broadcast()
		r.mu.Unlock()
		r.s.logf("%s", msg)
		r.s.showMessage(protocol.MessageTypeError, msg)
		r.s.changed()
		return
	}
	r.runs++
	r.runsCond.Broadcast()
	r.mu.Unlock()
	// Reload the project file and interface files.
	r.s.mu.Lock()
	delete(r.s.loaded, req.proj.Path)
	r.s.mu.Unlock()
	r.s.session.Update(Change{Everything: true})
	r.s.loadWorkspace()
}

// diagnostics returns the rebuild errors by file name.
func (r *rebuilder) diagnostics() map[string][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := make(map[string][]string, len(r.errs))
	for k, v := range r.errs {
		m[k] = v
	}
	return m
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
