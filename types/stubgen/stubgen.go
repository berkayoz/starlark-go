// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package stubgen writes Starlark interface files (see package
// [go.starlark.net/types/iface]) from types defined in Go, so that an
// application can generate the interface files of its modules and
// predeclared environments from the types its runtime actually uses.
//
// [Write] writes the interface file of a [Module]: an ordered list of
// named entries (types and typed values). [Compare] and
// [CompareModule] compare Go types with the types loaded from an
// interface file, in the manner of mypy's stubtest; an application
// can use them in a test to check that its interface files are up to
// date.
package stubgen // import "go.starlark.net/types/stubgen"

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// A Kind is the kind of an [Entry].
type Kind int

const (
	// A TypeKind entry declares a type: a record or dict shape is
	// declared by a class statement (or, for a dict shape with keys
	// that are not identifiers, the functional form of TypedDict),
	// and any other type by a type alias statement. A record or
	// dict shape declared by another module (see [Resolver]) is
	// re-exported.
	TypeKind Kind = iota

	// A ValueKind entry declares a value of the type: a def
	// statement for a callable type, and a declaration 'name: T'
	// otherwise. A value whose type is the class of a record or dict
	// shape ([types.ClassType]) is declared by the entry of the type.
	// A value of type [types.StructFunction], the struct function,
	// which is also the type constructor struct (whatever Go value
	// the application predeclares for it), is declared by the alias
	// 'name = struct'.
	ValueKind
)

// An Entry is a named declaration of a module.
type Entry struct {
	Name string
	Kind Kind
	Type types.Type
	// Doc is the documentation of the entry. If empty, the
	// documentation of the type is used (see [types.DocOf]).
	Doc string
}

// TypeEntry returns an entry that declares a type.
func TypeEntry(name string, t types.Type) Entry { return Entry{Name: name, Kind: TypeKind, Type: t} }

// ValueEntry returns an entry that declares a value of a type.
func ValueEntry(name string, t types.Type) Entry { return Entry{Name: name, Kind: ValueKind, Type: t} }

// A Resolver reports whether a type is declared by another module, by
// returning the label of that module (as used in a load statement)
// and the name of the type within it. It is consulted for records and
// dict shapes not declared by the module being written, and for other
// types that may have been declared as type aliases, such as unions
// of literals.
type Resolver func(t types.Type) (module, name string, ok bool)

// A Module describes the contents of an interface file.
type Module struct {
	Doc     string   // the module docstring
	Entries []Entry  // the declarations, in order
	Resolve Resolver // resolves types declared by other modules; may be nil
}

// Write returns the interface file that declares the module's
// entries. Its output is deterministic, and formatted canonically.
// A type that an interface file cannot express is an error, never
// silently Any.
func Write(m *Module) ([]byte, error) {
	w := &writer{
		m:      m,
		local:  make(map[types.Type]string),
		names:  make(map[string]bool),
		loads:  make(map[string]map[string]string),
		loaded: make(map[[2]string]string),
	}
	types_ := make(map[string]types.Type) // type entries, by name
	for _, e := range m.Entries {
		if e.Kind == TypeKind {
			types_[e.Name] = e.Type
		}
	}
	for _, e := range m.Entries {
		if c, ok := e.Type.(*types.ClassType); ok && e.Kind == ValueKind && types_[e.Name] == c.InstanceType() {
			continue // the value of the type's name; declared by its entry
		}
		if w.names[e.Name] {
			w.errorf(e.Name, "duplicate entry")
		}
		w.names[e.Name] = true
		// A type declared by this module, or re-exported by it,
		// is referred to by its name in this module.
		if e.Kind == TypeKind {
			if _, ok := w.local[e.Type]; !ok {
				w.local[e.Type] = e.Name
			}
		}
	}
	for _, e := range m.Entries {
		n := w.body.Len()
		if n > 0 {
			w.body.WriteString("\n")
		}
		w.entry(e)
		if w.body.Len() == n+1 {
			w.body.Truncate(n) // the entry wrote nothing
		}
	}
	if len(w.errs) > 0 {
		return nil, errors.Join(w.errs...)
	}

	var out bytes.Buffer
	if m.Doc != "" {
		out.WriteString(docstring("", m.Doc))
		out.WriteString("\n")
		if len(w.loads) > 0 {
			out.WriteString("\n")
		}
	}
	for _, module := range sortedKeys(w.loads) {
		names := w.loads[module]
		var args []string
		for _, local := range sortedKeys(names) {
			if names[local] == local {
				args = append(args, syntax.Quote(local, false))
			} else {
				args = append(args, local+" = "+syntax.Quote(names[local], false))
			}
		}
		line := "load(" + syntax.Quote(module, false) + ", " + strings.Join(args, ", ") + ")"
		if len(line) > 79 {
			line = "load(\n    " + syntax.Quote(module, false) + ",\n    " + strings.Join(args, ",\n    ") + ",\n)"
		}
		out.WriteString(line + "\n")
	}
	if out.Len() > 0 && w.body.Len() > 0 {
		out.WriteString("\n")
	}
	out.Write(w.body.Bytes())
	return out.Bytes(), nil
}

