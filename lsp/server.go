// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package lsp implements a language server for Starlark, using the
// static type system of package types, interface files (package
// types/iface), and project files (package lsp/project). See
// doc/lsp.md for its documentation, and cmd/starlark-lsp for the
// program.
package lsp // import "go.starlark.net/lsp"

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"go.starlark.net/lsp/host"
	"go.starlark.net/lsp/internal/jsonrpc2"
	"go.starlark.net/lsp/project"
	"go.starlark.net/lsp/protocol"
)

// Options configures a server.
type Options struct {
	// DiagnosticDelay is the delay after a change before diagnostics
	// are computed and published. The default is 200ms.
	DiagnosticDelay time.Duration
	// RebuildDelay is the delay after a change to a watched file
	// before the project's rebuild command runs. The default is 500ms.
	RebuildDelay time.Duration
	// QueryDelay is the delay after a change to a file watched by a
	// host before the host is asked again. The default is 500ms.
	QueryDelay time.Duration
	// Host says how to ask hosts about their projects (see package
	// go.starlark.net/lsp/host). The "host" setting overrides it.
	Host *host.Config
	// Log, if non-nil, receives the server's log.
	Log io.Writer
}

// A server is a Starlark language server, connected to one client.
type server struct {
	conn    *jsonrpc2.Conn
	session *lspSession
	opts    Options
	logger  *log.Logger

	mu          sync.Mutex
	state       serverState
	caps        clientCaps
	folders     []string
	diagTimer   *time.Timer
	published   map[string]string // file name => hash of the diagnostics last published
	progressSeq int
	watchID     string // ID of the registration of watched files
	watchKey    string // the watchers registered
	watching    bool   // the client accepted the watchers

	// rebuildShown holds the files whose rebuild errors were
	// published while not open (see publishRebuildErrors).
	rebuildShown map[string]bool
	loaded       map[string]bool // project files whose files were loaded

	rebuild *rebuilder
	hosts   *hostRunner
}

type serverState int

const (
	stateNew serverState = iota
	stateInitialized
	stateShutdown
)

// clientCaps records the capabilities of the client that matter.
type clientCaps struct {
	utf8               bool // positions are in UTF-8 bytes
	workDoneProgress   bool
	dynamicWatch       bool
	changeAnnotations  bool
	configuration      bool
	hierarchicalSyms   bool
	markdown           bool
	snippets           bool
	relativePatterns   bool
	showMessageRequest bool
}

// Serve serves the language server protocol on the stream (r, w)
// until the client disconnects or exits, or ctx is done.
func Serve(ctx context.Context, r io.Reader, w io.Writer, opts *Options) error {
	s := newServer(jsonrpc2.NewConn(r, w), opts)
	return s.run(ctx)
}

// newServer returns a server for the connection.
func newServer(conn *jsonrpc2.Conn, opts *Options) *server {
	s := &server{
		conn:      conn,
		session:   newSession(),
		published: make(map[string]string),
		loaded:    make(map[string]bool),
	}
	if opts != nil {
		s.opts = *opts
	}
	if s.opts.DiagnosticDelay == 0 {
		s.opts.DiagnosticDelay = 200 * time.Millisecond
	}
	if s.opts.RebuildDelay == 0 {
		s.opts.RebuildDelay = 500 * time.Millisecond
	}
	if s.opts.QueryDelay == 0 {
		s.opts.QueryDelay = 500 * time.Millisecond
	}
	logw := s.opts.Log
	if logw == nil {
		logw = io.Discard
	}
	s.logger = log.New(logw, "starlark-lsp: ", log.LstdFlags)
	s.rebuild = newRebuilder(s)
	s.hosts = newHostRunner(s)
	if s.opts.Host != nil {
		s.session.Update(change{HostConfig: s.opts.Host})
	}
	return s
}

// errExit is returned by run after an exit notification.
var errExit = fmt.Errorf("exit")

func (s *server) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	err := s.conn.Run(ctx, func(ctx context.Context, req *jsonrpc2.Request, reply jsonrpc2.Replier) {
		if req.Method == protocol.MethodExit {
			cancel()
			return
		}
		s.handle(ctx, req, reply)
	})
	if err == context.Canceled {
		return nil
	}
	return err
}

func (s *server) logf(format string, args ...any) { s.logger.Printf(format, args...) }

