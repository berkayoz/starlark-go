// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.starlark.net/lsp/project"
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// maxAutoImports limits the number of auto-import completions.
const maxAutoImports = 100

// A completer computes the completions at a position.
type completer struct {
	s          *server
	a          *analysis // the original analysis
	m          *mapper   // of the original content
	off        int       // the cursor offset
	st         lexState
	items      []protocol.CompletionItem
	seen       map[string]bool
	incomplete bool
}

func (s *server) completion(ctx context.Context, snap *snapshot, p *protocol.CompletionParams) (any, error) {
	a, m, err := s.open(snap, p.TextDocument.URI)
	if err != nil {
		return nil, nil
	}
	off := m.offset(p.Position.Line, p.Position.Character)
	c := &completer{s: s, a: a, m: m, off: off, seen: make(map[string]bool)}
	c.complete(ctx)
	items := c.items
	if items == nil {
		items = []protocol.CompletionItem{}
	}
	return &protocol.CompletionList{IsIncomplete: c.incomplete, Items: items}, nil
}

// add adds an item that replaces content[start:off] with text.
func (c *completer) add(label string, kind protocol.CompletionItemKind, detail, doc string, start int, text, sortPrefix string) *protocol.CompletionItem {
	key := label + "\x00" + text
	if c.seen[key] {
		return nil
	}
	c.seen[key] = true
	item := protocol.CompletionItem{
		Label:    label,
		Kind:     kind,
		Detail:   detail,
		SortText: sortPrefix + label,
		TextEdit: protocol.Or_TextEdit_InsertReplaceEdit{Value: protocol.TextEdit{
			Range:   c.m.rangeOf(start, c.off),
			NewText: text,
		}},
	}
	if text != label {
		item.FilterText = string(c.a.content[start:c.off]) // let the client filter by what was typed
		if strings.HasPrefix(text, string(c.a.content[start:c.off])) || start == c.off {
			item.FilterText = text
		}
	}
	if doc != "" {
		item.Documentation = protocol.Or_string_MarkupContent{Value: markup(c.s.capabilities().markdown, doc)}
	}
	c.items = append(c.items, item)
	return &c.items[len(c.items)-1]
}

func (c *completer) complete(ctx context.Context) {
	a, off := c.a, c.off
	c.st = scanPrefix(a.content, off)
	if c.st.inComment {
		return
	}
	if c.completeLoad() {
		return
	}
	b, cur, _ := a.tolerant(off)
	f := b.file()
	if f == nil {
		return
	}
	path := pathAt(f, cur)
	if c.st.inString {
		c.completeString(b, path)
		return
	}
	start := wordStart(a.content, off)
	n := innermost(path)

	// After a dot: fields and methods.
	if id, ok := n.(*syntax.Ident); ok && len(path) >= 2 {
		if dot, ok := path[len(path)-2].(*syntax.DotExpr); ok && dot.Name == id {
			c.completeFields(b.exprType(dot.X), start)
			return
		}
	}
	if start > 0 && a.content[start-1] == '.' {
		return // x.‸ that we could not analyze
	}
	if len(c.items) == 0 && start > 0 && start < len(a.content) && isDigitByte(a.content[start]) {
		return
	}

	// In a type expression: type names.
	if typeExprOf(path) != nil {
		c.completeTypeNames(b, path, start)
		return
	}

	// The keyword arguments of the enclosing call.
	if call, argIndex := enclosingCallArg(path, cur); call != nil && argIndex >= 0 {
		if isPositionalWord(call, argIndex, path) {
			c.completeKwargs(b, call, start)
		}
	}

	// Keys of a dict literal with a shape, at a key position.
	if c.st.dictKeyPosition(a.content, off) {
		if dict := enclosingDict(path); dict != nil {
			if shape := shapeOf(b.expectedOf(dict)); shape != nil {
				for _, k := range shape.Keys() {
					if dictHasKey(dict, k.Name) {
						continue
					}
					c.add(syntax.Quote(k.Name, false), protocol.CompletionItemKindField, keyDetail(c.a.pr(), k.Type, k.Required), docText(k.Doc), start,
						syntax.Quote(k.Name, false)+": ", "0")
				}
			}
		}
	}

	// Literal values of the expected type.
	if e, ok := n.(syntax.Expr); ok {
		if want := b.expectedOf(e); want != nil {
			if values := types.LiteralValues(want); len(values) > 0 {
				detail := typeString(c.a.pr(), want)
				for _, v := range values {
					q := syntax.Quote(v, false)
					c.add(q, protocol.CompletionItemKindEnumMember, detail, "", start, q, "0")
				}
			}
		}
	}

	c.completeNames(b, path, n, start)
	if ctx.Err() == nil && start < off {
		c.completeAutoImports(b, string(a.content[start:off]), start)
	}
}

