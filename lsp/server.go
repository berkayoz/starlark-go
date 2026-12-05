// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package lsp implements a language server for Starlark, using the
// static type system of package types, interface files (package
// types/iface), and project descriptions (packages hostapi and
// internal/workspace). It serves, over JSON-RPC, the features of
// package internal/ide, computed over the snapshots of package
// internal/session. See doc/lsp.md for its documentation, and
// cmd/starlark-lsp for the program.
package lsp // import "go.starlark.net/lsp"

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/ide"
	"go.starlark.net/internal/session"
	"go.starlark.net/internal/workspace"
	"go.starlark.net/lsp/internal/jsonrpc2"
	"go.starlark.net/lsp/protocol"
)

// Options configures a server.
type Options struct {
	// DiagnosticDelay is the delay after a change before diagnostics
	// are computed and published. The default is 200ms.
	DiagnosticDelay time.Duration
	// HostQueryDelay is the delay after a change to the inputs of a
	// host project before its driver is run again. The default is
	// 500ms.
	HostQueryDelay time.Duration
	// Log, if non-nil, receives the server's log.
	Log io.Writer
}

// A server is a Starlark language server, connected to one client.
type server struct {
	conn    *jsonrpc2.Conn
	session *session.Session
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

	// external holds the diagnostics that come from outside the
	// checker, by origin and file name (see setExternalDiagnostics).
	external map[string]map[string][]externalDiagnostic
	// externalShown holds the files whose external diagnostics were
	// published while not open.
	externalShown map[string]bool
	loaded        map[string]bool // keys of the projects whose files were loaded

	// Hosts (see views.go).
	initHosts      []*hostapi.Manifest          // from initializationOptions.hosts
	configHosts    []*hostapi.Manifest          // from the starlark.hosts setting
	configHostsRaw string                       // its JSON
	registryStamps map[string]session.FileStamp // manifest directories and files
	reported       map[string]bool              // messages reported once

	vmu         sync.Mutex
	vcond       *sync.Cond // signalled when a view's state changes
	views       map[session.ViewKey]*hostView
	conflicts   map[string]string // root => conflict message (see noteConflict)
	closed      bool              // no more queries
	viewWG      sync.WaitGroup    // running queries
	viewCtx     context.Context   // cancelled when the server stops
	cancelViews context.CancelFunc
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
		published: make(map[string]string),
		loaded:    make(map[string]bool),
		external:  make(map[string]map[string][]externalDiagnostic),
		reported:  make(map[string]bool),
		// The JSON of no starlark.hosts setting.
		configHostsRaw: "null",
		views:          make(map[session.ViewKey]*hostView),
		conflicts:      make(map[string]string),
	}
	s.vcond = sync.NewCond(&s.vmu)
	s.viewCtx, s.cancelViews = context.WithCancel(context.Background())
	s.session = session.New(s.useView)
	if opts != nil {
		s.opts = *opts
	}
	if s.opts.DiagnosticDelay == 0 {
		s.opts.DiagnosticDelay = 200 * time.Millisecond
	}
	if s.opts.HostQueryDelay == 0 {
		s.opts.HostQueryDelay = 500 * time.Millisecond
	}
	logw := s.opts.Log
	if logw == nil {
		logw = io.Discard
	}
	s.logger = log.New(logw, "starlark-lsp: ", log.LstdFlags)
	return s
}

// errExit is returned by run after an exit notification.
var errExit = fmt.Errorf("exit")

func (s *server) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Stop the drivers, and wait for them.
	defer s.closeViews()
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
	snap := s.session.Snapshot()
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
type requestHandler func(s *server, ctx context.Context, snap *session.Snapshot, params json.RawMessage) (any, error)

// handler adapts a feature of package ide, which it calls with the
// options of the client's capabilities.
func handler[P, R any](f func(ctx context.Context, snap *session.Snapshot, opts ide.Options, params *P) (R, error)) requestHandler {
	return func(s *server, ctx context.Context, snap *session.Snapshot, raw json.RawMessage) (any, error) {
		p := new(P)
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, p); err != nil {
				return nil, jsonrpc2.Errorf(jsonrpc2.InvalidParams, "%v", err)
			}
		}
		return f(ctx, snap, s.ideOptions(), p)
	}
}

var requestHandlers map[string]requestHandler

