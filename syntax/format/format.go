// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package format formats Starlark source code.
//
// It formats a file as buildifier formats a .bzl file, using the
// printer of github.com/bazel-contrib/buildtools/v10/build, which
// parses the type syntax of Starlark: annotations, type alias
// statements, cast, and isinstance.
//
// That parser does not accept string literals as type arguments
// (Values["image.tag"], Literal["a"]), which the type syntax of
// go.starlark.net permits. As a workaround, Source parses the file
// first with package syntax, replaces each string literal within a
// type expression by a placeholder identifier, formats the result,
// and puts the literals back. The long-term fix is for buildtools to
// parse string literals in type expressions, at which point the
// workaround can be removed.
//
// The buildtools parser does not accept the class statements and
// decorators of interface files (.stari), so Source reports an error
// for an interface file that contains either; it formats other
// interface files.
//
// A long union within parentheses keeps its line breaks, with the
// '|' operator at the end of each line but the last:
//
//	type Value = (
//	    int |
//	    str |
//	    list[str]
//	)
package format // import "go.starlark.net/syntax/format"

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/bazel-contrib/buildtools/v10/build"

	"go.starlark.net/syntax"
)

// Source formats a Starlark file and returns the formatted source,
// whose newlines are "\n".
//
// opts are the dialect options of the file, used to parse it and to
// find the string literals within its type expressions; nil means
// &syntax.FileOptions{TypeSyntax: true}.
//
// If the file cannot be formatted, Source returns an error of type
// [syntax.Error], whose Pos.Col is 0 if the column is unknown. This
// is the case if the file does not parse with opts, or if buildtools
// cannot parse it (for example, an interface file with a class
// statement).
func Source(filename string, src []byte, opts *syntax.FileOptions) ([]byte, error) {
	if opts == nil {
		opts = &syntax.FileOptions{TypeSyntax: true}
	}
	f, err := opts.Parse(filename, src, 0)
	if err != nil {
		var serr syntax.Error
		if errors.As(err, &serr) {
			return nil, serr
		}
		return nil, syntax.Error{Pos: syntax.MakePosition(&filename, 1, 0), Msg: err.Error()}
	}
	if err := checkInterfaceSyntax(f); err != nil {
		return nil, err
	}

	h := hideTypeStrings(f, src)
	bf, err := build.ParseBzl(filename, h.src)
	if err != nil {
		return nil, h.error(filename, src, err)
	}
	keepUTF8(bf)
	return h.restore(build.Format(bf)), nil
}

// keepUTF8 makes the printer of buildtools keep the non-ASCII
// characters of the string literals of f. The printer quotes some
// literals again (single-quoted ones, for example), escaping each
// non-ASCII byte in octal ("\303\251" for "é"), which package syntax
// rejects in a string literal. keepUTF8 gives such a literal the
// quoted form the printer would use, but with those bytes unescaped,
// and the printer then uses it as written.
func keepUTF8(f *build.File) {
	build.Walk(f, func(x build.Expr, _ []build.Expr) {
		s, ok := x.(*build.StringExpr)
		if !ok || !utf8.ValidString(s.Value) {
			return
		}
		q := build.FormatString(s)
		if u := unescapeHigh(q); u != q {
			s.Token = u
		}
	})
}

// unescapeHigh replaces the octal escapes of non-ASCII bytes in q, a
// string literal quoted by buildtools, by the bytes themselves.
func unescapeHigh(q string) string {
	var buf strings.Builder
	for i := 0; i < len(q); i++ {
		c := q[i]
		if c != '\\' || i+1 == len(q) {
			buf.WriteByte(c)
			continue
		}
		if i+3 < len(q) && isOctal(q[i+1]) && isOctal(q[i+2]) && isOctal(q[i+3]) {
			if n := (q[i+1]-'0')<<6 | (q[i+2]-'0')<<3 | (q[i+3] - '0'); q[i+1] <= '3' && n >= utf8.RuneSelf {
				buf.WriteByte(n)
				i += 3
				continue
			}
		}
		buf.WriteString(q[i : i+2]) // other escape, such as \\ or \n
		i++
	}
	return buf.String()
}

func isOctal(c byte) bool { return '0' <= c && c <= '7' }

// checkInterfaceSyntax reports an error for the first class statement
// of an interface file, which buildtools cannot parse. (Decorators,
// which buildtools cannot parse either, occur only within classes.)
func checkInterfaceSyntax(f *syntax.File) error {
	for _, stmt := range f.Stmts {
		if c, ok := stmt.(*syntax.ClassStmt); ok {
			return syntax.Error{Pos: c.Class, Msg: "cannot format class statements: buildtools does not parse them"}
		}
	}
	return nil
}

// typeStringPrefix is the prefix of the placeholders of the string
// literals of type expressions.
const typeStringPrefix = "__starlark_type_arg_"

// A hiddenSource is a source file whose string literals within type
// expressions are replaced by placeholder identifiers.
type hiddenSource struct {
	src   []byte
	strs  map[string]string // the quoted literal of each placeholder
	edits []edit            // in increasing order
}

// An edit records the replacement of src[from:to] of the original
// source by the placeholder at hidden.src[hfrom:hto].
type edit struct {
	from, to, hfrom, hto int
	lit                  *syntax.Literal
}

