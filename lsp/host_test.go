// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Tests of host projects: discovery, driver queries (with the test
// binary as a fake driver; see package drivertest), and the features on
// their files.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/drivertest"
	"go.starlark.net/internal/ide"
	"go.starlark.net/internal/session"
	"go.starlark.net/internal/workspace"
	"go.starlark.net/lsp/protocol"
)

// The test binary is also the fake driver of the tests, and the
// tests see no manifest of the developer's.
func TestMain(m *testing.M) { drivertest.Main(m) }

// gardenCache writes the interface files of the garden host into a
// cache directory, outside the workspace, and returns it.
func gardenCache(t *testing.T, extra string) string {
	cache := tempDir(t)
	writeFiles(t, cache, []archiveFile{
		{"plants.stari", "class Plant:\n    \"A plant.\"\n    name: str\n    height: int\n"},
		{"env.stari", "load(\"//plants.stari\", \"Plant\")\n\ndef plant(name: str) -> Plant:\n    \"Plants a plant.\"\n" + extra},
	})
	return cache
}

// gardenResponse returns the response of the garden host's driver for
// a project whose interface files are in cache.
func gardenResponse(cache string) *hostapi.Response {
	return &hostapi.Response{
		Packages: []*hostapi.Package{{
			Root:        ".",
			Labels:      map[string]string{"@garden": cache},
			Predeclared: []hostapi.Predeclared{{Files: "**/*.star", Interface: filepath.Join(cache, "env.stari")}},
		}},
		Inputs: []string{"garden.yaml", "beds/*.txt"},
	}
}

