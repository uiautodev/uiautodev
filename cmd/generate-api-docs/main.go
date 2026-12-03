// Command generate-api-docs renders the API inventory from the Echo route
// registrations and their handler comments.
//
// Usage:
//
//	go generate ./webserver        # rewrite webserver/apidoc/openapi.gen.json and docs/api.md
//	go run ./cmd/generate-api-docs -check   # fail if the committed files are stale
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/uiautodev/uiautodev/internal/apidocgen"
)

func main() {
	check := flag.Bool("check", false, "verify the generated files are up to date instead of writing them")
	flag.Parse()

	root, err := apidocgen.FindRoot(".")
	if err != nil {
		fatal(err)
	}
	result, err := apidocgen.Generate(root)
	if err != nil {
		fatal(err)
	}

	targets := []struct {
		path    string
		content []byte
	}{
		{"webserver/apidoc/openapi.gen.json", result.OpenAPI},
		{"docs/api.md", result.Markdown},
	}
	for _, target := range targets {
		path := filepath.Join(root, target.path)
		if *check {
			current, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(current, target.content) {
				fatal(fmt.Errorf("%s is stale; run `go generate ./webserver`", target.path))
			}
			continue
		}
		if err := os.WriteFile(path, target.content, 0o644); err != nil {
			fatal(err)
		}
	}
	if !*check {
		fmt.Printf("generated %d routes\n", len(result.Routes))
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "generate-api-docs:", err)
	os.Exit(1)
}
