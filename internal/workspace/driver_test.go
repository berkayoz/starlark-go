// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workspace

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.starlark.net/hostapi"
	"go.starlark.net/internal/drivertest"
)

func TestQuery(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	writeTree(t, root, "garden.yaml")
	m := drivertest.Manifest("garden", "garden.yaml")
	drivertest.WriteControl(t, root, &drivertest.Control{Response: &hostapi.Response{
		Packages:    []*hostapi.Package{{Root: ".", Labels: map[string]string{"@garden": cache}}},
		Inputs:      []string{"garden.yaml", "beds/**"},
		Diagnostics: []hostapi.Diagnostic{{Line: 1, Message: "bad bed"}},
	}})
	p, err := Query(context.Background(), m, root, "garden.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != KindHost || p.Host != "garden" || p.Root != root || p.File != filepath.Join(root, "garden.yaml") ||
		p.Packages[0].Labels["@garden"] != cache || !p.MatchWatch(filepath.Join(root, "beds", "x")) ||
		len(p.Diagnostics) != 1 || p.Diagnostics[0].File != p.File {
		t.Errorf("project = %+v", p)
	}

	for _, test := range []struct {
		control *drivertest.Control
		want    string
	}{
		{&drivertest.Control{Fail: "garden.yaml: line 3: no beds"}, "host garden: driver " + m.Command[0] + " failed: exit status 1: garden.yaml: line 3: no beds"},
		{&drivertest.Control{Stdout: "not json"}, "host garden: driver " + m.Command[0] + ": invalid response: invalid character"},
		{&drivertest.Control{Stdout: `{"version": 1, "interfaceVersion": 1, "packages": [{"root": "."}], "extra": 1}`}, `unknown field "extra"`},
		{&drivertest.Control{Response: &hostapi.Response{InterfaceVersion: 7, Packages: []*hostapi.Package{{Root: "."}}}},
			"host garden writes interface version 7; this starlark-lsp reads [1]; upgrade starlark-lsp"},
		{&drivertest.Control{Fail: strings.Repeat("x", 10000)}, "xxx …"},
	} {
		drivertest.WriteControl(t, root, test.control)
		_, err := Query(context.Background(), m, root, "garden.yaml")
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%+v: got %v, want %q", test.control, err, test.want)
		}
		if err != nil && len(err.Error()) > 5000 {
			t.Errorf("error of %d bytes", len(err.Error()))
		}
	}

	// A program that is not found, does not exist, or is not
	// executable: the error names the manifest and says what to do.
	notExec := filepath.Join(t.TempDir(), "garden")
	os.WriteFile(notExec, []byte("#!/bin/sh\n"), 0o644)
	for _, test := range []struct{ prog, want string }{
		{"starlark-no-such-driver", "driver program starlark-no-such-driver is not found in PATH"},
		{filepath.Join(root, "no", "garden"), "driver program " + filepath.Join(root, "no", "garden") + " does not exist"},
		{notExec, "driver program " + notExec + " is not executable"},
	} {
		if runtime.GOOS == "windows" && test.prog == notExec {
			continue
		}
		bad := &hostapi.Manifest{Version: 1, Name: "nope", Markers: []string{"x"}, Command: []string{test.prog}, Path: "/cfg/nope.json"}
		_, err := Query(context.Background(), bad, root, "x")
		if err == nil || !strings.Contains(err.Error(), "host nope: "+test.want) ||
			!strings.Contains(err.Error(), "the manifest /cfg/nope.json") || !strings.Contains(err.Error(), "run the host's install command again") {
			t.Errorf("%s: got %v", test.prog, err)
		}
	}
	if _, err := DriverPath(m); err != nil {
		t.Errorf("DriverPath: %v", err)
	}
}

func TestQueryTimeout(t *testing.T) {
	root := t.TempDir()
	m := drivertest.Manifest("garden", "garden.yaml")
	drivertest.WriteControl(t, root, &drivertest.Control{Sleep: "1m"})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Query(ctx, m, root, "garden.yaml")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("got %v, want a timeout", err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("took %v", d)
	}
	// The driver is gone.
	for _, pid := range drivertest.PIDs(root) {
		if drivertest.Alive(pid) {
			t.Errorf("driver %d still exists", pid)
		}
	}

	ctx, cancel = context.WithCancel(context.Background())
	go func() {
		for drivertest.Starts(root) < 2 {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	if _, err := Query(ctx, m, root, "garden.yaml"); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("got %v, want cancelled", err)
	}
}