// installHost writes the manifest of a fake host into a temporary
// manifest directory and points STARLARK_HOSTS_PATH at it.
func installHost(t *testing.T, m *hostapi.Manifest) string {
	dir := tempDir(t)
	if _, err := m.Write(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STARLARK_HOSTS_PATH", dir)
	return dir
}

func (c *client) waitView(host, root string, n int) {
	c.t.Helper()
	if !c.server.waitView(host, root, n, 20*time.Second) {
		c.t.Fatalf("timed out waiting for %d queries of %s at %s", n, host, root)
	}
}

func (c *client) notifyChanged(names ...string) {
	var changes []any
	for _, name := range names {
		changes = append(changes, map[string]any{"uri": ide.PathToURI(name), "type": protocol.FileChangeTypeChanged})
	}
	c.conn.Notify(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{"changes": changes})
}

func (c *client) hoverText(name string, line, char uint32) string {
	c.t.Helper()
	var h *protocol.Hover
	c.call(protocol.MethodTextDocumentHover, map[string]any{
		"textDocument": map[string]any{"uri": ide.PathToURI(name)},
		"position":     protocol.Position{Line: line, Character: char},
	}, &h)
	if h == nil {
		return ""
	}
	mc, _ := h.Contents.Value.(protocol.MarkupContent)
	return mc.Value
}

func (c *client) messageContaining(s string) bool {
	for _, m := range c.messages {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

const gardenMain = `load("@garden//plants", "Plant")

def height(p: Plant) -> int:
    return p.height

x = plant("rose")
`

// TestHostProject checks the life of a host project: the first query,
// the features on its files and on the interface files in the host's
// cache, re-queries when inputs or the marker change, failures, and
// the driver's diagnostics.
func TestHostProject(t *testing.T) {
	installHost(t, drivertest.Manifest("garden", "garden.yaml"))
	root := tempDir(t)
	cache := gardenCache(t, "")
	writeFiles(t, root, []archiveFile{
		{"garden.yaml", "beds: 3\n"},
		{"beds/a.txt", "rose\n"},
		{"main.star", gardenMain},
	})
	drivertest.WriteControl(t, root, &drivertest.Control{Response: gardenResponse(cache)})
	c := newClient(t, root, clientOptions{})
	main := filepath.Join(root, "main.star")
	c.open(main, gardenMain)
	c.waitView("garden", root, 1)
	c.waitDiagnostics(main, 0)
	if n := drivertest.Starts(root); n != 1 {
		t.Errorf("driver ran %d times, want 1", n)
	}

	// Features: hover on a predeclared name and a field from the
	// cache, completion, and definition into the cache.
	if h := c.hoverText(main, 5, 5); !strings.Contains(h, "def plant(name: str) -> Plant") || !strings.Contains(h, "Plants a plant.") {
		t.Errorf("hover of plant = %q", h)
	}
	if h := c.hoverText(main, 3, 14); !strings.Contains(h, "height: int") {
		t.Errorf("hover of p.height = %q", h)
	}
	var list protocol.CompletionList
	c.call(protocol.MethodTextDocumentCompletion, map[string]any{
		"textDocument": map[string]any{"uri": ide.PathToURI(main)},
		"position":     protocol.Position{Line: 3, Character: 13},
	}, &list)
	var labels []string
	for _, item := range list.Items {
		labels = append(labels, item.Label)
	}
	if !slices.Contains(labels, "height") || !slices.Contains(labels, "name") {
		t.Errorf("completion after p. = %v", labels)
	}
	var locs []protocol.Location
	c.call(protocol.MethodTextDocumentDefinition, map[string]any{
		"textDocument": map[string]any{"uri": ide.PathToURI(main)},
		"position":     protocol.Position{Line: 2, Character: 14},
	}, &locs)
	plants := filepath.Join(cache, "plants.stari")
	if len(locs) != 1 || ide.URIToPath(locs[0].URI) != plants {
		t.Fatalf("definition of Plant = %v", locs)
	}
	// The interface file in the cache belongs to the host project:
	// its "//" labels resolve in the cache.
	env := filepath.Join(cache, "env.stari")
	data, _ := os.ReadFile(env)
	c.open(env, string(data))
	c.waitDiagnostics(env, 0)
	if p, _ := c.server.session.Snapshot().Project(env); p.Kind != workspace.KindHost {
		t.Errorf("project of %s = %s", env, p.Key)
	}
	c.conn.Notify(protocol.MethodTextDocumentDidClose, map[string]any{"textDocument": map[string]any{"uri": ide.PathToURI(env)}})

	// A change to an input: the driver runs again, and what was read
	// from disk (the regenerated interface files) is read again.
	c.change(main, 2, gardenMain+"weed()\n")
	c.waitDiagnostics(main, 1)
	writeFiles(t, cache, []archiveFile{{"env.stari", string(data) + "\ndef weed() -> None: ...\n"}})
	writeFiles(t, root, []archiveFile{{"beds/a.txt", "rose\nweed\n"}})
	c.notifyChanged(filepath.Join(root, "beds", "a.txt"))
	c.waitView("garden", root, 2)
	c.waitDiagnostics(main, 0)

	// A file that matches no input does not.
	writeFiles(t, root, []archiveFile{{"beds/notes.md", "x"}})
	c.notifyChanged(filepath.Join(root, "beds", "notes.md"))

	// A change to the marker, with a failing driver: the last good
	// description is kept, and the error is a diagnostic of the
	// marker, which is not open, and a message.
	marker := filepath.Join(root, "garden.yaml")
	drivertest.WriteControl(t, root, &drivertest.Control{Fail: "garden.yaml:1: beds must be a list"})
	c.notifyChanged(marker)
	c.waitView("garden", root, 3)
	diags := c.waitDiagnostics(marker, 1)
	if msg := diags[0].Message; !strings.Contains(msg, "host garden: driver") || !strings.Contains(msg, "garden.yaml:1: beds must be a list") ||
		diags[0].Severity != protocol.DiagnosticSeverityError {
		t.Errorf("marker diagnostic = %+v", diags[0])
	}
	c.waitFor("failure message", func() bool { return c.messageContaining("beds must be a list") })
	if h := c.hoverText(main, 5, 5); !strings.Contains(h, "-> Plant") {
		t.Errorf("after a failure, hover of plant = %q", h)
	}
	c.waitDiagnostics(main, 0)

	// Recovery, with diagnostics of the driver on a file that is not
	// open: the failure is cleared.
	resp := gardenResponse(cache)
	resp.Diagnostics = []hostapi.Diagnostic{
		{File: "beds/a.txt", Line: 2, Col: 1, Message: "weeds are not plants"},
		{Severity: "warning", Message: "beds is deprecated"},
	}
	drivertest.WriteControl(t, root, &drivertest.Control{Response: resp})
	c.notifyChanged(marker)
	c.waitView("garden", root, 4)
	diags = c.waitDiagnostics(filepath.Join(root, "beds", "a.txt"), 1)
	if d := diags[0]; d.Message != "weeds are not plants" || d.Source != "garden" || d.Range.Start.Line != 1 || d.Range.End.Character != 4 {
		t.Errorf("driver diagnostic = %+v", d)
	}
	c.waitFor("the driver's diagnostic of the marker", func() bool {
		d := c.diags[marker]
		return len(d) == 1 && d[0].Message == "beds is deprecated"
	})
	diags = c.waitDiagnostics(marker, 1)
	if d := diags[0]; d.Severity != protocol.DiagnosticSeverityWarning || d.Source != "garden" {
		t.Errorf("driver diagnostic on the marker = %+v", d)
	}
	// The next response replaces them.
	drivertest.WriteControl(t, root, &drivertest.Control{Response: gardenResponse(cache)})
	c.notifyChanged(marker)
	c.waitView("garden", root, 5)
	c.waitDiagnostics(filepath.Join(root, "beds", "a.txt"), 0)
	c.waitDiagnostics(marker, 0)
	if n := drivertest.Starts(root); n != 5 {
		t.Errorf("driver ran %d times, want 5", n)
	}

	// Removing the marker ends the project, and its view; creating it
	// again starts a new one.
	if err := os.Rename(marker, marker+".old"); err != nil {
		t.Fatal(err)
	}
	c.conn.Notify(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
		"changes": []any{map[string]any{"uri": ide.PathToURI(marker), "type": protocol.FileChangeTypeDeleted}},
	})
	c.waitDiagnostics(main, 4) // no project: @garden, Plant, plant and weed are unknown
	deadline := time.Now().Add(20 * time.Second)
	for {
		c.server.vmu.Lock()
		v := c.server.views[session.ViewKey{Host: "garden", Root: root}]
		c.server.vmu.Unlock()
		if v == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the view to be dropped")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := os.Rename(marker+".old", marker); err != nil {
		t.Fatal(err)
	}
	c.conn.Notify(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
		"changes": []any{map[string]any{"uri": ide.PathToURI(marker), "type": protocol.FileChangeTypeCreated}},
	})
	c.waitView("garden", root, 1)
	c.waitDiagnostics(main, 0)
	if n := drivertest.Starts(root); n != 6 {
		t.Errorf("driver ran %d times, want 6", n)
	}
}

// TestHostPolling checks that, without file watchers, the server
// notices changes to a host's inputs and driver by their states on
// disk, when a file is saved.
func TestHostPolling(t *testing.T) {
	installHost(t, drivertest.Manifest("garden", "garden.yaml"))
	root := tempDir(t)
	cache := gardenCache(t, "")
	writeFiles(t, root, []archiveFile{
		{"garden.yaml", "beds: 3\n"},
		{"beds/a.txt", "rose\n"},
		{"main.star", gardenMain + "weed()\n"},
	})
	drivertest.WriteControl(t, root, &drivertest.Control{Response: gardenResponse(cache)})
	c := newClient(t, root, clientOptions{})
	main := filepath.Join(root, "main.star")
	c.open(main, gardenMain+"weed()\n")
	c.waitView("garden", root, 1)
	c.waitDiagnostics(main, 1)

	data, _ := os.ReadFile(filepath.Join(cache, "env.stari"))
	writeFiles(t, cache, []archiveFile{{"env.stari", string(data) + "\ndef weed() -> None: ...\n"}})
	// A change to a file matching the inputs.
	writeFiles(t, root, []archiveFile{{"beds/a.txt", "rose\nweed\n"}})
	c.conn.Notify(protocol.MethodTextDocumentDidSave, map[string]any{"textDocument": map[string]any{"uri": ide.PathToURI(main)}})
	c.waitView("garden", root, 2)
	c.waitDiagnostics(main, 0)
}

// TestHostVersionMismatch checks the message of a driver that writes
// interface files of a version the server cannot read.
func TestHostVersionMismatch(t *testing.T) {
	installHost(t, drivertest.Manifest("garden", "garden.yaml"))
	root := tempDir(t)
	writeFiles(t, root, []archiveFile{{"garden.yaml", ""}, {"main.star", "x = 1\n"}})
	resp := gardenResponse(tempDir(t))
	resp.InterfaceVersion = 2
	drivertest.WriteControl(t, root, &drivertest.Control{Response: resp})
	c := newClient(t, root, clientOptions{})
	main := filepath.Join(root, "main.star")
	c.open(main, "x = 1\n")
	c.waitView("garden", root, 1)
	diags := c.waitDiagnostics(filepath.Join(root, "garden.yaml"), 1)
	want := "host garden writes interface version 2; this starlark-lsp reads [1]; upgrade starlark-lsp"
	if diags[0].Message != want {
		t.Errorf("got %q, want %q", diags[0].Message, want)
	}
	// With no description, the file has the default project.
	c.waitDiagnostics(main, 0)
}

// TestHostDiscovery checks which project applies to a file: a static
// description and a marker in the same directory (the static one
// wins), at different levels (the nearest wins), and the markers of
// two hosts in one directory (the first host wins, with a warning).
func TestHostDiscovery(t *testing.T) {
	dir := installHost(t, drivertest.Manifest("garden", "garden.yaml"))
	if _, err := drivertest.Manifest("orchard", "orchard.yaml").Write(dir); err != nil {
		t.Fatal(err)
	}
	root := tempDir(t)
	cache := gardenCache(t, "")
	static := `{"version": 1, "packages": [{"root": "."}]}`
	writeFiles(t, root, []archiveFile{
		{"same/starlark.json", static}, {"same/garden.yaml", ""}, {"same/a.star", ""},
		{"up/garden.yaml", ""}, {"up/down/starlark.json", static}, {"up/down/a.star", ""}, {"up/b.star", ""},
		{"both/garden.yaml", ""}, {"both/orchard.yaml", ""}, {"both/c.star", ""},
	})
	for _, d := range []string{"up", "both"} {
		drivertest.WriteControl(t, filepath.Join(root, d), &drivertest.Control{Response: gardenResponse(cache)})
	}
	c := newClient(t, root, clientOptions{})
	for _, d := range []string{"up", "both"} {
		c.waitView("garden", filepath.Join(root, d), 1)
	}
	snap := c.server.session.Snapshot()
	for _, test := range []struct{ file, want string }{
		{"same/a.star", "static " + filepath.Join(root, "same", "starlark.json")},
		{"up/down/a.star", "static " + filepath.Join(root, "up", "down", "starlark.json")},
		{"up/b.star", "host " + filepath.Join(root, "up", "garden.yaml")},
		{"both/c.star", "host " + filepath.Join(root, "both", "garden.yaml")},
	} {
		p, err := snap.Project(filepath.Join(root, test.file))
		if got := p.Kind.String() + " " + p.File; err != nil || got != test.want {
			t.Errorf("project of %s = %s (%v), want %s", test.file, got, err, test.want)
		}
	}
	diags := c.waitDiagnostics(filepath.Join(root, "both", "orchard.yaml"), 1)
	if d := diags[0]; d.Severity != protocol.DiagnosticSeverityWarning || !strings.Contains(d.Message, "takes precedence over orchard.yaml (host orchard)") {
		t.Errorf("conflict diagnostic = %+v", d)
	}
	c.waitFor("conflict message", func() bool { return c.messageContaining("takes precedence") })
	c.mu.Lock()
	n := 0
	for _, m := range c.messages {
		if strings.Contains(m, "takes precedence") {
			n++
		}
	}
	c.mu.Unlock()
	if n != 1 {
		t.Errorf("conflict reported %d times", n)
	}
	// The orchard host is never queried, and neither is the static
	// project's directory.
	c.server.vmu.Lock()
	var keys []string
	for k := range c.server.views {
		keys = append(keys, k.String())
	}
	c.server.vmu.Unlock()
	slices.Sort(keys)
	if want := []string{"garden:" + filepath.Join(root, "both"), "garden:" + filepath.Join(root, "up")}; !slices.Equal(keys, want) {
		t.Errorf("views = %v, want %v", keys, want)
	}
}

// TestHostSingleFlight checks that only one query of a view runs at a
// time, and that a burst of changes makes one more query.
func TestHostSingleFlight(t *testing.T) {
	installHost(t, drivertest.Manifest("garden", "garden.yaml"))
	root := tempDir(t)
	cache := gardenCache(t, "")
	writeFiles(t, root, []archiveFile{{"garden.yaml", ""}, {"beds/a.txt", ""}, {"main.star", gardenMain}})
	drivertest.WriteControl(t, root, &drivertest.Control{Response: gardenResponse(cache)})
	c := newClient(t, root, clientOptions{serverOpts: &Options{DiagnosticDelay: 5 * time.Millisecond, HostQueryDelay: 200 * time.Millisecond}})
	main := filepath.Join(root, "main.star")
	c.open(main, gardenMain)
	c.waitView("garden", root, 1)

	drivertest.WriteControl(t, root, &drivertest.Control{Response: gardenResponse(cache), Sleep: "500ms"})
	input := filepath.Join(root, "beds", "a.txt")
	for range 10 {
		c.notifyChanged(input)
	}
	// While the second query runs, another burst.
	deadline := time.Now().Add(20 * time.Second)
	for drivertest.Starts(root) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the second query")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for range 10 {
		c.notifyChanged(input, filepath.Join(root, "garden.yaml"))
	}
	c.waitView("garden", root, 3)
	if n := drivertest.Starts(root); n != 3 {
		t.Errorf("driver ran %d times, want 3", n)
	}
	if drivertest.Overlapped(root) {
		t.Errorf("queries overlapped: %v", drivertest.Log(root))
	}
}