func isDigitByte(c byte) bool { return '0' <= c && c <= '9' }

func keyDetail(p *types.Printer, t types.Type, required bool) string {
	s := typeString(p, t)
	if required {
		s += " (required)"
	}
	return s
}

// completeFields offers the fields and methods of a type.
func (c *completer) completeFields(t types.Type, start int) {
	if t == nil {
		return
	}
	for _, name := range fieldNames(t) {
		f, ok := fieldOf(t, name)
		kind := protocol.CompletionItemKindField
		detail := ""
		if ok {
			detail = typeString(c.a.pr(), f.read)
			if f.method || isCallable(f.read) {
				kind = protocol.CompletionItemKindMethod
				if ct, ok := f.read.(types.CallableType); ok {
					detail = signature(c.a.pr(), name, ct)
				}
			}
		}
		c.add(name, kind, detail, docText(f.doc), start, name, "1")
	}
}

func isCallable(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := t.(types.CallableType)
	return ok
}

// enclosingCallArg returns the innermost call whose parentheses
// contain the cursor, and the index of the argument at the cursor
// (len(Args) if none).
func enclosingCallArg(path []syntax.Node, cur syntax.Position) (*syntax.CallExpr, int) {
	for i := len(path) - 1; i >= 0; i-- {
		call, ok := path[i].(*syntax.CallExpr)
		if !ok {
			continue
		}
		if !before(call.Lparen, cur) || before(call.Rparen, cur) {
			continue
		}
		for j, arg := range call.Args {
			if contains(arg, cur) {
				return call, j
			}
		}
		return call, len(call.Args)
	}
	return nil, -1
}

// isPositionalWord reports whether the argument at index i of the
// call is absent or a lone identifier (being typed), so that a keyword
// may be typed there.
func isPositionalWord(call *syntax.CallExpr, i int, path []syntax.Node) bool {
	if i >= len(call.Args) {
		return true
	}
	_, ok := call.Args[i].(*syntax.Ident)
	return ok
}

// completeKwargs offers the keyword arguments of a call.
func (c *completer) completeKwargs(b *analysis, call *syntax.CallExpr, start int) {
	callee := b.typeOf(call.Fn)
	ct := callableOf(callee)
	if ct == nil {
		return
	}
	given := make(map[string]bool)
	names := ct.ParamNames()
	npos := 0
	for _, arg := range call.Args {
		if id, _ := argName(arg); id != nil {
			given[id.Name] = true
		} else if u, ok := arg.(*syntax.UnaryExpr); ok && (u.Op == syntax.STAR || u.Op == syntax.STARSTAR) {
			// *args, **kwargs
		} else if id, ok := arg.(*syntax.Ident); !ok || !strings.HasPrefix(id.Name, placeholder) {
			// A positional argument fills a parameter.
			if npos < ct.NumPositionalParams() {
				given[names[npos]] = true
			}
			npos++
		}
	}
	for i := ct.NumPositionalOnlyParams(); i < ct.NumNonResidualParams(); i++ {
		name := names[i]
		if given[name] || name == placeholder {
			continue
		}
		c.add(name+"=", protocol.CompletionItemKindVariable, keyDetail(c.a.pr(), ct.ParamType(i), ct.IsMandatory(i)),
			docText(b.callParamDoc(call, callee, ct, name)), start, name+"=", "0")
	}
}

