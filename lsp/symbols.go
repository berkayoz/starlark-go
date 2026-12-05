// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"go.starlark.net/lsp/protocol"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types/iface"
)

// docSymbols returns the hierarchical symbols of a file.
func docSymbols(f *syntax.File, m *mapper) []protocol.DocumentSymbol {
	var syms []protocol.DocumentSymbol
	sym := func(name string, kind protocol.SymbolKind, detail string, whole syntax.Node, id *syntax.Ident) protocol.DocumentSymbol {
		return protocol.DocumentSymbol{
			Name:           name,
			Kind:           kind,
			Detail:         detail,
			Range:          m.rangeOfLoc(nodeLoc(whole)),
			SelectionRange: m.rangeOfLoc(identLoc(id)),
		}
	}
	var stmts func(list []syntax.Stmt, inClass bool) []protocol.DocumentSymbol
	stmts = func(list []syntax.Stmt, inClass bool) []protocol.DocumentSymbol {
		var out []protocol.DocumentSymbol
		for _, stmt := range list {
			switch stmt := stmt.(type) {
			case *syntax.DefStmt:
				kind := protocol.SymbolKindFunction
				setter := false
				if inClass {
					kind = protocol.SymbolKindMethod
					for _, d := range stmt.Decorators {
						if id, ok := d.X.(*syntax.Ident); ok && id.Name == "property" {
							kind = protocol.SymbolKindProperty
						}
						if _, ok := d.X.(*syntax.DotExpr); ok {
							setter = true // already listed as a property
						}
					}
				}
				if setter {
					continue
				}
				s := sym(stmt.Name.Name, kind, "", stmt, stmt.Name)
				s.Children = stmts(stmt.Body, false)
				out = append(out, s)
			case *syntax.ClassStmt:
				s := sym(stmt.Name.Name, protocol.SymbolKindClass, "", stmt, stmt.Name)
				s.Children = stmts(stmt.Body, true)
				out = append(out, s)
			case *syntax.TypeAliasStmt:
				out = append(out, sym(stmt.Name.Name, protocol.SymbolKindInterface, "type", stmt, stmt.Name))
			case *syntax.VarStmt:
				kind := protocol.SymbolKindVariable
				if inClass {
					kind = protocol.SymbolKindField
				}
				out = append(out, sym(stmt.Name.Name, kind, "", stmt, stmt.Name))
			case *syntax.AssignStmt:
				if inClass {
					continue
				}
				for _, id := range assignedIdents(stmt.LHS) {
					kind := protocol.SymbolKindVariable
					if isConstName(id.Name) {
						kind = protocol.SymbolKindConstant
					}
					out = append(out, sym(id.Name, kind, "", stmt, id))
				}
			case *syntax.IfStmt:
				out = append(out, stmts(stmt.True, inClass)...)
				out = append(out, stmts(stmt.False, inClass)...)
			case *syntax.ForStmt:
				out = append(out, stmts(stmt.Body, inClass)...)
			}
		}
		return out
	}
	syms = stmts(f.Stmts, false)
	if syms == nil {
		syms = []protocol.DocumentSymbol{}
	}
	return syms
}

// assignedIdents returns the identifiers assigned by an assignment target.
func assignedIdents(lhs syntax.Expr) []*syntax.Ident {
	switch lhs := unparen(lhs).(type) {
	case *syntax.Ident:
		return []*syntax.Ident{lhs}
	case *syntax.TupleExpr:
		var ids []*syntax.Ident
		for _, x := range lhs.List {
			ids = append(ids, assignedIdents(x)...)
		}
		return ids
	case *syntax.ListExpr:
		var ids []*syntax.Ident
		for _, x := range lhs.List {
			ids = append(ids, assignedIdents(x)...)
		}
		return ids
	}
	return nil
}

func isConstName(name string) bool {
	hasUpper := false
	for _, r := range name {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsUpper(r) {
			hasUpper = true
		}
	}
	return hasUpper
}

func (s *server) documentSymbol(ctx context.Context, snap *snapshot, p *protocol.DocumentSymbolParams) (any, error) {
	a, m, err := s.open(snap, p.TextDocument.URI)
	if err != nil || a.file() == nil {
		return []protocol.DocumentSymbol{}, nil
	}
	syms := docSymbols(a.file(), m)
	if s.capabilities().hierarchicalSyms {
		return syms, nil
	}
	// Flatten.
	var flat []protocol.SymbolInformation
	var visit func(syms []protocol.DocumentSymbol, container string)
	visit = func(syms []protocol.DocumentSymbol, container string) {
		for _, sym := range syms {
			flat = append(flat, protocol.SymbolInformation{
				BaseSymbolInformation: protocol.BaseSymbolInformation{Name: sym.Name, Kind: sym.Kind, ContainerName: container},
				Location:              protocol.Location{URI: p.TextDocument.URI, Range: sym.SelectionRange},
			})
			visit(sym.Children, sym.Name)
		}
	}
	visit(syms, "")
	if flat == nil {
		flat = []protocol.SymbolInformation{}
	}
	return flat, nil
}