// handle dispatches a message. It is called in order of arrival.
func (s *server) handle(ctx context.Context, req *jsonrpc2.Request, reply jsonrpc2.Replier) {
	s.mu.Lock()
	state := s.state
	s.mu.Unlock()
	if req.IsNotification() {
		if state != stateInitialized && req.Method != protocol.MethodInitialized {
			return
		}
		if err := s.notify(ctx, req.Method, req.Params); err != nil {
			s.logf("%s: %v", req.Method, err)
		}
		return
	}
	switch req.Method {
	case protocol.MethodInitialize:
		if state != stateNew {
			reply(nil, jsonrpc2.Errorf(jsonrpc2.InvalidRequest, "server already initialized"))
			return
		}
		var params protocol.InitializeParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			reply(nil, jsonrpc2.Errorf(jsonrpc2.InvalidParams, "%v", err))
			return
		}
		reply(s.initialize(&params))
		return
	case protocol.MethodShutdown:
		s.mu.Lock()
		s.state = stateShutdown
		s.mu.Unlock()
		s.rebuild.stop()
		s.hosts.stop()
		reply(nil, nil)
		return
	}
	if state != stateInitialized {
		reply(nil, jsonrpc2.Errorf(-32002, "server not initialized"))
		return
	}
	h, ok := requestHandlers[req.Method]
	if !ok {
		reply(nil, jsonrpc2.Errorf(jsonrpc2.MethodNotFound, "method not supported: %s", req.Method))
		return
	}
	if workspaceRequests[req.Method] {
		s.refreshDisk()
	}
	// The request runs on the current snapshot, concurrently with
	// later messages.
	snap := s.session.snapshot()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.logf("panic in %s: %v\n%s", req.Method, r, debug.Stack())
				reply(nil, jsonrpc2.Errorf(jsonrpc2.InternalError, "internal error in %s: %v", req.Method, r))
			}
		}()
		res, err := h(s, ctx, snap, req.Params)
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		reply(res, err)
	}()
}

// A requestHandler handles a request on a snapshot.
type requestHandler func(s *server, ctx context.Context, snap *snapshot, params json.RawMessage) (any, error)

// handler adapts a typed handler.
func handler[P any](f func(s *server, ctx context.Context, snap *snapshot, params *P) (any, error)) requestHandler {
	return func(s *server, ctx context.Context, snap *snapshot, raw json.RawMessage) (any, error) {
		p := new(P)
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, p); err != nil {
				return nil, jsonrpc2.Errorf(jsonrpc2.InvalidParams, "%v", err)
			}
		}
		return f(s, ctx, snap, p)
	}
}

var requestHandlers map[string]requestHandler

func init() {
	requestHandlers = map[string]requestHandler{
		protocol.MethodTextDocumentCompletion:           handler((*server).completion),
		protocol.MethodTextDocumentHover:                handler((*server).hover),
		protocol.MethodTextDocumentSignatureHelp:        handler((*server).signatureHelp),
		protocol.MethodTextDocumentDefinition:           handler((*server).definition),
		protocol.MethodTextDocumentTypeDefinition:       handler((*server).typeDefinition),
		protocol.MethodTextDocumentReferences:           handler((*server).references),
		protocol.MethodTextDocumentDocumentHighlight:    handler((*server).documentHighlight),
		protocol.MethodTextDocumentPrepareRename:        handler((*server).prepareRename),
		protocol.MethodTextDocumentRename:               handler((*server).rename),
		protocol.MethodTextDocumentDocumentSymbol:       handler((*server).documentSymbol),
		protocol.MethodWorkspaceSymbol:                  handler((*server).workspaceSymbol),
		protocol.MethodTextDocumentPrepareCallHierarchy: handler((*server).prepareCallHierarchy),
		protocol.MethodCallHierarchyIncomingCalls:       handler((*server).incomingCalls),
		protocol.MethodCallHierarchyOutgoingCalls:       handler((*server).outgoingCalls),
		protocol.MethodTextDocumentCodeAction:           handler((*server).codeAction),
		protocol.MethodTextDocumentFormatting:           handler((*server).formatting),
	}
}

