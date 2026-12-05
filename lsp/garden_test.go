// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package lsp

// Tests with the garden planner, a made-up host (package
// lsp/internal/gardenhost), whose query runs as a process
// (garden-query, built by the tests) and in process.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.starlark.net/lsp/host"
	"go.starlark.net/lsp/internal/gardenhost"
	"go.starlark.net/lsp/protocol"
)

var (
	gardenQueryOnce sync.Once
	gardenQuery     string
	gardenQueryErr  error
)

// gardenCommand returns the host configuration that runs garden-query,
// which it builds once.
func gardenCommand(t *testing.T) *host.Config {
	t.Helper()
	gardenQueryOnce.Do(func() {
		dir, err := os.MkdirTemp("", "garden-query")
		if err != nil {
			gardenQueryErr = err
			return
		}
		gardenQuery = filepath.Join(dir, "garden-query")
		out, err := exec.Command("go", "build", "-o", gardenQuery, "go.starlark.net/lsp/internal/gardenhost/garden-query").CombinedOutput()
		if err != nil {
			gardenQueryErr = fmt.Errorf("building garden-query: %v\n%s", err, out)
		}
	})
	if gardenQueryErr != nil {
		t.Skip(gardenQueryErr)
	}
	return &host.Config{Command: []string{gardenQuery, "{dir}"}, Markers: []string{gardenhost.Marker}}
}

// writeGarden writes a garden project, and the host's shipped files
// in a separate directory (a cache, outside the project), and returns
// both directories.
func writeGarden(t *testing.T) (dir, shipped string) {
	dir, shipped = tempDir(t), tempDir(t)
	writeFiles(t, shipped, []archiveFile{
		{"host/v1/common.stari", "class Quantity:\n    amount: float\n\nclass QuantityDict(TypedDict, total=False):\n    amount: float\n"},
		{"host/v1/bed.schema.yaml", "type: object\nrequired: [name]\nproperties:\n  name: {type: string}\n"},
		{"env/app.stari", "load(\"@values\", _Values = \"Values\")\n\nvalues: _Values\n\"\"\"The values of the package.\"\"\"\n"},
		{"env/test.stari", "def expect(cond: bool) -> None: ...\n"},
	})
	writeFiles(t, dir, []archiveFile{
		{"garden.yaml", gardenYAML(shipped, true)},
		{"values.schema.yaml", "type: object\nrequired: [season, harvest]\nproperties:\n  season:\n    description: The season.\n    enum: [spring, summer]\n  harvest:\n    type: object\n    x-garden-quantity: true\n"},
		{"dep/values.schema.yaml", "type: object\nproperties:\n  factor: {type: integer}\n"},
		{"app/main.star", "s: str = values.season\nn: int = values.season\nh: float = values.harvest.amount\n"},
		{"dep/main.star", "f: int | None = values.factor\ng: str = values.factor\n"},
		{"app/beds/north.yaml", "name: north\n"},
	})
	return dir, shipped
}

func gardenYAML(shipped string, appEnv bool) string {
	return fmt.Sprintf(`shipped: %q
packages:
  - name: //
    root: app
    values: values.schema.yaml
    env: %t
  - name: "@dep"
    root: dep
    values: dep/values.schema.yaml
`, shipped, appEnv)
}

