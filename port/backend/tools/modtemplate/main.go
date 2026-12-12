// Command modtemplate makes a new module or plugin with the layout of
// port/docs/architecture.md. Run it from port/backend:
//
//	go run ./tools/modtemplate -name segment
//	go run ./tools/modtemplate -name mailjet -kind plugins
//
// `make module NAME=x` runs it. Then add x.New() to internal/app/modules.go.
package main

import (
	"bytes"
	"embed"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"mauticgo/internal/platform/module"
)

//go:embed files
var files embed.FS

// GoModule is the Go module path of port/backend.
const GoModule = "mauticgo"

type data struct {
	Name   string // module name and package name
	Import string // import path of the module root
}

func main() {
	name := flag.String("name", "", "module name, for example segment")
	kind := flag.String("kind", "modules", "modules or plugins")
	root := flag.String("root", ".", "port/backend directory")
	flag.Parse()
	dir, err := Create(*root, *kind, *name)
	if err != nil {
		fmt.Fprintln(os.Stderr, "modtemplate:", err)
		os.Exit(1)
	}
	fmt.Printf("created %s\nnext: add %s.New() to internal/app/modules.go\n", dir, *name)
}

// Render gives the files of a new module: the path relative to the module
// directory, and the gofmt-formatted content.
func Render(kind, name string) (map[string][]byte, error) {
	if kind != "modules" && kind != "plugins" {
		return nil, fmt.Errorf("kind %q must be modules or plugins", kind)
	}
	if err := module.ValidateName(name); err != nil {
		return nil, err
	}
	if token.IsKeyword(name) {
		return nil, fmt.Errorf("module name %q is a Go keyword", name)
	}
	d := data{Name: name, Import: GoModule + "/" + kind + "/" + name}
	out := map[string][]byte{}
	err := fs.WalkDir(files, "files", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		src, err := files.ReadFile(p)
		if err != nil {
			return err
		}
		t, err := template.New(p).Option("missingkey=error").Parse(string(src))
		if err != nil {
			return err
		}
		var b bytes.Buffer
		if err := t.Execute(&b, d); err != nil {
			return err
		}
		code, err := format.Source(b.Bytes())
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		out[strings.TrimSuffix(strings.TrimPrefix(p, "files/"), ".tmpl")] = code
		return nil
	})
	return out, err
}

// Create writes a new module under root/kind/name. It fails when the
// directory exists, so it never overwrites a module.
func Create(root, kind, name string) (string, error) {
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return "", fmt.Errorf("%s is not port/backend: %w", root, err)
	}
	out, err := Render(kind, name)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, kind, name)
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s exists", dir)
	}
	for p, code := range out {
		f := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(f, code, 0o644); err != nil {
			return "", err
		}
	}
	return dir, nil
}