func (s *server) initialize(params *protocol.InitializeParams) (any, error) {
	caps := params.Capabilities
	var c clientCaps
	if g := caps.General; g != nil {
		for _, enc := range g.PositionEncodings {
			if enc == protocol.PositionEncodingKindUTF8 {
				c.utf8 = true
			}
		}
	}
	if w := caps.Window; w != nil {
		c.workDoneProgress = w.WorkDoneProgress
		c.showMessageRequest = w.ShowMessage != nil
	}
	if w := caps.Workspace; w != nil {
		if w.DidChangeWatchedFiles != nil {
			c.dynamicWatch = w.DidChangeWatchedFiles.DynamicRegistration
			c.relativePatterns = w.DidChangeWatchedFiles.RelativePatternSupport
		}
		if w.WorkspaceEdit != nil && w.WorkspaceEdit.ChangeAnnotationSupport != nil {
			c.changeAnnotations = true
		}
		c.configuration = w.Configuration
	}
	if td := caps.TextDocument; td != nil {
		if td.DocumentSymbol != nil {
			c.hierarchicalSyms = td.DocumentSymbol.HierarchicalDocumentSymbolSupport
		}
		if td.Hover != nil {
			for _, k := range td.Hover.ContentFormat {
				if k == protocol.MarkupKindMarkdown {
					c.markdown = true
				}
			}
			if len(td.Hover.ContentFormat) == 0 {
				c.markdown = true
			}
		} else {
			c.markdown = true
		}
		if td.Completion != nil && td.Completion.CompletionItem != nil {
			c.snippets = td.Completion.CompletionItem.SnippetSupport
		}
	} else {
		c.markdown = true
	}

	var folders []string
	for _, f := range params.WorkspaceFolders {
		if p := uriToPath(protocol.DocumentURI(f.URI)); p != "" {
			folders = append(folders, p)
		}
	}
	if len(folders) == 0 && params.RootURI != nil {
		if p := uriToPath(*params.RootURI); p != "" {
			folders = append(folders, p)
		}
	}

	s.mu.Lock()
	s.caps = c
	s.folders = folders
	s.state = stateInitialized
	s.mu.Unlock()
	s.session.Update(change{Folders: folders})
	if opts, ok := params.InitializationOptions.(map[string]any); ok {
		if cfg, ok := hostSetting(opts["host"]); ok {
			s.session.Update(change{HostConfig: cfg})
		}
	}

	encoding := protocol.PositionEncodingKindUTF16
	if c.utf8 {
		encoding = protocol.PositionEncodingKindUTF8
	}
	sc := protocol.ServerCapabilities{
		PositionEncoding: encoding,
		TextDocumentSync: protocol.Or_TextDocumentSyncOptions_TextDocumentSyncKind{Value: protocol.TextDocumentSyncOptions{
			OpenClose: true,
			Change:    protocol.TextDocumentSyncKindIncremental,
			Save:      protocol.Or_bool_SaveOptions{Value: protocol.SaveOptions{IncludeText: false}},
		}},
		CompletionProvider: &protocol.CompletionOptions{
			TriggerCharacters: []string{".", `"`, "/", "=", " ", ":", "-", "(", "'", "@"},
		},
		HoverProvider: protocol.Or_bool_HoverOptions{Value: true},
		SignatureHelpProvider: &protocol.SignatureHelpOptions{
			TriggerCharacters:   []string{"(", ","},
			RetriggerCharacters: []string{"="},
		},
		DefinitionProvider:        protocol.Or_bool_DefinitionOptions{Value: true},
		TypeDefinitionProvider:    protocol.Or_bool_TypeDefinitionOptions_TypeDefinitionRegistrationOptions{Value: true},
		ReferencesProvider:        protocol.Or_bool_ReferenceOptions{Value: true},
		DocumentHighlightProvider: protocol.Or_bool_DocumentHighlightOptions{Value: true},
		RenameProvider:            protocol.Or_bool_RenameOptions{Value: protocol.RenameOptions{PrepareProvider: true}},
		DocumentSymbolProvider:    protocol.Or_bool_DocumentSymbolOptions{Value: true},
		WorkspaceSymbolProvider:   protocol.Or_bool_WorkspaceSymbolOptions{Value: true},
		CallHierarchyProvider:     protocol.Or_bool_CallHierarchyOptions_CallHierarchyRegistrationOptions{Value: true},
		CodeActionProvider: protocol.Or_bool_CodeActionOptions{Value: protocol.CodeActionOptions{
			CodeActionKinds: []protocol.CodeActionKind{protocol.CodeActionKindQuickFix, protocol.CodeActionKindSourceOrganizeImports},
		}},
		DocumentFormattingProvider: protocol.Or_bool_DocumentFormattingOptions{Value: true},
		Workspace: &protocol.WorkspaceOptions{
			WorkspaceFolders: &protocol.WorkspaceFoldersServerCapabilities{
				Supported:           true,
				ChangeNotifications: protocol.Or_string_bool{Value: true},
			},
		},
	}
	return &protocol.InitializeResult{
		Capabilities: sc,
		ServerInfo:   &protocol.ServerInfo{Name: "starlark-lsp"},
	}, nil
}