// enclosingDict returns the innermost dict literal of the path.
func enclosingDict(path []syntax.Node) *syntax.DictExpr {
	for i := len(path) - 1; i >= 0; i-- {
		switch n := path[i].(type) {
		case *syntax.DictExpr:
			return n
		case *syntax.CallExpr, *syntax.ListExpr:
			return nil
		}
	}
	return nil
}

func dictHasKey(dict *syntax.DictExpr, key string) bool {
	for _, e := range dict.List {
		if k, ok := stringValue(e.(*syntax.DictEntry).Key); ok && k == key {
			return true
		}
	}
	return false
}

// completeString completes inside a string literal.
func (c *completer) completeString(b *analysis, path []syntax.Node) {
	a, off := c.a, c.off
	start := c.st.strStart
	typed := string(a.content[start:off])
	n := innermost(path)
	lit, ok := n.(*syntax.Literal)
	if !ok {
		return
	}
	var parent syntax.Node
	if len(path) >= 2 {
		parent = path[len(path)-2]
	}
	switch par := parent.(type) {
	case *syntax.DictEntry:
		if par.Key == lit && len(path) >= 3 {
			dict, _ := path[len(path)-3].(*syntax.DictExpr)
			if dict == nil || typeExprOf(path) != nil {
				return
			}
			want := b.expectedOf(dict)
			if shape := shapeOf(want); shape != nil {
				for _, k := range shape.Keys() {
					if dictHasKey(dict, k.Name) && k.Name != typed {
						continue
					}
					c.add(k.Name, protocol.CompletionItemKindField, keyDetail(c.a.pr(), k.Type, k.Required), docText(k.Doc), start, k.Name, "0")
				}
			}
			return
		}
		if par.Value == lit {
			c.completeLiterals(b.expectedOf(lit), start)
		}
		return
	case *syntax.IndexExpr:
		if par.Y == lit {
			obj := b.typeOf(par.X)
			for _, k := range keyNames(obj) {
				f, _ := keyOf(obj, k)
				c.add(k, protocol.CompletionItemKindField, keyDetail(c.a.pr(), f.read, f.required), docText(f.doc), start, k, "0")
			}
			return
		}
	case *syntax.TypeApplyExpr:
		c.completePaths(b, par, typed, start)
		return
	}
	c.completeLiterals(b.expectedOf(lit), start)
}

// completeLiterals offers the literal values of an expected type.
func (c *completer) completeLiterals(want types.Type, start int) {
	if want == nil {
		return
	}
	values := types.LiteralValues(want)
	if len(values) == 0 {
		return
	}
	detail := typeString(c.a.pr(), want)
	for _, v := range values {
		c.add(v, protocol.CompletionItemKindEnumMember, detail, "", start, v, "0")
	}
}

// completePaths offers the paths of a path type T["a.b"], or the
// values of Literal["..."].
func (c *completer) completePaths(b *analysis, app *syntax.TypeApplyExpr, typed string, start int) {
	if app.Fn.Name == "Literal" {
		return
	}
	base := b.ctorType(app.Fn)
	if base == nil {
		return
	}
	// Complete the last segment of the typed path.
	prefix := ""
	t := base
	if i := strings.LastIndex(typed, "."); i >= 0 {
		prefix = typed[:i+1]
		pt, err := types.PathType(base, typed[:i], typeCtx)
		if err != nil {
			return
		}
		t = pt
	}
	for _, name := range append(fieldNames(t), keyNamesNotIdent(t)...) {
		f, ok := fieldOf(t, name)
		if !ok {
			f, ok = keyOf(t, name)
		}
		if !ok || f.method {
			continue
		}
		c.add(prefix+name, protocol.CompletionItemKindField, typeString(c.a.pr(), f.read), docText(f.doc), start, prefix+name, "0")
		rt := f.read
		suffix := ""
		for k := 0; k < 3; k++ {
			e := elemType(rt)
			if e == nil {
				e = mappingValue(rt)
			}
			if e == nil {
				break
			}
			suffix += "[]"
			rt = e
			c.add(prefix+name+suffix, protocol.CompletionItemKindField, typeString(c.a.pr(), rt), docText(f.doc), start, prefix+name+suffix, "1")
		}
	}
}