type writer struct {
	m      *Module
	body   bytes.Buffer
	local  map[types.Type]string        // types declared by this module
	names  map[string]bool              // names declared by this module
	loads  map[string]map[string]string // module -> local name -> name
	loaded map[[2]string]string         // (module, name) -> local name
	errs   []error
}

func (w *writer) errorf(path, format string, args ...any) {
	w.errs = append(w.errs, fmt.Errorf("%s: %s", path, fmt.Sprintf(format, args...)))
}

func (w *writer) printf(format string, args ...any) {
	fmt.Fprintf(&w.body, format, args...)
}

// resolve returns the module and name of a type declared elsewhere.
func (w *writer) resolve(t types.Type) (module, name string, ok bool) {
	if w.m.Resolve == nil {
		return "", "", false
	}
	return w.m.Resolve(t)
}

// reexport reports whether the type entry e is a record or dict
// shape declared by another module.
func (w *writer) reexport(e Entry) bool {
	switch e.Type.(type) {
	case *types.Record, *types.DictShape:
		_, _, ok := w.resolve(e.Type)
		return ok
	}
	return false
}

// load returns the local name of a symbol loaded from another module.
// A symbol loaded only to be re-exported has a private local name.
func (w *writer) load(module, name string, private bool) string {
	key := [2]string{module, name}
	if local, ok := w.loaded[key]; ok && (!private || strings.HasPrefix(local, "_")) {
		return local
	}
	local := name
	if private {
		local = "_" + name
	}
	for w.names[local] || w.isLoadedName(local) {
		local = "_" + local
	}
	if w.loads[module] == nil {
		w.loads[module] = make(map[string]string)
	}
	w.loads[module][local] = name
	if _, ok := w.loaded[key]; !ok || private {
		w.loaded[key] = local
	}
	return local
}

func (w *writer) isLoadedName(local string) bool {
	for _, names := range w.loads {
		if _, ok := names[local]; ok {
			return true
		}
	}
	return false
}

func (w *writer) entry(e Entry) {
	doc := e.Doc
	if doc == "" {
		doc = types.DocOf(e.Type)
	}
	doc = types.CleanDocstring(doc)
	if e.Kind == TypeKind {
		if module, name, ok := w.resolve(e.Type); ok && w.reexport(e) {
			w.printf("%s = %s\n", e.Name, w.load(module, name, true))
			return
		}
		switch t := e.Type.(type) {
		case *types.Record:
			w.record(e.Name, t, doc)
		case *types.DictShape:
			w.shape(e.Name, t, doc)
		default:
			w.printf("type %s = %s\n", e.Name, w.typeExpr(e.Name, e.Type, true))
			if doc != "" {
				w.printf("%s\n", docstring("", doc))
			}
		}
		return
	}

	switch t := e.Type.(type) {
	case *types.ClassType:
		inst := t.InstanceType()
		if name, ok := w.local[inst]; ok && name == e.Name {
			return // declared by the type's entry
		}
		w.printf("%s = %s\n", e.Name, w.typeName(e.Name, inst))
		return
	case types.CallableType:
		if t == types.StructFunction {
			// The struct function, which is also the type
			// constructor struct (see types.InterfaceUniverse).
			w.printf("%s = struct\n", e.Name)
			if e.Doc != "" {
				w.printf("%s\n", docstring("", types.CleanDocstring(e.Doc)))
			}
			return
		}
		if e.Doc == "" {
			doc = docOfCallable(t)
		}
		w.def("", e.Name, t, doc, false)
		return
	}
	w.printf("%s: %s\n", e.Name, w.typeExpr(e.Name, e.Type, false))
	if doc != "" {
		w.printf("%s\n", docstring("", doc))
	}
}