// notify handles a notification.
func (s *server) notify(ctx context.Context, method string, raw json.RawMessage) error {
	switch method {
	case protocol.MethodInitialized:
		go s.afterInitialized()
	case protocol.MethodTextDocumentDidOpen:
		var p protocol.DidOpenTextDocumentParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		name := uriToPath(p.TextDocument.URI)
		if name == "" {
			return nil
		}
		snap := s.session.Update(change{Overlays: map[string]*overlay{name: {Content: []byte(p.TextDocument.Text), Version: p.TextDocument.Version}}})
		s.hosts.discover(snap)
		s.refreshDisk()
		s.changed()
	case protocol.MethodTextDocumentDidChange:
		var p protocol.DidChangeTextDocumentParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		name := uriToPath(p.TextDocument.URI)
		if name == "" {
			return nil
		}
		snap := s.session.snapshot()
		o := snap.overlay(name)
		if o == nil {
			return fmt.Errorf("change to %s, which is not open", name)
		}
		content := o.Content
		for _, ch := range p.ContentChanges {
			if ch.Range == nil {
				content = []byte(ch.Text)
				continue
			}
			m := newMapper(content, s.utf8())
			start := m.offset(ch.Range.Start.Line, ch.Range.Start.Character)
			end := m.offset(ch.Range.End.Line, ch.Range.End.Character)
			if end < start {
				return fmt.Errorf("invalid range in change to %s", name)
			}
			next := make([]byte, 0, len(content)-(end-start)+len(ch.Text))
			next = append(next, content[:start]...)
			next = append(next, ch.Text...)
			next = append(next, content[end:]...)
			content = next
		}
		s.session.Update(change{Overlays: map[string]*overlay{name: {Content: content, Version: p.TextDocument.Version}}})
		s.changed()
	case protocol.MethodTextDocumentDidClose:
		var p protocol.DidCloseTextDocumentParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		name := uriToPath(p.TextDocument.URI)
		if name == "" {
			return nil
		}
		s.session.Update(change{Overlays: map[string]*overlay{name: nil}})
		if !statFile(name).exists {
			s.session.forget(name) // never saved
		}
		s.clearDiagnostics(name)
		s.changed()
	case protocol.MethodTextDocumentDidSave:
		// The contents are those of the overlay, but saving may run
		// tools that change other files.
		s.refreshDisk()
	case protocol.MethodWorkspaceDidChangeWatchedFiles:
		var p protocol.DidChangeWatchedFilesParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		s.filesChanged(p.Changes)
	case protocol.MethodWorkspaceDidChangeWorkspaceFolders:
		var p protocol.DidChangeWorkspaceFoldersParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		s.mu.Lock()
		folders := append([]string(nil), s.folders...)
		for _, f := range p.Event.Removed {
			name := uriToPath(protocol.DocumentURI(f.URI))
			for i, g := range folders {
				if g == name {
					folders = append(folders[:i], folders[i+1:]...)
					break
				}
			}
		}
		for _, f := range p.Event.Added {
			if name := uriToPath(protocol.DocumentURI(f.URI)); name != "" {
				folders = append(folders, name)
			}
		}
		s.folders = folders
		s.mu.Unlock()
		s.session.Update(change{Folders: folders})
		go s.loadWorkspace()
		s.changed()
	case protocol.MethodWorkspaceDidChangeConfiguration:
		go s.fetchConfiguration()
	}
	return nil
}

func (s *server) utf8() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caps.utf8
}

func (s *server) capabilities() clientCaps {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caps
}

// afterInitialized runs after the initialized notification: it
// fetches the configuration, registers file watchers, and loads the
// workspace's projects.
func (s *server) afterInitialized() {
	s.fetchConfiguration()
	s.loadWorkspace()
}

