// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"go.starlark.net/internal/session"
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// A posKey identifies a declaration by its position.
type posKey struct {
	file      string
	line, col int32
}

func posKeyOf(p syntax.Position) posKey { return posKey{p.Filename(), p.Line, p.Col} }

type symbolKind int

const (
	symName  symbolKind = iota // a variable, function, or type, by its origin
	symField                   // a field of a record or a key of a shape, by its declaration
)

// A symbol is the thing whose references are sought.
type symbol struct {
	kind  symbolKind
	name  string
	key   posKey // the origin declaration
	decl  location
	def   *posKey // for a parameter: the origin of its function's name
	param string  // for a parameter: its name
}

// A ref is a reference to a symbol.
type ref struct {
	loc      location // for a string, its contents, without the quotes
	write    bool
	possible bool // possibly a reference (on a value of unknown type)
	decl     bool
}

// symbolOf returns the symbol of a target, or nil.
func (a *analysis) symbolOf(t *target) *symbol {
	switch t.kind {
	case tName:
		dm, did := a.bindingDecl(t.id, true)
		if did == nil {
			return nil
		}
		sym := &symbol{kind: symName, name: t.id.Name, key: posKeyOf(did.NamePos), decl: identLoc(did)}
		paramOf(dm, did, sym)
		return sym
	case tLoadName:
		res := a.loadResult(t.load)
		if res == nil || res.Module == nil {
			return nil
		}
		eb := res.Module.ExportBinding(t.name)
		if eb == nil || eb.First == nil {
			return nil
		}
		dm, did := origin(res.Module, eb.First)
		sym := &symbol{kind: symName, name: t.name, key: posKeyOf(did.NamePos), decl: identLoc(did)}
		paramOf(dm, did, sym)
		return sym
	case tKwarg:
		l := a.kwargDecl(t.call, t.name)
		if !l.valid() {
			return nil
		}
		if cl, ok := a.typeOf(t.call.Fn).(*types.ClassType); ok {
			if f, ok := fieldOf(cl.InstanceType(), t.name); ok && f.pos.IsValid() {
				return &symbol{kind: symField, name: t.name, key: posKeyOf(f.pos), decl: pointLoc(a.snap, f.pos)}
			}
		}
		m, _, err := a.snap.ModuleIn(a.root, l.start.Filename())
		if err != nil || m.File == nil {
			return nil
		}
		id := identAt(m.File, l.start)
		if id == nil {
			return nil
		}
		sym := &symbol{kind: symName, name: t.name, key: posKeyOf(id.NamePos), decl: identLoc(id)}
		paramOf(m, id, sym)
		return sym
	case tField, tKey:
		var f fieldInfo
		var ok bool
		if t.kind == tField {
			f, ok = fieldOf(t.obj, t.name)
		} else {
			f, ok = keyOf(t.obj, t.name)
		}
		if !ok || !f.pos.IsValid() {
			return nil
		}
		return &symbol{kind: symField, name: t.name, key: posKeyOf(f.pos), decl: pointLoc(a.snap, f.pos)}
	case tTypePath:
		if base := a.ctorType(t.ctor); base != nil && !strings.Contains(t.name, ".") {
			if f, ok := a.pathField(base, t.name); ok && f.pos.IsValid() {
				return &symbol{kind: symField, name: f.name, key: posKeyOf(f.pos), decl: pointLoc(a.snap, f.pos)}
			}
		}
	case tClassMember:
		return &symbol{kind: symField, name: t.name, key: posKeyOf(t.id.NamePos), decl: t.loc}
	}
	return nil
}

// identAt returns the identifier at a position of a file, or nil.
func identAt(f *syntax.File, p syntax.Position) *syntax.Ident {
	if id, ok := innermost(pathAt(f, p)).(*syntax.Ident); ok && samePos(id.NamePos, p) {
		return id
	}
	return nil
}

