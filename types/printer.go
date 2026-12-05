// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package types

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"

	"go.starlark.net/syntax"
)

// A Printer formats types for display, as their String methods do,
// but naming the unions that are type aliases and eliding the
// elements of long unions.
//
// Types are interned, so a type alias is not part of the type it
// denotes: "type Season = Literal["spring", "summer"]" and the
// expression Literal["spring", "summer"] denote the same type, which
// String prints in full. A Printer is given the aliases in scope, and
// prints any union equal to one by the alias's name. A union that
// contains all the elements of an alias, such as Season | None, is
// printed using its name too.
//
// The zero Printer prints types as String does. A Printer must not be
// copied or modified after first use; it is safe for concurrent use.
type Printer struct {
	// Aliases maps union types to the names of the type aliases
	// that denote them. Other types are ignored.
	Aliases map[Type]string

	// MaxUnion, if positive, is the maximum number of elements of a
	// union to print: aliases, other types, and the values of
	// literal types each count as one. The rest are elided and
	// counted, as in Literal["a", "b", … 98 more].
	MaxUnion int

	once    sync.Once
	byLen   []*UnionType // aliased unions, largest first
	aliased map[*UnionType]string
}

func (p *Printer) init() {
	p.once.Do(func() {
		p.aliased = make(map[*UnionType]string)
		for t, name := range p.Aliases {
			if u, ok := t.(*UnionType); ok {
				if prev, ok := p.aliased[u]; !ok || name < prev {
					p.aliased[u] = name
				}
			}
		}
		for u := range p.aliased {
			p.byLen = append(p.byLen, u)
		}
		slices.SortFunc(p.byLen, func(x, y *UnionType) int {
			if c := cmp.Compare(len(y.types), len(x.types)); c != 0 {
				return c
			}
			return cmp.Compare(p.aliased[x], p.aliased[y])
		})
	})
}

// String returns the string form of a type.
func (p *Printer) String(t Type) string {
	if p == nil {
		p = new(Printer)
	}
	p.init()
	var buf strings.Builder
	p.write(&buf, t)
	return buf.String()
}

// Signature returns the signature of a callable, as [Signature]
// does.
func (p *Printer) Signature(c CallableType) string {
	if p == nil {
		p = new(Printer)
	}
	p.init()
	var buf strings.Builder
	p.signature(&buf, c)
	return buf.String()
}

func (p *Printer) write(buf *strings.Builder, t Type) {
	switch t := t.(type) {
	case nil:
		buf.WriteString("<nil>")
	case *UnionType:
		p.union(buf, t)
	case *ListType:
		p.apply(buf, "list", t.elem)
	case *SetType:
		p.apply(buf, "set", t.elem)
	case *DictType:
		p.apply(buf, "dict", t.key, t.value)
	case *MappingType:
		p.apply(buf, "Mapping", t.key, t.value)
	case *CollectionType:
		p.apply(buf, "Collection", t.elem)
	case *SequenceType:
		p.apply(buf, "Sequence", t.elem)
	case *HomogeneousTupleType:
		buf.WriteString("tuple[")
		p.write(buf, t.elem)
		buf.WriteString(", ...]")
	case *FixedTupleType:
		if len(t.elems) == 0 {
			buf.WriteString("tuple[()]")
			return
		}
		p.apply(buf, "tuple", t.elems...)
	case *ClassType:
		p.apply(buf, "type", t.of)
	case *DocumentedCallable:
		p.write(buf, t.c)
	case *GeneralCallable:
		buf.WriteString("<def ")
		p.signature(buf, t)
		buf.WriteString(">")
	case *SimpleCallableType:
		buf.WriteString("Callable[")
		if len(t.params) == 0 && t.varargsAndKwargs {
			buf.WriteString("..., ")
		} else {
			buf.WriteString("[")
			for i, param := range t.params {
				if i > 0 {
					buf.WriteString(", ")
				}
				p.write(buf, param)
			}
			buf.WriteString("], ")
		}
		p.write(buf, t.result)
		buf.WriteString("]")
	case *TypeFunctionType:
		buf.WriteString("<builtin constructor ")
		p.write(buf, t.callable)
		buf.WriteString(">")
	case *StructType:
		if t == AnyStruct {
			buf.WriteString("struct")
			return
		}
		buf.WriteString("struct[")
		p.typeDict(buf, t.names, func(name string) Type { return t.fields[name] })
		if t.partial {
			if len(t.names) > 0 {
				buf.WriteString(", ")
			}
			buf.WriteString("...")
		}
		buf.WriteString("]")
	case *DictShape:
		if t.name != "" {
			buf.WriteString(t.name)
			return
		}
		buf.WriteString("TypedDict(")
		p.typeDict(buf, t.derived().names, func(k string) Type { return t.d.byName[k].Type })
		buf.WriteString(")")
	default:
		buf.WriteString(t.String())
	}
}