// fetchConfiguration reads the "starlark" settings of the client.
func (s *server) fetchConfiguration() {
	if !s.capabilities().configuration {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var res []json.RawMessage
	err := s.conn.Call(ctx, protocol.MethodWorkspaceConfiguration, &protocol.ConfigurationParams{
		Items: []protocol.ConfigurationItem{{Section: "starlark"}},
	}, &res)
	if err != nil || len(res) == 0 {
		return
	}
	var cfg struct {
		DiagnosticDelay *int            `json:"diagnosticDelay"` // milliseconds
		RebuildDelay    *int            `json:"rebuildDelay"`    // milliseconds
		QueryDelay      *int            `json:"queryDelay"`      // milliseconds
		Host            json.RawMessage `json:"host"`
	}
	if json.Unmarshal(res[0], &cfg) != nil {
		return
	}
	if len(cfg.Host) > 0 {
		var v any
		json.Unmarshal(cfg.Host, &v)
		if hc, ok := hostSetting(v); ok && !sameHostConfig(hc, s.session.snapshot().hostConfig) {
			s.hosts.reset()
			snap := s.session.Update(change{HostConfig: hc})
			s.hosts.discover(snap)
			s.changed()
		}
	}
	s.mu.Lock()
	if cfg.DiagnosticDelay != nil && *cfg.DiagnosticDelay >= 0 {
		s.opts.DiagnosticDelay = time.Duration(*cfg.DiagnosticDelay) * time.Millisecond
	}
	if cfg.RebuildDelay != nil && *cfg.RebuildDelay >= 0 {
		s.opts.RebuildDelay = time.Duration(*cfg.RebuildDelay) * time.Millisecond
	}
	if cfg.QueryDelay != nil && *cfg.QueryDelay >= 0 {
		s.opts.QueryDelay = time.Duration(*cfg.QueryDelay) * time.Millisecond
	}
	s.mu.Unlock()
}

// projects returns the project files of the workspace folders and of
// the open files, in order.
func (s *server) projects(snap *snapshot) []*project.File {
	seen := make(map[string]bool)
	var projs []*project.File
	add := func(p *project.File) {
		if p == nil {
			return
		}
		key := projectKey(p)
		if !seen[key] {
			seen[key] = true
			projs = append(projs, p)
		}
	}
	for _, dir := range snap.Folders() {
		for _, name := range findProjectFiles(snap, dir) {
			if p, err := snap.projectOfDir(filepath.Dir(name)); err == nil {
				add(p)
			}
		}
		if p, err := snap.projectOfDir(dir); err == nil {
			add(p)
		}
	}
	for _, a := range snap.answers() {
		add(a.proj)
	}
	for _, name := range snap.OpenFiles() {
		if p, err := snap.Project(name); err == nil && (p.Path != "" || p.Host) {
			add(p)
		}
	}
	return projs
}

// hostSetting returns the host configuration of a "host" setting:
// {"command": [...], "markers": [...]}.
func hostSetting(v any) (*host.Config, bool) {
	if v == nil {
		return nil, false
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var cfg host.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, false
	}
	return &cfg, true
}

func sameHostConfig(a, b *host.Config) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Func == nil && b.Func == nil && slices.Equal(a.Command, b.Command) && slices.Equal(a.Markers, b.Markers)
}

// loadWorkspace loads the files of the workspace's projects that have
// not been loaded yet, with progress, so that later requests are
// fast, and registers the file watchers.
func (s *server) loadWorkspace() {
	snap := s.session.snapshot()
	s.hosts.discover(snap)
	projs := s.projects(snap)
	s.registerWatchers(snap, projs)
	for _, p := range projs {
		key := projectKey(p)
		s.mu.Lock()
		done := s.loaded[key]
		s.loaded[key] = true
		s.mu.Unlock()
		if done {
			continue
		}
		s.withProgress("Loading "+displayName(p), func(report func(msg string, pct uint32)) {
			files, err := p.ListFiles(snap.lister)
			if err != nil {
				s.logf("listing files of %s: %v", p.Path, err)
			}
			for i, name := range files {
				if i%20 == 0 {
					report(fmt.Sprintf("%d/%d files", i, len(files)), uint32(100*i/max(len(files), 1)))
				}
				snap.Load(name)
			}
		})
	}
	s.changed()
}

