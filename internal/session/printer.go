// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package session

import (
	"go.starlark.net/resolve"
	"go.starlark.net/types"
	"go.starlark.net/types/iface"
)

// maxUnion is the number of elements of a union shown in hovers and
// completion details.
const maxUnion = 12

// Printer returns the type printer of a module (which may be nil),
// computed once per module: it names the unions that are type aliases
// visible from the module, preferring its own names (global, or
// loaded), then those of its environment, then those exported by the
// modules it depends on.
func (s *Snapshot) Printer(m *iface.Module) *types.Printer { return s.session.printer(m) }

func (s *Session) printer(m *iface.Module) *types.Printer {
	if m == nil {
		return &types.Printer{MaxUnion: maxUnion}
	}
	s.infoMu.Lock()
	p := s.printers[m]
	s.infoMu.Unlock()
	if p != nil {
		return p
	}
	aliases := make(map[types.Type]string)
	add := func(name string, c types.Constructor) {
		if t, ok := types.AliasType(c); ok {
			if _, dup := aliases[t]; !dup {
				aliases[t] = name
			}
		}
	}
	if rm, ok := fileModule(m); ok && m.Table != nil {
		for _, bs := range [][]*resolve.Binding{rm.Globals, rm.Locals} {
			for _, b := range bs {
				if b.First != nil {
					add(b.First.Name, m.Table.Constructor(b))
				}
			}
		}
	}
	for _, name := range m.Env.Names() {
		add(name, m.Env.TypeConstructor(resolve.Predeclared, name))
	}
	seen := map[*iface.Module]bool{m: true}
	queue := []*iface.Module{m}
	if em, ok := m.Env.Predeclared().(*iface.Module); ok {
		queue = append(queue, em)
	}
	for len(queue) > 0 {
		dep := queue[0]
		queue = queue[1:]
		if dep != m {
			for _, name := range dep.Exports() {
				add(name, dep.ExportConstructor(name))
			}
		}
		for _, l := range dep.Loads {
			if l.Module != nil && !seen[l.Module] {
				seen[l.Module] = true
				queue = append(queue, l.Module)
			}
		}
	}
	p = &types.Printer{Aliases: aliases, MaxUnion: maxUnion}
	s.infoMu.Lock()
	if prev := s.printers[m]; prev != nil {
		p = prev
	} else {
		s.printers[m] = p
	}
	s.infoMu.Unlock()
	return p
}

func fileModule(m *iface.Module) (*resolve.Module, bool) {
	if m.File == nil {
		return nil, false
	}
	rm, ok := m.File.Module.(*resolve.Module)
	return rm, ok
}
