// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package ide implements the features of the Starlark language server
// as functions of a snapshot of a session (see package
// internal/session): hover, completion, signature help, definition,
// references, highlights, rename, symbols, call hierarchy, code
// actions, formatting, and diagnostics; and [Check], the engine of the
// check command. Its vocabulary is the data types of package
// lsp/protocol, but it knows nothing of connections: package lsp
// serves these features over JSON-RPC.
package ide // import "go.starlark.net/internal/ide"

// Options are the capabilities of the client that affect the results
// of the features.
type Options struct {
	// UTF8 reports that positions are in UTF-8 bytes; otherwise they
	// are in UTF-16 code units.
	UTF8 bool
	// Markdown reports that the client displays documentation in
	// Markdown; otherwise it is plain text.
	Markdown bool
	// HierarchicalSymbols reports that DocumentSymbol returns a tree
	// of document symbols; otherwise a flat list of symbol
	// information.
	HierarchicalSymbols bool
	// ChangeAnnotations reports that Rename returns document changes
	// with change annotations, which mark the possible references (on
	// values of unknown type) for confirmation; otherwise it leaves
	// possible references alone.
	ChangeAnnotations bool
}
