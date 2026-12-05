// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package gardenhost is a made-up host for the language server's
// tests: a garden planner. It answers the host query (package
// go.starlark.net/lsp/host) for the directory of its configuration
// file, garden.yaml, in process (Answer) or as a command
// (garden-query).
//
// garden.yaml lists the packages of a project:
//
//	shipped: dir     # where the host's shipped files are (default ".")
//	packages:
//	  - name: //
//	    root: app
//	    deps: {dep: dep}          # @dep, a directory
//	    repoDefault: dep.star
//	    values: values.yaml      # @values, from this schema
//	    env: true                 # the shipped environment (default true)
//
// The host ships interface files, written once: host/v1 (the @host
// modules), env/app.stari (the environment of every package, which
// loads @values, so each package has its own Values) and
// env/test.stari (for tests/**). Its schemas use its own vendor
// keywords, x-garden-quantity and x-garden-int-or-string, which the
// answer rewrites, and its data files beds/*.yaml have the shipped
// schema host/v1/bed.schema.yaml.
package gardenhost // import "go.starlark.net/lsp/internal/gardenhost"

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"go.starlark.net/lsp/host"
	"go.starlark.net/lsp/project"
	"go.yaml.in/yaml/v3"
)

// Marker is the host's configuration file.
const Marker = "garden.yaml"

type config struct {
	Shipped  string `yaml:"shipped"`
	Packages []struct {
		Name        string            `yaml:"name"`
		Root        string            `yaml:"root"`
		Deps        map[string]string `yaml:"deps"`
		RepoDefault string            `yaml:"repoDefault"`
		Values      string            `yaml:"values"`
		Env         *bool             `yaml:"env"`
	} `yaml:"packages"`
}

// Config returns the host configuration that answers in process.
func Config() *host.Config {
	return &host.Config{Markers: []string{Marker}, Func: Answer}
}

// Answer answers the host query for the directory of a garden.yaml.
func Answer(ctx context.Context, dir string) (*host.Answer, error) {
	data, err := os.ReadFile(filepath.Join(dir, Marker))
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var cfg config
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%s: %v", Marker, err)
	}
	if len(cfg.Packages) == 0 {
		return nil, fmt.Errorf("%s: no packages", Marker)
	}
	shipped := cfg.Shipped
	if shipped == "" {
		shipped = "."
	}
	a := &host.Answer{
		Version: host.Version,
		Schemas: &host.Schemas{
			Modules: make(map[string]*host.SchemaModule),
			Rewrites: map[string]json.RawMessage{
				"x-garden-quantity":      json.RawMessage(`{"type": null, "x-starlark-type": {"expr": "Quantity", "load": {"Quantity": ["@host//common.stari", "Quantity"]}}, "x-starlark-assign": {"expr": "Quantity | QuantityDict", "load": {"Quantity": ["@host//common.stari", "Quantity"], "QuantityDict": ["@host//common.stari", "QuantityDict"]}}}`),
				"x-garden-int-or-string": json.RawMessage(`{"type": null, "anyOf": [{"type": "integer"}, {"type": "string"}]}`),
			},
		},
		DataSchemas: []*host.DataSchema{{
			Files:  "**/beds/*.yaml",
			Schema: &host.SchemaRef{File: filepath.Join(shipped, "host/v1/bed.schema.yaml")},
		}},
	}
	for _, p := range cfg.Packages {
		pkg := &project.Package{
			Name:        p.Name,
			Root:        p.Root,
			RepoDefault: p.RepoDefault,
			Labels: map[string]string{
				"@host": filepath.Join(shipped, "host/v1"),
				"@env":  filepath.Join(shipped, "env"),
			},
			Dialect: &project.Dialect{},
		}
		for name, d := range p.Deps {
			pkg.Labels["@"+name] = d
		}
		if p.Values != "" {
			module := p.Name + " values"
			pkg.Schemas = map[string]string{"@values": module}
			a.Schemas.Modules[module] = &host.SchemaModule{
				Doc:     "The values of " + p.Name + ".",
				Exports: map[string]*host.SchemaRef{"Values": {File: p.Values}},
			}
		}
		if p.Env == nil || *p.Env {
			pkg.Predeclared = []project.Predeclared{
				{Files: "tests/**/*.star", Interface: filepath.Join(shipped, "env/test.stari")},
				{Files: "**/*.star", Interface: filepath.Join(shipped, "env/app.stari")},
			}
		}
		a.Packages = append(a.Packages, pkg)
	}
	return a, nil
}
