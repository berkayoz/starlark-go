// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"go.starlark.net/internal/ide"
	"go.starlark.net/lsp/protocol"
)

// genRecords returns an interface file of n records, each with a
// companion dict shape, that refer to each other, and a literal type
// with 300 members.
func genRecords(n int) string {
	var b strings.Builder
	b.WriteString("\"\"\"Generated records.\"\"\"\n\n")
	b.WriteString("type Name = Literal[")
	for i := 0; i < 300; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q", fmt.Sprintf("name%03d", i))
	}
	b.WriteString("]\n\n")
	for i := 0; i < n; i++ {
		next := (i + 1) % n
		fmt.Fprintf(&b, `class R%[1]d(Mapping[str, Any]):
    """R%[1]d is record number %[1]d."""

    name: Required[Name]
    """The name."""

    count: int | None

    items: list[R%[2]d] | None

    @property
    def child(self) -> R%[2]d | None:
        """The child."""
    @child.setter
    def child(self, value: R%[2]d | R%[2]dDict | None) -> None: ...

class R%[1]dDict(TypedDict, total=False):
    name: Required[Name]
    count: int | None
    items: list[R%[2]d | R%[2]dDict]
    child: R%[2]d | R%[2]dDict | None

`, i, next)
	}
	return b.String()
}

func TestScale(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	dir := tempDir(t)
	const n = 1000
	main := "load(\"//api.stari\", \"R500\")\nr = R500(name = \"name001\")\nx = r.child\nr.child = {\"name\": \"name002\", \"items\": []}\n"
	writeFiles(t, dir, []archiveFile{
		{"starlark.json", `{"version": 1, "packages": [{"root": "."}]}`},
		{"api.stari", genRecords(n)},
		{"main.star", main},
	})
	c := newClient(t, dir, clientOptions{})
	name := filepath.Join(dir, "main.star")
	start := time.Now()
	c.open(name, main)
	c.waitDiagnostics(name, 0)
	t.Logf("cold: %v", time.Since(start))

	doc := map[string]any{"uri": ide.PathToURI(name)}
	measure := func(what string, f func()) {
		f() // warm up
		var times []time.Duration
		for i := 0; i < 10; i++ {
			start := time.Now()
			f()
			times = append(times, time.Since(start))
		}
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		median := times[len(times)/2]
		t.Logf("%s: median %v", what, median)
		if median > 100*time.Millisecond && !raceEnabled {
			t.Errorf("%s takes %v, want well under 100ms", what, median)
		}
	}
	measure("field completion", func() {
		var list protocol.CompletionList
		c.call(protocol.MethodTextDocumentCompletion, map[string]any{"textDocument": doc, "position": protocol.Position{Line: 2, Character: 6}}, &list)
		if !hasLabel(list.Items, "child") {
			t.Fatalf("no completion child")
		}
	})
	measure("dict key completion", func() {
		var list protocol.CompletionList
		c.call(protocol.MethodTextDocumentCompletion, map[string]any{"textDocument": doc, "position": protocol.Position{Line: 3, Character: 12}}, &list)
		if !hasLabel(list.Items, "count") {
			t.Fatalf("no completion count")
		}
	})
	measure("literal completion", func() {
		var list protocol.CompletionList
		c.call(protocol.MethodTextDocumentCompletion, map[string]any{"textDocument": doc, "position": protocol.Position{Line: 1, Character: 17}}, &list)
		if !hasLabel(list.Items, "name299") {
			t.Fatalf("no completion name299")
		}
	})
	measure("hover", func() {
		var h protocol.Hover
		c.call(protocol.MethodTextDocumentHover, map[string]any{"textDocument": doc, "position": protocol.Position{Line: 2, Character: 7}}, &h)
		if mc, _ := h.Contents.Value.(protocol.MarkupContent); !strings.Contains(mc.Value, "The child.") {
			t.Fatalf("hover: %v", h.Contents.Value)
		}
	})
	measure("completion after an edit", func() {
		c.change(name, 2, main+"y = r.")
		var list protocol.CompletionList
		c.call(protocol.MethodTextDocumentCompletion, map[string]any{"textDocument": doc, "position": protocol.Position{Line: 4, Character: 6}}, &list)
		if !hasLabel(list.Items, "items") {
			t.Fatalf("no completion items")
		}
	})
}

func hasLabel(items []protocol.CompletionItem, label string) bool {
	for _, it := range items {
		if it.Label == label {
			return true
		}
	}
	return false
}