func keyNamesNotIdent(t types.Type) []string {
	var out []string
	for _, k := range keyNames(t) {
		if !types.IsIdentifier(k) {
			out = append(out, k)
		}
	}
	return out
}

// completeTypeNames offers the names of types.
func (c *completer) completeTypeNames(b *analysis, path []syntax.Node, start int) {
	universe := types.Universe
	if b.file().Options.InterfaceFile {
		universe = types.InterfaceUniverse
	}
	for _, name := range sortedKeys(universe) {
		c.add(name, protocol.CompletionItemKindClass, "", "", start, name, "5")
	}
	if b.mod.Env != nil {
		for _, name := range b.mod.Env.Names() {
			if ctor := b.mod.Env.TypeConstructor(resolve.Predeclared, name); ctor != nil {
				c.add(name, protocol.CompletionItemKindClass, "", docText(docOf(ctor)), start, name, "4")
			}
		}
	}
	if rm, ok := b.file().Module.(*resolve.Module); ok && b.mod.Table != nil {
		for _, bs := range [][]*resolve.Binding{rm.Globals, rm.Locals} {
			for _, bd := range bs {
				if bd.First == nil || bd.First.Name == placeholder {
					continue
				}
				if ctor := b.mod.Table.Constructor(bd); ctor != nil {
					c.add(bd.First.Name, protocol.CompletionItemKindClass, "", docText(docOf(ctor)), start, bd.First.Name, "2")
				}
			}
		}
	}
}

// completeNames offers the names in scope.
func (c *completer) completeNames(b *analysis, path []syntax.Node, n syntax.Node, start int) {
	cur, _ := n.(*syntax.Ident)
	skip := func(bd *resolve.Binding) bool {
		return bd == nil || bd.First == nil || bd.First.Name == placeholder ||
			cur != nil && bd.First == cur || strings.HasPrefix(bd.First.Name, placeholder)
	}
	addBinding := func(bd *resolve.Binding, sortPrefix string) {
		if skip(bd) {
			return
		}
		name := bd.First.Name
		typ := b.bindingType(bd)
		if ctor := b.bindingCtor(bd); ctor != nil && typ == nil {
			c.add(name, protocol.CompletionItemKindClass, "type", docText(docOf(ctor)), start, name, sortPrefix)
			return
		}
		c.addValue(name, typ, "", start, sortPrefix)
	}
	// Locals of the enclosing functions, innermost first.
	for i := len(path) - 1; i >= 0; i-- {
		var fn *resolve.Function
		switch d := path[i].(type) {
		case *syntax.DefStmt:
			fn, _ = d.Function.(*resolve.Function)
		case *syntax.LambdaExpr:
			fn, _ = d.Function.(*resolve.Function)
		}
		if fn != nil {
			for _, bd := range fn.Locals {
				addBinding(bd, "2")
			}
		}
	}
	if rm, ok := b.file().Module.(*resolve.Module); ok {
		for _, bd := range rm.Locals {
			addBinding(bd, "3")
		}
		for _, bd := range rm.Globals {
			addBinding(bd, "3")
		}
	}
	if b.mod.Env != nil {
		pm := b.mod.Env.Predeclared()
		for _, name := range b.mod.Env.Names() {
			doc := ""
			if im, ok := pm.(*iface.Module); ok {
				doc = docText(im.ExportDoc(name))
			}
			if ctor := pm.ExportConstructor(name); ctor != nil && pm.ExportType(name) == nil {
				c.add(name, protocol.CompletionItemKindClass, "type", doc, start, name, "4")
				continue
			}
			c.addValue(name, pm.ExportType(name), doc, start, "4")
		}
	}
	for _, name := range starlark.Universe.Keys() {
		c.addValue(name, starlark.UniversalType(name), "", start, "5")
	}
	if b.file().Options.ResolveTypes() {
		for _, name := range sortedKeys(types.Universe) {
			if !starlark.Universe.Has(name) {
				c.add(name, protocol.CompletionItemKindClass, "type", "", start, name, "6")
			}
		}
	}
}

