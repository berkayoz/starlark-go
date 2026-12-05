// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Example-host is a tiny host of the Starlark language server, for
// testing the editor support of a host by hand (see
// editors/vscode/TESTING.md) and as a model for real hosts (see "How a
// host integrates" in doc/lsp.md).
//
// Its projects are marked by a file garden.json, which lists the kinds
// of plants that the project's Starlark files may plant:
//
//	{"kinds": ["tomato", "basil", "mint"]}
//
// Its driver derives interface files from that list, with
// go.starlark.net/types/stubgen, writes them into the user's cache
// directory, and describes the project: its .star files have the
// predeclared names of env.stari (a function plant and a record type
// Plant), and load the type PlantKind, the kinds as a union of
// literals, with load("@garden//kinds", "PlantKind").
//
// Usage:
//
//	example-host install [-dir dir]    register the host with the language server
//	example-host uninstall [-dir dir]  remove the registration
//	example-host driver                the driver, which the language server runs
//
// Install writes the host's manifest, naming this program, into the
// user's manifest directory (or dir).
package main // import "go.starlark.net/editors/vscode/example-host"

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"go.starlark.net/hostapi"
	"go.starlark.net/types"
	"go.starlark.net/types/stubgen"
)

// The name of the host, and of its marker file.
const (
	hostName = "garden"
	marker   = "garden.json"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "driver":
		cache, err := os.UserCacheDir()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		hostapi.Main(driver(filepath.Join(cache, "starlark-example-host")))
	case "install", "uninstall":
		fs := flag.NewFlagSet(cmd, flag.ExitOnError)
		dir := fs.String("dir", "", "the manifest `directory` (default: the user's)")
		fs.Parse(args)
		if err := install(cmd == "install", *dir); err != nil {
			fmt.Fprintf(os.Stderr, "example-host %s: %v\n", cmd, err)
			os.Exit(1)
		}
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: example-host install [-dir dir] | uninstall [-dir dir] | driver")
	os.Exit(2)
}

// install writes (or removes) the host's manifest in the directory dir,
// by default the user's manifest directory.
func install(add bool, dir string) error {
	if dir == "" {
		d, err := hostapi.UserManifestDir()
		if err != nil {
			return err
		}
		dir = d
	}
	if !add {
		name := filepath.Join(dir, hostName+".json")
		if err := os.Remove(name); err != nil {
			return err
		}
		fmt.Println("removed", name)
		return nil
	}
	// The manifest names this program by the path it was started
	// by, without resolving symbolic links: a link that a package
	// manager maintains stays valid when the program is upgraded.
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	m := &hostapi.Manifest{
		Version: hostapi.Version,
		Name:    hostName,
		Markers: []string{marker},
		Command: []string{exe, "driver"},
	}
	name, err := m.Write(dir)
	if err != nil {
		return err
	}
	fmt.Println("wrote", name)
	return nil
}

// A config is the contents of a marker file.
type config struct {
	Kinds []string `json:"kinds"`
}

// modules returns the interface modules of a project whose marker
// lists the kinds: kinds.stari, which declares the type PlantKind, and
// env.stari, the predeclared environment, which uses it.
func modules(kinds []string) (kindsMod, envMod *stubgen.Module) {
	kindT := types.Literals(kinds...)
	if len(kinds) == 0 {
		kindT = types.Str
	}
	plantT := types.NewRecord("Plant").
		SetDoc("A Plant grows in a bed.").
		AddField(types.RecordField{Name: "name", Type: types.Str, Required: true, Doc: "The name of the plant."}).
		AddField(types.RecordField{Name: "kind", Type: kindT, Required: true, Doc: "The kind of plant."})
	kindsMod = &stubgen.Module{
		Doc:     "The kinds of plants of the project, from " + marker + ".",
		Entries: []stubgen.Entry{{Name: "PlantKind", Kind: stubgen.TypeKind, Type: kindT, Doc: "A kind of plant."}},
	}
	plantFn := types.Document(
		types.NewCallable([]string{"name", "kind"}, []types.Type{types.Str, kindT}, 0, 2, []bool{true, true}, nil, nil, plantT),
		types.CallableDoc{
			Name:      "plant",
			Doc:       "Returns a new plant.",
			ParamDocs: map[string]string{"name": "The name of the plant.", "kind": "The kind of plant."},
		})
	envMod = &stubgen.Module{
		Doc: "The predeclared names of a garden.",
		Entries: []stubgen.Entry{
			stubgen.TypeEntry("Plant", plantT),
			stubgen.ValueEntry("plant", plantFn),
		},
		// PlantKind is declared by kinds.stari.
		Resolve: func(t types.Type) (string, string, bool) {
			if t == kindT && len(kinds) > 0 {
				return "//kinds.stari", "PlantKind", true
			}
			return "", "", false
		},
	}
	return kindsMod, envMod
}

// driver returns the driver of the host, which writes the interface
// files of a project into a directory of its own under cache.
func driver(cache string) func(ctx context.Context, req *hostapi.Request) (*hostapi.Response, error) {
	return func(ctx context.Context, req *hostapi.Request) (*hostapi.Response, error) {
		data, err := os.ReadFile(filepath.Join(req.Root, req.Marker))
		if err != nil {
			return nil, err
		}
		var cfg config
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			// A failure: the server reports it on the marker file.
			return nil, fmt.Errorf("%s: %v", req.Marker, err)
		}
		var diags []hostapi.Diagnostic
		if len(cfg.Kinds) == 0 {
			diags = append(diags, hostapi.Diagnostic{Severity: "warning", Message: "no kinds of plants: any string is a kind"})
		}

		// Each project has its own directory of interface files,
		// since they depend on its marker.
		sum := sha256.Sum256([]byte(req.Root))
		dir := filepath.Join(cache, hex.EncodeToString(sum[:8]))
		kindsMod, envMod := modules(cfg.Kinds)
		for name, m := range map[string]*stubgen.Module{"kinds.stari": kindsMod, "env.stari": envMod} {
			data, err := stubgen.Write(m)
			if err != nil {
				return nil, err
			}
			if err := writeIfChanged(filepath.Join(dir, name), data); err != nil {
				return nil, err
			}
		}
		return &hostapi.Response{
			Packages: []*hostapi.Package{{
				Root:        ".", // relative to req.Root
				Labels:      map[string]string{"@garden": dir},
				Predeclared: []hostapi.Predeclared{{Files: "**/*.star", Interface: filepath.Join(dir, "env.stari")}},
			}},
			// Describe the project again when the marker changes.
			Inputs:      []string{req.Marker},
			Diagnostics: diags,
		}, nil
	}
}

// writeIfChanged writes the file, unless it already has the contents,
// so that its modification time changes only when its contents do. It
// writes a temporary file and renames it, so that a reader sees the
// old or the new contents.
func writeIfChanged(name string, data []byte) error {
	if old, err := os.ReadFile(name); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), "."+filepath.Base(name)+".tmp*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err1 := f.Close(); err == nil {
		err = err1
	}
	if err == nil {
		err = os.Rename(f.Name(), name)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