// TestHostShutdown checks that stopping the server kills a running
// driver, and does not wait for it to finish.
func TestHostShutdown(t *testing.T) {
	installHost(t, drivertest.Manifest("garden", "garden.yaml"))
	root := tempDir(t)
	writeFiles(t, root, []archiveFile{{"garden.yaml", ""}, {"main.star", "x = 1\n"}})
	drivertest.WriteControl(t, root, &drivertest.Control{Response: gardenResponse(tempDir(t)), Sleep: "1m"})
	c := newClient(t, root, clientOptions{progress: true})
	c.open(filepath.Join(root, "main.star"), "x = 1\n")
	deadline := time.Now().Add(20 * time.Second)
	for drivertest.Starts(root) < 1 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the driver")
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.waitFor("progress", func() bool { return slices.Contains(c.progress, "begin:Querying garden") })
	start := time.Now()
	if !c.close() {
		t.Fatal("the server did not stop")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("stopping took %v", d)
	}
	// The server waited for the query, which killed the driver.
	c.server.vmu.Lock()
	for _, v := range c.server.views {
		if v.running {
			t.Errorf("view %s is still running", v.key)
		}
	}
	c.server.vmu.Unlock()
	for _, pid := range drivertest.PIDs(root) {
		if drivertest.Alive(pid) {
			t.Errorf("driver %d is still running", pid)
		}
	}
}