// addValue adds a name with a value of type typ.
func (c *completer) addValue(name string, typ types.Type, doc string, start int, sortPrefix string) {
	kind := protocol.CompletionItemKindVariable
	detail := typeString(c.a.pr(), typ)
	switch t := typ.(type) {
	case *types.ClassType:
		kind = protocol.CompletionItemKindClass
		detail = t.String()
		if doc == "" {
			doc = docText(t.Doc())
		}
	case types.CallableType:
		if typ != types.Any {
			kind = protocol.CompletionItemKindFunction
			detail = signature(c.a.pr(), name, t)
			if doc == "" {
				doc = docText(docOf(typ))
			}
		}
	}
	if typ == nil {
		detail = ""
	}
	c.add(name, kind, detail, doc, start, name, sortPrefix)
}

// completeAutoImports offers the names exported by the modules
// reachable from the file's package that the file does not load.
func (c *completer) completeAutoImports(b *analysis, word string, start int) {
	if b.file().Options.InterfaceFile && false {
		return
	}
	snap := c.a.snap
	_, pkg := snap.Package(c.a.name)
	loaded := make(map[string]map[string]bool) // module file => names loaded
	var loads []*iface.LoadResult
	for _, res := range c.a.loads() {
		if res.Path != "" && res.Stmt != nil {
			names := loaded[res.Path]
			if names == nil {
				names = make(map[string]bool)
				loaded[res.Path] = names
			}
			for _, from := range res.Stmt.From {
				names[from.Name] = true
			}
			loads = append(loads, res)
		}
	}
	inScope := make(map[string]bool)
	for _, it := range c.items {
		inScope[it.Label] = true
	}
	lower := strings.ToLower(word)
	count := 0
	for _, mod := range c.s.reachableModules(snap, c.a.name, pkg) {
		if mod.path == c.a.name {
			continue
		}
		m, err := snap.LoadFrom(c.a.name, mod.path)
		if err != nil || m.File == nil {
			continue
		}
		for _, name := range m.Exports() {
			if !strings.HasPrefix(strings.ToLower(name), lower) || inScope[name] || loaded[mod.path][name] {
				continue
			}
			if count >= maxAutoImports {
				c.incomplete = true
				return
			}
			count++
			typ := m.ExportType(name)
			detail := "load from " + mod.label
			item := c.add(name, protocol.CompletionItemKindVariable, detail, docText(m.ExportDoc(name)), start, name, "9")
			if item == nil {
				continue
			}
			if m.ExportConstructor(name) != nil {
				item.Kind = protocol.CompletionItemKindClass
			} else if _, ok := typ.(types.CallableType); ok && typ != types.Any {
				item.Kind = protocol.CompletionItemKindFunction
			}
			item.LabelDetails = &protocol.CompletionItemLabelDetails{Description: mod.label}
			item.AdditionalTextEdits = c.importEdits(loads, mod, name)
		}
	}
}

// loads returns the results of the file's load statements.
func (a *analysis) loads() []*iface.LoadResult {
	if a.mod == nil {
		return nil
	}
	return a.mod.Loads
}

