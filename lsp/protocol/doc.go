// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package protocol defines the Go types of the Language Server Protocol
// (LSP) 3.17, generated from the official LSP meta model
// (metaModel.json) by ./internal/generate.
//
// The generated files are:
//
//   - tsprotocol.go: structures, enumerations and type aliases;
//   - tsjson.go: union ("or") types and their JSON (un)marshalling;
//   - tsmethods.go: method name constants and the [Methods] table.
//
// Unions other than "T | null" are represented by structs (named
// Or_A_B... or after the LSP type alias, such as [ProgressToken]) with
// a single Value field holding the concrete Go value of one of the
// alternatives, or nil for null. Unmarshalling picks the first
// alternative that fits the JSON exactly.
//
// Do not edit the generated files: run go generate instead.
package protocol

//go:generate go run ./internal/generate
