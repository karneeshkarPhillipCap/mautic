// Command inventory builds the static inventory of the PHP Mautic app.
//
// Usage (from port/inventory):
//
//	go run ./cmd/inventory [-root ../..] [-out .] [kind ...]
//
// With no kind it runs every extractor and writes INVENTORY.md.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"mauticinventory/internal/extract"
	"mauticinventory/internal/repo"
)

func main() {
	root := flag.String("root", "../..", "Mautic repository root")
	out := flag.String("out", ".", "output directory for the JSON files and INVENTORY.md")
	flag.Parse()
	absRoot, err := filepath.Abs(*root)
	check(err)
	want := map[string]bool{}
	for _, k := range flag.Args() {
		want[k] = true
	}
	start := time.Now()
	r, err := repo.Load(absRoot)
	check(err)
	fmt.Fprintf(os.Stderr, "parsed %d PHP files, %d classes, %d files with parse errors in %s\n", len(r.Paths), len(r.Classes), len(r.ParseErrors), time.Since(start).Round(time.Millisecond))
	var results []*extract.Result
	for _, x := range extract.All() {
		if len(want) > 0 && !want[x.Name] {
			continue
		}
		t := time.Now()
		res := x.Run(r)
		results = append(results, res)
		check(writeJSON(filepath.Join(*out, x.Name+".json"), x, res))
		fmt.Fprintf(os.Stderr, "%-13s %6d items %4d gaps %s\n", x.Name, res.Count, len(res.Gaps), time.Since(t).Round(time.Millisecond))
	}
	if len(want) == 0 {
		dg := extract.BundleGraph(r)
		check(writeJSON(filepath.Join(*out, "bundle_graph.json"), extract.Extractor{Name: "bundle_graph", Desc: "Bundle import graph"}, dg))
		check(os.WriteFile(filepath.Join(*out, "INVENTORY.md"), []byte(extract.Report(r, results, dg)), 0o644))
	}
	if len(r.ParseErrors) > 0 {
		keys := make([]string, 0, len(r.ParseErrors))
		for k := range r.ParseErrors {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(os.Stderr, "parse error: %s\n", r.ParseErrors[k][0])
		}
	}
}

func writeJSON(path string, x extract.Extractor, res *extract.Result) error {
	doc := map[string]any{
		"kind":        x.Name,
		"description": x.Desc,
		"count":       res.Count,
		"per_bundle":  res.PerBundle,
		"gaps":        res.Gaps,
		"items":       res.Items,
	}
	for k, v := range res.Extra {
		doc[k] = v
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