func TestGardenCheck(t *testing.T) {
	dir, _ := writeGarden(t)
	want := []string{
		`main.star:2: cannot assign type 'Literal["spring", "summer"]' to 'n' of type 'int'`,
		`main.star:2: cannot assign type 'int | None' to 'g' of type 'str'`,
	}
	for _, test := range []struct {
		name string
		host *host.Config
	}{
		{"process", gardenCommand(t)},
		{"in process", gardenhost.Config()},
	} {
		t.Run(test.name, func(t *testing.T) {
			errs, err := Check([]string{dir}, &CheckOptions{Host: test.host})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range errs {
				got = append(got, fmt.Sprintf("%s:%d: %s", filepath.Base(e.Pos.Filename()), e.Pos.Line, e.Msg))
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
	// A query failure is an error, with the command's standard error.
	writeFiles(t, dir, []archiveFile{{"garden.yaml", "packages: []\nweeds: 3\n"}})
	if _, err := Check([]string{dir}, &CheckOptions{Host: gardenCommand(t)}); err == nil || !strings.Contains(err.Error(), "field weeds not found") {
		t.Errorf("invalid garden.yaml: err = %v", err)
	}
}

func TestGardenServer(t *testing.T) {
	dir, shipped := writeGarden(t)
	c := newClient(t, dir, clientOptions{host: gardenCommand(t), progress: true})
	main := filepath.Join(dir, "app", "main.star")
	content, _ := os.ReadFile(main)
	c.open(main, string(content))
	diags := c.waitDiagnostics(main, 1)
	if !strings.Contains(diags[0].Message, "to 'n' of type 'int'") {
		t.Errorf("main.star: %q", diags[0].Message)
	}

	// Hover and definition into a schema-backed type.
	pos := func(line, char uint32) map[string]any {
		return map[string]any{"textDocument": map[string]any{"uri": pathToURI(main)}, "position": protocol.Position{Line: line, Character: char}}
	}
	var hover protocol.Hover
	c.call(protocol.MethodTextDocumentHover, pos(0, 18), &hover)
	if text := fmt.Sprint(hover.Contents); !strings.Contains(text, "The season.") {
		t.Errorf("hover: %s", text)
	}
	var locs []protocol.Location
	c.call(protocol.MethodTextDocumentDefinition, pos(0, 18), &locs)
	if len(locs) != 1 || uriToPath(locs[0].URI) != filepath.Join(dir, "values.schema.yaml") || locs[0].Range.Start.Line != 3 {
		t.Errorf("definition: %+v", locs)
	}

	// The shipped environment, opened, belongs to the package that
	// loads it (D0b): its @values resolves.
	env := filepath.Join(shipped, "env", "app.stari")
	data, _ := os.ReadFile(env)
	c.open(env, string(data))
	c.waitDiagnostics(env, 0)
	if p := c.server.session.snapshot().Project(env); !p.Host || p.Dir != dir {
		t.Errorf("project of the shipped environment: %+v", p)
	}

	// The data schema of beds/*.yaml.
	var ds *dataSchemaResult
	c.call(methodDataSchemaFor, map[string]any{"uri": pathToURI(filepath.Join(dir, "app", "beds", "north.yaml"))}, &ds)
	if ds == nil || !strings.Contains(ds.Content, `"required"`) {
		t.Errorf("data schema: %+v", ds)
	}

	// A change to the marker (always watched): a new answer, without
	// the environment, and new diagnostics.
	touch := func(content string) {
		writeFiles(t, dir, []archiveFile{{"garden.yaml", content}})
		c.conn.Notify(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
			"changes": []any{map[string]any{"uri": pathToURI(filepath.Join(dir, "garden.yaml")), "type": protocol.FileChangeTypeChanged}},
		})
	}
	touch(gardenYAML(shipped, false))
	c.waitFor("undefined: values", func() bool {
		d := c.diags[main]
		return len(d) > 0 && strings.Contains(d[0].Message, "undefined: values")
	})

	// A failure is reported with the command's standard error, and
	// the last good answer is kept.
	touch("packages: []\nweeds: 3\n")
	marker := filepath.Join(dir, "garden.yaml")
	diags = c.waitDiagnostics(marker, 1)
	if !strings.Contains(diags[0].Message, "field weeds not found") {
		t.Errorf("diagnostic of garden.yaml: %q", diags[0].Message)
	}
	if d := c.pushedDiagnostics(main); len(d) == 0 || !strings.Contains(d[0].Message, "undefined: values") {
		t.Errorf("the last good answer was lost: %v", d)
	}
	c.waitFor("an error message", func() bool {
		for _, m := range c.messages {
			if strings.Contains(m, "field weeds not found") {
				return true
			}
		}
		return false
	})
	touch(gardenYAML(shipped, true))
	c.waitDiagnostics(marker, 0)
	c.waitDiagnostics(main, 1)
}