// hideTypeStrings returns src (the source of f) with each string
// literal within a type expression replaced by a placeholder
// identifier.
func hideTypeStrings(f *syntax.File, src []byte) *hiddenSource {
	h := &hiddenSource{src: src}
	if !bytes.ContainsAny(src, `"'`) {
		return h
	}

	seen := make(map[*syntax.Literal]bool)
	var lits []*syntax.Literal
	var inType func(t syntax.Expr)
	inType = func(t syntax.Expr) {
		if t == nil {
			return
		}
		syntax.Walk(t, func(n syntax.Node) bool {
			switch n := n.(type) {
			case *syntax.Literal:
				if n.Token == syntax.STRING && !seen[n] {
					seen[n] = true
					lits = append(lits, n)
				}
			case *syntax.DictEntry:
				// struct[{"name": T}]: buildtools parses the keys.
				inType(n.Value)
				return false
			}
			return true
		})
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.DefStmt:
			for _, t := range n.ParamTypes {
				inType(t)
			}
			inType(n.ResultType)
		case *syntax.AssignStmt:
			inType(n.Type)
		case *syntax.VarStmt:
			inType(n.Type)
		case *syntax.TypeAliasStmt:
			inType(n.Value)
		case *syntax.CastExpr:
			inType(n.Type)
		case *syntax.IsInstanceExpr:
			inType(n.Type)
		}
		return true
	})
	if len(lits) == 0 {
		return h
	}

	lines := newLineTable(src)
	edits := make([]edit, len(lits))
	for i, l := range lits {
		start, end := l.Span()
		edits[i] = edit{from: lines.offset(start), to: lines.offset(end), lit: l}
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].from < edits[j].from })

	prefix := typeStringPrefix
	for bytes.Contains(src, []byte(prefix)) {
		prefix += "_"
	}
	out := make([]byte, 0, len(src))
	strs := make(map[string]string, len(edits))
	last := 0
	for i := range edits {
		e := &edits[i]
		if e.from < last || e.from > e.to || e.to > len(src) {
			return h // can't happen; leave the literals to buildtools
		}
		// The trailing underscore ensures that no name is a
		// prefix of another.
		name := fmt.Sprintf("%s%d_", prefix, i)
		out = append(out, src[last:e.from]...)
		e.hfrom = len(out)
		out = append(out, name...)
		e.hto = len(out)
		// Quote the literal as buildtools quotes other
		// strings, with double quotes.
		strs[name] = syntax.Quote(e.lit.Value.(string), false)
		last = e.to
	}
	h.src = append(out, src[last:]...)
	h.strs = strs
	h.edits = edits
	return h
}

// restore replaces the placeholders in data, the formatted hidden
// source, by their literals.
func (h *hiddenSource) restore(data []byte) []byte {
	if len(h.strs) == 0 {
		return data
	}
	pairs := make([]string, 0, 2*len(h.strs))
	for name, lit := range h.strs {
		pairs = append(pairs, name, lit)
	}
	return []byte(strings.NewReplacer(pairs...).Replace(string(data)))
}

// error converts err, an error of buildtools in parsing the hidden
// source, to a syntax.Error at the corresponding position of src, the
// original source.
func (h *hiddenSource) error(filename string, src []byte, err error) error {
	var perr build.ParseError
	if !errors.As(err, &perr) {
		return syntax.Error{Pos: syntax.MakePosition(&filename, 1, 0), Msg: err.Error()}
	}
	if len(h.edits) == 0 {
		pos := syntax.MakePosition(&filename, int32(perr.Pos.Line), int32(perr.Pos.LineRune))
		return syntax.Error{Pos: pos, Msg: perr.Message}
	}
	// Map the byte offset in the hidden source to the original.
	off, delta := perr.Pos.Byte, 0
	for _, e := range h.edits {
		if off < e.hfrom {
			break
		}
		if off < e.hto {
			off, delta = e.from, 0 // within a placeholder
			break
		}
		delta = e.to - e.hto
	}
	off += delta
	pos := newLineTable(src).position(off)
	return syntax.Error{Pos: syntax.MakePosition(&filename, pos.Line, pos.Col), Msg: perr.Message}
}

// A lineTable maps between positions, as the scanner of package
// syntax computes them, and byte offsets in a source file. A newline
// is "\n", "\r\n", or "\r", and columns count runes (an invalid
// UTF-8 byte is one rune).
type lineTable struct {
	src   []byte
	lines []int // byte offset of the start of each line
}

func newLineTable(src []byte) *lineTable {
	lines := []int{0}
	for i := 0; i < len(src); i++ {
		switch src[i] {
		case '\r':
			if i+1 < len(src) && src[i+1] == '\n' {
				i++
			}
			lines = append(lines, i+1)
		case '\n':
			lines = append(lines, i+1)
		}
	}
	return &lineTable{src, lines}
}

// offset returns the byte offset of p, or -1 if p is out of range.
func (t *lineTable) offset(p syntax.Position) int {
	if p.Line < 1 || int(p.Line) > len(t.lines) {
		return -1
	}
	off := t.lines[p.Line-1]
	for col := int32(1); col < p.Col && off < len(t.src); col++ {
		_, size := utf8.DecodeRune(t.src[off:])
		off += size
	}
	return off
}

// position returns the position of the byte offset off.
func (t *lineTable) position(off int) syntax.Position {
	off = max(0, min(off, len(t.src)))
	line := sort.Search(len(t.lines), func(i int) bool { return t.lines[i] > off }) // >= 1
	col := 1 + utf8.RuneCount(t.src[t.lines[line-1]:off])
	return syntax.MakePosition(nil, int32(line), int32(col))
}