// typeName returns the name of a declared record or dict shape.
func (w *writer) typeName(path string, t types.Type) string {
	if name, ok := w.local[t]; ok {
		return name
	}
	if module, name, ok := w.resolve(t); ok {
		return w.load(module, name, false)
	}
	w.errorf(path, "type %s is not declared by this module, nor resolved to another", t)
	return "Any"
}

func (w *writer) record(name string, r *types.Record, doc string) {
	if name != r.Name() {
		w.errorf(name, "record %s is declared with a different name", r.Name())
	}
	var bases []string
	for _, super := range r.Supertypes(nil) {
		bases = append(bases, w.typeExpr(name, super, false))
	}
	if len(bases) > 0 {
		w.printf("class %s(%s):\n", name, strings.Join(bases, ", "))
	} else {
		w.printf("class %s:\n", name)
	}
	var members []string
	if doc != "" {
		members = append(members, docstring("    ", doc)+"\n")
	}
	if init := r.ExplicitConstructor(); init != nil {
		var buf bytes.Buffer
		w.signature(&buf, "    ", "__init__", name+".__init__", init.WithResultType(types.None), docOfCallable(init), true)
		members = append(members, buf.String())
	}
	for _, f := range r.OwnFields() {
		path := name + "." + f.Name
		var buf bytes.Buffer
		fdoc := types.CleanDocstring(f.Doc)
		assign := f.AssignType
		if assign == f.Type {
			assign = nil
		}
		read := func() string {
			t := w.typeExpr(path, f.Type, false)
			if f.Required {
				t = "Required[" + t + "]"
			}
			return t
		}
		switch {
		case f.Method:
			c, ok := f.Type.(types.CallableType)
			if !ok {
				w.errorf(path, "method has non-callable type %s", f.Type)
				continue
			}
			mdoc := docOfCallable(c)
			if mdoc == "" {
				mdoc = fdoc
			}
			w.signature(&buf, "    ", f.Name, path, c, mdoc, true)

		case !types.IsIdentifier(f.Name):
			key := "Literal[" + syntax.Quote(f.Name, false) + "]"
			fmt.Fprintf(&buf, "    @overload\n    def __getitem__(self, key: %s) -> %s:%s", key, read(), body("        ", fdoc))
			if !f.ReadOnly {
				if assign == nil {
					assign = f.Type
				}
				fmt.Fprintf(&buf, "    @overload\n    def __setitem__(self, key: %s, value: %s) -> None: ...\n", key, w.typeExpr(path, assign, false))
			}

		case f.ReadOnly || assign != nil:
			fmt.Fprintf(&buf, "    @property\n    def %s(self) -> %s:%s", f.Name, read(), body("        ", fdoc))
			if !f.ReadOnly {
				fmt.Fprintf(&buf, "    @%s.setter\n    def %s(self, value: %s) -> None: ...\n", f.Name, f.Name, w.typeExpr(path, assign, false))
			}

		default:
			fmt.Fprintf(&buf, "    %s: %s\n", f.Name, read())
			if fdoc != "" {
				fmt.Fprintf(&buf, "%s\n", docstring("    ", fdoc))
			}
		}
		members = append(members, buf.String())
	}
	// Extra fields (__getattr__ and __setattr__).
	if read, assign := r.OwnExtraFields(); read != nil {
		path := name + ".__getattr__"
		var buf bytes.Buffer
		fmt.Fprintf(&buf, "    def __getattr__(self, name: str) -> %s: ...\n", w.typeExpr(path, read, false))
		if assign != nil {
			fmt.Fprintf(&buf, "    def __setattr__(self, name: str, value: %s) -> None: ...\n", w.typeExpr(name+".__setattr__", assign, false))
		}
		members = append(members, buf.String())
	}
	// Operators, as operator methods; several of the same method are
	// overloads.
	if ops := r.OwnOperators(); len(ops) > 0 {
		count := make(map[string]int)
		for _, o := range ops {
			count[o.Method()]++
		}
		var buf bytes.Buffer
		for _, o := range ops {
			m := o.Method()
			path := name + "." + m
			if count[m] > 1 {
				buf.WriteString("    @overload\n")
			}
			if o.Unary() {
				fmt.Fprintf(&buf, "    def %s(self) -> %s: ...\n", m, w.typeExpr(path, o.Result, false))
			} else {
				fmt.Fprintf(&buf, "    def %s(self, other: %s) -> %s: ...\n", m, w.typeExpr(path, o.Other, false), w.typeExpr(path, o.Result, false))
			}
		}
		members = append(members, buf.String())
	}
	// Members of the class value: static methods.
	for _, f := range r.OwnClassFields() {
		path := name + "." + f.Name
		c, ok := f.Type.(types.CallableType)
		if !ok {
			w.errorf(path, "cannot express the non-callable class field of type %s (only static methods)", f.Type)
			continue
		}
		mdoc := docOfCallable(c)
		if mdoc == "" {
			mdoc = types.CleanDocstring(f.Doc)
		}
		var buf bytes.Buffer
		buf.WriteString("    @staticmethod\n")
		w.signature(&buf, "    ", f.Name, path, c, mdoc, false)
		members = append(members, buf.String())
	}
	if len(members) == 0 {
		members = append(members, "    ...\n")
	}
	w.printf("%s", strings.Join(members, "\n"))
}