// TestExplicitHosts checks the hosts given by the client: in the
// initialization options, and in the starlark.hosts setting, which
// may change; and that invalid ones are reported.
func TestExplicitHosts(t *testing.T) {
	root := tempDir(t)
	cache := gardenCache(t, "")
	writeFiles(t, root, []archiveFile{
		{"g/garden.yaml", ""}, {"g/main.star", gardenMain},
		{"o/orchard.yaml", ""}, {"o/main.star", gardenMain},
	})
	for _, d := range []string{"g", "o"} {
		drivertest.WriteControl(t, filepath.Join(root, d), &drivertest.Control{Response: gardenResponse(cache)})
	}
	asJSON := func(v any) any {
		data, _ := json.Marshal(v)
		var x any
		json.Unmarshal(data, &x)
		return x
	}
	c := newClient(t, root, clientOptions{initOpts: map[string]any{"hosts": []any{
		asJSON(drivertest.Manifest("garden", "garden.yaml")),
		map[string]any{"version": 1, "name": "Bad Name", "markers": []string{"x"}, "command": []string{"x"}},
	}}})
	gmain := filepath.Join(root, "g", "main.star")
	c.open(gmain, gardenMain)
	c.waitView("garden", filepath.Join(root, "g"), 1)
	c.waitDiagnostics(gmain, 0)
	c.waitFor("invalid host message", func() bool { return c.messageContaining(`initializationOptions.hosts[1]: invalid name "Bad Name"`) })

	// The orchard host, added in the settings.
	omain := filepath.Join(root, "o", "main.star")
	c.open(omain, gardenMain)
	c.waitDiagnostics(omain, 3) // no project: @garden, Plant and plant are unknown
	c.mu.Lock()
	c.config["hosts"] = []any{asJSON(drivertest.Manifest("orchard", "orchard.yaml"))}
	c.mu.Unlock()
	c.conn.Notify(protocol.MethodWorkspaceDidChangeConfiguration, map[string]any{"settings": nil})
	c.waitView("orchard", filepath.Join(root, "o"), 1)
	c.waitDiagnostics(omain, 0)
}

