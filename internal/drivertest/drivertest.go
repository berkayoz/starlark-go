// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package drivertest helps test the use of host drivers: a test binary
// acts as a fake driver, whose behaviour a control file in the project
// root selects, and the environment of the tests is made hermetic, so
// that no manifest of the developer's applies.
//
// A package's TestMain calls [Main], which runs the fake driver if the
// binary was started as one, and otherwise runs the tests in a
// hermetic environment.
package drivertest // import "go.starlark.net/internal/drivertest"

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.starlark.net/hostapi"
)

// driverArg is the argument by which a test binary runs as a fake
// driver.
const driverArg = "-drivertest.driver"

// ControlFile is the name of the control file of the fake driver, in
// the project root.
const ControlFile = "fakedriver.json"

// LogFile is the name of the file, in the project root, to which the
// fake driver appends a line "start <pid>" when it starts and "end
// <pid>" when it answers.
const LogFile = "fakedriver.log"

// A Control selects the behaviour of the fake driver.
type Control struct {
	// Response is the response to write. Its Version and
	// InterfaceVersion default to the current ones.
	Response *hostapi.Response `json:"response,omitempty"`
	// Stdout, if set, is written to standard output instead of a
	// response.
	Stdout string `json:"stdout,omitempty"`
	// Fail, if set, makes the driver print it to standard error and
	// exit with status 1.
	Fail string `json:"fail,omitempty"`
	// Sleep is a delay (in time.ParseDuration syntax) before
	// answering, during which the driver ignores cancellation.
	Sleep string `json:"sleep,omitempty"`
}

// Main runs the fake driver, if the test binary was started as one
// (see [Manifest]); otherwise it runs the tests with the environment
// variables that locate manifests set to empty directories, and
// exits.
func Main(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == driverArg {
		driver()
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "drivertest")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, kv := range [][2]string{
		{"HOME", dir},
		{"XDG_CONFIG_HOME", filepath.Join(dir, "config")},
		{"XDG_CONFIG_DIRS", filepath.Join(dir, "xdg")},
		{"STARLARK_HOSTS_PATH", ""},
		{"AppData", filepath.Join(dir, "appdata")}, // os.UserConfigDir on Windows
	} {
		os.Setenv(kv[0], kv[1])
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// Manifest returns the manifest of a host whose driver is the fake
// driver of the test binary.
func Manifest(name string, markers ...string) *hostapi.Manifest {
	exe, err := os.Executable()
	if err != nil {
		exe = os.Args[0]
	}
	exe, _ = filepath.Abs(exe)
	return &hostapi.Manifest{
		Version: hostapi.Version,
		Name:    name,
		Markers: markers,
		Command: []string{exe, driverArg},
	}
}

// WriteControl writes the control file of the fake driver in root.
func WriteControl(t testing.TB, root string, c *Control) {
	t.Helper()
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	// Write and rename, so that a running driver reads all of it.
	tmp := filepath.Join(root, "."+ControlFile+".tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(root, ControlFile)); err != nil {
		t.Fatal(err)
	}
}

// Log returns the lines of the log of the fake driver in root.
func Log(root string) []string {
	data, _ := os.ReadFile(filepath.Join(root, LogFile))
	return strings.Fields(strings.ReplaceAll(string(data), " ", "_"))
}

// Starts returns the number of times the fake driver started in root.
func Starts(root string) int {
	n := 0
	for _, l := range Log(root) {
		if strings.HasPrefix(l, "start_") {
			n++
		}
	}
	return n
}

// Overlapped reports whether two runs of the fake driver in root
// overlapped in time.
func Overlapped(root string) bool {
	running := 0
	for _, l := range Log(root) {
		if strings.HasPrefix(l, "start_") {
			running++
			if running > 1 {
				return true
			}
		} else {
			running--
		}
	}
	return false
}

// PIDs returns the process IDs of the runs of the fake driver in root.
func PIDs(root string) []int {
	var pids []int
	for _, l := range Log(root) {
		var pid int
		if _, err := fmt.Sscanf(l, "start_%d", &pid); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func logLine(root, line string) {
	f, err := os.OpenFile(filepath.Join(root, LogFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	fmt.Fprintln(f, line)
	f.Close()
}

// driver is the fake driver.
func driver() {
	hostapi.Main(func(ctx context.Context, req *hostapi.Request) (*hostapi.Response, error) {
		logLine(req.Root, fmt.Sprintf("start %d", os.Getpid()))
		defer logLine(req.Root, fmt.Sprintf("end %d", os.Getpid()))
		data, err := os.ReadFile(filepath.Join(req.Root, ControlFile))
		if err != nil {
			return nil, err
		}
		c := new(Control)
		if err := json.Unmarshal(data, c); err != nil {
			return nil, fmt.Errorf("%s: %v", ControlFile, err)
		}
		if c.Sleep != "" {
			d, err := time.ParseDuration(c.Sleep)
			if err != nil {
				return nil, err
			}
			time.Sleep(d)
		}
		if c.Fail != "" {
			return nil, fmt.Errorf("%s", c.Fail)
		}
		if c.Stdout != "" {
			os.Stdout.WriteString(c.Stdout)
			logLine(req.Root, fmt.Sprintf("end %d", os.Getpid()))
			os.Exit(0)
		}
		if c.Response == nil {
			return nil, fmt.Errorf("%s: no response", ControlFile)
		}
		return c.Response, nil
	})
}