// apply prints a type application, name[args].
func (p *Printer) apply(buf *strings.Builder, name string, args ...Type) {
	buf.WriteString(name)
	buf.WriteByte('[')
	for i, arg := range args {
		if i > 0 {
			buf.WriteString(", ")
		}
		p.write(buf, arg)
	}
	buf.WriteByte(']')
}

func (p *Printer) typeDict(buf *strings.Builder, keys []string, value func(string) Type) {
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(syntax.Quote(k, false))
		buf.WriteString(": ")
		p.write(buf, value(k))
	}
	buf.WriteByte('}')
}

// union prints a union: its alias name, if it has one, or else its
// elements, with the aliased unions within it printed by name, and
// adjacent literal types grouped as Literal["a", "b"].
func (p *Printer) union(buf *strings.Builder, u *UnionType) {
	if name, ok := p.aliased[u]; ok {
		buf.WriteString(name)
		return
	}
	// Find the aliases whose elements are all in u, largest first.
	var covered map[Type]bool
	aliasAt := make(map[int]string) // index of first element => alias
	for _, a := range p.byLen {
		if len(a.types) >= len(u.types) {
			continue
		}
		ok := true
		for _, t := range a.types {
			if covered[t] || !u.contains(t) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		if covered == nil {
			covered = make(map[Type]bool)
		}
		for _, t := range a.types {
			covered[t] = true
		}
		first := slices.Index(u.types, a.types[0])
		aliasAt[first] = p.aliased[a]
	}

	// Collect the parts: alias names, types, and groups of literals.
	type part struct {
		text string
		lits []*LiteralType
	}
	var parts []part
	for i := 0; i < len(u.types); i++ {
		if name, ok := aliasAt[i]; ok {
			parts = append(parts, part{text: name})
		}
		t := u.types[i]
		if covered[t] {
			continue
		}
		if lit, ok := t.(*LiteralType); ok {
			if n := len(parts); n > 0 && parts[n-1].lits != nil && i > 0 && isLiteral(u.types[i-1]) && !covered[u.types[i-1]] {
				parts[n-1].lits = append(parts[n-1].lits, lit)
			} else {
				parts = append(parts, part{lits: []*LiteralType{lit}})
			}
			continue
		}
		parts = append(parts, part{text: p.String(t)})
	}

	// Print them, up to MaxUnion elements.
	total := 0
	for _, pt := range parts {
		total += max(len(pt.lits), 1)
	}
	budget := total
	if p.MaxUnion > 0 && total > p.MaxUnion {
		budget = p.MaxUnion
	}
	elided := func() string { return fmt.Sprintf("… %d more", total-budget) }
	printed := 0
	for i, pt := range parts {
		if i > 0 {
			buf.WriteString(" | ")
		}
		if pt.lits == nil {
			if printed == budget {
				buf.WriteString(elided())
				return
			}
			buf.WriteString(pt.text)
			printed++
			continue
		}
		buf.WriteString("Literal[")
		for j, l := range pt.lits {
			if j > 0 {
				buf.WriteString(", ")
			}
			if printed == budget {
				buf.WriteString(elided())
				buf.WriteString("]")
				return
			}
			buf.WriteString(syntax.Quote(l.value, false))
			printed++
		}
		buf.WriteString("]")
	}
}

func isLiteral(t Type) bool {
	_, ok := t.(*LiteralType)
	return ok
}

// signature prints the signature of a callable, as Signature does.
func (p *Printer) signature(buf *strings.Builder, c CallableType) {
	var params []string
	names := c.ParamNames()
	opt := func(i int, s string) string {
		if c.IsMandatory(i) {
			return s
		}
		return "[" + s + "]"
	}
	i := 0
	for ; i < c.NumPositionalOnlyParams(); i++ {
		params = append(params, opt(i, p.String(c.ParamType(i))))
	}
	if i > 0 {
		params = append(params, "/")
	}
	for ; i < c.NumPositionalParams(); i++ {
		params = append(params, names[i]+": "+opt(i, p.String(c.ParamType(i))))
	}
	if c.VarargsType() != nil {
		params = append(params, "*args: "+p.String(c.VarargsType()))
	} else if i < c.NumNonResidualParams() {
		params = append(params, "*")
	}
	for ; i < c.NumNonResidualParams(); i++ {
		params = append(params, names[i]+": "+opt(i, p.String(c.ParamType(i))))
	}
	if c.KwargsType() != nil {
		params = append(params, "**kwargs: "+p.String(c.KwargsType()))
	}
	buf.WriteString("(" + strings.Join(params, ", ") + ") -> " + p.String(c.ResultType()))
}

// AliasType returns the type denoted by a constructor if it is that
// of a non-generic type alias, such as "type Season = Literal[...]".
func AliasType(c Constructor) (Type, bool) {
	w, ok := c.(*wrappedType)
	if !ok {
		return nil, false
	}
	return w.t, true
}