// TestManifestReload checks that a manifest installed while the server
// runs is used.
func TestManifestReload(t *testing.T) {
	dir := tempDir(t)
	t.Setenv("STARLARK_HOSTS_PATH", dir)
	root := tempDir(t)
	cache := gardenCache(t, "")
	writeFiles(t, root, []archiveFile{{"garden.yaml", ""}, {"main.star", gardenMain}})
	drivertest.WriteControl(t, root, &drivertest.Control{Response: gardenResponse(cache)})
	c := newClient(t, root, clientOptions{watch: true})
	main := filepath.Join(root, "main.star")
	c.open(main, gardenMain)
	c.waitDiagnostics(main, 3)
	c.waitFor("watchers", func() bool { return len(c.registered) > 0 })
	c.mu.Lock()
	data, _ := json.Marshal(c.registered[len(c.registered)-1].RegisterOptions)
	c.mu.Unlock()
	if !strings.Contains(string(data), string(ide.PathToURI(dir))) {
		t.Errorf("watchers %s do not include the manifest directory", data)
	}

	name, err := drivertest.Manifest("garden", "garden.yaml").Write(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.conn.Notify(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
		"changes": []any{map[string]any{"uri": ide.PathToURI(name), "type": protocol.FileChangeTypeCreated}},
	})
	c.waitView("garden", root, 1)
	c.waitDiagnostics(main, 0)
	// The marker is now watched.
	c.waitFor("marker watcher", func() bool {
		data, _ := json.Marshal(c.registered[len(c.registered)-1].RegisterOptions)
		return strings.Contains(string(data), `"**/garden.yaml"`)
	})
	// A change to the manifest queries again.
	c.notifyChanged(name)
	c.waitView("garden", root, 2)

	// An invalid manifest is reported.
	os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644)
	c.notifyChanged(filepath.Join(dir, "broken.json"))
	c.waitFor("broken manifest message", func() bool { return c.messageContaining("broken.json") })
}

