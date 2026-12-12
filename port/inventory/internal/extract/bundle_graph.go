package extract

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"mauticinventory/internal/repo"
)

// BundleEdge is "From imports To": non-test code of From names classes of To.
type BundleEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Refs counts distinct (file, class) pairs.
	Refs int `json:"refs"`
	// Files counts the files of From that name a class of To.
	Files int `json:"files"`
	// Layers counts refs by the sub-namespace of the target class (Entity, Model, Event, ...).
	Layers map[string]int `json:"by_target_layer"`
	// Twig counts template references from templates of From to the Twig namespace of To.
	Twig int `json:"twig_refs,omitempty"`
	// Back is true when the edge goes against the proposed port order (see feedback_edges).
	Back bool `json:"back_edge,omitempty"`
}

type BundleNode struct {
	Bundle  string `json:"bundle"`
	Plugin  bool   `json:"plugin"`
	Files   int    `json:"php_files"`
	Classes int    `json:"classes"`
	Out     int    `json:"depends_on"`
	In      int    `json:"used_by"`
	SCC     int    `json:"scc"`
	Order   int    `json:"port_order"`
}

var twigNSRe = regexp.MustCompile(`['"]@([A-Za-z]+)/`)

func BundleGraph(r *repo.Repo) *Result {
	res := &Result{Kind: "bundle_graph"}
	type key struct{ from, to string }
	edges := map[key]*BundleEdge{}
	files := map[key]map[string]bool{}
	nodes := map[string]*BundleNode{}
	for _, b := range r.Bundles {
		nodes[b.Name] = &BundleNode{Bundle: b.Name, Plugin: b.Plugin}
	}
	edge := func(from, to string) *BundleEdge {
		k := key{from, to}
		e := edges[k]
		if e == nil {
			e = &BundleEdge{From: from, To: to, Layers: map[string]int{}}
			edges[k] = e
			files[k] = map[string]bool{}
		}
		return e
	}
	entAdj := map[string]map[string]int{} // Entity/ files of A that name Entity classes of B
	for _, p := range r.Paths {
		if repo.IsTest(p) {
			continue
		}
		b := r.BundleOfPath(p)
		if b == nil {
			continue
		}
		f := r.Files[p]
		nodes[b.Name].Files++
		nodes[b.Name].Classes += len(f.Classes)
		for ref := range fileRefs(f) {
			to := r.BundleOfClass(ref)
			if to == "" || to == b.Name {
				continue
			}
			e := edge(b.Name, to)
			e.Refs++
			files[key{b.Name, to}][p] = true
			parts := strings.Split(ref, "\\")
			layer := "(root)"
			if len(parts) > 3 {
				layer = parts[2]
			}
			e.Layers[layer]++
			if strings.Contains(p, "/Entity/") && layer == "Entity" {
				if entAdj[b.Name] == nil {
					entAdj[b.Name] = map[string]int{}
				}
				entAdj[b.Name][to]++
			}
		}
	}
	// Twig layer: templates of bundle A that name @B/ templates.
	twigNS := map[string]string{}
	for _, b := range r.Bundles {
		ns := strings.TrimSuffix(b.Name, "Bundle")
		if !b.Plugin {
			ns = "Mautic" + ns
		}
		twigNS[ns] = b.Name
	}
	for _, b := range r.Bundles {
		views := filepath.Join(r.Root, b.Dir, "Resources", "views")
		filepath.WalkDir(views, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".twig") {
				return nil
			}
			src, _ := os.ReadFile(p)
			for _, m := range twigNSRe.FindAllStringSubmatch(string(src), -1) {
				if to, ok := twigNS[m[1]]; ok && to != b.Name {
					edge(b.Name, to).Twig++
				}
			}
			return nil
		})
	}
	var list []*BundleEdge
	for k, e := range edges {
		e.Files = len(files[k])
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].From != list[j].From {
			return list[i].From < list[j].From
		}
		return list[i].To < list[j].To
	})
	// the PHP graph decides the order; Twig-only edges are reported but do not order bundles
	names := sortedKeys(nodes)
	adj := map[string]map[string]int{}
	phpEdges := 0
	for _, e := range list {
		if e.Refs == 0 {
			continue
		}
		phpEdges++
		if adj[e.From] == nil {
			adj[e.From] = map[string]int{}
		}
		adj[e.From][e.To] = e.Refs
		nodes[e.From].Out++
		nodes[e.To].In++
	}
	sccs := tarjan(names, adj)
	sccOf := map[string]int{}
	for i, c := range sccs {
		for _, n := range c {
			sccOf[n] = i
		}
	}
	// Tarjan emits SCCs in reverse topological order of the condensation:
	// an SCC comes after every SCC it depends on. That is the port order (dependencies first).
	order := []string{}
	type cycle struct {
		Bundles []string `json:"bundles"`
		// Order is the proposed order inside the cycle (dependencies first), by a weighted feedback arc heuristic.
		Order []string `json:"order"`
		// Feedback lists the edges that go against Order: removing them breaks every cycle in this SCC.
		Feedback       []map[string]any `json:"feedback_edges"`
		FeedbackRefs   int              `json:"feedback_refs"`
		InternalRefs   int              `json:"internal_refs"`
		MutualPairs    []map[string]any `json:"mutual_pairs"`
		InternalEdges  int              `json:"internal_edges"`
		AcyclicIfDrop  []string         `json:"acyclic_if_removed,omitempty"`
		LargestBundles []string         `json:"-"`
	}
	var cycles []cycle
	back := map[key]bool{}
	for i, c := range sccs {
		inner := c
		if len(c) > 1 {
			inner = fasOrder(c, adj)
			cy := cycle{Bundles: append([]string(nil), c...), Order: inner}
			sort.Strings(cy.Bundles)
			pos := map[string]int{}
			for j, n := range inner {
				pos[n] = j
			}
			for _, a := range inner {
				for _, b := range sortedKeys(adj[a]) {
					w := adj[a][b]
					if sccOf[b] != i {
						continue
					}
					cy.InternalRefs += w
					cy.InternalEdges++
					// a depends on b, so b must come first; an edge to a later bundle is a back edge
					if pos[b] > pos[a] {
						back[key{a, b}] = true
						cy.Feedback = append(cy.Feedback, map[string]any{"from": a, "to": b, "refs": w})
						cy.FeedbackRefs += w
					}
					if a < b && adj[b][a] > 0 {
						cy.MutualPairs = append(cy.MutualPairs, map[string]any{"a": a, "b": b, "a_to_b": w, "b_to_a": adj[b][a]})
					}
				}
			}
			// the loop above visits edges in a fixed order, so a stable sort gives the same output on every run
			sort.SliceStable(cy.Feedback, func(x, y int) bool { return cy.Feedback[x]["refs"].(int) > cy.Feedback[y]["refs"].(int) })
			sort.SliceStable(cy.MutualPairs, func(x, y int) bool {
				return cy.MutualPairs[x]["a_to_b"].(int)+cy.MutualPairs[x]["b_to_a"].(int) > cy.MutualPairs[y]["a_to_b"].(int)+cy.MutualPairs[y]["b_to_a"].(int)
			})
			// single bundles whose removal makes the SCC acyclic
			for _, n := range c {
				rest := []string{}
				for _, m := range c {
					if m != n {
						rest = append(rest, m)
					}
				}
				ok := true
				for _, s := range tarjan(rest, adj) {
					if len(s) > 1 {
						ok = false
						break
					}
				}
				if ok {
					cy.AcyclicIfDrop = append(cy.AcyclicIfDrop, n)
				}
			}
			cycles = append(cycles, cy)
		}
		order = append(order, inner...)
	}
	for j, n := range order {
		nodes[n].Order = j + 1
		nodes[n].SCC = sccOf[n]
	}
	for _, e := range list {
		e.Back = back[key{e.From, e.To}]
	}
	var nodeList []BundleNode
	for _, n := range order {
		nodeList = append(nodeList, *nodes[n])
	}
	// layers: the longest path (in the condensation) from a bundle with no deps
	level := map[int]int{}
	for i, c := range sccs {
		l := 0
		for _, a := range c {
			for b := range adj[a] {
				if j := sccOf[b]; j != i && level[j]+1 > l {
					l = level[j] + 1
				}
			}
		}
		level[i] = l
	}
	levels := map[int][]string{}
	for _, n := range order {
		levels[level[sccOf[n]]] = append(levels[level[sccOf[n]]], n)
	}
	var levelList [][]string
	for l := 0; l < len(levels); l++ {
		sort.Strings(levels[l])
		levelList = append(levelList, levels[l])
	}
	twigOnly := []string{}
	for _, e := range list {
		if e.Refs == 0 && e.Twig > 0 {
			twigOnly = append(twigOnly, e.From+" -> "+e.To)
		}
	}
	// the data model graph: only Entity -> Entity references, for the schema port order
	entNames := []string{}
	for n := range nodes {
		entNames = append(entNames, n)
	}
	sort.Strings(entNames)
	var entOrder []string
	var entCycles []map[string]any
	for _, c := range tarjan(entNames, entAdj) {
		if len(c) > 1 {
			o := fasOrder(c, entAdj)
			pos := map[string]int{}
			for j, n := range o {
				pos[n] = j
			}
			var fb []string
			for _, a := range o {
				for _, b := range sortedKeys(entAdj[a]) {
					if pos[b] > pos[a] && slicesContains(c, b) {
						fb = append(fb, a+" -> "+b)
					}
				}
			}
			entCycles = append(entCycles, map[string]any{"bundles": c, "order": o, "feedback_edges": fb})
			c = o
		}
		for _, n := range c {
			if len(entAdj[n]) > 0 || entIn(entAdj, n) {
				entOrder = append(entOrder, n)
			}
		}
	}
	var entEdges []map[string]any
	for _, a := range sortedKeys(entAdj) {
		for _, b := range sortedKeys(entAdj[a]) {
			entEdges = append(entEdges, map[string]any{"from": a, "to": b, "refs": entAdj[a][b]})
		}
	}
	totalRefs := 0
	for _, e := range list {
		totalRefs += e.Refs
	}
	res.Items = list
	res.Count = len(list)
	res.PerBundle = map[string]int{}
	for _, e := range list {
		if e.Refs > 0 {
			res.PerBundle[e.From]++
		}
	}
	res.Gaps = []Gap{
		{"bundle_graph", Source{File: "app/bundles"}, "an edge is a class name in non-test PHP: use imports, qualified names and FQCN strings; service ids, event name strings, route names, translation keys and JS calls across bundles are not edges"},
		{"bundle_graph", Source{File: "app/bundles"}, "Twig refs (@MauticX/...) are counted on the edges but do not change the order"},
		{"bundle_graph", Source{File: "app/bundles"}, "the order inside a cycle comes from a greedy feedback arc set heuristic (Eades, Lin and Smyth, weighted by refs); it is a proposal, not the minimum cut"},
	}
	res.Extra = map[string]any{
		"nodes":           nodeList,
		"port_order":      order,
		"levels":          levelList,
		"cycles":          cycles,
		"scc_count":       len(sccs),
		"edges_with_php":  phpEdges,
		"total_refs":      totalRefs,
		"twig_only_edges": twigOnly,
		"entity_graph": map[string]any{
			"note":   "Entity/ files of a bundle that name Entity classes of another bundle; the order is for the schema and repository port",
			"edges":  entEdges,
			"order":  entOrder,
			"cycles": entCycles,
		},
		"order_definition": "dependencies first: a bundle comes after every bundle it imports, except along the feedback edges of its cycle",
	}
	return res
}

