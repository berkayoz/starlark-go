// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

import (
	"sort"
	"unicode/utf8"

	"go.starlark.net/syntax"
)

// A Mapper converts between the positions of a file's content: byte
// offsets, LSP positions (line and character, in UTF-8 or UTF-16
// code units, as negotiated), and syntax positions (1-based line and
// rune column).
type Mapper struct {
	content []byte
	lines   []int // byte offset of the start of each line
	utf8    bool  // LSP characters are UTF-8 bytes (else UTF-16 code units)
}

// NewMapper returns a mapper of the content. If utf8 is set, LSP
// characters are UTF-8 bytes; otherwise they are UTF-16 code units.
func NewMapper(content []byte, utf8 bool) *Mapper {
	lines := []int{0}
	for i, b := range content {
		if b == '\n' {
			lines = append(lines, i+1)
		}
	}
	return &Mapper{content: content, lines: lines, utf8: utf8}
}

// lineEnd returns the offset of the end of line i (0-based),
// excluding the newline (and a preceding carriage return).
func (m *Mapper) lineEnd(i int) int {
	end := len(m.content)
	if i+1 < len(m.lines) {
		end = m.lines[i+1] - 1
	}
	if end > m.lines[i] && m.content[end-1] == '\r' {
		end--
	}
	return end
}

// Offset returns the byte offset of an LSP position, clamped to the
// content.
func (m *Mapper) Offset(line, char uint32) int {
	if int(line) >= len(m.lines) {
		return len(m.content)
	}
	start, end := m.lines[line], m.lineEnd(int(line))
	if m.utf8 {
		off := start + int(char)
		if off > end {
			off = end
		}
		return off
	}
	units := uint32(0)
	off := start
	for off < end && units < char {
		r, size := utf8.DecodeRune(m.content[off:])
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
		off += size
	}
	return off
}

// position returns the LSP position of a byte offset.
func (m *Mapper) position(off int) (line, char uint32) {
	if off > len(m.content) {
		off = len(m.content)
	}
	if off < 0 {
		off = 0
	}
	i := sort.Search(len(m.lines), func(i int) bool { return m.lines[i] > off }) - 1
	start := m.lines[i]
	if m.utf8 {
		return uint32(i), uint32(off - start)
	}
	units := 0
	for p := start; p < off; {
		r, size := utf8.DecodeRune(m.content[p:])
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
		p += size
	}
	return uint32(i), uint32(units)
}

// syntaxOffset returns the byte offset of a syntax position (1-based
// line and rune column) in the content, or -1 if invalid.
func (m *Mapper) syntaxOffset(p syntax.Position) int {
	if p.Line < 1 || int(p.Line) > len(m.lines) {
		if int(p.Line) == len(m.lines)+1 && p.Col <= 1 {
			return len(m.content)
		}
		return -1
	}
	off := m.lines[p.Line-1]
	end := m.lineEnd(int(p.Line - 1))
	for col := int32(1); col < p.Col && off < end; col++ {
		_, size := utf8.DecodeRune(m.content[off:])
		off += size
	}
	return off
}

// syntaxPos returns the syntax line and column of a byte offset.
func (m *Mapper) syntaxPos(off int) (line, col int32) {
	if off > len(m.content) {
		off = len(m.content)
	}
	i := sort.Search(len(m.lines), func(i int) bool { return m.lines[i] > off }) - 1
	return int32(i + 1), int32(utf8.RuneCount(m.content[m.lines[i]:off]) + 1)
}
