// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Test harness: an in-process client connected to a server.

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.starlark.net/lsp/host"
	"go.starlark.net/lsp/internal/jsonrpc2"
	"go.starlark.net/lsp/protocol"
)

// An archive is a txtar archive: a comment and files.
type archive struct {
	comment string
	files   []archiveFile
}

type archiveFile struct {
	name string
	data string
}

// parseArchive parses the txtar format: lines "-- name --" begin files.
func parseArchive(data string) *archive {
	a := new(archive)
	var cur *archiveFile
	var b strings.Builder
	flush := func() {
		if cur != nil {
			cur.data = b.String()
			a.files = append(a.files, *cur)
		} else {
			a.comment = b.String()
		}
		b.Reset()
	}
	for _, line := range strings.SplitAfter(data, "\n") {
		trimmed := strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(trimmed, "-- ") && strings.HasSuffix(trimmed, " --") && len(trimmed) > 6 {
			flush()
			cur = &archiveFile{name: strings.TrimSpace(trimmed[3 : len(trimmed)-3])}
			continue
		}
		b.WriteString(line)
	}
	flush()
	return a
}

// A client is a test client connected to a server.
type client struct {
	t      testing.TB
	conn   *jsonrpc2.Conn
	server *server
	root   string
	utf8   bool

	mu          sync.Mutex
	diags       map[string][]protocol.Diagnostic // by file name
	diagVersion map[string]int
	notes       []notification
	cond        *sync.Cond
	registered  []protocol.Registration
	progress    []string // kinds of progress notifications, in order
	messages    []string
	config      map[string]any
	requests    []string // methods of server-to-client requests
}

type notification struct {
	method string
	params json.RawMessage
}

// clientOptions configures a test client.
type clientOptions struct {
	utf8       bool
	noAnnot    bool // the client does not support change annotations
	folders    []string
	progress   bool
	watch      bool
	noMarkdown bool
	serverOpts *Options
	host       *host.Config // the host of the default server options
}