// tarjan returns the strongly connected components of the graph restricted to nodes,
// in reverse topological order (dependencies first). Nodes are visited in sorted order.
func tarjan(nodes []string, adj map[string]map[string]int) [][]string {
	in := map[string]bool{}
	for _, n := range nodes {
		in[n] = true
	}
	index := map[string]int{}
	low := map[string]int{}
	on := map[string]bool{}
	var stack []string
	var out [][]string
	i := 0
	var strong func(v string)
	strong = func(v string) {
		index[v], low[v] = i, i
		i++
		stack = append(stack, v)
		on[v] = true
		for _, w := range sortedKeys(adj[v]) {
			if !in[w] {
				continue
			}
			if _, seen := index[w]; !seen {
				strong(w)
				low[v] = min(low[v], low[w])
			} else if on[w] {
				low[v] = min(low[v], index[w])
			}
		}
		if low[v] == index[v] {
			var c []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				on[w] = false
				c = append(c, w)
				if w == v {
					break
				}
			}
			sort.Strings(c)
			out = append(out, c)
		}
	}
	for _, n := range nodes {
		if _, seen := index[n]; !seen {
			strong(n)
		}
	}
	return out
}

// fasOrder orders the nodes of one SCC so that few refs point forward (dependencies first).
// It is the Eades-Lin-Smyth greedy heuristic on weighted edges, where an edge a->b means
// "a depends on b", so b should come before a.
func fasOrder(nodes []string, adj map[string]map[string]int) []string {
	left := map[string]bool{}
	for _, n := range nodes {
		left[n] = true
	}
	outW := func(n string) (w int) {
		for m, x := range adj[n] {
			if left[m] && m != n {
				w += x
			}
		}
		return
	}
	inW := func(n string) (w int) {
		for m := range left {
			if m != n {
				w += adj[m][n]
			}
		}
		return
	}
	var first, last []string // first: dependencies (sinks), last: dependents (sources)
	for len(left) > 0 {
		changed := true
		for changed {
			changed = false
			for _, n := range sortedKeys(left) {
				if outW(n) == 0 { // depends on nothing left: port it early
					first = append(first, n)
					delete(left, n)
					changed = true
				} else if inW(n) == 0 { // nothing left depends on it: port it late
					last = append([]string{n}, last...)
					delete(left, n)
					changed = true
				}
			}
		}
		if len(left) == 0 {
			break
		}
		// pick the node that is most "depended on": in - out is the largest
		best, bestD := "", 0
		for _, n := range sortedKeys(left) {
			d := inW(n) - outW(n)
			if best == "" || d > bestD {
				best, bestD = n, d
			}
		}
		first = append(first, best)
		delete(left, best)
	}
	return append(first, last...)
}

func entIn(adj map[string]map[string]int, n string) bool {
	for _, m := range adj {
		if m[n] > 0 {
			return true
		}
	}
	return false
}