// importEdits returns the edits that load name from a module: added
// to an existing load of the module, or a new load statement after
// the others (or at the top of the file, after its docstring).
func (c *completer) importEdits(loads []*iface.LoadResult, mod reachable, name string) []protocol.TextEdit {
	q := syntax.Quote(name, false)
	for _, res := range loads {
		if res.Path != mod.path {
			continue
		}
		stmt := res.Stmt
		last := stmt.From[len(stmt.From)-1]
		end := last.NamePos
		// The end of the last argument: the string of From (or To=From).
		off := c.m.syntaxOffset(end)
		if off < 0 {
			continue
		}
		off = tokenEnd(c.a.content, off)
		if stmt.To[len(stmt.To)-1].NamePos != last.NamePos && off > 0 {
			// x="y": From is the string
		}
		return []protocol.TextEdit{{Range: c.m.rangeOf(off, off), NewText: ", " + q}}
	}
	text := "load(" + syntax.Quote(mod.label, false) + ", " + q + ")\n"
	off := 0
	f := c.a.file()
	if f != nil {
		var lastLoad syntax.Stmt
		for _, stmt := range f.Stmts {
			if _, ok := stmt.(*syntax.LoadStmt); ok {
				lastLoad = stmt
			}
		}
		if lastLoad != nil {
			off = lineAfter(c.a.content, c.m.syntaxOffset(endPos(lastLoad)))
		} else if len(f.Stmts) > 0 && syntax.IsDocstring(f.Stmts[0]) {
			off = lineAfter(c.a.content, c.m.syntaxOffset(endPos(f.Stmts[0])))
			text = "\n" + text
		}
	} else {
		// Without a syntax tree: after the last line starting with load(.
		for i := 0; i < len(c.a.content); {
			j := strings.IndexByte(string(c.a.content[i:]), '\n')
			line := c.a.content[i:]
			if j >= 0 {
				line = c.a.content[i : i+j]
			}
			if strings.HasPrefix(string(line), "load(") {
				if j < 0 {
					off = len(c.a.content)
				} else {
					off = i + j + 1
				}
			}
			if j < 0 {
				break
			}
			i += j + 1
		}
	}
	return []protocol.TextEdit{{Range: c.m.rangeOf(off, off), NewText: text}}
}

// lineAfter returns the offset of the start of the line after off.
func lineAfter(content []byte, off int) int {
	if off < 0 {
		return 0
	}
	for off < len(content) && content[off] != '\n' {
		off++
	}
	if off < len(content) {
		off++
	}
	return off
}

// A reachable module is a module that a file of a package may load.
type reachable struct {
	path  string
	label string
}

// reachableModules returns the modules that a file of the package may
// load: the files of the project's packages and of the package's
// label directories, with the labels by which the file loads them.
func (s *server) reachableModules(snap *snapshot, from string, pkg *project.Package) []reachable {
	var files []string
	seen := make(map[string]bool)
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			files = append(files, name)
		}
	}
	for _, repo := range pkg.Repos() {
		names, _ := snap.listTree(pkg.Labels[repo], nil)
		for _, name := range names {
			if isStarlark(name) {
				add(name)
			}
		}
	}
	sort.Strings(files)
	var out []reachable
	byLabel := make(map[string]bool)
	// Schema-backed modules.
	for _, label := range pkg.SchemaLabels() {
		byLabel[label] = true
		out = append(out, reachable{pkg.SchemaFile(label), label})
	}
	for _, name := range files {
		// x.star and x.stari are one module, listed once, as x.stari,
		// the file that the editor loads for it.
		if strings.HasSuffix(name, ".star") && snap.exists(name+"i") {
			continue
		}
		label := writtenLabel(snap, pkg, from, name)
		if label == "" {
			continue
		}
		if byLabel[label] {
			continue
		}
		byLabel[label] = true
		out = append(out, reachable{name, label})
	}
	return out
}

// writtenLabel returns the label that the editor writes to load the
// named file from a file of the package (from), or "":
//
//   - "@name" alone, if it loads the file (see [repoLabel]);
//   - otherwise the label that [project.Package.Label] gives for the
//     module's source file x.star, with its extension, even if the
//     file loaded is the interface file x.stari beside it, since the
//     host loads x.star at run time;
//   - for an interface file x.stari with no x.star beside it, a native
//     module that the host implements itself, that label without the
//     extension: x. Interface files are editor-only, so a .stari label
//     is never written.
func writtenLabel(snap *snapshot, pkg *project.Package, from, name string) string {
	for _, label := range pkg.SchemaLabels() {
		if pkg.SchemaFile(label) == name {
			return label
		}
	}
	if repo := repoLabel(snap, pkg, from, name); repo != "" {
		return repo
	}
	file, stub := name, false
	if base, ok := strings.CutSuffix(name, iface.Ext); ok {
		if snap.exists(base + ".star") {
			file = base + ".star"
		} else {
			stub = true
		}
	}
	label := pkg.Label(from, file)
	if label == "" || !stub {
		return label
	}
	short := strings.TrimSuffix(label, iface.Ext)
	if target, err := pkg.Resolve(from, short); err != nil || existingCandidate(snap, target) != name {
		return ""
	}
	return short
}