// fuzzyMatch reports whether query is a case-insensitive subsequence of name.
func fuzzyMatch(query, name string) bool {
	q := []rune(strings.ToLower(query))
	i := 0
	for _, r := range strings.ToLower(name) {
		if i < len(q) && r == q[i] {
			i++
		}
	}
	return i == len(q)
}

const maxWorkspaceSymbols = 500

func (s *server) workspaceSymbol(ctx context.Context, snap *snapshot, p *protocol.WorkspaceSymbolParams) (any, error) {
	seen := make(map[string]bool)
	var files []string
	for _, proj := range s.projects(snap) {
		names, _ := proj.ListFiles(snap.lister)
		for _, pkg := range proj.Packages {
			for _, r := range s.reachableModules(snap, filepath.Join(pkg.Root, "x.star"), pkg) {
				names = append(names, r.path)
			}
		}
		for _, n := range names {
			if !seen[n] {
				seen[n] = true
				files = append(files, n)
			}
		}
	}
	for _, n := range snap.OpenFiles() {
		if !seen[n] && isStarlark(n) {
			seen[n] = true
			files = append(files, n)
		}
	}
	sort.Strings(files)
	out := []protocol.SymbolInformation{}
	for _, name := range files {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		a, err := snap.analyze(name)
		if err != nil || a.file() == nil {
			continue
		}
		m := newMapper(a.content, s.utf8())
		var visit func(syms []protocol.DocumentSymbol, container string)
		visit = func(syms []protocol.DocumentSymbol, container string) {
			for _, sym := range syms {
				if len(out) >= maxWorkspaceSymbols {
					return
				}
				if sym.Kind == protocol.SymbolKindVariable && container != "" {
					continue // locals
				}
				if fuzzyMatch(p.Query, sym.Name) {
					out = append(out, protocol.SymbolInformation{
						BaseSymbolInformation: protocol.BaseSymbolInformation{Name: sym.Name, Kind: sym.Kind, ContainerName: containerName(container, name)},
						Location:              protocol.Location{URI: pathToURI(name), Range: sym.SelectionRange},
					})
				}
				if sym.Kind == protocol.SymbolKindClass {
					visit(sym.Children, sym.Name)
				}
			}
		}
		visit(docSymbols(a.file(), m), "")
	}
	return out, nil
}

func containerName(container, file string) string {
	if container != "" {
		return container
	}
	return filepath.Base(file)
}

// Call hierarchy.

// callItem returns the call hierarchy item of a def statement.
func (s *server) callItem(snap *snapshot, name string, def *syntax.DefStmt) (protocol.CallHierarchyItem, bool) {
	content, err := snap.ReadFile(name)
	if err != nil {
		return protocol.CallHierarchyItem{}, false
	}
	m := newMapper(content, s.utf8())
	return protocol.CallHierarchyItem{
		Name:           def.Name.Name,
		Kind:           protocol.SymbolKindFunction,
		Detail:         filepath.Base(name),
		URI:            pathToURI(name),
		Range:          m.rangeOfLoc(nodeLoc(def)),
		SelectionRange: m.rangeOfLoc(identLoc(def.Name)),
	}, true
}

// moduleItem returns the call hierarchy item of a file's toplevel.
func (s *server) moduleItem(snap *snapshot, name string) protocol.CallHierarchyItem {
	content, _ := snap.ReadFile(name)
	m := newMapper(content, s.utf8())
	r := m.rangeOf(0, len(content))
	return protocol.CallHierarchyItem{
		Name:           filepath.Base(name),
		Kind:           protocol.SymbolKindModule,
		URI:            pathToURI(name),
		Range:          r,
		SelectionRange: m.rangeOf(0, 0),
	}
}

func (s *server) prepareCallHierarchy(ctx context.Context, snap *snapshot, p *protocol.CallHierarchyPrepareParams) (any, error) {
	a, m, err := s.open(snap, p.TextDocument.URI)
	if err != nil {
		return nil, nil
	}
	pos, _ := a.position(m, p.Position)
	t := a.targetAt(pos)
	if t.kind != tName {
		return nil, nil
	}
	dm, did := a.bindingDecl(t.id, true)
	def := defOf(dm, did)
	if def == nil {
		return nil, nil
	}
	item, ok := s.callItem(snap, dm.Path, def)
	if !ok {
		return nil, nil
	}
	return []protocol.CallHierarchyItem{item}, nil
}

