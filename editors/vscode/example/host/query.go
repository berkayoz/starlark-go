//go:build ignore

// Query is the example's host query: the language server runs it as
// "go run host/query.go {dir}" in the directory of garden.yaml, and
// it prints, as JSON, what the made-up garden host knows about the
// project:
//
//   - one package, whose files get the predeclared environment of
//     env.stari, which the host ships;
//   - a schema-backed module @plants, whose PlantKind is an enum of
//     the lines of plants.txt (an inline schema, located in
//     plants.txt), and whose Bed comes from bed.schema.yaml;
//   - the schema of the data files beds/*.yaml;
//   - plants.txt, to watch.
//
// A line "fail" in plants.txt makes it fail.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	dir := os.Args[len(os.Args)-1]
	data, err := os.ReadFile(filepath.Join(dir, "plants.txt"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var kinds []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "fail" {
			fmt.Fprintln(os.Stderr, "plants.txt: invalid plant list")
			os.Exit(1)
		}
		if line != "" {
			kinds = append(kinds, line)
		}
	}
	answer := map[string]any{
		"version": 1,
		"packages": []any{map[string]any{
			"root":        ".",
			"labels":      map[string]any{"@plants": map[string]any{"schema": "plants"}},
			"predeclared": []any{map[string]any{"files": "**/*.star", "interface": "env.stari"}},
		}},
		"schemas": map[string]any{
			"modules": map[string]any{
				"plants": map[string]any{
					"doc": "The plants of the garden host.",
					"exports": map[string]any{
						"PlantKind": map[string]any{
							"schema":   map[string]any{"description": "A kind of plant.", "enum": kinds},
							"location": map[string]any{"file": "plants.txt", "line": 1},
						},
						"Bed": map[string]any{"file": "bed.schema.yaml"},
					},
				},
			},
			"rewrites": map[string]any{
				"x-garden-size": map[string]any{"type": nil, "anyOf": []any{
					map[string]any{"type": "integer"},
					map[string]any{"type": "string", "pattern": "^[0-9]+(cm|m)$"},
				}},
			},
		},
		"dataSchemas": []any{map[string]any{"files": "beds/*.yaml", "schema": map[string]any{"file": "bed.schema.yaml"}}},
		"watch":       []string{"plants.txt"},
	}
	json.NewEncoder(os.Stdout).Encode(answer)
}
