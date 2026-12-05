//go:build ignore

// Gen writes generated/kinds.stari from plants.txt. It is the example
// project's rebuild command: the language server runs it when
// plants.txt changes. A line "fail" makes it fail.
package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func main() {
	data, err := os.ReadFile("plants.txt")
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
			kinds = append(kinds, strconv.Quote(line))
		}
	}
	out := "\"\"\"Generated from plants.txt by gen.go. DO NOT EDIT.\"\"\"\n\n" +
		"type PlantKind = Literal[" + strings.Join(kinds, ", ") + "]\n" +
		"\"\"\"A kind of plant.\"\"\"\n"
	if err := os.WriteFile("generated/kinds.stari", []byte(out), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