// projectKey identifies a project.
func projectKey(p *project.File) string {
	switch {
	case p.Host:
		return "host:" + p.Dir
	case p.Path != "":
		return p.Path
	}
	return "default:" + p.Dir
}

func displayName(p *project.File) string {
	if p.Host {
		return filepath.Base(p.Dir)
	}
	if p.Path == "" {
		return p.Dir
	}
	return filepath.Base(filepath.Dir(p.Path)) + "/" + project.FileName
}

// withProgress runs f, reporting work-done progress to the client if
// it supports it.
func (s *server) withProgress(title string, f func(report func(msg string, pct uint32))) {
	if !s.capabilities().workDoneProgress {
		f(func(string, uint32) {})
		return
	}
	s.mu.Lock()
	s.progressSeq++
	token := protocol.ProgressToken{Value: fmt.Sprintf("starlark-%d", s.progressSeq)}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := s.conn.Call(ctx, protocol.MethodWindowWorkDoneProgressCreate, &protocol.WorkDoneProgressCreateParams{Token: token}, nil)
	cancel()
	if err != nil {
		f(func(string, uint32) {})
		return
	}
	s.conn.Notify(protocol.MethodProgress, &protocol.ProgressParams{Token: token, Value: protocol.WorkDoneProgressBegin{
		Kind: "begin", Title: title, Percentage: 0,
	}})
	f(func(msg string, pct uint32) {
		s.conn.Notify(protocol.MethodProgress, &protocol.ProgressParams{Token: token, Value: protocol.WorkDoneProgressReport{
			Kind: "report", Message: msg, Percentage: pct,
		}})
	})
	s.conn.Notify(protocol.MethodProgress, &protocol.ProgressParams{Token: token, Value: protocol.WorkDoneProgressEnd{Kind: "end"}})
}

// filesChanged handles changes to files on disk.
func (s *server) filesChanged(changes []protocol.FileEvent) {
	var names, dirs []string
	projectChanged := false
	for _, c := range changes {
		name := uriToPath(c.URI)
		if name == "" {
			continue
		}
		names = append(names, name)
		if c.Type != protocol.FileChangeTypeChanged {
			// A created or deleted file (or directory) changes the
			// listing of its directory.
			dirs = append(dirs, filepath.Dir(name), name)
		}
		if filepath.Base(name) == project.FileName {
			projectChanged = true
		}
	}
	if len(names) == 0 {
		return
	}
	old := s.session.snapshot()
	snap := s.session.Update(change{Disk: names, Dirs: dirs})
	for _, name := range names {
		if snap.overlay(name) == nil && !statFile(name).exists {
			s.session.forget(name)
		}
	}
	if projectChanged {
		s.mu.Lock()
		for _, name := range names {
			delete(s.loaded, name)
		}
		s.mu.Unlock()
		go s.loadWorkspace()
	}
	// Ask again the hosts that watch the files.
	s.hosts.filesChanged(old, names)
	// Run the rebuild commands of the projects that watch the files.
	for _, p := range s.projects(old) {
		if p.Rebuild == nil {
			continue
		}
		for _, name := range names {
			if p.MatchWatch(name) {
				s.rebuild.trigger(p, name)
				break
			}
		}
	}
	_ = snap
	s.changed()
}

// changed schedules the computation of diagnostics after a change.
func (s *server) changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.diagTimer != nil {
		s.diagTimer.Stop()
	}
	s.diagTimer = time.AfterFunc(s.opts.DiagnosticDelay, s.diagnose)
}

