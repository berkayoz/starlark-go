// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"go.starlark.net/hostapi"
)

// InterfaceVersions are the versions of the interface-file language
// that this package's users read (see [hostapi.InterfaceVersion]).
var InterfaceVersions = []int{hostapi.InterfaceVersion}

// QueryTimeout is the time a driver may take to answer.
const QueryTimeout = 5 * time.Minute

// maxStderr bounds the standard error of a driver quoted in an error.
const maxStderr = 4 << 10

// DriverPath returns the file name of the driver program of a host:
// its Command[0], looked up in PATH if it is not absolute. It is an
// error if the program does not exist or is not executable; the error
// names the manifest and says to run the host's install command again,
// since a host records its own path when it is installed, and an
// upgrade may have moved it.
func DriverPath(m *hostapi.Manifest) (string, error) {
	if len(m.Command) == 0 {
		return "", fmt.Errorf("host %s: missing command", m.Name)
	}
	prog := m.Command[0]
	if !filepath.IsAbs(prog) {
		path, err := exec.LookPath(prog)
		if err != nil {
			return "", missingDriver(m, fmt.Sprintf("driver program %s is not found in PATH", prog))
		}
		return path, nil
	}
	fi, err := os.Stat(prog)
	switch {
	case err != nil && errors.Is(err, fs.ErrNotExist):
		return prog, missingDriver(m, fmt.Sprintf("driver program %s does not exist", prog))
	case err != nil:
		return prog, missingDriver(m, fmt.Sprintf("cannot run driver program %s: %v", prog, err))
	case fi.IsDir() || runtime.GOOS != "windows" && fi.Mode()&0o111 == 0:
		return prog, missingDriver(m, fmt.Sprintf("driver program %s is not executable", prog))
	}
	return prog, nil
}

// missingDriver returns the error of a host whose driver program
// cannot be started.
func missingDriver(m *hostapi.Manifest, msg string) error {
	from := "the host manifest given by the client"
	if m.Path != "" {
		from = "the manifest " + m.Path
	}
	return fmt.Errorf("host %s: %s; it is named by %s; run the host's install command again to update it", m.Name, msg, from)
}

// RunDriver runs the driver of a host for the project whose root
// directory root contains the marker file named marker (a base name),
// and returns the request it wrote and the response it read.
//
// The driver runs directly, not by a shell, in the directory root,
// with the request on its standard input. If the driver fails (exits
// with a non-zero status, or writes an invalid response), the error
// includes the start of its standard error. If ctx is done before the
// driver exits, the driver (and, where the platform allows, the
// processes it started) is killed. A response whose interface version
// is not one of [InterfaceVersions] is an error.
func RunDriver(ctx context.Context, m *hostapi.Manifest, root, marker string) (*hostapi.Request, *hostapi.Response, error) {
	path, err := DriverPath(m)
	if err != nil {
		return nil, nil, err
	}
	req := &hostapi.Request{
		Version:           hostapi.Version,
		Root:              root,
		Marker:            marker,
		InterfaceVersions: slices.Clone(InterfaceVersions),
	}
	in, err := json.Marshal(req)
	if err != nil {
		return nil, nil, err
	}
	var stdout bytes.Buffer
	stderr := &limitedBuffer{max: maxStderr}
	cmd := exec.CommandContext(ctx, path, m.Command[1:]...)
	cmd.Args[0] = m.Command[0]
	cmd.Dir = root
	cmd.Stdin = bytes.NewReader(in)
	cmd.Stdout = &stdout
	cmd.Stderr = stderr
	// A process started by the driver may keep its output open; do
	// not wait for it after the driver is killed.
	cmd.WaitDelay = 2 * time.Second
	setProcessGroup(cmd)
	err = cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return req, nil, fmt.Errorf("host %s: driver %s timed out%s", m.Name, m.Command[0], stderr.suffix())
		}
		return req, nil, fmt.Errorf("host %s: driver %s cancelled", m.Name, m.Command[0])
	}
	var execErr *exec.Error
	if errors.As(err, &execErr) || cmd.Process == nil && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission)) {
		// The program could not be started.
		return req, nil, missingDriver(m, fmt.Sprintf("cannot run driver program %s: %v", path, err))
	}
	if err != nil {
		return req, nil, fmt.Errorf("host %s: driver %s failed: %v%s", m.Name, m.Command[0], err, stderr.suffix())
	}
	resp, err := hostapi.ParseResponse(stdout.Bytes())
	if err != nil {
		return req, nil, fmt.Errorf("host %s: driver %s: %v%s", m.Name, m.Command[0], err, stderr.suffix())
	}
	if !slices.Contains(InterfaceVersions, resp.InterfaceVersion) {
		upgrade := "upgrade starlark-lsp"
		if resp.InterfaceVersion < slices.Min(InterfaceVersions) {
			upgrade = "upgrade " + m.Name
		}
		return req, nil, fmt.Errorf("host %s writes interface version %d; this starlark-lsp reads %v; %s",
			m.Name, resp.InterfaceVersion, InterfaceVersions, upgrade)
	}
	return req, resp, nil
}

// Query runs the driver of a host for the project at root, whose
// marker file is named marker (a base name), and returns the project
// it describes (see [RunDriver] and [Host]).
func Query(ctx context.Context, m *hostapi.Manifest, root, marker string) (*Project, error) {
	req, resp, err := RunDriver(ctx, m, root, marker)
	if err != nil {
		return nil, err
	}
	return Host(m.Name, req, resp)
}

// A limitedBuffer keeps the first max bytes written to it.
type limitedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.max - b.buf.Len(); room < len(p) {
		p = p[:max(room, 0)]
		b.truncated = true
	}
	b.buf.Write(p)
	return n, nil
}

// suffix returns ": " and the trimmed contents, or "".
func (b *limitedBuffer) suffix() string {
	s := strings.TrimSpace(strings.ToValidUTF8(b.buf.String(), "�"))
	if s == "" {
		return ""
	}
	if b.truncated {
		s += " …"
	}
	return ": " + s
}