func init() {
	requestHandlers = map[string]requestHandler{
		protocol.MethodTextDocumentCompletion:           handler(ide.Completion),
		protocol.MethodTextDocumentHover:                handler(ide.Hover),
		protocol.MethodTextDocumentSignatureHelp:        handler(ide.SignatureHelp),
		protocol.MethodTextDocumentDefinition:           handler(ide.Definition),
		protocol.MethodTextDocumentTypeDefinition:       handler(ide.TypeDefinition),
		protocol.MethodTextDocumentReferences:           handler(ide.References),
		protocol.MethodTextDocumentDocumentHighlight:    handler(ide.DocumentHighlight),
		protocol.MethodTextDocumentPrepareRename:        handler(ide.PrepareRename),
		protocol.MethodTextDocumentRename:               handler(ide.Rename),
		protocol.MethodTextDocumentDocumentSymbol:       handler(ide.DocumentSymbol),
		protocol.MethodWorkspaceSymbol:                  handler(ide.WorkspaceSymbol),
		protocol.MethodTextDocumentPrepareCallHierarchy: handler(ide.PrepareCallHierarchy),
		protocol.MethodCallHierarchyIncomingCalls:       handler(ide.IncomingCalls),
		protocol.MethodCallHierarchyOutgoingCalls:       handler(ide.OutgoingCalls),
		protocol.MethodTextDocumentCodeAction:           handler(ide.CodeAction),
		protocol.MethodTextDocumentFormatting:           handler(ide.Formatting),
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
		if p := ide.URIToPath(protocol.DocumentURI(f.URI)); p != "" {
			folders = append(folders, p)
		}
	}
	if len(folders) == 0 && params.RootURI != nil {
		if p := ide.URIToPath(*params.RootURI); p != "" {
			folders = append(folders, p)
		}
	}

	var initOpts struct {
		Hosts []json.RawMessage `json:"hosts"`
	}
	if params.InitializationOptions != nil {
		if data, err := json.Marshal(params.InitializationOptions); err == nil {
			if err := json.Unmarshal(data, &initOpts); err != nil {
				s.reportOnce(protocol.MessageTypeWarning, fmt.Sprintf("starlark-lsp: invalid initializationOptions: %v", err))
			}
		}
	}
	initHosts := s.parseHosts("initializationOptions.hosts", initOpts.Hosts)

	s.mu.Lock()
	s.caps = c
	s.folders = folders
	s.state = stateInitialized
	s.initHosts = initHosts
	s.mu.Unlock()
	s.session.Update(session.Change{Folders: folders})
	s.reloadRegistry()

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
		name := ide.URIToPath(p.TextDocument.URI)
		if name == "" {
			return nil
		}
		s.session.Update(session.Change{Overlays: map[string]*session.Overlay{name: {Content: []byte(p.TextDocument.Text), Version: p.TextDocument.Version}}})
		s.refreshDisk()
		s.changed()
	case protocol.MethodTextDocumentDidChange:
		var p protocol.DidChangeTextDocumentParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		name := ide.URIToPath(p.TextDocument.URI)
		if name == "" {
			return nil
		}
		snap := s.session.Snapshot()
		o := snap.Overlay(name)
		if o == nil {
			return fmt.Errorf("change to %s, which is not open", name)
		}
		content := o.Content
		for _, ch := range p.ContentChanges {
			if ch.Range == nil {
				content = []byte(ch.Text)
				continue
			}
			m := ide.NewMapper(content, s.utf8())
			start := m.Offset(ch.Range.Start.Line, ch.Range.Start.Character)
			end := m.Offset(ch.Range.End.Line, ch.Range.End.Character)
			if end < start {
				return fmt.Errorf("invalid range in change to %s", name)
			}
			next := make([]byte, 0, len(content)-(end-start)+len(ch.Text))
			next = append(next, content[:start]...)
			next = append(next, ch.Text...)
			next = append(next, content[end:]...)
			content = next
		}
		s.session.Update(session.Change{Overlays: map[string]*session.Overlay{name: {Content: content, Version: p.TextDocument.Version}}})
		s.changed()
	case protocol.MethodTextDocumentDidClose:
		var p protocol.DidCloseTextDocumentParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		name := ide.URIToPath(p.TextDocument.URI)
		if name == "" {
			return nil
		}
		s.session.Update(session.Change{Overlays: map[string]*session.Overlay{name: nil}})
		if !session.Stat(name).Exists {
			s.session.Forget(name) // never saved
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
			name := ide.URIToPath(protocol.DocumentURI(f.URI))
			for i, g := range folders {
				if g == name {
					folders = append(folders[:i], folders[i+1:]...)
					break
				}
			}
		}
		for _, f := range p.Event.Added {
			if name := ide.URIToPath(protocol.DocumentURI(f.URI)); name != "" {
				folders = append(folders, name)
			}
		}
		s.folders = folders
		s.mu.Unlock()
		s.session.Update(session.Change{Folders: folders})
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

// ideOptions returns the options of the features for the client.
func (s *server) ideOptions() ide.Options {
	c := s.capabilities()
	return ide.Options{
		UTF8:                c.utf8,
		Markdown:            c.markdown,
		HierarchicalSymbols: c.hierarchicalSyms,
		ChangeAnnotations:   c.changeAnnotations,
	}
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
		DiagnosticDelay *int              `json:"diagnosticDelay"` // milliseconds
		HostQueryDelay  *int              `json:"hostQueryDelay"`  // milliseconds
		Hosts           []json.RawMessage `json:"hosts"`
	}
	if err := json.Unmarshal(res[0], &cfg); err != nil {
		s.reportOnce(protocol.MessageTypeWarning, fmt.Sprintf("starlark-lsp: invalid settings: %v", err))
		return
	}
	hostsRaw, _ := json.Marshal(cfg.Hosts)
	s.mu.Lock()
	if cfg.DiagnosticDelay != nil && *cfg.DiagnosticDelay >= 0 {
		s.opts.DiagnosticDelay = time.Duration(*cfg.DiagnosticDelay) * time.Millisecond
	}
	if cfg.HostQueryDelay != nil && *cfg.HostQueryDelay >= 0 {
		s.opts.HostQueryDelay = time.Duration(*cfg.HostQueryDelay) * time.Millisecond
	}
	hostsChanged := string(hostsRaw) != s.configHostsRaw
	s.configHostsRaw = string(hostsRaw)
	s.mu.Unlock()
	if hostsChanged {
		hosts := s.parseHosts("starlark.hosts", cfg.Hosts)
		s.mu.Lock()
		s.configHosts = hosts
		s.mu.Unlock()
		s.reloadRegistry()
		go s.loadWorkspace()
	}
}