// registerWatchers registers the watched files with the client.
func (s *server) registerWatchers(snap *snapshot, projs []*project.File) {
	caps := s.capabilities()
	if !caps.dynamicWatch {
		return
	}
	globs := []string{"**/" + project.FileName, "**/*.stari", "**/*.star"}
	type rel struct{ base, pattern string }
	var rels []rel
	dirs := make(map[string]bool)
	for _, w := range s.hosts.watchPatterns(snap) {
		if w.base == "" {
			globs = append(globs, w.pattern)
		} else {
			rels = append(rels, rel{w.base, w.pattern})
		}
	}
	for _, p := range projs {
		if p.Host {
			// Its watch globs are among the hosts' patterns.
		} else {
			for _, w := range p.WatchPatterns() {
				rels = append(rels, rel{w.Base, w.Pattern})
			}
		}
		// Directories outside the workspace that hold interface
		// files, such as label directories and environments.
		for _, pkg := range p.Packages {
			for _, dir := range pkg.Labels {
				dirs[dir] = true
			}
			for _, e := range pkg.Predeclared {
				dirs[filepath.Dir(e.Interface)] = true
			}
		}
	}
	for dir := range dirs {
		inside := false
		for _, f := range snap.Folders() {
			if strings.HasPrefix(dir+string(filepath.Separator), f+string(filepath.Separator)) {
				inside = true
			}
		}
		if !inside {
			rels = append(rels, rel{dir, "**/*.{star,stari}"})
		}
	}
	sort.Slice(rels, func(i, j int) bool {
		if rels[i].base != rels[j].base {
			return rels[i].base < rels[j].base
		}
		return rels[i].pattern < rels[j].pattern
	})
	var watchers []protocol.FileSystemWatcher
	var key strings.Builder
	for _, g := range globs {
		watchers = append(watchers, protocol.FileSystemWatcher{GlobPattern: protocol.GlobPattern{Value: protocol.Pattern(g)}})
		key.WriteString(g + "\n")
	}
	for _, r := range rels {
		var gp protocol.GlobPattern
		if caps.relativePatterns {
			gp.Value = protocol.RelativePattern{BaseURI: protocol.Or_WorkspaceFolder_URI{Value: protocol.URI(pathToURI(r.base))}, Pattern: protocol.Pattern(r.pattern)}
		} else {
			gp.Value = protocol.Pattern(filepath.ToSlash(r.base) + "/" + r.pattern)
		}
		watchers = append(watchers, protocol.FileSystemWatcher{GlobPattern: gp})
		key.WriteString(r.base + "\x00" + r.pattern + "\n")
	}
	s.mu.Lock()
	if s.watchKey == key.String() {
		s.mu.Unlock()
		return
	}
	oldID := s.watchID
	s.progressSeq++
	id := fmt.Sprintf("starlark-watch-%d", s.progressSeq)
	s.watchID, s.watchKey = id, key.String()
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if oldID != "" {
		s.conn.Call(ctx, protocol.MethodClientUnregisterCapability, &protocol.UnregistrationParams{
			Unregisterations: []protocol.Unregistration{{ID: oldID, Method: protocol.MethodWorkspaceDidChangeWatchedFiles}},
		}, nil)
	}
	err := s.conn.Call(ctx, protocol.MethodClientRegisterCapability, &protocol.RegistrationParams{
		Registrations: []protocol.Registration{{
			ID:              id,
			Method:          protocol.MethodWorkspaceDidChangeWatchedFiles,
			RegisterOptions: protocol.DidChangeWatchedFilesRegistrationOptions{Watchers: watchers},
		}},
	}, nil)
	if err != nil {
		s.logf("registering file watchers: %v", err)
	}
	s.mu.Lock()
	s.watching = err == nil
	s.mu.Unlock()
}

// refreshDisk checks whether the directories listed (see index.go)
// and, if the client does not report changes to files, the files read
// from disk have changed. It is called on events after which stale
// contents would be noticed: when a file is opened or saved, and
// before requests about the whole workspace.
func (s *server) refreshDisk() {
	s.mu.Lock()
	watching := s.watching
	s.mu.Unlock()
	snap := s.session.snapshot()
	if dirs := snap.staleDirs(); len(dirs) > 0 {
		s.session.Update(change{Dirs: dirs})
	}
	if watching {
		return
	}
	names := snap.staleDisk()
	if len(names) == 0 {
		return
	}
	var changes []protocol.FileEvent
	for _, name := range names {
		changes = append(changes, protocol.FileEvent{URI: pathToURI(name), Type: protocol.FileChangeTypeChanged})
	}
	s.filesChanged(changes)
}

// workspaceRequests are the requests about the whole workspace,
// before which refreshDisk checks the files on disk.
var workspaceRequests = map[string]bool{
	protocol.MethodTextDocumentReferences:     true,
	protocol.MethodTextDocumentRename:         true,
	protocol.MethodTextDocumentPrepareRename:  true,
	protocol.MethodWorkspaceSymbol:            true,
	protocol.MethodCallHierarchyIncomingCalls: true,
}

// showMessage shows a message to the user.
func (s *server) showMessage(typ protocol.MessageType, msg string) {
	s.conn.Notify(protocol.MethodWindowShowMessage, &protocol.ShowMessageParams{Type: typ, Message: msg})
}
