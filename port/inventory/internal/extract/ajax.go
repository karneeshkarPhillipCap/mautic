package extract

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"mauticinventory/internal/repo"
)

type AjaxAction struct {
	// Key is the value of the "action" request parameter, e.g. "lead:getLeadCount".
	// Core actions have no bundle prefix.
	Key        string   `json:"key"`
	Bundle     string   `json:"bundle"`
	Controller string   `json:"controller"`
	Method     string   `json:"method"`
	Params     []string `json:"params"`
	Returns    string   `json:"returns,omitempty"`
	// Inherited is set when the method is declared in a parent class.
	Inherited string `json:"inherited_from,omitempty"`
	// CallSites are files that send this action (JS, Twig or PHP).
	CallSites []Source `json:"call_sites,omitempty"`
	Source    Source   `json:"source"`
}

type AjaxCall struct {
	Action string `json:"action"`
	Source Source `json:"source"`
	// Resolved is false when no AjaxController method answers this action.
	Resolved bool `json:"resolved"`
}

const coreAjax = "Mautic\\CoreBundle\\Controller\\AjaxController"

// Ajax follows CoreBundle AjaxController::delegateAjaxAction and executeAjaxAction:
// "bundle:method" goes to Mautic\{Ucfirst(bundle)}Bundle\Controller\AjaxController
// (then Mautic{Ucfirst}Bundle), "plugin:bundle:method" to the MauticPlugin namespace,
// and "method" alone to the Core AjaxController. The target method is "{method}Action".
func Ajax(r *repo.Repo) *Result {
	res := &Result{Kind: "ajax"}
	var items []AjaxAction
	byKey := map[string]int{}
	for _, c := range prodClasses(r) {
		if shortName(c.FQCN) != "AjaxController" || !strings.Contains(c.FQCN, "\\Controller\\") {
			continue
		}
		if c.FQCN != coreAjax && !r.IsSubclass(c, coreAjax) && !r.IsSubclass(c, "Mautic\\CoreBundle\\Controller\\AjaxController") {
			res.Gaps = append(res.Gaps, Gap{"ajax", classSource(c), "AjaxController does not extend the Core AjaxController; it is not reached by delegateAjaxAction unless it has executeAjaxAction"})
		}
		bundle := bundleOf(r, c.File.Path)
		prefix := ajaxPrefix(c.FQCN)
		// Methods from the class and its parents (method_exists sees inherited methods).
		// Core methods are reachable through any bundle prefix, but list them only once under Core.
		seen := map[string]bool{}
		for _, anc := range r.Ancestors(c) {
			if anc.FQCN == coreAjax && c.FQCN != coreAjax {
				break
			}
			for i := range anc.Methods {
				m := &anc.Methods[i]
				if m.Visibility != "public" || m.Static || !strings.HasSuffix(m.Name, "Action") || len(m.Name) <= 6 {
					continue
				}
				if m.Name == "delegateAjaxAction" || m.Name == "executeAjaxAction" {
					continue
				}
				if seen[strings.ToLower(m.Name)] {
					continue
				}
				seen[strings.ToLower(m.Name)] = true
				name := strings.TrimSuffix(m.Name, "Action")
				a := AjaxAction{
					Key: prefix + name, Bundle: bundle, Controller: c.FQCN, Method: m.Name,
					Returns: m.ReturnType, Source: Source{anc.File.Path, m.Line},
				}
				if anc != c {
					a.Inherited = anc.FQCN
				}
				for _, p := range m.Params {
					t := p.Type
					if t != "" {
						t += " "
					}
					a.Params = append(a.Params, t+"$"+p.Name)
				}
				byKey[strings.ToLower(a.Key)] = len(items)
				items = append(items, a)
			}
		}
	}
	calls := ajaxCallSites(r, byKey)
	var unresolved []AjaxCall
	for i := range calls {
		k := strings.ToLower(normalizeAjaxKey(calls[i].Action))
		if ix, ok := byKey[k]; ok {
			calls[i].Resolved = true
			items[ix].CallSites = append(items[ix].CallSites, calls[i].Source)
			continue
		}
		// A bundle prefix also reaches inherited Core methods.
		if _, m, ok := strings.Cut(k, ":"); ok {
			if ix, ok := byKey[m[strings.LastIndex(m, ":")+1:]]; ok {
				calls[i].Resolved = true
				items[ix].CallSites = append(items[ix].CallSites, calls[i].Source)
				continue
			}
		}
		if !strings.Contains(k, ":") {
			continue // a bare word that is not a Core action is not an AJAX key (for example grapesjs "action: 'add'")
		}
		unresolved = append(unresolved, calls[i])
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
	res.Items = items
	res.Count = len(items)
	res.PerBundle = countBy(items, func(a AjaxAction) string { return a.Bundle })
	res.Extra = map[string]any{
		"dispatch": map[string]any{
			"route":      "mautic_core_ajax",
			"path":       "/s/ajax",
			"controller": coreAjax + "::delegateAjaxAction",
			"rule":       "action=bundle:method -> Mautic\\{Ucfirst(bundle)}Bundle\\Controller\\AjaxController::{method}Action, else Mautic\\Mautic{Ucfirst(bundle)}Bundle; action=plugin:bundle:method uses the MauticPlugin namespace; action=method runs on the Core AjaxController; requires IS_AUTHENTICATED_REMEMBERED",
		},
		"call_sites_total":     len(calls),
		"unresolved_calls":     unresolved,
		"actions_never_called": countUncalled(items),
	}
	for _, u := range unresolved {
		res.Gaps = append(res.Gaps, Gap{"ajax", u.Source, "call site action '" + u.Action + "' does not match an AjaxController method (dynamic, dead, or a different endpoint)"})
	}
	res.Gaps = append(res.Gaps, Gap{"ajax", Source{File: "app/bundles/CoreBundle/Assets/js"}, "call sites are found by regex on string literals; actions built at run time (string concatenation, variables) are not linked"})
	return res
}

func countUncalled(items []AjaxAction) int {
	n := 0
	for _, a := range items {
		if len(a.CallSites) == 0 {
			n++
		}
	}
	return n
}

// ajaxPrefix gives the action prefix that reaches a controller.
func ajaxPrefix(fqcn string) string {
	if fqcn == coreAjax {
		return ""
	}
	parts := strings.Split(fqcn, "\\")
	if len(parts) < 2 {
		return ""
	}
	b := strings.TrimSuffix(parts[1], "Bundle")
	if parts[0] == "MauticPlugin" {
		// plugin:focus:x and plugin:mauticFocus:x both work; the first is shorter.
		return "plugin:" + lcfirst(strings.TrimPrefix(b, "Mautic")) + ":"
	}
	return lcfirst(b) + ":"
}

func lcfirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// normalizeAjaxKey maps an action string to the key form used in items.
// "focus:x" (no plugin prefix) still reaches MauticPlugin only when a Mautic\FocusBundle
// exists, so it is kept as is; "plugin:mauticFocus:x" becomes "plugin:focus:x".
func normalizeAjaxKey(a string) string {
	parts := strings.Split(a, ":")
	if len(parts) == 3 && parts[0] == "plugin" {
		b := parts[1]
		if strings.HasPrefix(strings.ToLower(b), "mautic") {
			b = b[6:]
		}
		return "plugin:" + lcfirst(b) + ":" + parts[2]
	}
	if len(parts) == 2 {
		b := parts[0]
		if strings.HasPrefix(strings.ToLower(b), "mautic") && len(b) > 6 {
			b = b[6:]
		}
		return lcfirst(b) + ":" + parts[1]
	}
	return a
}

var ajaxCallRes = []*regexp.Regexp{
	regexp.MustCompile(`ajaxActionRequest\(\s*['"]([a-zA-Z:]+)['"]`),
	regexp.MustCompile(`[?&'"` + "`" + `]action=([a-zA-Z][a-zA-Z:]*)`),
	regexp.MustCompile(`\baction\s*:\s*['"]([a-zA-Z]+(?::[a-zA-Z]+){0,2})[&'"]`),
	regexp.MustCompile(`['"]action['"]?\s*[:=]>?\s*['"]([a-zA-Z]+(?::[a-zA-Z]+){1,2})['"]`),
	regexp.MustCompile(`\baction\s*:\s*['"]([a-zA-Z]+(?::[a-zA-Z]+){1,2})['"]`),
	regexp.MustCompile(`mautic_core_ajax['"]\s*,\s*\{\s*['"]?action['"]?\s*:\s*['"]([a-zA-Z:]+)['"]`),
}

// ajaxCallSites scans JS, Twig and PHP outside tests for action strings.
// A quoted "bundle:method" string also counts when it names a known action
// exactly (data-action attributes, loadAjaxColumn, token callbacks).
var ajaxQuoted = regexp.MustCompile("['\"`]((?:plugin:)?[a-z][a-zA-Z]+:[a-z][a-zA-Z]+)['\"`]")

func ajaxCallSites(r *repo.Repo, known map[string]int) []AjaxCall {
	var out []AjaxCall
	seen := map[string]bool{}
	for _, d := range []string{"app/bundles", "plugins"} {
		filepath.WalkDir(filepath.Join(r.Root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if e.IsDir() {
				if e.Name() == "node_modules" || e.Name() == "Tests" || e.Name() == "libraries" || e.Name() == "dist" || e.Name() == ".parcel-cache" {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(p)
			if ext != ".js" && ext != ".twig" && ext != ".php" {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			s := string(b)
			rel := r.Rel(p)
			if ext != ".php" {
				for _, m := range ajaxQuoted.FindAllStringSubmatchIndex(s, -1) {
					act := s[m[2]:m[3]]
					if _, ok := known[strings.ToLower(normalizeAjaxKey(act))]; !ok {
						continue
					}
					line := strings.Count(s[:m[0]], "\n") + 1
					key := rel + "|" + act + "|" + itoa(line)
					if !seen[key] {
						seen[key] = true
						out = append(out, AjaxCall{Action: act, Source: Source{rel, line}})
					}
				}
			}
			for _, re := range ajaxCallRes {
				for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
					act := s[m[2]:m[3]]
					line := strings.Count(s[:m[0]], "\n") + 1
					key := rel + "|" + act + "|" + itoa(line)
					if seen[key] {
						continue
					}
					seen[key] = true
					out = append(out, AjaxCall{Action: act, Source: Source{rel, line}})
				}
			}
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source.File != out[j].Source.File {
			return out[i].Source.File < out[j].Source.File
		}
		return out[i].Source.Line < out[j].Source.Line
	})
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
