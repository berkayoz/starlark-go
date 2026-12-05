// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package session

// Analysis of files with syntax errors.
//
// The parser does not recover from errors: a file with one syntax
// error has no syntax tree, so hover, definition, and references
// would find nothing anywhere in it. To keep them working, a snapshot
// analyzes a repaired version of the file instead, in which
// the top-level statements that do not parse are blanked out: each of
// their characters other than line breaks is replaced by a space.
// The rest of the file keeps its current text at the same offsets, so
// positions need no mapping between the two versions.
//
// The statements to blank are found from the parse errors, and,
// first, from the lines changed since the last version of the file
// that parsed: while typing, the error is usually where the edit is,
// though the parser may report it later (after an unclosed bracket,
// for example).
//
// Diagnostics are computed from the file itself, not its repaired
// version: only the syntax error is reported.

import (
	"bytes"
	"errors"

	"go.starlark.net/syntax"
)

// maxRepairParses bounds the number of parses of a repair.
const maxRepairParses = 32

// A chunk is a top-level statement: a range of lines.
type chunk struct{ start, end int } // byte offsets: [start, end)

// chunks splits content into top-level statements: each starts at a
// line beginning with a character other than a space, a comment, or
// a closing bracket, outside triple-quoted strings. Lines that
// continue a statement at column 0 (else:, elif, a closing bracket)
// belong to the previous chunk.
func chunks(content []byte) []chunk {
	var out []chunk
	inTriple := "" // the open triple quote, if any
	off := 0
	for off < len(content) {
		end := len(content)
		if i := bytes.IndexByte(content[off:], '\n'); i >= 0 {
			end = off + i + 1
		}
		line := content[off:end]
		if inTriple == "" && startsChunk(line) || len(out) == 0 {
			out = append(out, chunk{off, end})
		} else {
			out[len(out)-1].end = end
		}
		inTriple = scanTriple(line, inTriple)
		off = end
	}
	return out
}

// startsChunk reports whether a line starts a top-level statement.
func startsChunk(line []byte) bool {
	if len(line) == 0 {
		return false
	}
	switch line[0] {
	case ' ', '\t', '\r', '\n', '#', ')', ']', '}':
		return false
	}
	for _, kw := range []string{"else", "elif"} {
		if bytes.HasPrefix(line, []byte(kw)) && (len(line) == len(kw) || !isWordByte(line[len(kw)])) {
			return false
		}
	}
	return true
}

// scanTriple returns the open triple quote at the end of line, given
// the one open at its start.
func scanTriple(line []byte, open string) string {
	for i := 0; i < len(line); i++ {
		if open != "" {
			if line[i] == '\\' {
				i++
				continue
			}
			if bytes.HasPrefix(line[i:], []byte(open)) {
				i += 2
				open = ""
			}
			continue
		}
		switch c := line[i]; c {
		case '#':
			return ""
		case '"', '\'':
			if q := string([]byte{c, c, c}); bytes.HasPrefix(line[i:], []byte(q)) {
				open = q
				i += 2
				continue
			}
			// Skip a single-quoted string.
			for i++; i < len(line) && line[i] != c && line[i] != '\n'; i++ {
				if line[i] == '\\' {
					i++
				}
			}
		}
	}
	return open
}

// Repair returns a version of content, the contents of the named
// file (perhaps edited), that parses with the options of the file's
// package, in which the top-level statements that do not are blanked
// out, or nil if there is none within the parse budget. The statement
// containing offset keep (if keep >= 0) is never blanked. The
// statements that differ from the last contents of the open file that
// parsed are tried first.
func (s *Snapshot) Repair(name string, content []byte, keep int) []byte {
	_, pkg := s.Package(name)
	return s.repairWith(name, content, keep, pkg.Options())
}

// repairWith is like Repair, with the specified file options.
func (s *Snapshot) repairWith(name string, content []byte, keep int, opts *syntax.FileOptions) []byte {
	return repair(name, content, s.session.goodContent(name), keep, opts)
}