func (w *writer) shape(name string, s *types.DictShape, doc string) {
	if name != s.Name() {
		w.errorf(name, "dict shape %s is declared with a different name", s.Name())
	}
	keys := s.Keys()
	identifiers := true
	required := 0
	for _, k := range keys {
		if !types.IsIdentifier(k.Name) {
			identifiers = false
		}
		if k.Required {
			required++
		}
	}
	// total=False unless most keys are required.
	total := required > len(keys)-required
	// The extra items (PEP 728).
	var extra string
	switch e := s.ExtraItems(); {
	case e == types.Never:
		extra = "closed=True"
	case e != nil:
		extra = "extra_items=" + w.typeExpr(name+".extra_items", e, false)
	}
	field := func(path string, k *types.ShapeKey) string {
		t := w.typeExpr(path, k.Type, false)
		switch {
		case k.Required && !total:
			t = "Required[" + t + "]"
		case !k.Required && total:
			t = "NotRequired[" + t + "]"
		}
		return t
	}

	if !identifiers {
		// The functional form.
		var entries []string
		for _, k := range keys {
			path := name + "[" + syntax.Quote(k.Name, false) + "]"
			if k.Doc != "" {
				w.errorf(path, "cannot declare the doc of a key of a TypedDict with keys that are not identifiers")
			}
			entries = append(entries, syntax.Quote(k.Name, false)+": "+field(path, k))
		}
		args := syntax.Quote(name, false) + ", {" + strings.Join(entries, ", ") + "}"
		if !total {
			args += ", total=False"
		}
		if extra != "" {
			args += ", " + extra
		}
		line := name + " = TypedDict(" + args + ")"
		if len(line) > 79 {
			line = name + " = TypedDict(\n    " + syntax.Quote(name, false) + ",\n    {\n        " +
				strings.Join(entries, ",\n        ") + ",\n    },\n"
			if !total {
				line += "    total=False,\n"
			}
			if extra != "" {
				line += "    " + extra + ",\n"
			}
			line += ")"
		}
		w.printf("%s\n", line)
		if doc != "" {
			w.printf("%s\n", docstring("", doc))
		}
		return
	}

	bases := "TypedDict"
	if !total {
		bases += ", total=False"
	}
	if extra != "" {
		bases += ", " + extra
	}
	w.printf("class %s(%s):\n", name, bases)
	// The keys are separated by blank lines only if some have docs.
	var parts []string
	if doc != "" {
		parts = append(parts, docstring("    ", doc)+"\n")
	}
	separate := slices.ContainsFunc(keys, func(k *types.ShapeKey) bool { return k.Doc != "" })
	var group strings.Builder
	for _, k := range keys {
		m := fmt.Sprintf("    %s: %s\n", k.Name, field(name+"."+k.Name, k))
		if doc := types.CleanDocstring(k.Doc); doc != "" {
			m += docstring("    ", doc) + "\n"
		}
		if separate {
			parts = append(parts, m)
		} else {
			group.WriteString(m)
		}
	}
	if group.Len() > 0 {
		parts = append(parts, group.String())
	}
	if len(parts) == 0 {
		parts = append(parts, "    ...\n")
	}
	w.printf("%s", strings.Join(parts, "\n"))
}

// def writes a def statement.
func (w *writer) def(indent, name string, c types.CallableType, doc string, method bool) {
	if doc == "" {
		doc = docOfCallable(c)
	}
	var buf bytes.Buffer
	w.signature(&buf, indent, name, name, c, doc, method)
	w.body.Write(buf.Bytes())
}