// repoLabel returns the label "@name" naming only a repository (see
// [project.Package.RepoDefault]) that loads the named file, or "": the
// first of the files tried for the label (see [iface.Candidates]) that
// exists must be that file. So it never returns a label that does not
// resolve, or that loads another file.
func repoLabel(snap *snapshot, pkg *project.Package, from, name string) string {
	if pkg.RepoDefault == "" {
		return ""
	}
	for _, repo := range pkg.Repos() {
		if repo == "//" {
			continue
		}
		target, err := pkg.Resolve(from, repo)
		if err != nil {
			continue
		}
		if loaded := existingCandidate(snap, target); loaded == name {
			return repo
		}
	}
	return ""
}

// existingCandidate returns the file that a label resolving to target
// loads: the first of its candidates that exists, or "".
func existingCandidate(snap *snapshot, target string) string {
	for _, cand := range iface.Candidates(target) {
		if snap.exists(cand) {
			return cand
		}
	}
	return ""
}

// Load statements: labels and symbols.

var (
	loadModuleRE = regexp.MustCompile(`(?s)(?:^|\n)load\(\s*(["'])([^"'\n]*)$`)
	loadSymbolRE = regexp.MustCompile(`(?s)(?:^|\n)load\(\s*(["'])([^"'\n]*)["']\s*,([^)]*)$`)
)

// completeLoad completes the label or a symbol of a load statement,
// lexically. It reports whether the cursor is in a load statement.
func (c *completer) completeLoad() bool {
	if !c.st.inString {
		return false
	}
	// Examine the text of the statement up to the cursor.
	from := strings.LastIndex(string(c.a.content[:c.off]), "load(")
	if from < 0 || from > 0 && c.a.content[from-1] != '\n' {
		return false
	}
	text := string(c.a.content[:c.off])
	if strings.Count(text[from:], ")") > 0 {
		return false
	}
	if m := loadModuleRE.FindStringSubmatch(text[max(from-1, 0):]); m != nil {
		c.completeLabel(m[2])
		return true
	}
	if m := loadSymbolRE.FindStringSubmatch(text[max(from-1, 0):]); m != nil {
		c.completeLoadSymbols(m[2], m[3])
		return true
	}
	return false
}