// waitHosts waits until the hosts have answered the queries asked
// so far, and the server has loaded their projects.
func (c *client) waitHosts() {
	c.t.Helper()
	h := c.server.hosts
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.mu.Lock()
		n := len(h.states)
		h.mu.Unlock()
		if n > 0 && h.idle() {
			return
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("timed out waiting for host answers")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// fileHost is a host whose answer for a directory is the file
// starlark-host.json in it, which is also its marker: a stand-in for
// a host's query command in tests.
var fileHost = &host.Config{
	Markers: []string{"starlark-host.json"},
	Func: func(ctx context.Context, dir string) (*host.Answer, error) {
		data, err := os.ReadFile(filepath.Join(dir, "starlark-host.json"))
		if err != nil {
			return nil, err
		}
		return host.Parse(data, dir)
	},
}

// newClient starts a server and connects a client to it, and
// initializes it with the workspace folders (default: root).
func newClient(t testing.TB, root string, opts clientOptions) *client {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	sopts := opts.serverOpts
	if sopts == nil {
		sopts = &Options{DiagnosticDelay: 5 * time.Millisecond, QueryDelay: 20 * time.Millisecond, Host: opts.host}
		if os.Getenv("STARLARK_LSP_TEST_LOG") != "" {
			sopts.Log = os.Stderr
		}
	}
	server := newServer(jsonrpc2.NewConn(c2sR, s2cW), sopts)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		server.run(ctx)
		s2cW.Close()
		close(done)
	}()
	c := &client{
		t: t, server: server, root: root, utf8: opts.utf8,
		diags:       make(map[string][]protocol.Diagnostic),
		diagVersion: make(map[string]int),
		config:      map[string]any{},
	}
	c.cond = sync.NewCond(&c.mu)
	c.conn = jsonrpc2.NewConn(s2cR, c2sW)
	go c.conn.Run(context.Background(), c.handle)
	t.Cleanup(func() {
		ctx, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel2()
		c.conn.Call(ctx, protocol.MethodShutdown, nil, nil)
		c.conn.Notify(protocol.MethodExit, nil)
		c2sW.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		cancel()
	})

	caps := map[string]any{
		"general": map[string]any{"positionEncodings": encodings(opts.utf8)},
		"window":  map[string]any{"workDoneProgress": opts.progress, "showMessage": map[string]any{}},
		"workspace": map[string]any{
			"configuration":         true,
			"workspaceFolders":      true,
			"didChangeWatchedFiles": map[string]any{"dynamicRegistration": opts.watch, "relativePatternSupport": true},
			"diagnostics":           map[string]any{"refreshSupport": true},
		},
		"textDocument": map[string]any{
			"hover":          map[string]any{"contentFormat": markupKinds(opts.noMarkdown)},
			"documentSymbol": map[string]any{"hierarchicalDocumentSymbolSupport": true},
			"completion":     map[string]any{"completionItem": map[string]any{"snippetSupport": false}},
		},
	}
	if !opts.noAnnot {
		caps["workspace"].(map[string]any)["workspaceEdit"] = map[string]any{
			"documentChanges":         true,
			"changeAnnotationSupport": map[string]any{"groupsOnLabel": true},
		}
	}
	folders := opts.folders
	if folders == nil {
		folders = []string{root}
	}
	var wf []map[string]any
	for _, f := range folders {
		wf = append(wf, map[string]any{"uri": pathToURI(f), "name": filepath.Base(f)})
	}
	var res protocol.InitializeResult
	c.call(protocol.MethodInitialize, map[string]any{
		"processId":        nil,
		"rootUri":          pathToURI(root),
		"capabilities":     caps,
		"workspaceFolders": wf,
	}, &res)
	if opts.utf8 && res.Capabilities.PositionEncoding != protocol.PositionEncodingKindUTF8 {
		t.Fatalf("server chose encoding %q, want utf-8", res.Capabilities.PositionEncoding)
	}
	c.conn.Notify(protocol.MethodInitialized, map[string]any{})
	return c
}

func encodings(utf8 bool) []string {
	if utf8 {
		return []string{"utf-8", "utf-16"}
	}
	return []string{"utf-16"}
}

func markupKinds(noMarkdown bool) []string {
	if noMarkdown {
		return []string{"plaintext"}
	}
	return []string{"markdown", "plaintext"}
}

// handle handles server-to-client messages.
func (c *client) handle(ctx context.Context, req *jsonrpc2.Request, reply jsonrpc2.Replier) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if req.IsNotification() {
		c.notes = append(c.notes, notification{req.Method, req.Params})
		switch req.Method {
		case protocol.MethodTextDocumentPublishDiagnostics:
			var p protocol.PublishDiagnosticsParams
			json.Unmarshal(req.Params, &p)
			name := uriToPath(p.URI)
			c.diags[name] = p.Diagnostics
			c.diagVersion[name]++
		case protocol.MethodProgress:
			var p struct {
				Value struct {
					Kind  string `json:"kind"`
					Title string `json:"title"`
				} `json:"value"`
			}
			json.Unmarshal(req.Params, &p)
			c.progress = append(c.progress, p.Value.Kind+":"+p.Value.Title)
		case protocol.MethodWindowShowMessage:
			var p protocol.ShowMessageParams
			json.Unmarshal(req.Params, &p)
			c.messages = append(c.messages, p.Message)
		}
		c.cond.Broadcast()
		return
	}
	c.requests = append(c.requests, req.Method)
	switch req.Method {
	case protocol.MethodWorkspaceConfiguration:
		reply([]any{c.config}, nil)
	case protocol.MethodClientRegisterCapability:
		var p protocol.RegistrationParams
		json.Unmarshal(req.Params, &p)
		c.registered = append(c.registered, p.Registrations...)
		reply(nil, nil)
	default:
		reply(nil, nil)
	}
	c.cond.Broadcast()
}

// pushedDiagnostics waits for the server to publish the diagnostics
// of the named file, and returns them.
func (c *client) pushedDiagnostics(name string) []protocol.Diagnostic {
	c.t.Helper()
	var diags []protocol.Diagnostic
	c.waitFor("diagnostics of "+name, func() bool {
		d, ok := c.diags[name]
		diags = d
		return ok
	})
	return diags
}

// waitFor waits until cond (called with c.mu held) is true.
func (c *client) waitFor(what string, cond func() bool) {
	c.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	timer := time.AfterFunc(10*time.Second, func() {
		c.mu.Lock()
		c.cond.Broadcast()
		c.mu.Unlock()
	})
	defer timer.Stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	for !cond() {
		if time.Now().After(deadline) {
			c.t.Fatalf("timed out waiting for %s", what)
		}
		c.cond.Wait()
	}
}

// call makes a request, failing the test on error.
func (c *client) call(method string, params, result any) {
	c.t.Helper()
	if err := c.tryCall(method, params, result); err != nil {
		c.t.Fatalf("%s: %v", method, err)
	}
}

func (c *client) tryCall(method string, params, result any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return c.conn.Call(ctx, method, params, result)
}

// open opens a file in the editor.
func (c *client) open(name string, content string) {
	c.conn.Notify(protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{"uri": pathToURI(name), "languageId": "starlark", "version": 1, "text": content},
	})
}

// change replaces the whole content of an open file.
func (c *client) change(name string, version int, content string) {
	c.conn.Notify(protocol.MethodTextDocumentDidChange, map[string]any{
		"textDocument":   map[string]any{"uri": pathToURI(name), "version": version},
		"contentChanges": []any{map[string]any{"text": content}},
	})
}

// writeFiles writes the files of an archive under root.
func writeFiles(t testing.TB, root string, files []archiveFile) {
	for _, f := range files {
		name := filepath.Join(root, filepath.FromSlash(f.name))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(f.data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