// docOfCallable returns the documentation of a callable, including a
// description of its parameters (see [types.DocstringParams]).
func docOfCallable(c types.CallableType) string {
	doc := types.CleanDocstring(types.DocOf(c))
	pd, ok := c.(types.HasParamDocs)
	if !ok {
		return doc
	}
	existing := types.DocstringParams(doc)
	var args []string
	for _, name := range c.ParamNames() {
		if pdoc := pd.ParamDoc(name); pdoc != "" && existing[name] == "" {
			args = append(args, "    "+name+": "+strings.Join(strings.Fields(pdoc), " "))
		}
	}
	if len(args) == 0 {
		return doc
	}
	if doc != "" {
		doc += "\n\n"
	}
	return doc + "Args:\n" + strings.Join(args, "\n")
}

// signature writes the def statement of a function or method.
func (w *writer) signature(buf *bytes.Buffer, indent, name, path string, c types.CallableType, doc string, method bool) {
	var params []string
	if method {
		params = append(params, "self")
	}
	n := c.NumNonResidualParams()
	names := c.ParamNames()
	numPos := c.NumPositionalParams()
	seenOptional := false
	for i := 0; i < n; i++ {
		if i == numPos {
			if c.VarargsType() != nil {
				params = append(params, "*args: "+w.typeExpr(path, c.VarargsType(), false))
			} else {
				params = append(params, "*")
			}
		}
		pname := names[i]
		if !types.IsIdentifier(pname) || pname == "self" && method {
			w.errorf(path, "parameter name %q is not permitted", pname)
		}
		p := pname + ": " + w.typeExpr(path+"("+pname+")", c.ParamType(i), false)
		if c.IsMandatory(i) {
			if seenOptional && i < numPos {
				w.errorf(path, "cannot express a mandatory positional parameter (%s) that follows an optional one", pname)
			}
		} else {
			p += " = ..."
			if i < numPos {
				seenOptional = true
			}
		}
		params = append(params, p)
		if i+1 == c.NumPositionalOnlyParams() {
			params = append(params, "/")
		}
	}
	if numPos == n && c.VarargsType() != nil {
		params = append(params, "*args: "+w.typeExpr(path, c.VarargsType(), false))
	}
	if c.KwargsType() != nil {
		params = append(params, "**kwargs: "+w.typeExpr(path, c.KwargsType(), false))
	}
	result := w.typeExpr(path, c.ResultType(), false)
	head := fmt.Sprintf("%sdef %s(%s) -> %s:", indent, name, strings.Join(params, ", "), result)
	if len(head) > 79 && len(params) > 0 {
		head = fmt.Sprintf("%sdef %s(\n%s    %s,\n%s) -> %s:", indent, name, indent,
			strings.Join(params, ",\n"+indent+"    "), indent, result)
	}
	buf.WriteString(head)
	buf.WriteString(body(indent+"    ", doc))
}

// body returns the body of a def statement: its docstring, or '...'.
func body(indent, doc string) string {
	if doc == "" {
		return " ...\n"
	}
	return "\n" + docstring(indent, doc) + "\n"
}