// paramOf records in sym the function of a parameter, if the
// declaration id is a parameter of a def statement.
func paramOf(m *iface.Module, id *syntax.Ident, sym *symbol) {
	if m == nil || m.File == nil {
		return
	}
	syntax.Walk(m.File, func(n syntax.Node) bool {
		if sym.def != nil {
			return false
		}
		if def, ok := n.(*syntax.DefStmt); ok {
			if paramIdent(def, id.Name) == id {
				k := posKeyOf(def.Name.NamePos)
				sym.def, sym.param = &k, id.Name
				return false
			}
		}
		return true
	})
}

// searchFiles returns the files in which to look for references: the
// files of the project of the named file, and the open files.
func searchFiles(snap *session.Snapshot, name string) []string {
	seen := make(map[string]bool)
	var files []string
	add := func(n string) {
		if !seen[n] && IsStarlark(n) {
			seen[n] = true
			files = append(files, n)
		}
	}
	add(name)
	if proj, err := snap.Project(name); err == nil {
		if fs, err := snap.ProjectFiles(proj); err == nil {
			for _, f := range fs {
				add(f)
			}
		}
		// Interface files of the project's packages.
		for _, pkg := range proj.Packages {
			for _, f := range reachableModules(snap, name, pkg) {
				if within(f.path, pkg.Root) {
					add(f.path)
				}
			}
		}
	}
	for _, f := range snap.OpenFiles() {
		add(f)
	}
	sort.Strings(files)
	return files
}