// repair returns a version of content that parses with opts, in which
// the top-level statements that do not are blanked out, or nil if
// there is none within the parse budget. The statement containing
// offset keep (if keep >= 0) is never blanked. If lastGood is
// non-nil, the statements that differ from it are tried first.
func repair(name string, content, lastGood []byte, keep int, opts *syntax.FileOptions) []byte {
	cs := chunks(content)
	if len(cs) == 0 {
		return nil
	}
	blank := make([]bool, len(cs))
	keepChunk := -1
	if keep >= 0 {
		keepChunk = chunkAt(cs, keep)
	}
	parses := 0
	parse := func() (ok bool, errLine int) {
		parses++
		v := blanked(content, cs, blank)
		_, err := opts.Parse(name, v, 0)
		if err == nil {
			return true, 0
		}
		var serr syntax.Error
		if errors.As(err, &serr) {
			return false, int(serr.Pos.Line)
		}
		return false, -1
	}
	// First, blank the statements changed since the last good version.
	if lastGood != nil {
		changed := changedChunks(content, lastGood, cs)
		any := false
		for i := range cs {
			if changed[i] && i != keepChunk {
				blank[i] = true
				any = true
			}
		}
		if any {
			if ok, _ := parse(); ok {
				return blanked(content, cs, blank)
			}
		}
	}
	// Then, blank the statement of each error, or the one before it if
	// the error is at the start of a statement (after an unclosed
	// bracket, say) and blanking that one moves the error further.
	ok, line := parse()
	if ok {
		return content
	}
	for !ok && parses < maxRepairParses {
		if line < 1 {
			return nil
		}
		off := lineOffset(content, line)
		if off < 0 || off >= len(content) {
			off = len(content)
		}
		i := chunkAt(cs, max(off-1, 0))
		if off < len(content) {
			i = chunkAt(cs, off)
		}
		var cands []int
		if off < len(content) && cs[i].start == off && i > 0 {
			cands = append(cands, i-1)
		}
		cands = append(cands, i)
		for c := i - 1; c >= 0; c-- {
			cands = append(cands, c) // nearest earlier statements
		}
		progress := false
		for _, c := range cands {
			if blank[c] || c == keepChunk {
				continue
			}
			blank[c] = true
			ok2, line2 := parse()
			if ok2 || line2 > line {
				ok, line, progress = ok2, line2, true
				break
			}
			blank[c] = false
			if parses >= maxRepairParses {
				return nil
			}
		}
		if !progress {
			return nil
		}
	}
	if ok {
		return blanked(content, cs, blank)
	}
	return nil
}

// chunkAt returns the index of the chunk containing offset off.
func chunkAt(cs []chunk, off int) int {
	for i, c := range cs {
		if off < c.end {
			return i
		}
	}
	return len(cs) - 1
}

// lineOffset returns the offset of the start of line (1-based) of
// content, len(content) for the line after the last one, or -1.
func lineOffset(content []byte, line int) int {
	if line < 1 {
		return -1
	}
	off := 0
	for i := 1; i < line; i++ {
		j := bytes.IndexByte(content[off:], '\n')
		if j < 0 {
			if i == line-1 {
				// The line after the last one.
				return len(content)
			}
			return -1
		}
		off += j + 1
	}
	return off
}

// isWordByte reports whether c may be part of an identifier (bytes of
// non-ASCII runes are treated as letters).
func isWordByte(c byte) bool {
	return c == '_' || c >= 0x80 || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// blanked returns content with the blanked chunks replaced by spaces
// (keeping line breaks).
func blanked(content []byte, cs []chunk, blank []bool) []byte {
	out := bytes.Clone(content)
	for i, c := range cs {
		if !blank[i] {
			continue
		}
		for j := c.start; j < c.end; j++ {
			if out[j] != '\n' && out[j] != '\r' {
				out[j] = ' '
			}
		}
	}
	return out
}

// changedChunks reports which chunks of content contain lines that
// are not in the old content's corresponding position: lines outside
// the common prefix and suffix of lines.
func changedChunks(content, old []byte, cs []chunk) []bool {
	a := bytes.SplitAfter(content, []byte("\n"))
	b := bytes.SplitAfter(old, []byte("\n"))
	pre := 0
	for pre < len(a) && pre < len(b) && bytes.Equal(a[pre], b[pre]) {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && bytes.Equal(a[len(a)-1-suf], b[len(b)-1-suf]) {
		suf++
	}
	changed := make([]bool, len(cs))
	if pre == len(a) && pre == len(b) {
		return changed
	}
	// Byte range of the changed lines of content.
	start := 0
	for _, l := range a[:pre] {
		start += len(l)
	}
	end := len(content)
	for _, l := range a[len(a)-suf:] {
		end -= len(l)
	}
	for i, c := range cs {
		if c.start < end && start < c.end || start == end && c.start <= start && start < c.end {
			changed[i] = true
		}
	}
	return changed
}