// docstring returns a docstring literal, indented.
func docstring(indent, doc string) string {
	doc = strings.ReplaceAll(doc, `\`, `\\`)
	doc = strings.ReplaceAll(doc, `"""`, `\"""`)
	lines := strings.Split(doc, "\n")
	if len(lines) == 1 {
		if strings.HasSuffix(doc, `"`) {
			doc = doc[:len(doc)-1] + `\"`
		}
		return indent + `"""` + doc + `"""`
	}
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = indent + lines[i]
		}
	}
	return indent + `"""` + strings.Join(lines, "\n") + "\n" + indent + `"""`
}

// typeExpr returns the type expression that denotes t. If top is
// set, t is the value of the type alias being declared, and is not
// replaced by its name.
func (w *writer) typeExpr(path string, t types.Type, top bool) string {
	if !top {
		if name, ok := w.local[t]; ok {
			return name
		}
		if module, name, ok := w.resolve(t); ok {
			return w.load(module, name, false)
		}
	}
	switch t := t.(type) {
	case *types.Record, *types.DictShape:
		return w.typeName(path, t)
	case *types.UnionType:
		return w.union(path, t, top)
	case *types.LiteralType:
		return "Literal[" + syntax.Quote(t.Value(), false) + "]"
	case *types.ListType:
		return "list[" + w.typeExpr(path, t.ElemType(), false) + "]"
	case *types.SetType:
		return "set[" + w.typeExpr(path, t.ElemType(), false) + "]"
	case *types.DictType:
		return "dict[" + w.typeExpr(path, t.KeyType(), false) + ", " + w.typeExpr(path, t.ValueType(), false) + "]"
	case *types.MappingType:
		return "Mapping[" + w.typeExpr(path, t.KeyType(), false) + ", " + w.typeExpr(path, t.ValueType(), false) + "]"
	case *types.SequenceType:
		return "Sequence[" + w.typeExpr(path, t.ElemType(), false) + "]"
	case *types.CollectionType:
		return "Collection[" + w.typeExpr(path, t.ElemType(), false) + "]"
	case *types.HomogeneousTupleType:
		return "tuple[" + w.typeExpr(path, t.ElemType(), false) + ", ...]"
	case *types.FixedTupleType:
		if len(t.ElemTypes()) == 0 {
			return "tuple[()]"
		}
		var elems []string
		for _, e := range t.ElemTypes() {
			elems = append(elems, w.typeExpr(path, e, false))
		}
		return "tuple[" + strings.Join(elems, ", ") + "]"
	case *types.StructType:
		if t == types.AnyStruct {
			return "struct"
		}
		var fields []string
		for _, name := range t.FieldNames() {
			fields = append(fields, syntax.Quote(name, false)+": "+w.typeExpr(path+"."+name, t.Field(name, nil), false))
		}
		s := "struct[{" + strings.Join(fields, ", ") + "}"
		if t.IsPartial() {
			s += ", ..."
		}
		return s + "]"
	case *types.ClassType:
		w.errorf(path, "cannot express the type %s in an annotation", t)
		return "Any"
	case types.CallableType:
		if d, ok := t.(*types.DocumentedCallable); ok {
			t = d.Callable()
		}
		if t == types.AnyCallable {
			return "Callable"
		}
		// Callable[[P1, ...], R] denotes a simple callable with
		// positional-only parameters.
		var params []types.Type
		for i := range t.NumNonResidualParams() {
			params = append(params, t.ParamType(i))
		}
		if t.VarargsType() == nil && t.KwargsType() == nil {
			if t == types.SimpleCallable(params, false, t.ResultType()) {
				var ps []string
				for _, p := range params {
					ps = append(ps, w.typeExpr(path, p, false))
				}
				return "Callable[[" + strings.Join(ps, ", ") + "], " + w.typeExpr(path, t.ResultType(), false) + "]"
			}
		}
		if t == types.SimpleCallable(nil, true, t.ResultType()) {
			return "Callable[..., " + w.typeExpr(path, t.ResultType(), false) + "]"
		}
		w.errorf(path, "cannot express the callable type %s in an annotation (only Callable[[...], R])", types.Signature(t))
		return "Any"
	}
	// A type with a universal name, such as str or Any?
	if c, ok := types.Universe[t.String()]; ok && types.Nullary(c) == t {
		return t.String()
	}
	w.errorf(path, "cannot express the type %s", t)
	return "Any"
}

// union returns the type expression for a union, grouping its literal
// members into one Literal[...] (or the name of a type alias that
// declares them), with None last.
func (w *writer) union(path string, u *types.UnionType, top bool) string {
	elems := types.Unfold(u)
	var (
		parts    []string
		literals []string
		litPos   = -1
		hasNone  bool
	)
	for _, e := range elems {
		switch e := e.(type) {
		case *types.LiteralType:
			if litPos < 0 {
				litPos = len(parts)
				parts = append(parts, "")
			}
			literals = append(literals, e.Value())
			continue
		}
		if e == types.None {
			hasNone = true
			continue
		}
		parts = append(parts, w.typeExpr(path, e, false))
	}
	if litPos >= 0 {
		lits := types.Literals(literals...)
		var s string
		if len(literals) > 1 && (!top || len(parts) > 1 || hasNone) {
			if name, ok := w.local[lits]; ok {
				s = name
			} else if module, name, ok := w.resolve(lits); ok {
				s = w.load(module, name, false)
			}
		}
		if s == "" {
			var quoted []string
			for _, v := range literals {
				quoted = append(quoted, syntax.Quote(v, false))
			}
			s = "Literal[" + strings.Join(quoted, ", ") + "]"
		}
		parts[litPos] = s
	}
	if hasNone {
		parts = append(parts, "None")
	}
	return strings.Join(parts, " | ")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
