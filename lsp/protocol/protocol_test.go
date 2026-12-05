// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package protocol

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// TestGeneratedFilesUpToDate runs the generator into a temporary
// directory and checks that its output matches the checked-in files.
func TestGeneratedFilesUpToDate(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generator run in short mode")
	}
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	if _, err := os.Stat(goTool); err != nil {
		if goTool, err = exec.LookPath("go"); err != nil {
			t.Skip("go tool not found")
		}
	}
	dir := t.TempDir()
	cmd := exec.Command(goTool, "run", "./internal/generate", "-out", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("running generator: %v\n%s", err, out)
	}
	for _, name := range []string{"tsprotocol.go", "tsjson.go", "tsmethods.go"} {
		want, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is out of date; run go generate ./lsp/protocol", name)
		}
	}
}

// roundTrip decodes input into v, re-encodes it, and checks that the
// result is the same JSON value as input.
func roundTrip(t *testing.T, input string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(input), v); err != nil {
		t.Fatalf("unmarshal %T: %v", v, err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	var want, got any
	if err := json.Unmarshal([]byte(input), &want); err != nil {
		t.Fatalf("bad test input: %v", err)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		wantJSON, _ := json.MarshalIndent(want, "", "  ")
		gotJSON, _ := json.MarshalIndent(got, "", "  ")
		t.Errorf("%T round trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", v, gotJSON, wantJSON)
	}
}

func typeOf(v any) string { return reflect.TypeOf(v).String() }

func TestInitializeParams(t *testing.T) {
	const input = `{
	"processId": 4242,
	"clientInfo": {"name": "Visual Studio Code", "version": "1.95.3"},
	"locale": "en",
	"rootPath": "/home/user/proj",
	"rootUri": "file:///home/user/proj",
	"capabilities": {
		"workspace": {
			"applyEdit": true,
			"workspaceEdit": {
				"documentChanges": true,
				"resourceOperations": ["create", "rename", "delete"],
				"failureHandling": "textOnlyTransactional",
				"normalizesLineEndings": true,
				"changeAnnotationSupport": {"groupsOnLabel": true}
			},
			"configuration": true,
			"didChangeWatchedFiles": {"dynamicRegistration": true, "relativePatternSupport": true},
			"symbol": {
				"dynamicRegistration": true,
				"symbolKind": {"valueSet": [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26]},
				"tagSupport": {"valueSet": [1]},
				"resolveSupport": {"properties": ["location.range"]}
			},
			"codeLens": {"refreshSupport": true},
			"executeCommand": {"dynamicRegistration": true},
			"didChangeConfiguration": {"dynamicRegistration": true},
			"workspaceFolders": true,
			"semanticTokens": {"refreshSupport": true},
			"fileOperations": {"dynamicRegistration": true, "didCreate": true, "didRename": true, "didDelete": true, "willCreate": true, "willRename": true, "willDelete": true},
			"inlineValue": {"refreshSupport": true},
			"inlayHint": {"refreshSupport": true},
			"diagnostics": {"refreshSupport": true}
		},
		"textDocument": {
			"publishDiagnostics": {
				"relatedInformation": true,
				"versionSupport": true,
				"tagSupport": {"valueSet": [1, 2]},
				"codeDescriptionSupport": true,
				"dataSupport": true
			},
			"synchronization": {"dynamicRegistration": true, "willSave": true, "willSaveWaitUntil": true, "didSave": true},
			"completion": {
				"dynamicRegistration": true,
				"contextSupport": true,
				"completionItem": {
					"snippetSupport": true,
					"commitCharactersSupport": true,
					"documentationFormat": ["markdown", "plaintext"],
					"deprecatedSupport": true,
					"preselectSupport": true,
					"tagSupport": {"valueSet": [1]},
					"insertReplaceSupport": true,
					"resolveSupport": {"properties": ["documentation", "detail", "additionalTextEdits"]},
					"insertTextModeSupport": {"valueSet": [1, 2]},
					"labelDetailsSupport": true
				},
				"insertTextMode": 2,
				"completionItemKind": {"valueSet": [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25]},
				"completionList": {"itemDefaults": ["commitCharacters", "editRange", "insertTextFormat", "insertTextMode", "data"]}
			},
			"hover": {"dynamicRegistration": true, "contentFormat": ["markdown", "plaintext"]},
			"signatureHelp": {
				"dynamicRegistration": true,
				"signatureInformation": {
					"documentationFormat": ["markdown", "plaintext"],
					"parameterInformation": {"labelOffsetSupport": true},
					"activeParameterSupport": true
				},
				"contextSupport": true
			},
			"definition": {"dynamicRegistration": true, "linkSupport": true},
			"references": {"dynamicRegistration": true},
			"documentHighlight": {"dynamicRegistration": true},
			"documentSymbol": {
				"dynamicRegistration": true,
				"symbolKind": {"valueSet": [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26]},
				"hierarchicalDocumentSymbolSupport": true,
				"tagSupport": {"valueSet": [1]},
				"labelSupport": true
			},
			"codeAction": {
				"dynamicRegistration": true,
				"isPreferredSupport": true,
				"disabledSupport": true,
				"dataSupport": true,
				"resolveSupport": {"properties": ["edit"]},
				"codeActionLiteralSupport": {"codeActionKind": {"valueSet": ["", "quickfix", "refactor", "source"]}},
				"honorsChangeAnnotations": true
			},
			"formatting": {"dynamicRegistration": true},
			"rename": {"dynamicRegistration": true, "prepareSupport": true, "prepareSupportDefaultBehavior": 1, "honorsChangeAnnotations": true},
			"callHierarchy": {"dynamicRegistration": true},
			"semanticTokens": {
				"dynamicRegistration": true,
				"tokenTypes": ["namespace", "type", "function"],
				"tokenModifiers": ["declaration", "readonly"],
				"formats": ["relative"],
				"requests": {"range": true, "full": {"delta": true}},
				"multilineTokenSupport": true,
				"serverCancelSupport": true,
				"augmentsSyntaxTokens": true
			},
			"diagnostic": {"dynamicRegistration": true, "relatedDocumentSupport": true}
		},
		"window": {
			"showMessage": {"messageActionItem": {"additionalPropertiesSupport": true}},
			"showDocument": {"support": true},
			"workDoneProgress": true
		},
		"general": {
			"staleRequestSupport": {"cancel": true, "retryOnContentModified": ["textDocument/semanticTokens/full"]},
			"regularExpressions": {"engine": "ECMAScript", "version": "ES2020"},
			"markdown": {"parser": "marked", "version": "1.1.0"},
			"positionEncodings": ["utf-16"]
		}
	},
	"initializationOptions": {"verbose": true, "level": 2},
	"trace": "off",
	"workspaceFolders": [{"uri": "file:///home/user/proj", "name": "proj"}],
	"workDoneToken": "1d546990-40a3-4b77-8134-46622995f6b0"
}`
	var p InitializeParams
	roundTrip(t, input, &p)

	if p.ProcessID == nil || *p.ProcessID != 4242 {
		t.Errorf("ProcessID = %v", p.ProcessID)
	}
	if p.RootURI == nil || *p.RootURI != "file:///home/user/proj" {
		t.Errorf("RootURI = %v", p.RootURI)
	}
	if len(p.WorkspaceFolders) != 1 || p.WorkspaceFolders[0].URI != "file:///home/user/proj" {
		t.Errorf("WorkspaceFolders = %v", p.WorkspaceFolders)
	}
	if tok, ok := p.WorkDoneToken.Value.(string); !ok || tok == "" {
		t.Errorf("WorkDoneToken = %#v", p.WorkDoneToken)
	}
	if opts, ok := p.InitializationOptions.(map[string]any); !ok || opts["level"] != 2.0 {
		t.Errorf("InitializationOptions = %#v", p.InitializationOptions)
	}
	c := p.Capabilities
	if got := c.General.PositionEncodings; !reflect.DeepEqual(got, []PositionEncodingKind{PositionEncodingKindUTF16}) {
		t.Errorf("positionEncodings = %v", got)
	}
	if !c.Window.WorkDoneProgress {
		t.Error("window.workDoneProgress not set")
	}
	if !c.Workspace.WorkspaceFolders || !c.Workspace.Configuration ||
		!c.Workspace.DidChangeWatchedFiles.DynamicRegistration ||
		!c.Workspace.WorkspaceEdit.ChangeAnnotationSupport.GroupsOnLabel {
		t.Errorf("workspace capabilities = %+v", c.Workspace)
	}
	if got := c.TextDocument.Hover.ContentFormat; !reflect.DeepEqual(got, []MarkupKind{MarkupKindMarkdown, MarkupKindPlainText}) {
		t.Errorf("hover.contentFormat = %v", got)
	}
	if !c.TextDocument.Completion.CompletionItem.SnippetSupport {
		t.Error("completionItem.snippetSupport not set")
	}
	if !c.TextDocument.DocumentSymbol.HierarchicalDocumentSymbolSupport {
		t.Error("hierarchicalDocumentSymbolSupport not set")
	}
	if full, ok := c.TextDocument.SemanticTokens.Requests.Full.Value.(ClientSemanticTokensRequestFullDelta); !ok || !full.Delta {
		t.Errorf("semanticTokens.requests.full = %#v", c.TextDocument.SemanticTokens.Requests.Full)
	}

	// A minimal client: null rootUri and processId must survive.
	var q InitializeParams
	roundTrip(t, `{"processId": null, "rootUri": null, "capabilities": {}}`, &q)
	if q.ProcessID != nil || q.RootURI != nil {
		t.Errorf("null fields decoded as %v, %v", q.ProcessID, q.RootURI)
	}
}

func TestInitializeResult(t *testing.T) {
	res := InitializeResult{
		Capabilities: ServerCapabilities{
			PositionEncoding: PositionEncodingKindUTF16,
			TextDocumentSync: Or_TextDocumentSyncOptions_TextDocumentSyncKind{Value: TextDocumentSyncOptions{
				OpenClose: true,
				Change:    TextDocumentSyncKindIncremental,
				Save:      Or_bool_SaveOptions{Value: SaveOptions{IncludeText: true}},
			}},
			CompletionProvider:     &CompletionOptions{TriggerCharacters: []string{"."}},
			HoverProvider:          Or_bool_HoverOptions{Value: true},
			DefinitionProvider:     Or_bool_DefinitionOptions{Value: true},
			RenameProvider:         Or_bool_RenameOptions{Value: RenameOptions{PrepareProvider: true}},
			DocumentSymbolProvider: Or_bool_DocumentSymbolOptions{Value: true},
			DiagnosticProvider: Or_DiagnosticOptions_DiagnosticRegistrationOptions{Value: DiagnosticOptions{
				InterFileDependencies: true,
			}},
			Workspace: &WorkspaceOptions{
				WorkspaceFolders: &WorkspaceFoldersServerCapabilities{
					Supported:           true,
					ChangeNotifications: Or_string_bool{Value: true},
				},
			},
		},
		ServerInfo: &ServerInfo{Name: "starlark-lsp"},
	}
	data, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"capabilities":{"positionEncoding":"utf-16","textDocumentSync":{"openClose":true,"change":2,"save":{"includeText":true}},` +
		`"completionProvider":{"triggerCharacters":["."]},"hoverProvider":true,"definitionProvider":true,"documentSymbolProvider":true,` +
		`"renameProvider":{"prepareProvider":true},"diagnosticProvider":{"interFileDependencies":true,"workspaceDiagnostics":false},` +
		`"workspace":{"workspaceFolders":{"supported":true,"changeNotifications":true}}},"serverInfo":{"name":"starlark-lsp"}}`
	if string(data) != want {
		t.Errorf("got  %s\nwant %s", data, want)
	}
	var back InitializeResult
	roundTrip(t, string(data), &back)
	if _, ok := back.Capabilities.TextDocumentSync.Value.(TextDocumentSyncOptions); !ok {
		t.Errorf("textDocumentSync decoded as %T", back.Capabilities.TextDocumentSync.Value)
	}
	if _, ok := back.Capabilities.RenameProvider.Value.(RenameOptions); !ok {
		t.Errorf("renameProvider decoded as %T", back.Capabilities.RenameProvider.Value)
	}

	// Values of the wrong type are rejected.
	if _, err := json.Marshal(Or_bool_HoverOptions{Value: "yes"}); err == nil {
		t.Error("marshalling a union with a bad Value succeeded")
	}
}

func TestDidChangeTextDocumentParams(t *testing.T) {
	const input = `{
	"textDocument": {"uri": "file:///w/BUILD.bazel", "version": 7},
	"contentChanges": [
		{"range": {"start": {"line": 1, "character": 4}, "end": {"line": 1, "character": 7}}, "rangeLength": 3, "text": "foo"},
		{"text": "load(\"//:defs.bzl\", \"x\")\n"}
	]
}`
	var p DidChangeTextDocumentParams
	roundTrip(t, input, &p)
	if p.TextDocument.Version != 7 || p.TextDocument.URI != "file:///w/BUILD.bazel" {
		t.Errorf("textDocument = %+v", p.TextDocument)
	}
	if len(p.ContentChanges) != 2 {
		t.Fatalf("got %d changes", len(p.ContentChanges))
	}
	inc, full := p.ContentChanges[0], p.ContentChanges[1]
	if inc.Range == nil || *inc.Range != (Range{Position{1, 4}, Position{1, 7}}) || inc.Text != "foo" {
		t.Errorf("incremental change = %+v", inc)
	}
	if full.Range != nil || !strings.HasPrefix(full.Text, "load(") {
		t.Errorf("full change = %+v", full)
	}
}

func TestHover(t *testing.T) {
	const input = `{
	"contents": {"kind": "markdown", "value": "` + "```starlark\\ndef glob(include, exclude=[])\\n```" + `"},
	"range": {"start": {"line": 3, "character": 0}, "end": {"line": 3, "character": 4}}
}`
	var h Hover
	roundTrip(t, input, &h)
	mc, ok := h.Contents.Value.(MarkupContent)
	if !ok || mc.Kind != MarkupKindMarkdown || !strings.Contains(mc.Value, "def glob") {
		t.Errorf("contents = %#v", h.Contents.Value)
	}

	// Deprecated MarkedString forms.
	var h2 Hover
	roundTrip(t, `{"contents": [{"language": "python", "value": "x = 1"}, "plain"]}`, &h2)
	arr, ok := h2.Contents.Value.([]MarkedString)
	if !ok || len(arr) != 2 {
		t.Fatalf("contents = %#v", h2.Contents.Value)
	}
	if _, ok := arr[0].Value.(MarkedStringWithLanguage); !ok {
		t.Errorf("contents[0] = %#v", arr[0].Value)
	}
	if s, ok := arr[1].Value.(string); !ok || s != "plain" {
		t.Errorf("contents[1] = %#v", arr[1].Value)
	}
}

func TestCompletionList(t *testing.T) {
	const input = `{
	"isIncomplete": false,
	"itemDefaults": {"commitCharacters": ["("], "editRange": {"insert": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 2}}, "replace": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 3}}}},
	"items": [
		{
			"label": "len",
			"labelDetails": {"detail": "(x)", "description": "builtin"},
			"kind": 3,
			"detail": "len(x) -> int",
			"documentation": {"kind": "markdown", "value": "Returns the length of x."},
			"sortText": "0001",
			"filterText": "len",
			"insertText": "len($1)",
			"insertTextFormat": 2,
			"textEdit": {"range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 2}}, "newText": "len($1)"},
			"additionalTextEdits": [{"range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 0}}, "newText": "# edited\n"}],
			"data": {"id": 17}
		},
		{
			"label": "cc_library",
			"kind": 3,
			"documentation": "Plain text docs.",
			"textEdit": {"newText": "cc_library", "insert": {"start": {"line": 2, "character": 0}, "end": {"line": 2, "character": 2}}, "replace": {"start": {"line": 2, "character": 0}, "end": {"line": 2, "character": 5}}},
			"deprecated": true,
			"tags": [1]
		}
	]
}`
	var l CompletionList
	roundTrip(t, input, &l)
	if len(l.Items) != 2 {
		t.Fatalf("got %d items", len(l.Items))
	}
	a, b := l.Items[0], l.Items[1]
	if a.Kind != CompletionItemKindFunction || a.InsertTextFormat != InsertTextFormatSnippet || a.LabelDetails.Description != "builtin" {
		t.Errorf("item 0 = %+v", a)
	}
	if _, ok := a.Documentation.Value.(MarkupContent); !ok {
		t.Errorf("item 0 documentation = %#v", a.Documentation.Value)
	}
	if _, ok := a.TextEdit.Value.(TextEdit); !ok {
		t.Errorf("item 0 textEdit = %#v", a.TextEdit.Value)
	}
	if d, ok := a.Data.(map[string]any); !ok || d["id"] != 17.0 {
		t.Errorf("item 0 data = %#v", a.Data)
	}
	if _, ok := b.Documentation.Value.(string); !ok {
		t.Errorf("item 1 documentation = %#v", b.Documentation.Value)
	}
	if _, ok := b.TextEdit.Value.(InsertReplaceEdit); !ok {
		t.Errorf("item 1 textEdit = %#v", b.TextEdit.Value)
	}
	if _, ok := l.ItemDefaults.EditRange.Value.(EditRangeWithInsertReplace); !ok {
		t.Errorf("itemDefaults.editRange = %#v", l.ItemDefaults.EditRange.Value)
	}

	// The completion result union: list vs. array of items.
	var r Or_CompletionItemArr_CompletionList
	roundTrip(t, input, &r)
	if _, ok := r.Value.(CompletionList); !ok {
		t.Errorf("result = %T", r.Value)
	}
	roundTrip(t, `[{"label": "a"}]`, &r)
	if _, ok := r.Value.([]CompletionItem); !ok {
		t.Errorf("result = %T", r.Value)
	}
}

func TestWorkspaceEdit(t *testing.T) {
	const input = `{
	"documentChanges": [
		{
			"textDocument": {"uri": "file:///w/a.bzl", "version": 3},
			"edits": [
				{"range": {"start": {"line": 1, "character": 0}, "end": {"line": 1, "character": 3}}, "newText": "bar"},
				{"range": {"start": {"line": 5, "character": 2}, "end": {"line": 5, "character": 5}}, "newText": "bar", "annotationId": "rename"}
			]
		},
		{"textDocument": {"uri": "file:///w/b.bzl", "version": null}, "edits": []},
		{"kind": "create", "uri": "file:///w/new.bzl", "options": {"ignoreIfExists": true}},
		{"kind": "rename", "oldUri": "file:///w/old.bzl", "newUri": "file:///w/renamed.bzl", "annotationId": "rename"},
		{"kind": "delete", "uri": "file:///w/gone.bzl", "options": {"recursive": true}}
	],
	"changeAnnotations": {
		"rename": {"label": "Rename foo to bar", "needsConfirmation": true, "description": "Renames a symbol"}
	}
}`
	var e WorkspaceEdit
	roundTrip(t, input, &e)
	var kinds []string
	for _, c := range e.DocumentChanges {
		kinds = append(kinds, typeOf(c.Value))
	}
	want := []string{"protocol.TextDocumentEdit", "protocol.TextDocumentEdit", "protocol.CreateFile", "protocol.RenameFile", "protocol.DeleteFile"}
	if !reflect.DeepEqual(kinds, want) {
		t.Errorf("document change types = %v, want %v", kinds, want)
	}
	tde := e.DocumentChanges[0].Value.(TextDocumentEdit)
	if v := tde.TextDocument.Version; v == nil || *v != 3 {
		t.Errorf("version = %v", v)
	}
	if _, ok := tde.Edits[0].Value.(TextEdit); !ok {
		t.Errorf("edit 0 = %T", tde.Edits[0].Value)
	}
	if ate, ok := tde.Edits[1].Value.(AnnotatedTextEdit); !ok || ate.AnnotationID != "rename" || ate.NewText != "bar" {
		t.Errorf("edit 1 = %#v", tde.Edits[1].Value)
	}
	if v := e.DocumentChanges[1].Value.(TextDocumentEdit).TextDocument.Version; v != nil {
		t.Errorf("null version decoded as %v", *v)
	}
	if a := e.ChangeAnnotations["rename"]; !a.NeedsConfirmation {
		t.Errorf("annotation = %+v", a)
	}

	var e2 WorkspaceEdit
	roundTrip(t, `{"changes": {"file:///w/a.bzl": [{"range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 1}}, "newText": "x"}]}}`, &e2)
	if len(e2.Changes["file:///w/a.bzl"]) != 1 {
		t.Errorf("changes = %v", e2.Changes)
	}
}

func TestPublishDiagnosticsParams(t *testing.T) {
	const input = `{
	"uri": "file:///w/BUILD",
	"version": 12,
	"diagnostics": [
		{
			"range": {"start": {"line": 2, "character": 4}, "end": {"line": 2, "character": 9}},
			"severity": 1,
			"code": "undefined-name",
			"codeDescription": {"href": "https://example.com/docs/undefined-name"},
			"source": "starlark",
			"message": "undefined: srcz",
			"tags": [1],
			"relatedInformation": [
				{"location": {"uri": "file:///w/defs.bzl", "range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 4}}}, "message": "did you mean srcs?"}
			],
			"data": {"fix": "srcs"}
		},
		{
			"range": {"start": {"line": 9, "character": 0}, "end": {"line": 9, "character": 1}},
			"severity": 2,
			"code": 42,
			"message": "unused variable"
		}
	]
}`
	var p PublishDiagnosticsParams
	roundTrip(t, input, &p)
	if len(p.Diagnostics) != 2 {
		t.Fatalf("got %d diagnostics", len(p.Diagnostics))
	}
	d0, d1 := p.Diagnostics[0], p.Diagnostics[1]
	if d0.Severity != DiagnosticSeverityError || d0.Code.Value != "undefined-name" || d0.CodeDescription.Href == "" ||
		!reflect.DeepEqual(d0.Tags, []DiagnosticTag{DiagnosticTagUnnecessary}) || len(d0.RelatedInformation) != 1 {
		t.Errorf("diagnostic 0 = %+v", d0)
	}
	if d1.Severity != DiagnosticSeverityWarning || d1.Code.Value != int32(42) {
		t.Errorf("diagnostic 1 = %+v", d1)
	}
}

func TestDocumentDiagnosticReport(t *testing.T) {
	const input = `{
	"kind": "full",
	"resultId": "r1",
	"items": [
		{"range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 3}}, "severity": 3, "message": "info"}
	],
	"relatedDocuments": {
		"file:///w/a.bzl": {"kind": "unchanged", "resultId": "r0"},
		"file:///w/b.bzl": {"kind": "full", "items": []}
	}
}`
	var r DocumentDiagnosticReport
	roundTrip(t, input, &r)
	full, ok := r.Value.(RelatedFullDocumentDiagnosticReport)
	if !ok {
		t.Fatalf("report = %T", r.Value)
	}
	if full.Kind != string(DocumentDiagnosticReportKindFull) || full.ResultID != "r1" || len(full.Items) != 1 {
		t.Errorf("report = %+v", full)
	}
	if _, ok := full.RelatedDocuments["file:///w/a.bzl"].Value.(UnchangedDocumentDiagnosticReport); !ok {
		t.Errorf("related a = %T", full.RelatedDocuments["file:///w/a.bzl"].Value)
	}
	if _, ok := full.RelatedDocuments["file:///w/b.bzl"].Value.(FullDocumentDiagnosticReport); !ok {
		t.Errorf("related b = %T", full.RelatedDocuments["file:///w/b.bzl"].Value)
	}

	var u DocumentDiagnosticReport
	roundTrip(t, `{"kind": "unchanged", "resultId": "r1"}`, &u)
	if _, ok := u.Value.(RelatedUnchangedDocumentDiagnosticReport); !ok {
		t.Errorf("report = %T", u.Value)
	}

	// Building a report in Go: an empty, non-nil Items slice is required
	// to emit [] rather than null.
	data, err := json.Marshal(DocumentDiagnosticReport{Value: RelatedFullDocumentDiagnosticReport{
		FullDocumentDiagnosticReport: FullDocumentDiagnosticReport{Kind: string(DocumentDiagnosticReportKindFull), Items: []Diagnostic{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"kind":"full","items":[]}` {
		t.Errorf("got %s", data)
	}
}

func TestUnions(t *testing.T) {
	// Definition results.
	for _, tc := range []struct {
		input, want string
	}{
		{`null`, "<nil>"},
		{`{"uri": "file:///a", "range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 0}}}`, "protocol.Location"},
		{`[{"uri": "file:///a", "range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 0}}}]`, "[]protocol.Location"},
		{`[{"targetUri": "file:///a", "targetRange": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 0}}, "targetSelectionRange": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 0}}}]`, "[]protocol.LocationLink"},
	} {
		var r Or_Location_LocationArr_LocationLinkArr
		roundTrip(t, tc.input, &r)
		got := "<nil>"
		if r.Value != nil {
			got = typeOf(r.Value)
		}
		if got != tc.want {
			t.Errorf("%s: decoded as %s, want %s", tc.input, got, tc.want)
		}
	}

	// PrepareRenameResult.
	for _, tc := range []struct {
		input, want string
	}{
		{`{"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 3}}`, "protocol.Range"},
		{`{"range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 3}}, "placeholder": "foo"}`, "protocol.PrepareRenamePlaceholder"},
		{`{"defaultBehavior": true}`, "protocol.PrepareRenameDefaultBehavior"},
	} {
		var r PrepareRenameResult
		roundTrip(t, tc.input, &r)
		if got := typeOf(r.Value); got != tc.want {
			t.Errorf("%s: decoded as %s, want %s", tc.input, got, tc.want)
		}
	}

	// Progress tokens.
	var p ProgressParams
	roundTrip(t, `{"token": 7, "value": {"kind": "begin", "title": "Indexing", "percentage": 0}}`, &p)
	if p.Token.Value != int32(7) {
		t.Errorf("token = %#v", p.Token.Value)
	}
	var c WorkDoneProgressCreateParams
	roundTrip(t, `{"token": "abc"}`, &c)
	if c.Token.Value != "abc" {
		t.Errorf("token = %#v", c.Token.Value)
	}

	// Unknown fields (e.g. from newer protocol versions) fall back to
	// a lenient decoding.
	var ca Or_Command_CodeAction
	if err := json.Unmarshal([]byte(`{"title": "Fix", "command": "fix", "tooltip": "Fix it"}`), &ca); err != nil {
		t.Fatal(err)
	}
	if cmd, ok := ca.Value.(Command); !ok || cmd.Command != "fix" {
		t.Errorf("code action = %#v", ca.Value)
	}
	if err := json.Unmarshal([]byte(`{"title": "Fix", "kind": "quickfix"}`), &ca); err != nil {
		t.Fatal(err)
	}
	if _, ok := ca.Value.(CodeAction); !ok {
		t.Errorf("code action = %#v", ca.Value)
	}

	// Mismatched JSON kinds are errors.
	var h Or_bool_HoverOptions
	if err := json.Unmarshal([]byte(`"yes"`), &h); err == nil {
		t.Errorf("unmarshal of string into Or_bool_HoverOptions succeeded: %#v", h.Value)
	}

	// Watchers with string and relative glob patterns.
	var reg DidChangeWatchedFilesRegistrationOptions
	roundTrip(t, `{"watchers": [{"globPattern": "**/*.bzl"}, {"globPattern": {"baseUri": "file:///w", "pattern": "BUILD"}, "kind": 7}]}`, &reg)
	if reg.Watchers[0].GlobPattern.Value != Pattern("**/*.bzl") {
		t.Errorf("watcher 0 = %#v", reg.Watchers[0].GlobPattern.Value)
	}
	if _, ok := reg.Watchers[1].GlobPattern.Value.(RelativePattern); !ok || reg.Watchers[1].Kind != WatchKindCreate|WatchKindChange|WatchKindDelete {
		t.Errorf("watcher 1 = %#v", reg.Watchers[1])
	}

	// Signature help parameter labels: string or [start, end] offsets.
	var si SignatureInformation
	roundTrip(t, `{"label": "f(a, b)", "parameters": [{"label": "a"}, {"label": [5, 6]}], "activeParameter": 0}`, &si)
	if si.Parameters[0].Label.Value != "a" || si.Parameters[1].Label.Value != [2]uint32{5, 6} {
		t.Errorf("parameters = %#v", si.Parameters)
	}
	if si.ActiveParameter == nil || *si.ActiveParameter != 0 {
		t.Errorf("activeParameter = %v", si.ActiveParameter)
	}
}

func TestMethods(t *testing.T) {
	for _, tc := range []struct {
		method string
		want   MethodInfo
	}{
		{MethodTextDocumentHover, MethodInfo{Method: "textDocument/hover", Direction: ClientToServer, Params: "HoverParams", Result: "*Hover", RegistrationOptions: "HoverRegistrationOptions"}},
		{MethodInitialize, MethodInfo{Method: "initialize", Direction: ClientToServer, Params: "InitializeParams", Result: "InitializeResult"}},
		{MethodWorkspaceDidChangeWatchedFiles, MethodInfo{Method: "workspace/didChangeWatchedFiles", Direction: ClientToServer, Notification: true, Params: "DidChangeWatchedFilesParams", RegistrationOptions: "DidChangeWatchedFilesRegistrationOptions"}},
		{MethodCancelRequest, MethodInfo{Method: "$/cancelRequest", Direction: BothDirections, Notification: true, Params: "CancelParams"}},
		{MethodProgress, MethodInfo{Method: "$/progress", Direction: BothDirections, Notification: true, Params: "ProgressParams"}},
		{MethodWindowWorkDoneProgressCreate, MethodInfo{Method: "window/workDoneProgress/create", Direction: ServerToClient, Params: "WorkDoneProgressCreateParams"}},
	} {
		if got := Methods[tc.method]; got != tc.want {
			t.Errorf("Methods[%q] = %+v, want %+v", tc.method, got, tc.want)
		}
	}
	for name, info := range Methods {
		if name != info.Method {
			t.Errorf("Methods[%q].Method = %q", name, info.Method)
		}
	}
}
