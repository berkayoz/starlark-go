// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"context"

	"go.starlark.net/lsp/protocol"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/jsonschema"
)

// protoLoc converts a location (whose positions name its file) to an
// LSP location.
func (s *server) protoLoc(snap *snapshot, l location) (protocol.Location, bool) {
	if !l.valid() {
		return protocol.Location{}, false
	}
	name := l.start.Filename()
	if loc, ok := s.session.schemaLocation(name, int(l.start.Line)); ok {
		// A declaration of a schema-backed module: its schema.
		return s.schemaProtoLoc(snap, loc)
	}
	content, err := snap.ReadFile(name)
	if err != nil {
		return protocol.Location{}, false
	}
	m := newMapper(content, s.utf8())
	return protocol.Location{URI: pathToURI(name), Range: m.rangeOfLoc(l)}, true
}

// schemaProtoLoc returns the LSP location of a schema location: the
// token at its line and column (such as a property name), or the
// start of its line.
func (s *server) schemaProtoLoc(snap *snapshot, loc jsonschema.Location) (protocol.Location, bool) {
	if loc.File == "" {
		return protocol.Location{}, false
	}
	content, err := snap.ReadFile(loc.File)
	if err != nil {
		content = nil
	}
	m := newMapper(content, s.utf8())
	line, col := max(loc.Line, 1), max(loc.Column, 1)
	start := m.syntaxOffset(syntax.MakePosition(&loc.File, int32(line), int32(col)))
	if start < 0 {
		return protocol.Location{URI: pathToURI(loc.File), Range: protocol.Range{
			Start: protocol.Position{Line: uint32(line - 1)},
			End:   protocol.Position{Line: uint32(line - 1)},
		}}, true
	}
	end := start
	if loc.Column > 0 {
		end = tokenEnd(content, start)
	}
	return protocol.Location{URI: pathToURI(loc.File), Range: m.rangeOf(start, end)}, true
}

func (s *server) locations(snap *snapshot, locs []location) []protocol.Location {
	out := []protocol.Location{}
	seen := make(map[string]bool)
	for _, l := range locs {
		if seen[l.key()] {
			continue
		}
		seen[l.key()] = true
		if pl, ok := s.protoLoc(snap, l); ok {
			out = append(out, pl)
		}
	}
	return out
}

func (s *server) definition(ctx context.Context, snap *snapshot, p *protocol.DefinitionParams) (any, error) {
	a, m, err := s.open(snap, p.TextDocument.URI)
	if err != nil {
		return nil, nil
	}
	pos, _ := a.position(m, p.Position)
	return s.locations(snap, a.definitions(a.targetAt(pos))), nil
}

// definitions returns the declarations of a target.
func (a *analysis) definitions(t *target) []location {
	snap := a.snap
	switch t.kind {
	case tName:
		dm, did := a.bindingDecl(t.id, true)
		if did == nil {
			return nil
		}
		_ = dm
		return []location{identLoc(did)}
	case tField:
		if f, ok := fieldOf(t.obj, t.name); ok && f.pos.IsValid() {
			return []location{snap.pointLoc(f.pos)}
		}
	case tKey:
		if f, ok := keyOf(t.obj, t.name); ok && f.pos.IsValid() {
			return []location{snap.pointLoc(f.pos)}
		}
	case tKwarg:
		if l := a.kwargDecl(t.call, t.name); l.valid() {
			return []location{l}
		}
	case tLabel:
		if res := a.loadResult(t.load); res != nil && res.Path != "" {
			p := syntax.MakePosition(&res.Path, 1, 1)
			return []location{{p, p}}
		}
	case tLoadName:
		res := a.loadResult(t.load)
		if res == nil || res.Module == nil {
			return nil
		}
		eb := res.Module.ExportBinding(t.name)
		if eb == nil || eb.First == nil {
			return nil
		}
		_, id := snap.origin(res.Module, eb.First)
		return []location{identLoc(id)}
	case tTypePath:
		if base := a.ctorType(t.ctor); base != nil {
			if f, ok := a.pathField(base, t.name); ok && f.pos.IsValid() {
				return []location{snap.pointLoc(f.pos)}
			}
		}
	case tClassMember:
		return []location{t.loc}
	}
	return nil
}

// ctorType returns the type denoted by a type constructor identifier.
func (a *analysis) ctorType(e syntax.Expr) types.Type {
	id, ok := e.(*syntax.Ident)
	if !ok {
		return nil
	}
	ctor := a.constructorOf(id)
	if ctor == nil {
		return nil
	}
	var t types.Type
	func() {
		defer func() { recover() }()
		t = types.Nullary(ctor)
	}()
	return t
}

func (s *server) typeDefinition(ctx context.Context, snap *snapshot, p *protocol.TypeDefinitionParams) (any, error) {
	a, m, err := s.open(snap, p.TextDocument.URI)
	if err != nil {
		return nil, nil
	}
	pos, _ := a.position(m, p.Position)
	t := a.targetAt(pos)
	var locs []location
	for _, nt := range namedTypes(a.targetType(t)) {
		if p := posOf(nt); p.IsValid() {
			locs = append(locs, snap.pointLoc(p))
		}
	}
	return s.locations(snap, locs), nil
}

// targetType returns the type of the value of a target.
func (a *analysis) targetType(t *target) types.Type {
	switch t.kind {
	case tName:
		if typeExprOf(t.path) != nil || isTypeDecl(a, t.id) {
			if typ := a.ctorType(t.id); typ != nil {
				return typ
			}
		}
		return a.nameType(t.id, t.path)
	case tField:
		if f, ok := fieldOf(t.obj, t.name); ok {
			if t.write && f.assign != nil {
				return f.assign
			}
			return f.read
		}
		return a.typeOf(innermostExprOf(t.path))
	case tKey:
		if f, ok := keyOf(t.obj, t.name); ok {
			if t.write && f.assign != nil {
				return f.assign
			}
			return f.read
		}
	case tKwarg:
		if c := callableOf(a.typeOf(t.call.Fn)); c != nil {
			if i := paramIndex(c, t.name); i >= 0 {
				return c.ParamType(i)
			}
		}
	case tLoadName:
		if res := a.loadResult(t.load); res != nil && res.Module != nil {
			if c := res.Module.ExportConstructor(t.name); c != nil {
				return a.nullary(c)
			}
			return res.Module.ExportType(t.name)
		}
	case tTypePath:
		if base := a.ctorType(t.ctor); base != nil {
			pt, _ := types.PathType(base, t.name, typeCtx)
			return pt
		}
	}
	return nil
}

func (a *analysis) nullary(c types.Constructor) (t types.Type) {
	defer func() { recover() }()
	return types.Nullary(c)
}