// completeLabel offers labels: the repositories, then the directories
// and Starlark files under the typed directory.
func (c *completer) completeLabel(typed string) {
	snap := c.a.snap
	_, pkg := snap.Package(c.a.name)
	start := c.st.strStart
	var base, prefix string
	switch {
	case strings.HasPrefix(typed, "//"):
		base, prefix = pkg.Labels["//"], "//"
	case strings.HasPrefix(typed, "@"):
		repo, _, ok := strings.Cut(typed, "//")
		if !ok {
			c.completeSchemaLabels(pkg, start)
			for _, r := range pkg.Repos() {
				if r != "//" {
					c.add(r+"//", protocol.CompletionItemKindModule, pkg.Labels[r], "", start, r+"//", "0")
					// The repository's default module, if it exists.
					if pkg.RepoDefault != "" {
						if target, err := pkg.Resolve(c.a.name, r); err == nil {
							if loaded := existingCandidate(snap, target); loaded != "" {
								c.add(r, protocol.CompletionItemKindModule, loaded, "", start, r, "0")
							}
						}
					}
				}
			}
			return
		}
		base, prefix = pkg.Labels[repo], repo+"//"
	default:
		for _, r := range pkg.Repos() {
			label := r
			if r != "//" {
				label += "//"
			}
			c.add(label, protocol.CompletionItemKindModule, pkg.Labels[r], "", start, label, "0")
		}
		c.completeSchemaLabels(pkg, start)
		base, prefix = filepath.Dir(c.a.name), ""
	}
	if base == "" {
		return
	}
	rest := strings.TrimPrefix(typed, prefix)
	dirPart := ""
	if i := strings.LastIndexAny(rest, "/:"); i >= 0 {
		dirPart = rest[:i+1]
	}
	dir := filepath.Join(base, filepath.FromSlash(strings.ReplaceAll(strings.TrimSuffix(dirPart, ":"), ":", "/")))
	l := c.a.snap.readDir(dir)
	if l.err != nil {
		return
	}
	for _, name := range l.dirs {
		if !strings.HasPrefix(name, ".") {
			label := prefix + dirPart + name + "/"
			c.add(label, protocol.CompletionItemKindFolder, "", "", start, label, "1")
		}
	}
	files := slices.Clone(l.files)
	for name := range c.a.snap.overlays {
		if filepath.Dir(name) == dir && !slices.Contains(files, filepath.Base(name)) {
			files = append(files, filepath.Base(name)) // open, not yet saved
		}
	}
	for _, name := range files {
		if strings.HasPrefix(name, ".") || !isStarlark(name) || filepath.Join(dir, name) == c.a.name {
			continue
		}
		// Labels are written as in writtenLabel. x.star and x.stari
		// are one module: a label naming x.star loads x.stari if it
		// exists (see iface.Candidates). Offer only x.star, the label
		// that also loads at run time. An interface file x.stari with
		// no x.star beside it is a native module: offer x, which
		// loads x.stari first. Interface files are editor-only, so
		// never offer a .stari label.
		module := name
		if base, ok := strings.CutSuffix(name, iface.Ext); ok {
			if slices.Contains(files, base+".star") {
				continue
			}
			module = base
		}
		label := prefix + dirPart + module
		c.add(label, protocol.CompletionItemKindModule, "", "", start, label, "0")
	}
}

// completeSchemaLabels offers the labels of schema-backed modules,
// with the files of their schemas as details.
func (c *completer) completeSchemaLabels(pkg *project.Package, start int) {
	for _, label := range pkg.SchemaLabels() {
		detail := "schema-backed module"
		if loc, ok := c.a.snap.schemaFileLocation(pkg.SchemaFile(label)); ok {
			detail = filepath.Base(loc.File)
		}
		c.add(label, protocol.CompletionItemKindModule, detail, "", start, label, "0")
	}
}

// completeLoadSymbols offers the names exported by a loaded module.
func (c *completer) completeLoadSymbols(label, args string) {
	snap := c.a.snap
	_, pkg := snap.Package(c.a.name)
	target, err := pkg.Resolve(c.a.name, label)
	if err != nil {
		return
	}
	var m *iface.Module
	for _, cand := range iface.Candidates(target) {
		if snap.exists(cand) {
			m, _ = snap.LoadFrom(c.a.name, cand)
			break
		}
	}
	if m == nil {
		return
	}
	present := make(map[string]bool)
	for _, q := range regexp.MustCompile(`["']([^"']*)["']`).FindAllStringSubmatch(args, -1) {
		present[q[1]] = true
	}
	start := c.st.strStart
	for _, name := range m.Exports() {
		if present[name] {
			continue
		}
		detail := typeString(c.a.pr(), m.ExportType(name))
		kind := protocol.CompletionItemKindVariable
		if m.ExportConstructor(name) != nil {
			kind, detail = protocol.CompletionItemKindClass, "type"
		} else if t, ok := m.ExportType(name).(types.CallableType); ok && m.ExportType(name) != types.Any {
			kind, detail = protocol.CompletionItemKindFunction, signature(c.a.pr(), name, t)
		}
		c.add(name, kind, detail, docText(m.ExportDoc(name)), start, name, "0")
	}
}
