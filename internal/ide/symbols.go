// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"go.starlark.net/internal/session"
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types/iface"
)

// docSymbols returns the hierarchical symbols of a file.
func docSymbols(f *syntax.File, m *Mapper) []protocol.DocumentSymbol {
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

// DocumentSymbol returns the symbols of the file: a tree of
// []protocol.DocumentSymbol if opts.HierarchicalSymbols is set, or
// else a list of []protocol.SymbolInformation.
func DocumentSymbol(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.DocumentSymbolParams) (any, error) {
	a, m, err := open(snap, p.TextDocument.URI, opts.UTF8)
	if err != nil || a.file() == nil {
		return []protocol.DocumentSymbol{}, nil
	}
	syms := docSymbols(a.file(), m)
	if opts.HierarchicalSymbols {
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

// WorkspaceSymbol returns the symbols of the workspace's projects (see
// [session.Snapshot.WorkspaceProjects]) and open files that match the
// query.
func WorkspaceSymbol(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.WorkspaceSymbolParams) ([]protocol.SymbolInformation, error) {
	seen := make(map[string]bool)
	var files []string
	for _, proj := range snap.WorkspaceProjects() {
		names, _ := snap.ProjectFiles(proj)
		for _, pkg := range proj.Packages {
			for _, r := range reachableModules(snap, filepath.Join(pkg.Root, "x.star"), pkg) {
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
		if !seen[n] && IsStarlark(n) {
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
		a, err := analyze(snap, name)
		if err != nil || a.file() == nil {
			continue
		}
		m := NewMapper(a.content, opts.UTF8)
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
						Location:              protocol.Location{URI: PathToURI(name), Range: sym.SelectionRange},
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
func callItem(snap *session.Snapshot, name string, def *syntax.DefStmt, utf8 bool) (protocol.CallHierarchyItem, bool) {
	content, err := snap.ReadFile(name)
	if err != nil {
		return protocol.CallHierarchyItem{}, false
	}
	m := NewMapper(content, utf8)
	return protocol.CallHierarchyItem{
		Name:           def.Name.Name,
		Kind:           protocol.SymbolKindFunction,
		Detail:         filepath.Base(name),
		URI:            PathToURI(name),
		Range:          m.rangeOfLoc(nodeLoc(def)),
		SelectionRange: m.rangeOfLoc(identLoc(def.Name)),
	}, true
}

// moduleItem returns the call hierarchy item of a file's toplevel.
func moduleItem(snap *session.Snapshot, name string, utf8 bool) protocol.CallHierarchyItem {
	content, _ := snap.ReadFile(name)
	m := NewMapper(content, utf8)
	r := m.rangeOf(0, len(content))
	return protocol.CallHierarchyItem{
		Name:           filepath.Base(name),
		Kind:           protocol.SymbolKindModule,
		URI:            PathToURI(name),
		Range:          r,
		SelectionRange: m.rangeOf(0, 0),
	}
}

// PrepareCallHierarchy returns the call hierarchy item of the
// function named at the position.
func PrepareCallHierarchy(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.CallHierarchyPrepareParams) ([]protocol.CallHierarchyItem, error) {
	a, m, err := open(snap, p.TextDocument.URI, opts.UTF8)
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
	item, ok := callItem(snap, dm.Path, def, opts.UTF8)
	if !ok {
		return nil, nil
	}
	return []protocol.CallHierarchyItem{item}, nil
}

// defAt returns the module and def statement named at the selection
// range of a call hierarchy item.
func defAt(snap *session.Snapshot, item protocol.CallHierarchyItem, utf8 bool) (*iface.Module, *syntax.DefStmt) {
	name := URIToPath(item.URI)
	a, err := analyze(snap, name)
	if err != nil || a.file() == nil {
		return nil, nil
	}
	m := NewMapper(a.content, utf8)
	pos, _ := a.position(m, item.SelectionRange.Start)
	id := identAt(a.file(), pos)
	if id == nil {
		return nil, nil
	}
	return a.mod, defOf(a.mod, id)
}

// IncomingCalls returns the calls of the function of a call hierarchy
// item in the files of its project and the open files.
func IncomingCalls(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.CallHierarchyIncomingCallsParams) ([]protocol.CallHierarchyIncomingCall, error) {
	mod, def := defAt(snap, p.Item, opts.UTF8)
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
	for _, name := range appendUniq(searchFiles(snap, mod.Path), mod.Path) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		a, err := analyzeIn(snap, mod.Path, name)
		if err != nil || a.file() == nil {
			continue
		}
		m := NewMapper(a.content, opts.UTF8)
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
					item, _ = callItem(snap, name, enclosing, opts.UTF8)
				} else {
					item = moduleItem(snap, name, opts.UTF8)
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

// OutgoingCalls returns the calls that the function of a call
// hierarchy item makes.
func OutgoingCalls(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.CallHierarchyOutgoingCallsParams) ([]protocol.CallHierarchyOutgoingCall, error) {
	mod, def := defAt(snap, p.Item, opts.UTF8)
	out := []protocol.CallHierarchyOutgoingCall{}
	if def == nil {
		return out, nil
	}
	a, err := analyze(snap, mod.Path)
	if err != nil {
		return out, nil
	}
	m := NewMapper(a.content, opts.UTF8)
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
				item, ok := callItem(snap, dm.Path, cdef, opts.UTF8)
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
