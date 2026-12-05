// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Analysis of incomplete code.
//
// While the user types, the file often does not parse: x. lacks a
// field name, f(a, lacks a closing parenthesis, {"k lacks a value.
// Like other language servers whose parsers do not recover from
// errors, the server completes the code at the cursor with a
// placeholder identifier and whatever closes the open brackets and
// strings, and analyzes that version of the file instead.

import (
	"bytes"
	"strings"

	"go.starlark.net/syntax"
)

// placeholder is the identifier inserted at the cursor.
const placeholder = "__starlark_cursor__"

// lexState describes the lexical context of a position.
type lexState struct {
	brackets  []byte // open brackets, innermost last
	inString  bool
	quote     string // the open string's quote (', ", ''', or """)
	strStart  int    // offset of the start of the open string's content
	inComment bool
	lastTok   byte // the last significant character before the position (outside strings)
}

// scanPrefix scans content[:off] for open brackets and strings.
func scanPrefix(content []byte, off int) lexState {
	var st lexState
	i := 0
	for i < off {
		c := content[i]
		switch {
		case c == '#':
			j := bytes.IndexByte(content[i:off], '\n')
			if j < 0 {
				st.inComment = true
				return st
			}
			i += j
			continue
		case c == '"' || c == '\'':
			q := string(c)
			if i+2 < len(content) && content[i+1] == c && content[i+2] == c {
				q = strings.Repeat(q, 3)
			}
			start := i + len(q)
			j := start
			closed := false
			for j < off {
				if content[j] == '\\' {
					j += 2
					continue
				}
				if len(q) == 1 && content[j] == '\n' {
					break
				}
				if bytes.HasPrefix(content[j:], []byte(q)) {
					closed = true
					break
				}
				j++
			}
			if !closed && j >= off {
				st.inString, st.quote, st.strStart = true, q, start
				return st
			}
			if !closed {
				i = j // unterminated single-line string
				continue
			}
			i = j + len(q)
			st.lastTok = '"'
			continue
		case c == '(' || c == '[' || c == '{':
			st.brackets = append(st.brackets, c)
		case c == ')' || c == ']' || c == '}':
			if n := len(st.brackets); n > 0 {
				st.brackets = st.brackets[:n-1]
			}
		}
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' && c != '\\' {
			st.lastTok = c
		}
		i++
	}
	return st
}

// closers returns the text that closes the open brackets.
func (st lexState) closers() string {
	var b strings.Builder
	for i := len(st.brackets) - 1; i >= 0; i-- {
		switch st.brackets[i] {
		case '(':
			b.WriteByte(')')
		case '[':
			b.WriteByte(']')
		case '{':
			b.WriteByte('}')
		}
	}
	return b.String()
}

// dictKeyPosition reports whether the position is at a key of the
// innermost dict literal: after its "{" or a ",".
func (st lexState) dictKeyPosition(content []byte, off int) bool {
	if len(st.brackets) == 0 || st.brackets[len(st.brackets)-1] != '{' {
		return false
	}
	// The last significant character before the key (or its string).
	end := off
	if st.inString {
		end = st.strStart - len(st.quote)
	}
	prev := scanPrefix(content, end).lastTok
	if !st.inString {
		// Skip the word being typed.
		j := wordStart(content, off)
		prev = scanPrefix(content, j).lastTok
	}
	return prev == '{' || prev == ','
}

// wordStart returns the start of the identifier that ends at off.
func wordStart(content []byte, off int) int {
	i := off
	for i > 0 && isWordByte(content[i-1]) {
		i--
	}
	return i
}

// isWordByte reports whether c may be part of an identifier (bytes of
// non-ASCII runes are treated as letters).
func isWordByte(c byte) bool {
	return c == '_' || c >= 0x80 || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// tolerant returns the analysis of the file for a request at offset
// off: the file itself if it parses, or else a version completed with
// a placeholder at the cursor. It also returns the syntax position of
// the cursor in the analyzed content, and whether it was patched.
func (a *analysis) tolerant(off int) (*analysis, syntax.Position, bool) {
	pos := func(content []byte, off int) syntax.Position {
		mm := newMapper(content, true)
		line, col := mm.syntaxPos(off)
		name := a.name
		return syntax.MakePosition(&name, line, col)
	}
	if a.file() != nil && !a.repaired {
		return a, pos(a.content, off), false
	}
	st := scanPrefix(a.content, off)
	if st.inComment {
		return a, pos(a.content, off), false
	}
	prefix := a.content[:off]
	var mid string
	if st.inString {
		mid = placeholder + st.quote
		if st.dictKeyPosition(a.content, off) {
			mid += ": None"
		}
	} else {
		mid = placeholder
		if st.dictKeyPosition(a.content, off) {
			mid += ": None"
		}
	}
	nextLine := len(a.content)
	if i := bytes.IndexByte(a.content[off:], '\n'); i >= 0 {
		nextLine = off + i + 1
	}
	variants := [][]byte{
		join(prefix, mid, st.closers(), "\n", string(a.content[nextLine:])),
		join(prefix, mid, st.closers(), "\n"),
	}
	if !st.inString && !st.dictKeyPosition(a.content, off) {
		// Keep the rest of the line (e.g. auto-closed brackets).
		variants = append([][]byte{join(prefix, placeholder, string(a.content[off:]))}, variants...)
	}
	for _, v := range variants {
		b, err := a.snap.analyzeContent(a.name, v)
		if err == nil && b.file() != nil {
			return b, pos(v, off), true
		}
	}
	// The file has a syntax error elsewhere: repair the other
	// statements of the first variant.
	_, pkg := a.snap.Package(a.name)
	good := a.snap.session.goodContent(a.name)
	if v := repair(a.name, variants[0], good, off, pkg.Options()); v != nil {
		b, err := a.snap.analyzeContent(a.name, v)
		if err == nil && b.file() != nil {
			return b, pos(v, off), true
		}
	}
	return a, pos(a.content, off), false
}

func join(prefix []byte, parts ...string) []byte {
	n := len(prefix)
	for _, p := range parts {
		n += len(p)
	}
	out := make([]byte, 0, n)
	out = append(out, prefix...)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
