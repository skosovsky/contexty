//go:build ignore

// Inventory test declarations independently of Go's active build constraints.
package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"log"
	"os"
	"path/filepath"
)

func inspect(path string) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
			names = append(names, fn.Name.Name)
		}
	}

	// Check even files invisible to every individual go list invocation.
	matched, live, other := false, false, false
	for _, tags := range [][]string{nil, {"race"}, {"integration", "race"}, {"e2e", "race"}, {"live", "race"}, {"fuzz"}} {
		ctx := build.Default
		ctx.BuildTags = tags
		ok, err := ctx.MatchFile(filepath.Dir(path), filepath.Base(path))
		if err != nil {
			return nil, err
		}
		if ok {
			matched = true
			if len(tags) > 0 && tags[0] == "live" {
				live = true
			} else {
				other = true
			}
		}
	}
	if !matched {
		return nil, fmt.Errorf("%s outside Make build profiles: %v", path, names)
	}
	for _, name := range names {
		if liveName, _ := filepath.Match("TestLive*", name); liveName && (!live || other) {
			return nil, fmt.Errorf("%s: %s must be isolated by the live build tag", path, name)
		}
	}
	return names, nil
}

func main() {
	sources := make(map[string][]string)
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return err
		}
		name := entry.Name()
		hidden, _ := filepath.Match("[._]*", name)
		if entry.IsDir() {
			if hidden || name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
				return filepath.SkipDir
			} else if !os.IsNotExist(err) {
				return err
			}
		} else if testFile, _ := filepath.Match("*_test.go", name); !hidden && testFile {
			if !entry.Type().IsRegular() {
				return fmt.Errorf("invalid test file %s", path)
			}
			names, err := inspect(path)
			if err != nil {
				return err
			}
			sources[path] = names
		}
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(sources); err != nil {
		log.Fatal(err)
	}
}
