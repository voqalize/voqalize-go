// Command gosurface writes the exported API of the voqalize-go module as the
// parity bench's Surface JSON (parity/surface/go.json).
//
// It lists every package of the root module except internal ones and
// commands, and in each package the exported constants, variables,
// functions and types, with the exported fields and methods of each type.
// It fails when exported API refers to a type of the module that is not
// listed (unexported or internal), when the API differs between
// linux/amd64, darwin/arm64 and windows/amd64, when a file none of them
// compiles exports names, and when .go files sit where Go ignores them or
// in a nested module. See lister.go and scan.go for the exact rules.
//
// Run from the parity directory:
//
//	go run ./cmd/gosurface
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	root := flag.String("root", "..", "directory of the module to list")
	out := flag.String("out", "surface/go.json", "file to write; - for stdout")
	name := flag.String("name", "voqalize", "id written for the module's root package")
	version := flag.String("version", "dev", "version written in source; keep \"dev\" for the committed file so it does not change on every commit")
	flag.Parse()

	if err := run(*root, *out, *name, *version); err != nil {
		fmt.Fprintln(os.Stderr, "gosurface:", err)
		os.Exit(1)
	}
}

func run(root, out, name, version string) error {
	s, err := List(root, name, version)
	if err != nil {
		return err
	}
	data, err := s.JSON()
	if err != nil {
		return err
	}
	if out == "-" {
		_, err = os.Stdout.Write(data)
		return err
	}
	return os.WriteFile(out, data, 0o644)
}