// defAt returns the module and def statement named at the selection
// range of a call hierarchy item.
func (s *server) defAt(snap *snapshot, item protocol.CallHierarchyItem) (*iface.Module, *syntax.DefStmt) {
	name := uriToPath(item.URI)
	a, err := snap.analyze(name)
	if err != nil || a.file() == nil {
		return nil, nil
	}
	m := newMapper(a.content, s.utf8())
	pos, _ := a.position(m, item.SelectionRange.Start)
	id := identAt(a.file(), pos)
	if id == nil {
		return nil, nil
	}
	return a.mod, defOf(a.mod, id)
}

func (s *server) incomingCalls(ctx context.Context, snap *snapshot, p *protocol.CallHierarchyIncomingCallsParams) (any, error) {
	mod, def := s.defAt(snap, p.Item)
	if def == nil {
		return []protocol.CallHierarchyIncomingCall{}, nil
	}
	target := posKeyOf(def.Name.NamePos)
	type caller struct {
		item   protocol.CallHierarchyItem
		ranges []protocol.Range
	}
	var callers []*caller
	byKey := make(map[string]*caller)
	for _, name := range appendUniq(s.searchFiles(snap, mod.Path), mod.Path) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		a, err := snap.analyze(name)
		if err != nil || a.file() == nil {
			continue
		}
		m := newMapper(a.content, s.utf8())
		var visit func(n syntax.Node, enclosing *syntax.DefStmt)
		visit = func(n syntax.Node, enclosing *syntax.DefStmt) {
			syntax.Walk(n, func(c syntax.Node) bool {
				if d, ok := c.(*syntax.DefStmt); ok && d != n {
					visit(d, d)
					return false
				}
				call, ok := c.(*syntax.CallExpr)
				if !ok {
					return true
				}
				id := calleeIdent(call)
				if id == nil {
					return true
				}
				if _, did := a.bindingDecl(id, true); did == nil || posKeyOf(did.NamePos) != target {
					return true
				}
				key := name
				var item protocol.CallHierarchyItem
				if enclosing != nil {
					key += "#" + enclosing.Name.Name + posKeyString(enclosing.Name.NamePos)
					item, _ = s.callItem(snap, name, enclosing)
				} else {
					item = s.moduleItem(snap, name)
				}
				cl := byKey[key]
				if cl == nil {
					cl = &caller{item: item}
					byKey[key] = cl
					callers = append(callers, cl)
				}
				cl.ranges = append(cl.ranges, m.rangeOfLoc(identLoc(id)))
				return true
			})
		}
		visit(a.file(), nil)
	}
	out := []protocol.CallHierarchyIncomingCall{}
	for _, c := range callers {
		out = append(out, protocol.CallHierarchyIncomingCall{From: c.item, FromRanges: c.ranges})
	}
	return out, nil
}

func posKeyString(p syntax.Position) string { return p.String() }

// calleeIdent returns the identifier that names the function of a
// call (f() or the name of a dot expression's operand is not
// considered), or nil.
func calleeIdent(call *syntax.CallExpr) *syntax.Ident {
	id, _ := unparen(call.Fn).(*syntax.Ident)
	return id
}

func (s *server) outgoingCalls(ctx context.Context, snap *snapshot, p *protocol.CallHierarchyOutgoingCallsParams) (any, error) {
	mod, def := s.defAt(snap, p.Item)
	out := []protocol.CallHierarchyOutgoingCall{}
	if def == nil {
		return out, nil
	}
	a, err := snap.analyze(mod.Path)
	if err != nil {
		return out, nil
	}
	m := newMapper(a.content, s.utf8())
	byKey := make(map[posKey]int)
	for _, stmt := range def.Body {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			if _, ok := n.(*syntax.DefStmt); ok {
				return false // nested defs make their own calls
			}
			call, ok := n.(*syntax.CallExpr)
			if !ok {
				return true
			}
			id := calleeIdent(call)
			if id == nil {
				return true
			}
			if b := bindingOf(id); b == nil || b.Scope == resolve.Universal {
				return true
			}
			dm, did := a.bindingDecl(id, true)
			cdef := defOf(dm, did)
			if cdef == nil {
				return true
			}
			k := posKeyOf(did.NamePos)
			i, ok := byKey[k]
			if !ok {
				item, ok := s.callItem(snap, dm.Path, cdef)
				if !ok {
					return true
				}
				i = len(out)
				byKey[k] = i
				out = append(out, protocol.CallHierarchyOutgoingCall{To: item})
			}
			out[i].FromRanges = append(out[i].FromRanges, m.rangeOfLoc(identLoc(id)))
			return true
		})
	}
	return out, nil
}
