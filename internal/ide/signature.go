// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ide

import (
	"context"
	"strings"
	"unicode/utf16"

	"go.starlark.net/internal/session"
	"go.starlark.net/lsp/protocol"
	"go.starlark.net/syntax"
	"go.starlark.net/types"
)

// SignatureHelp returns the signature of the call at the position.
func SignatureHelp(ctx context.Context, snap *session.Snapshot, opts Options, p *protocol.SignatureHelpParams) (*protocol.SignatureHelp, error) {
	a, m, err := open(snap, p.TextDocument.URI, opts.UTF8)
	if err != nil {
		return nil, nil
	}
	off := m.Offset(p.Position.Line, p.Position.Character)
	if st := scanPrefix(a.content, off); st.inComment {
		return nil, nil
	}
	b, cur, _ := a.tolerant(off)
	if b.file() == nil {
		return nil, nil
	}
	path := pathAt(b.file(), cur)
	call, argIndex := enclosingCallArg(path, cur)
	if call == nil {
		return nil, nil
	}
	callee := b.typeOf(call.Fn)
	c := callableOf(callee)
	if c == nil {
		return nil, nil
	}
	name := "f"
	switch fn := unparen(call.Fn).(type) {
	case *syntax.Ident:
		name = fn.Name
	case *syntax.DotExpr:
		name = fn.Name.Name
	}

	ps := params(a.pr(), c)
	label := name + "(" + strings.Join(ps, ", ") + ") -> " + typeString(a.pr(), c.ResultType())
	var infos []protocol.ParameterInformation
	// Parameter labels as [start, end) offsets into the label, in
	// UTF-16 code units, as LSP requires for offsets.
	offset := utf16Len(name + "(")
	paramNames := c.ParamNames()
	index := make(map[string]int) // parameter name => index in infos
	for _, ptext := range ps {
		start := offset
		end := start + utf16Len(ptext)
		offset = end + utf16Len(", ")
		if ptext == "/" || ptext == "*" {
			// Separators are not parameters, but they occupy
			// positions in the list; give them an entry so
			// that indices stay aligned.
			infos = append(infos, protocol.ParameterInformation{Label: protocol.Or_string_uint32Arr2{Value: [2]uint32{uint32(start), uint32(end)}}})
			continue
		}
		pname := strings.TrimLeft(strings.SplitN(ptext, ":", 2)[0], "*")
		pname = strings.TrimSpace(strings.SplitN(pname, "=", 2)[0])
		info := protocol.ParameterInformation{Label: protocol.Or_string_uint32Arr2{Value: [2]uint32{uint32(start), uint32(end)}}}
		if doc := b.callParamDoc(call, callee, c, pname); doc != "" {
			info.Documentation = protocol.Or_string_MarkupContent{Value: markup(opts.Markdown, docText(doc))}
		}
		index[pname] = len(infos)
		infos = append(infos, info)
	}

	// The active parameter.
	active := -1
	if argIndex < len(call.Args) {
		if id, _ := argName(call.Args[argIndex]); id != nil && id.Name != placeholder {
			if i, ok := index[id.Name]; ok {
				active = i
			} else if c.KwargsType() != nil {
				active = index["kwargs"]
			}
		}
	}
	if active < 0 && argIndex > 0 && isPlaceholderArg(call, argIndex) {
		// An argument being typed after named arguments: the first
		// parameter not yet given.
		given := make(map[string]bool)
		npos := 0
		for i := 0; i < argIndex && i < len(call.Args); i++ {
			if id, _ := argName(call.Args[i]); id != nil {
				given[id.Name] = true
			} else {
				npos++
			}
		}
		if len(given) > 0 {
			for i := npos; i < c.NumNonResidualParams(); i++ {
				if !given[paramNames[i]] {
					active = index[paramNames[i]]
					break
				}
			}
		}
	}
	if active < 0 {
		// A positional argument: count the positional arguments before it.
		npos := 0
		for i := 0; i < argIndex && i < len(call.Args); i++ {
			if id, _ := argName(call.Args[i]); id == nil {
				if u, ok := call.Args[i].(*syntax.UnaryExpr); !ok || u.Op != syntax.STAR && u.Op != syntax.STARSTAR {
					npos++
				}
			}
		}
		if npos < c.NumPositionalParams() && npos < len(paramNames) {
			active = index[paramNames[npos]]
		} else if c.VarargsType() != nil {
			active = index["args"]
		} else {
			active = len(infos) // none
		}
	}
	sig := protocol.SignatureInformation{
		Label:      label,
		Parameters: infos,
	}
	if doc := docOf(callee); doc != "" {
		sig.Documentation = protocol.Or_string_MarkupContent{Value: markup(opts.Markdown, docText(doc))}
	} else if cl, ok := callee.(*types.ClassType); ok {
		sig.Documentation = protocol.Or_string_MarkupContent{Value: markup(opts.Markdown, docText(cl.Doc()))}
	}
	ap := uint32(active)
	return &protocol.SignatureHelp{
		Signatures:      []protocol.SignatureInformation{sig},
		ActiveSignature: 0,
		ActiveParameter: &ap,
	}, nil
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// isPlaceholderArg reports whether the argument at index i of a call
// is absent or the placeholder of an incomplete argument.
func isPlaceholderArg(call *syntax.CallExpr, i int) bool {
	if i >= len(call.Args) {
		return true
	}
	id, ok := call.Args[i].(*syntax.Ident)
	return ok && strings.HasPrefix(id.Name, placeholder)
}
