// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hostapi_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"go.starlark.net/hostapi"
)

// This example is the driver subcommand of a host, "garden lsp-driver",
// for projects marked by garden.yaml. The host has written the
// interface files of its modules and of its predeclared environment
// into its cache directory (with go.starlark.net/types/stubgen), and
// describes a project whose files load the modules as "@garden//...".
func Example_driver() {
	hostapi.Main(func(ctx context.Context, req *hostapi.Request) (*hostapi.Response, error) {
		cache, err := os.UserCacheDir()
		if err != nil {
			return nil, err
		}
		stubs := filepath.Join(cache, "garden", "stubs", "v1")
		// A real host would parse req.Marker here, and report its
		// problems as diagnostics.
		return &hostapi.Response{
			Packages: []*hostapi.Package{{
				Root:   ".", // relative to req.Root
				Labels: map[string]string{"@garden": stubs},
				Predeclared: []hostapi.Predeclared{
					{Files: "**/*.star", Interface: filepath.Join(stubs, "env.stari")},
				},
			}},
			// Describe the project again when the marker changes.
			Inputs: []string{req.Marker},
		}, nil
	})
}

// This example is the install subcommand of a host, "garden
// install-editor-support", which registers the host with the language
// server: it writes the host's manifest into the user's manifest
// directory.
func ExampleManifest_Write() {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	m := &hostapi.Manifest{
		Version: hostapi.Version,
		Name:    "garden",
		Markers: []string{"garden.yaml"},
		Command: []string{exe, "lsp-driver"},
	}
	dir, err := hostapi.UserManifestDir()
	if err == nil {
		var name string
		name, err = m.Write(dir)
		fmt.Println("wrote", name)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