// loadWorkspace loads the files of the workspace's projects that have
// not been loaded yet, with progress, so that later requests are
// fast, and registers the file watchers.
func (s *server) loadWorkspace() {
	snap := s.session.Snapshot()
	projs := snap.WorkspaceProjects()
	s.registerWatchers(snap, projs)
	for _, p := range projs {
		s.mu.Lock()
		done := s.loaded[p.Key]
		s.loaded[p.Key] = true
		s.mu.Unlock()
		if done {
			continue
		}
		s.withProgress("Loading "+displayName(p), func(report func(msg string, pct uint32)) {
			files, err := snap.ProjectFiles(p)
			if err != nil {
				s.logf("listing files of %s: %v", p.Key, err)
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

// displayName returns the name of a project in progress reports: its
// description file and the name of its directory, or the directory of
// a default project.
func displayName(p *workspace.Project) string {
	if p.File == "" {
		return p.Root
	}
	return filepath.Base(filepath.Dir(p.File)) + "/" + filepath.Base(p.File)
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
	projectChanged, registryChanged := false, false
	reg := s.session.Snapshot().Registry()
	for _, c := range changes {
		name := ide.URIToPath(c.URI)
		if name == "" {
			continue
		}
		names = append(names, name)
		if c.Type != protocol.FileChangeTypeChanged {
			// A created or deleted file (or directory) changes the
			// listing of its directory.
			dirs = append(dirs, filepath.Dir(name), name)
		}
		if base := filepath.Base(name); base == hostapi.StaticFileName || reg.IsMarker(base) {
			projectChanged = true
		}
		if inManifestDir(reg, name) {
			registryChanged = true
		}
	}
	if len(names) == 0 {
		return
	}
	if registryChanged {
		s.reloadRegistry()
	}
	for _, v := range s.viewsAffected(names) {
		s.invalidate(v)
	}
	snap := s.session.Update(session.Change{Disk: names, Dirs: dirs})
	for _, name := range names {
		if snap.Overlay(name) == nil && !session.Stat(name).Exists {
			s.session.Forget(name)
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

// registerWatchers registers the watched files with the client: the
// static description files and the marker files of the hosts, the
// Starlark and interface files, the input globs of the projects (see
// [workspace.Project.WatchPatterns]), the directories outside the
// workspace folders that hold their label directories and
// environments, and the manifest directories.
func (s *server) registerWatchers(snap *session.Snapshot, projs []*workspace.Project) {
	caps := s.capabilities()
	if !caps.dynamicWatch {
		return
	}
	globs := []string{"**/" + hostapi.StaticFileName, "**/*.stari", "**/*.star"}
	for _, mk := range snap.Registry().Markers() {
		globs = append(globs, "**/"+mk)
	}
	type rel struct{ base, pattern string }
	var rels []rel
	if reg := snap.Registry(); reg != nil {
		for _, dir := range reg.Dirs {
			rels = append(rels, rel{dir, "*.json"})
		}
	}
	dirs := make(map[string]bool)
	for _, p := range projs {
		for _, w := range p.WatchPatterns() {
			rels = append(rels, rel{w.Base, w.Pattern})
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
			gp.Value = protocol.RelativePattern{BaseURI: protocol.Or_WorkspaceFolder_URI{Value: protocol.URI(ide.PathToURI(r.base))}, Pattern: protocol.Pattern(r.pattern)}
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

// refreshDisk checks whether the manifests, the inputs of the host
// views (see checkViews), the directories listed (see
// session.Snapshot.StaleDirs) and, if the client does not report
// changes to files, the files read from disk have changed. It is called on events after which stale
// contents would be noticed: when a file is opened or saved, and
// before requests about the whole workspace.
func (s *server) refreshDisk() {
	s.mu.Lock()
	watching := s.watching
	s.mu.Unlock()
	s.checkRegistry()
	s.checkViews(watching)
	snap := s.session.Snapshot()
	if dirs := snap.StaleDirs(); len(dirs) > 0 {
		s.session.Update(session.Change{Dirs: dirs})
	}
	if watching {
		return
	}
	names := snap.StaleDisk()
	if len(names) == 0 {
		return
	}
	var changes []protocol.FileEvent
	for _, name := range names {
		changes = append(changes, protocol.FileEvent{URI: ide.PathToURI(name), Type: protocol.FileChangeTypeChanged})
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