// TestHostDependency checks a host project, app, that loads the files
// of another, lib, through a label: the driver gives each its own
// directory of generated interface files, whose types are distinct.
// The files of lib loaded by a file of app are interpreted in app, so
// app's calls of lib's functions check; opened itself, a file of lib
// is interpreted in lib. An edit of lib's file updates the
// diagnostics of app's file.
func TestHostDependency(t *testing.T) {
	installHost(t, drivertest.Manifest("garden", "garden.yaml"))
	ws := tempDir(t)
	cacheApp, cacheLib := gardenCache(t, ""), gardenCache(t, "")
	app, lib := filepath.Join(ws, "app"), filepath.Join(ws, "lib")
	const libSrc = "load(\"@garden//plants\", \"Plant\")\n\ndef tall(p: Plant) -> bool:\n    return p.height > 1\n"
	const mainSrc = "load(\"@garden//plants\", \"Plant\")\nload(\"@lib//lib.star\", \"tall\")\n\ndef f(p: Plant) -> bool:\n    return tall(p)\n"
	writeFiles(t, ws, []archiveFile{
		{"app/garden.yaml", ""},
		{"app/main.star", mainSrc},
		{"lib/garden.yaml", ""},
		{"lib/lib.star", libSrc},
	})
	respApp := gardenResponse(cacheApp)
	respApp.Packages[0].Labels["@lib"] = "../lib"
	drivertest.WriteControl(t, app, &drivertest.Control{Response: respApp})
	drivertest.WriteControl(t, lib, &drivertest.Control{Response: gardenResponse(cacheLib)})

	c := newClient(t, ws, clientOptions{})
	main, libFile := filepath.Join(app, "main.star"), filepath.Join(lib, "lib.star")
	c.open(main, mainSrc)
	c.waitView("garden", app, 1)
	c.waitDiagnostics(main, 0)
	c.open(libFile, libSrc)
	c.waitView("garden", lib, 1)
	c.waitDiagnostics(libFile, 0)
	c.waitDiagnostics(main, 0)

	// Each context sees its own stubs.
	snap := c.server.session.Snapshot()
	inApp, err := snap.LoadIn(main, libFile)
	if err != nil {
		t.Fatal(err)
	}
	inLib, err := snap.Load(libFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := inApp.Loads[0].Path; got != filepath.Join(cacheApp, "plants.stari") {
		t.Errorf("lib.star loaded by main.star loads %s", got)
	}
	if got := inLib.Loads[0].Path; got != filepath.Join(cacheLib, "plants.stari") {
		t.Errorf("lib.star loads %s", got)
	}
	// Hover, in app, on lib's function, and definition into lib.
	if h := c.hoverText(main, 4, 12); !strings.Contains(h, "def tall(p: Plant) -> bool") {
		t.Errorf("hover of tall = %q", h)
	}
	var locs []protocol.Location
	c.call(protocol.MethodTextDocumentDefinition, map[string]any{
		"textDocument": map[string]any{"uri": ide.PathToURI(main)},
		"position":     protocol.Position{Line: 4, Character: 12},
	}, &locs)
	if len(locs) != 1 || ide.URIToPath(locs[0].URI) != libFile || locs[0].Range.Start.Line != 2 {
		t.Errorf("definition of tall = %v", locs)
	}

	// An edit of lib's file: main.star's call no longer checks.
	c.change(libFile, 2, strings.Replace(libSrc, "(p: Plant)", "(p: Plant, n: int)", 1))
	diags := c.waitDiagnostics(main, 1)
	if !strings.Contains(diags[0].Message, "missing") || !strings.Contains(diags[0].Message, "n") {
		t.Errorf("after editing lib.star, main.star: %q", diags[0].Message)
	}
	c.waitDiagnostics(libFile, 0)
	c.change(libFile, 3, libSrc)
	c.waitDiagnostics(main, 0)
	if n := drivertest.Starts(app) + drivertest.Starts(lib); n != 2 {
		t.Errorf("drivers ran %d times, want 2", n)
	}
}

// TestHostMissingDriver checks that a driver program that cannot be
// started is reported plainly, on the marker and in a message, naming
// the manifest and what to do.
func TestHostMissingDriver(t *testing.T) {
	root := tempDir(t)
	prog := filepath.Join(root, "bin", "garden")
	fake := drivertest.Manifest("garden", "garden.yaml")
	mdir := installHost(t, &hostapi.Manifest{Version: 1, Name: "garden", Markers: []string{"garden.yaml"}, Command: []string{prog, fake.Command[1]}})
	writeFiles(t, root, []archiveFile{{"garden.yaml", ""}, {"main.star", "x = 1\n"}})
	c := newClient(t, root, clientOptions{})
	c.open(filepath.Join(root, "main.star"), "x = 1\n")
	c.waitView("garden", root, 1)
	diags := c.waitDiagnostics(filepath.Join(root, "garden.yaml"), 1)
	want := "host garden: driver program " + prog + " does not exist; it is named by the manifest " + filepath.Join(mdir, "garden.json") + "; run the host's install command again"
	if !strings.Contains(diags[0].Message, want) {
		t.Errorf("marker diagnostic = %q, want %q", diags[0].Message, want)
	}
	c.waitFor("message", func() bool { return c.messageContaining("run the host's install command again") })

	// The program appears: the driver runs again, and the error is
	// cleared.
	drivertest.WriteControl(t, root, &drivertest.Control{Response: &hostapi.Response{Packages: []*hostapi.Package{{Root: "."}}}})
	if err := os.MkdirAll(filepath.Dir(prog), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fake.Command[0], prog); err != nil {
		t.Skip("cannot make a symbolic link:", err)
	}
	c.notifyChanged(prog)
	c.waitView("garden", root, 2)
	c.waitDiagnostics(filepath.Join(root, "garden.yaml"), 0)
}