func within(name, dir string) bool {
	return name == dir || strings.HasPrefix(name, dir+"/") || strings.HasPrefix(name, dir+`\`)
}

// findRefs returns the references to a symbol in the files, each
// analyzed on behalf of the root file root: in the project of the file
// of the request, whose types are those of the symbol.
func findRefs(ctx context.Context, snap *session.Snapshot, root string, sym *symbol, files []string) []ref {
	var refs []ref
	seen := make(map[string]bool)
	addRef := func(r ref) {
		if !r.loc.valid() || seen[r.loc.key()] {
			return
		}
		seen[r.loc.key()] = true
		refs = append(refs, r)
	}
	for _, name := range files {
		if ctx.Err() != nil {
			return nil
		}
		a, err := analyzeIn(snap, root, name)
		if err != nil || a.file() == nil {
			continue
		}
		a.collectRefs(sym, addRef)
	}
	return refs
}

// collectRefs reports the references to sym in the analyzed file.
func (a *analysis) collectRefs(sym *symbol, add func(ref)) {
	f := a.file()
	var visit func(n syntax.Node, path []syntax.Node)
	visit = func(n syntax.Node, path []syntax.Node) {
		path = append(path, n)
		a.refsAt(sym, n, path, add)
		syntax.Walk(n, func(c syntax.Node) bool {
			if c == n {
				return true
			}
			if c == nil {
				return false
			}
			visit(c, path)
			return false
		})
	}
	visit(f, nil)
}

// stringInner returns the location of the contents of a string
// literal (without its quotes) that starts at p.
func (a *analysis) stringInner(p syntax.Position, value string) location {
	m := NewMapper(a.content, true)
	start := m.syntaxOffset(p)
	if start < 0 {
		return location{}
	}
	name := a.name
	if start < len(a.content) && a.content[start] != '"' && a.content[start] != '\'' {
		// The position is already within the quotes (as for the
		// names of a load statement).
		el, ec := m.syntaxPos(start + len(value))
		return location{p, syntax.MakePosition(&name, el, ec)}
	}
	end := tokenEnd(a.content, start)
	q := 1
	if strings.HasPrefix(string(a.content[start:]), `"""`) || strings.HasPrefix(string(a.content[start:]), `'''`) {
		q = 3
	}
	sl, sc := m.syntaxPos(start + q)
	el, ec := m.syntaxPos(end - q)
	return location{syntax.MakePosition(&name, sl, sc), syntax.MakePosition(&name, el, ec)}
}

// refsAt reports the references to sym at node n.
func (a *analysis) refsAt(sym *symbol, n syntax.Node, path []syntax.Node, add func(ref)) {
	var parent syntax.Node
	if len(path) >= 2 {
		parent = path[len(path)-2]
	}
	switch n := n.(type) {
	case *syntax.Ident:
		// The name of a dot expression: a field.
		if dot, ok := parent.(*syntax.DotExpr); ok && dot.Name == n {
			if sym.kind != symField || n.Name != sym.name {
				return
			}
			obj := a.exprType(dot.X)
			write := isAssignTarget(path, dot)
			if obj == nil || obj == types.Any {
				add(ref{loc: identLoc(n), write: write, possible: true})
			} else if f, ok := fieldOf(obj, n.Name); ok && posKeyOf(f.pos) == sym.key {
				add(ref{loc: identLoc(n), write: write})
			}
			return
		}
		// A keyword argument.
		if bin, ok := parent.(*syntax.BinaryExpr); ok && bin.Op == syntax.EQ && bin.X == n && len(path) >= 3 {
			if call, ok := path[len(path)-3].(*syntax.CallExpr); ok {
				if n.Name != sym.name && n.Name != sym.param {
					return
				}
				callee := a.typeOf(call.Fn)
				if sym.kind == symField {
					if cl, ok := callee.(*types.ClassType); ok {
						if f, ok := fieldOf(cl.InstanceType(), n.Name); ok && posKeyOf(f.pos) == sym.key {
							add(ref{loc: identLoc(n), write: true})
						}
					}
					return
				}
				if sym.def != nil && n.Name == sym.param {
					if fid, ok := unparen(call.Fn).(*syntax.Ident); ok {
						if _, did := a.bindingDecl(fid, true); did != nil && posKeyOf(did.NamePos) == *sym.def {
							add(ref{loc: identLoc(n), write: true})
						}
					}
				}
				return
			}
		}
		// A field declared in a class.
		if sym.kind == symField {
			if n.Name == sym.name && posKeyOf(n.NamePos) == sym.key {
				add(ref{loc: identLoc(n), decl: true})
			}
			return
		}
		// Loaded names in a load statement are handled at the load.
		if _, ok := parent.(*syntax.LoadStmt); ok {
			return
		}
		b := bindingOf(n)
		if b == nil || b.Scope == resolve.Undefined || b.Scope == resolve.Universal {
			return
		}
		// An identifier by another name is not a reference, even
		// if it is an alias (x = y) of the symbol.
		if n.Name != sym.name {
			return
		}
		_, did := a.bindingDecl(n, true)
		if did == nil || posKeyOf(did.NamePos) != sym.key {
			return
		}
		add(ref{loc: identLoc(n), write: isAssignTarget(path, n) || did == n, decl: did == n})

	case *syntax.LoadStmt:
		if sym.kind != symName {
			return
		}
		res := a.loadResult(n)
		if res == nil || res.Module == nil {
			return
		}
		for i, from := range n.From {
			eb := res.Module.ExportBinding(from.Name)
			if eb == nil || eb.First == nil {
				continue
			}
			_, did := origin(res.Module, eb.First)
			if posKeyOf(did.NamePos) != sym.key {
				continue
			}
			// The string of the loaded name.
			add(ref{loc: a.stringInner(from.NamePos, from.Name)})
			// The local name, if it differs: load("m", x="y").
			to := n.To[i]
			if !samePos(to.NamePos, from.NamePos) {
				add(ref{loc: identLoc(to), write: true})
			}
		}

	case *syntax.Literal:
		if sym.kind != symField {
			return
		}
		s, ok := stringValue(n)
		if !ok || s != sym.name {
			return
		}
		switch par := parent.(type) {
		case *syntax.DictEntry:
			if par.Key != n || len(path) < 3 {
				return
			}
			dict, ok := path[len(path)-3].(*syntax.DictExpr)
			if !ok {
				return
			}
			want := a.expectedOf(dict)
			if shape := shapeOf(want); shape != nil {
				if k := shape.Key(s); k != nil && posKeyOf(k.Pos) == sym.key {
					add(ref{loc: a.stringInner(n.TokenPos, s), write: true})
				}
			}
		case *syntax.IndexExpr:
			if par.Y != n {
				return
			}
			obj := a.typeOf(par.X)
			if f, ok := keyOf(obj, s); ok && posKeyOf(f.pos) == sym.key {
				add(ref{loc: a.stringInner(n.TokenPos, s), write: isAssignTarget(path, par)})
			}
		}
	}
}

// References returns the references to the symbol at the position.
func References(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.ReferenceParams) ([]protocol.Location, error) {
	a, m, err := open(snap, p.TextDocument.URI, opts.UTF8)
	if err != nil {
		return nil, nil
	}
	pos, _ := a.position(m, p.Position)
	sym := a.symbolOf(a.targetAt(pos))
	if sym == nil {
		return []protocol.Location{}, nil
	}
	files := searchFiles(snap, a.name)
	if f := sym.key.file; f != "" {
		files = appendUniq(files, f)
	}
	refs := findRefs(ctx, snap, a.name, sym, files)
	var locs []location
	for _, r := range refs {
		if r.decl && !p.Context.IncludeDeclaration {
			continue
		}
		locs = append(locs, r.loc)
	}
	if p.Context.IncludeDeclaration && sym.decl.valid() {
		locs = append([]location{sym.decl}, locs...)
	}
	return locations(snap, locs, opts.UTF8), nil
}

func appendUniq(xs []string, x string) []string {
	for _, y := range xs {
		if y == x {
			return xs
		}
	}
	return append(xs, x)
}

// DocumentHighlight returns the references to the symbol at the
// position in its file.
func DocumentHighlight(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.DocumentHighlightParams) ([]protocol.DocumentHighlight, error) {
	a, m, err := open(snap, p.TextDocument.URI, opts.UTF8)
	if err != nil {
		return nil, nil
	}
	pos, _ := a.position(m, p.Position)
	t := a.targetAt(pos)
	sym := a.symbolOf(t)
	out := []protocol.DocumentHighlight{}
	if sym == nil {
		return out, nil
	}
	seen := make(map[string]bool)
	a.collectRefs(sym, func(r ref) {
		if seen[r.loc.key()] || r.possible {
			return
		}
		seen[r.loc.key()] = true
		kind := protocol.DocumentHighlightKindRead
		if r.write {
			kind = protocol.DocumentHighlightKindWrite
		}
		out = append(out, protocol.DocumentHighlight{Range: m.rangeOfLoc(r.loc), Kind: kind})
	})
	return out, nil
}

// renameError returns the reason a target cannot be renamed, or "".
func renameError(snap *session.Snapshot, a *analysis, t *target, sym *symbol) string {
	if sym == nil {
		switch t.kind {
		case tName:
			if b := bindingOf(t.id); b != nil {
				switch b.Scope {
				case resolve.Predeclared:
					return fmt.Sprintf("cannot rename %s: it is predeclared", t.id.Name)
				case resolve.Universal:
					return fmt.Sprintf("cannot rename %s: it is a built-in", t.id.Name)
				}
			}
		}
		return "no symbol to rename here"
	}
	declFile := sym.key.file
	switch sym.kind {
	case symName:
		if t.kind == tName {
			if b := bindingOf(t.id); b != nil && b.Scope == resolve.Predeclared {
				return fmt.Sprintf("cannot rename %s: it is predeclared", t.id.Name)
			}
		}
		if strings.HasSuffix(declFile, iface.Ext) {
			return fmt.Sprintf("cannot rename %s: it is declared in the interface file %s", sym.name, declFile)
		}
	case symField:
		// Fields can be renamed only if declared in an interface
		// file of the project's own packages.
		proj, _ := snap.Project(a.name)
		inside := false
		for _, pkg := range proj.Packages {
			if within(declFile, pkg.Root) {
				inside = true
			}
		}
		if !inside {
			return fmt.Sprintf("cannot rename %s: it is declared in %s, outside the project", sym.name, declFile)
		}
	}
	return ""
}

// PrepareRename returns the range and name of the symbol at the
// position, or an error saying why it cannot be renamed.
func PrepareRename(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.PrepareRenameParams) (*protocol.PrepareRenameResult, error) {
	a, m, err := open(snap, p.TextDocument.URI, opts.UTF8)
	if err != nil {
		return nil, nil
	}
	pos, _ := a.position(m, p.Position)
	t := a.targetAt(pos)
	sym := a.symbolOf(t)
	if msg := renameError(snap, a, t, sym); msg != "" {
		return nil, fmt.Errorf("%s", msg)
	}
	loc := t.loc
	if t.lit != nil || t.kind == tLoadName {
		loc = a.stringInner(t.loc.start, t.name)
	}
	return &protocol.PrepareRenameResult{Value: protocol.PrepareRenamePlaceholder{
		Range:       m.rangeOfLoc(loc),
		Placeholder: sym.name,
	}}, nil
}

// possibleAnnotation is the change annotation of possible references.
const possibleAnnotation = "possible"

// Rename returns the edits that rename the symbol at the position.
func Rename(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.RenameParams) (*protocol.WorkspaceEdit, error) {
	a, m, err := open(snap, p.TextDocument.URI, opts.UTF8)
	if err != nil {
		return nil, err
	}
	pos, _ := a.position(m, p.Position)
	t := a.targetAt(pos)
	sym := a.symbolOf(t)
	if msg := renameError(snap, a, t, sym); msg != "" {
		return nil, fmt.Errorf("%s", msg)
	}
	if sym.kind == symName && !types.IsIdentifier(p.NewName) {
		return nil, fmt.Errorf("%q is not a valid identifier", p.NewName)
	}
	files := appendUniq(searchFiles(snap, a.name), sym.key.file)
	refs := findRefs(ctx, snap, a.name, sym, files)
	if sym.decl.valid() {
		refs = append(refs, ref{loc: sym.decl, decl: true})
	}
	byFile := make(map[string][]protocol.Or_TextEdit_AnnotatedTextEdit)
	var order []string
	seen := make(map[string]bool)
	hasPossible := false
	for _, r := range refs {
		if seen[r.loc.key()] {
			continue
		}
		seen[r.loc.key()] = true
		if r.possible && !opts.ChangeAnnotations {
			continue // without annotations, leave possible references alone
		}
		name := r.loc.start.Filename()
		content, err := snap.ReadFile(name)
		if err != nil {
			continue
		}
		fm := NewMapper(content, opts.UTF8)
		start, end := fm.syntaxOffset(r.loc.start), fm.syntaxOffset(r.loc.end)
		if start < 0 || end < start || string(content[start:end]) != sym.name && !(sym.def != nil && string(content[start:end]) == sym.param) {
			continue // a reference by another name (an alias)
		}
		edit := protocol.TextEdit{Range: fm.rangeOf(start, end), NewText: p.NewName}
		var e protocol.Or_TextEdit_AnnotatedTextEdit
		if r.possible {
			hasPossible = true
			e.Value = protocol.AnnotatedTextEdit{TextEdit: edit, AnnotationID: possibleAnnotation}
		} else {
			e.Value = edit
		}
		if _, ok := byFile[name]; !ok {
			order = append(order, name)
		}
		byFile[name] = append(byFile[name], e)
	}
	sort.Strings(order)
	we := &protocol.WorkspaceEdit{}
	if opts.ChangeAnnotations {
		for _, name := range order {
			var version *int32
			if o := snap.Overlay(name); o != nil {
				v := o.Version
				version = &v
			}
			we.DocumentChanges = append(we.DocumentChanges, protocol.Or_TextDocumentEdit_CreateFile_RenameFile_DeleteFile{Value: protocol.TextDocumentEdit{
				TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
					TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: PathToURI(name)},
					Version:                version,
				},
				Edits: byFile[name],
			}})
		}
		if hasPossible {
			we.ChangeAnnotations = map[protocol.ChangeAnnotationIdentifier]protocol.ChangeAnnotation{
				possibleAnnotation: {
					Label:             "Possible references",
					NeedsConfirmation: true,
					Description:       fmt.Sprintf("Uses of .%s on values of unknown type", sym.name),
				},
			}
		}
	} else {
		we.Changes = make(map[protocol.DocumentURI][]protocol.TextEdit)
		for _, name := range order {
			for _, e := range byFile[name] {
				we.Changes[PathToURI(name)] = append(we.Changes[PathToURI(name)], e.Value.(protocol.TextEdit))
			}
		}
	}
	return we, nil
}
