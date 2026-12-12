package extract

import (
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strings"

	"mauticinventory/internal/php"
	"mauticinventory/internal/repo"
)

type Route struct {
	Name         string         `json:"name"`
	Path         string         `json:"path"`
	Controller   string         `json:"controller"`
	Methods      []string       `json:"methods"`
	Requirements map[string]any `json:"requirements,omitempty"`
	Defaults     map[string]any `json:"defaults,omitempty"`
	Group        string         `json:"group"`  // public, main, api, catchall, attribute, api_platform, vendor
	Origin       string         `json:"origin"` // config, config:standard_entity, attribute, api_resource, vendor
	Bundle       string         `json:"bundle"`
	Order        int            `json:"order"` // match order in the final router (lower first)
	Derived      bool           `json:"derived,omitempty"`
	Note         string         `json:"note,omitempty"`
	Extra        map[string]any `json:"extra,omitempty"`
	Source       Source         `json:"source"`
	_            struct{}
}

var standards = []struct{ suffix, action, method, path string }{
	{"getall", "getEntities", "GET", ""},
	{"getone", "getEntity", "GET", "/{id}"},
	{"new", "newEntity", "POST", "/new"},
	{"newbatch", "newEntities", "POST", "/batch/new"},
	{"editbatchput", "editEntities", "PUT", "/batch/edit"},
	{"editbatchpatch", "editEntities", "PATCH", "/batch/edit"},
	{"editput", "editEntity", "PUT", "/{id}/edit"},
	{"editpatch", "editEntity", "PATCH", "/{id}/edit"},
	{"deletebatch", "deleteEntities", "DELETE", "/batch/delete"},
	{"delete", "deleteEntity", "DELETE", "/{id}/delete"},
}

var idPlaceholder = regexp.MustCompile(`\{(.*?Id)\}`)

// Routes follows CoreBundle/Loader/RouteLoader.php, CoreSubscriber::onBuildRoute
// and app/config/routing.php.
func Routes(r *repo.Repo) *Result {
	res := &Result{Kind: "routes"}
	groups := map[string][]Route{}
	for _, cf := range configFiles(r) {
		routes := arr(cf.Value, "routes")
		if routes == nil {
			continue
		}
		for gi, gk := range routes.Keys {
			group := repo.KeyString(gk)
			ga, _ := routes.Vals[gi].(*repo.Array)
			if ga == nil {
				continue
			}
			for ri, rk := range ga.Keys {
				name := repo.KeyString(rk)
				d, _ := ga.Vals[ri].(*repo.Array)
				src := Source{File: cf.File.Path, Line: lineOf(cf.File.Return, "routes", group, name)}
				if d == nil {
					res.Gaps = append(res.Gaps, Gap{"routes", src, "route details are not a literal array"})
					continue
				}
				if se, _ := d.Get("standard_entity"); group == "api" && truthy(se) {
					base, _ := d.Get("name")
					pathBase, _ := d.Get("path")
					ctrl, _ := d.Get("controller")
					supported := map[string]bool{}
					if se, ok := d.Get("supported_endpoints"); ok {
						for _, s := range repo.Strings(se) {
							supported[s] = true
						}
					}
					for _, st := range standards {
						if len(supported) > 0 && !supported[st.suffix] {
							continue
						}
						// CoreSubscriber builds the route from the standard keys
						// only: the entry's own defaults and other keys are dropped.
						det := &repo.Array{}
						det.Set("path", repo.StrOr(pathBase)+st.path)
						det.Set("controller", repo.StrOr(ctrl)+"::"+st.action+"Action")
						det.Set("method", st.method)
						rt := buildRoute(group, "mautic_api_"+repo.StrOr(base)+"_"+st.suffix, det)
						rt.Origin = "config:standard_entity"
						rt.Note = "expanded from " + name
						rt.Bundle, rt.Source = cf.Bundle.Name, src
						groups[group] = append(groups[group], rt)
					}
					continue
				}
				rt := buildRoute(group, name, d)
				rt.Origin = "config"
				rt.Bundle, rt.Source = cf.Bundle.Name, src
				groups[group] = append(groups[group], rt)
			}
		}
	}
	for g, rs := range groups {
		if g != "public" && g != "main" && g != "api" && g != "catchall" {
			res.Gaps = append(res.Gaps, Gap{"routes", rs[0].Source, "unknown route group " + g + "; RouteLoader never loads it"})
		}
	}

	attr := attributeRoutes(r, res)
	apiPlatform := apiPlatformRoutes(r, res)

	// Final router order: routing.php adds api_platform first, then the mautic loader:
	// public, elfinder, api (/api), main (/s, with uploader), attributes (sorted), catchall.
	var all []Route
	all = append(all, apiPlatform...)
	all = append(all, prefixed(groups["public"], "")...)
	all = append(all, vendorRoutes("elfinder")...)
	all = append(all, prefixed(groups["api"], "/api")...)
	main := prefixed(groups["main"], "/s")
	main = append(main, prefixed(vendorRoutes("uploader"), "/s")...)
	all = append(all, main...)
	all = append(all, sortBySpecificity(attr)...)
	all = append(all, prefixed(groups["catchall"], "")...)
	all = append(all, vendorRoutes("dev")...)

	// Later routes with the same name replace earlier ones in a RouteCollection
	// (the earlier position is dropped, the new one is appended).
	seen := map[string]int{}
	var final []Route
	for _, rt := range all {
		if i, ok := seen[rt.Name]; ok {
			old := final[i]
			res.Gaps = append(res.Gaps, Gap{"routes", rt.Source, fmt.Sprintf("route name %s is defined twice; %s replaces %s", rt.Name, rt.Source.File, old.Source.File)})
			final[i].Name = ""
		}
		seen[rt.Name] = len(final)
		final = append(final, rt)
	}
	var out []Route
	for _, rt := range final {
		if rt.Name == "" {
			continue
		}
		rt.Order = len(out) + 1
		out = append(out, rt)
	}
	res.Items = out
	res.Count = len(out)
	res.PerBundle = countBy(out, func(r Route) string { return r.Bundle })
	res.Extra = map[string]any{
		"per_group":  countBy(out, func(r Route) string { return r.Group }),
		"per_origin": countBy(out, func(r Route) string { return r.Origin }),
		"load_order": []string{
			"api_platform (app/config/routing.php, prefix /api/v2)",
			"public (config 'public')",
			"elfinder (vendor FMElfinderBundle routing.yaml)",
			"api (config 'api', prefix /api)",
			"main (config 'main' + oneup uploader, prefix /s)",
			"attribute (#[Route] in app/bundles/*/Controller, sorted by specificity)",
			"catchall (config 'catchall')",
			"dev only: /_wdt, /_profiler (routing_dev.php)",
		},
	}
	return res
}

func truthy(v repo.Value) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case string:
		return x != "" && x != "0"
	case nil:
		return false
	}
	return true
}

func toMap(v repo.Value) map[string]any {
	a, ok := v.(*repo.Array)
	if !ok || a.Len() == 0 {
		return nil
	}
	m := map[string]any{}
	for i, k := range a.Keys {
		m[repo.KeyString(k)] = a.Vals[i]
	}
	return m
}

// buildRoute copies CoreSubscriber::addRouteToCollection.
func buildRoute(group, name string, d *repo.Array) Route {
	rt := Route{Name: name, Group: group}
	path, _ := d.Get("path")
	rt.Path = repo.StrOr(path)
	defaults := toMap(get(d, "defaults"))
	if defaults == nil {
		defaults = map[string]any{}
	}
	if c, ok := d.Get("controller"); ok {
		rt.Controller = repo.StrOr(c)
		defaults["_controller"] = rt.Controller
	}
	if f, ok := d.Get("format"); ok {
		defaults["_format"] = f
	} else if group == "api" {
		defaults["_format"] = "json"
	}
	if m, ok := d.Get("method"); ok {
		rt.Methods = repo.Strings(m)
	} else if group == "api" {
		rt.Methods = []string{"GET"}
	}
	req := toMap(get(d, "requirements"))
	if req == nil {
		req = map[string]any{}
	}
	if strings.Contains(rt.Path, "{page}") {
		setDefault(defaults, "page", int64(0))
		setDefault(req, "page", `\d+`)
	}
	if strings.Contains(rt.Path, "{objectId}") {
		setDefault(defaults, "objectId", int64(0))
		setDefault(req, "objectId", `[a-zA-Z0-9_-]+`)
	}
	if group == "api" {
		if strings.Contains(rt.Path, "{id}") {
			if _, ok := req["page"]; !ok {
				req["id"] = `\d+`
			}
		}
		for _, m := range idPlaceholder.FindAllStringSubmatch(rt.Path, -1) {
			setDefault(req, m[1], `\d+`)
		}
	}
	rt.Defaults, rt.Requirements = nilIfEmpty(defaults), nilIfEmpty(req)
	extra := map[string]any{}
	for i, k := range d.Keys {
		switch ks := repo.KeyString(k); ks {
		case "path", "controller", "method", "defaults", "requirements", "format", "standard_entity", "name", "supported_endpoints":
		default:
			extra[ks] = d.Vals[i]
		}
	}
	if len(extra) > 0 {
		rt.Extra = extra
		rt.Note = strings.TrimSpace(rt.Note + " config keys outside the RouteLoader contract are ignored by the loader")
	}
	return rt
}

func get(a *repo.Array, k string) repo.Value { v, _ := a.Get(k); return v }

func setDefault(m map[string]any, k string, v any) {
	if cur, ok := m[k]; !ok || cur == nil {
		m[k] = v
	}
}

func nilIfEmpty(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	return m
}

func prefixed(rs []Route, prefix string) []Route {
	out := make([]Route, len(rs))
	for i, rt := range rs {
		if prefix != "" {
			rt.Path = prefix + rt.Path
		}
		out[i] = rt
	}
	return out
}

// attributeRoutes reads #[Route] on methods of controllers under app/bundles/*/Controller.
// The loader only globs app/bundles, so plugin attributes would not load.
func attributeRoutes(r *repo.Repo, res *Result) []Route {
	var out []Route
	for _, c := range prodClasses(r) {
		p := c.File.Path
		inCore := strings.HasPrefix(p, "app/bundles/") && strings.Contains(p, "/Controller/")
		ctx := repo.Ctx{File: c.File, Class: c}
		classAttrs := findAttrs(c.Attrs, "Symfony\\Component\\Routing\\Attribute\\Route", "Symfony\\Component\\Routing\\Annotation\\Route")
		if len(classAttrs) > 0 {
			res.Gaps = append(res.Gaps, Gap{"routes", classSource(c), "class-level #[Route] prefix is not applied"})
		}
		for _, m := range c.Methods {
			for _, a := range findAttrs(m.Attrs, "Symfony\\Component\\Routing\\Attribute\\Route", "Symfony\\Component\\Routing\\Annotation\\Route") {
				src := Source{File: p, Line: a.Line}
				if !inCore {
					res.Gaps = append(res.Gaps, Gap{"routes", src, "#[Route] outside app/bundles/*/Controller is not loaded by RouteLoader"})
					continue
				}
				rt := Route{Group: "attribute", Origin: "attribute", Bundle: bundleOf(r, p), Source: src}
				pv, _ := r.ArgVal(a.Args, "path", 0, ctx)
				if pa, ok := pv.(*repo.Array); ok {
					rt.Note = "localized paths"
					rt.Extra = map[string]any{"paths": pa}
				} else {
					rt.Path = repo.StrOr(pv)
				}
				nv, ok := r.ArgVal(a.Args, "name", 1, ctx)
				if ok {
					rt.Name = repo.StrOr(nv)
				} else {
					// Symfony default name: lowercased class and method with "_"
					rt.Name = strings.ToLower(strings.ReplaceAll(c.FQCN, "\\", "_") + "_" + m.Name)
					rt.Derived = true
				}
				rt.Controller = c.FQCN + "::" + m.Name
				// The Route constructor reads the inline {name<req>?default}
				// values first (setPath); the attribute requirements and
				// defaults, with the method parameter defaults, override them.
				// The parameter defaults match on the raw path, so {page?}
				// does not get one (AttributeClassLoader lines 200-214).
				explicitReq := toMap(r.Eval(php.FindArg(a.Args, "requirements", 2), ctx))
				explicitDef := toMap(r.Eval(php.FindArg(a.Args, "defaults", 4), ctx))
				if explicitDef == nil {
					explicitDef = map[string]any{}
				}
				// The Route attribute constructor puts locale, format and
				// stateless into the defaults as _locale, _format, _stateless.
				for k, pos := range map[string]int{"locale": 10, "format": 11, "stateless": 13} {
					if v, ok := r.ArgVal(a.Args, k, pos, ctx); ok && v != nil {
						explicitDef["_"+k] = v
					}
				}
				paramDefaults(r, m, ctx, &rt, explicitDef)
				rt.Defaults = map[string]any{}
				rt.Path = inlinePlaceholders(rt.Path, &rt)
				maps.Copy(rt.Defaults, explicitDef)
				if len(explicitReq) > 0 {
					if rt.Requirements == nil {
						rt.Requirements = map[string]any{}
					}
					maps.Copy(rt.Requirements, explicitReq)
				}
				rt.Defaults["_controller"] = rt.Controller
				if mv, ok := r.ArgVal(a.Args, "methods", 6, ctx); ok {
					rt.Methods = repo.Strings(mv)
				}
				for _, k := range routeExtraArgs {
					if v, ok := r.ArgVal(a.Args, k.name, k.pos, ctx); ok {
						if rt.Extra == nil {
							rt.Extra = map[string]any{}
						}
						rt.Extra[k.name] = v
					}
				}
				out = append(out, rt)
			}
		}
	}
	return out
}

// routeExtraArgs are the other Route attribute constructor arguments, with
// their positions (vendor/symfony/routing/Attribute/Route.php).
var routeExtraArgs = []struct {
	name string
	pos  int
}{
	{"options", 3}, {"host", 5}, {"schemes", 7}, {"condition", 8}, {"priority", 9},
	{"locale", 10}, {"format", 11}, {"utf8", 12}, {"stateless", 13}, {"env", 14},
}

// paramDefaults copies AttributeClassLoader::addRoute (vendor/symfony/routing/
// Loader/AttributeClassLoader.php lines 200-214): a method parameter with a
// scalar or null default value gives the route default of the placeholder
// with the same name ({name} or {name:mapping}), unless one is set.
func paramDefaults(r *repo.Repo, m php.Method, ctx repo.Ctx, rt *Route, defaults map[string]any) {
	paths := []string{rt.Path}
	if pa, ok := rt.Extra["paths"].(*repo.Array); ok {
		paths = nil
		for _, v := range pa.Vals {
			paths = append(paths, repo.StrOr(v))
		}
	}
	for _, prm := range m.Params {
		if prm.Default == nil || prm.Variadic {
			continue
		}
		if v, set := defaults[prm.Name]; set && v != nil { // isset()
			continue
		}
		re := regexp.MustCompile(`\{(?:([^}:<]+):` + regexp.QuoteMeta(prm.Name) + `(?:\.[^}<]+)?|(` + regexp.QuoteMeta(prm.Name) + `))(?:<.*?>)?\}`)
		for _, path := range paths {
			sm := re.FindStringSubmatch(path)
			if sm == nil {
				continue
			}
			key := sm[1] + sm[2]
			switch v := r.Eval(prm.Default, ctx).(type) {
			case nil, bool, int64, float64, string:
				defaults[key] = v
			default:
				// A BackedEnum case would give its value; the extractor
				// cannot evaluate it.
				if _, isExpr := v.(repo.Expr); isExpr {
					rt.Note = strings.TrimPrefix(rt.Note+"; default of "+prm.Name+" is not evaluated", "; ")
				}
			}
			break
		}
	}
}

var inlineRe = regexp.MustCompile(`\{(!?\w+)(<[^>]*>)?(\?[^}]*)?\}`)

func inlinePlaceholders(path string, rt *Route) string {
	return inlineRe.ReplaceAllStringFunc(path, func(m string) string {
		sm := inlineRe.FindStringSubmatch(m)
		name := sm[1]
		if sm[2] != "" {
			if rt.Requirements == nil {
				rt.Requirements = map[string]any{}
			}
			rt.Requirements[strings.TrimPrefix(name, "!")] = sm[2][1 : len(sm[2])-1]
		}
		if sm[3] != "" {
			def := sm[3][1:]
			var v any = def
			if def == "" {
				v = nil
			}
			rt.Defaults[strings.TrimPrefix(name, "!")] = v
		}
		return "{" + name + "}"
	})
}

// sortBySpecificity copies RouteLoader::sortBySpecificity.
func sortBySpecificity(rs []Route) []Route {
	type entry struct {
		rt                          Route
		static, lastStatic, holders int
		order                       int
	}
	es := make([]entry, len(rs))
	for i, rt := range rs {
		e := entry{rt: rt, lastStatic: -1, order: i}
		pos := 0
		for _, seg := range strings.Split(rt.Path, "/") {
			if seg == "" {
				continue
			}
			if strings.Contains(seg, "{") {
				e.holders++
			} else {
				e.static++
				e.lastStatic = pos
			}
			pos++
		}
		es[i] = e
	}
	sort.SliceStable(es, func(i, j int) bool {
		a, b := es[i], es[j]
		if a.static != b.static {
			return a.static > b.static
		}
		if a.lastStatic != b.lastStatic {
			return a.lastStatic > b.lastStatic
		}
		if a.holders != b.holders {
			return a.holders < b.holders
		}
		return a.order < b.order
	})
	out := make([]Route, len(es))
	for i, e := range es {
		out[i] = e.rt
	}
	return out
}

// vendorRoutes lists routes that come from vendor bundles. vendor/ may be missing,
// so these are copied from the package versions in composer.lock.
func vendorRoutes(which string) []Route {
	v := func(name, path, ctrl string, methods []string, note string) Route {
		return Route{Name: name, Path: path, Controller: ctrl, Methods: methods, Group: "vendor", Origin: "vendor", Bundle: "(vendor)", Note: note,
			Source: Source{File: "app/bundles/CoreBundle/Loader/RouteLoader.php"}}
	}
	switch which {
	case "elfinder":
		// helios-ag/fm-elfinder-bundle 13.x Resources/config/routing.yaml
		return []Route{
			v("elfinder", "/elfinder/{instance}/{homeFolder}", "FM\\ElfinderBundle\\Controller\\ElFinderController::show", nil, "vendor helios-ag/fm-elfinder-bundle; defaults instance=default, homeFolder=''"),
			v("ef_connect", "/efconnect/{instance}/{homeFolder}", "FM\\ElfinderBundle\\Controller\\ElFinderController::load", nil, "vendor helios-ag/fm-elfinder-bundle; defaults instance=default, homeFolder=''"),
			v("ef_main_js", "/elfinder.main.js", "FM\\ElfinderBundle\\Controller\\ElFinderController::mainJS", nil, "vendor helios-ag/fm-elfinder-bundle"),
		}
	case "uploader":
		// oneup/uploader-bundle: one route per mapping, _uploader/{mapping}/upload, POST/PUT/PATCH
		return []Route{
			v("_uploader_upload_asset", "/_uploader/asset/upload", "Mautic\\AssetBundle\\Controller\\UploadController::upload", []string{"POST", "PUT", "PATCH"}, "vendor oneup/uploader-bundle, mapping 'asset' with the custom frontend Mautic\\AssetBundle\\Controller\\UploadController"),
		}
	case "dev":
		return []Route{
			v("_wdt", "/_wdt/{token}", "web_profiler.controller.profiler::toolbarAction", nil, "dev env only (routing_dev.php)"),
			v("_profiler_*", "/_profiler/...", "web_profiler.controller.profiler", nil, "dev env only (routing_dev.php); the profiler route set"),
		}
	}
	return nil
}

var apiOps = map[string]struct {
	method     string
	collection bool
}{
	"GetCollection": {"GET", true}, "Post": {"POST", true}, "Get": {"GET", false},
	"Put": {"PUT", false}, "Patch": {"PATCH", false}, "Delete": {"DELETE", false},
}

// apiOperationPos and apiResourcePos are the constructor positions of the
// arguments that apiPlatformRoutes reads (vendor/api-platform/core/src/
// Metadata: the HTTP operation classes share one constructor order). A key
// that is missing reads the argument only by name.
var apiOperationPos = map[string]int{"uriTemplate": 0, "routeName": 7, "defaults": 8, "stateless": 11, "controller": 18, "security": 45}

var apiResourcePos = map[string]int{"shortName": 1, "operations": 4, "defaults": 10, "stateless": 13, "controller": 20, "normalizationContext": 26, "denormalizationContext": 27}

// argPos gives the position of name in m, or -1 (by name only).
func argPos(m map[string]int, name string) int {
	if p, ok := m[name]; ok {
		return p
	}
	return -1
}

// apiPlatformRoutes reads #[ApiResource] operations. routing.php adds the prefix /api/v2/.
func apiPlatformRoutes(r *repo.Repo, res *Result) []Route {
	var out []Route
	for _, c := range prodClasses(r) {
		for _, a := range findAttrs(c.Attrs, "ApiPlatform\\Metadata\\ApiResource", "ApiResource") {
			ctx := repo.Ctx{File: c.File, Class: c}
			short := shortName(c.FQCN)
			// A null shortName is the same as none: API Platform uses the class name.
			if sv, ok := r.ArgVal(a.Args, "shortName", argPos(apiResourcePos, "shortName"), ctx); ok && sv != nil {
				short = repo.StrOr(sv)
			}
			norm := r.Eval(php.FindArg(a.Args, "normalizationContext", argPos(apiResourcePos, "normalizationContext")), ctx)
			denorm := r.Eval(php.FindArg(a.Args, "denormalizationContext", argPos(apiResourcePos, "denormalizationContext")), ctx)
			opsExpr, _ := php.FindArg(a.Args, "operations", argPos(apiResourcePos, "operations")).(*php.ArrayLit)
			if opsExpr == nil {
				res.Gaps = append(res.Gaps, Gap{"routes", Source{c.File.Path, a.Line}, "ApiResource without a literal operations list; default operations not listed"})
				continue
			}
			for _, it := range opsExpr.Items {
				n, ok := it.Val.(*php.New)
				if !ok {
					continue
				}
				// cascadeFromResource: an operation value that is null takes
				// the resource value (WithResourceTrait::copyFrom).
				inherited := func(name string) (repo.Value, bool) {
					if v, ok := r.ArgVal(n.Args, name, argPos(apiOperationPos, name), ctx); ok && v != nil {
						return v, true
					}
					if v, ok := r.ArgVal(a.Args, name, argPos(apiResourcePos, name), ctx); ok && v != nil {
						return v, true
					}
					return nil, false
				}
				if v, ok := r.ArgVal(n.Args, "routeName", argPos(apiOperationPos, "routeName"), ctx); ok && truthy(v) {
					// ApiLoader skips an operation with a routeName ("if ($operation->getRouteName())").
					continue
				}
				opName := shortName(n.Class)
				op, known := apiOps[opName]
				if !known {
					res.Gaps = append(res.Gaps, Gap{"routes", Source{c.File.Path, n.Line()}, "unknown API Platform operation " + opName})
					continue
				}
				rt := Route{Group: "api_platform", Origin: "api_resource", Bundle: bundleOf(r, c.File.Path), Source: Source{c.File.Path, n.Line()}}
				rt.Methods = []string{op.method}
				uri := ""
				if uv, ok := r.ArgVal(n.Args, "uriTemplate", argPos(apiOperationPos, "uriTemplate"), ctx); ok && uv != nil {
					// A null uriTemplate is the same as none: API Platform derives the path.
					uri = repo.StrOr(uv)
				} else {
					seg := pathSegment(short, "_")
					uri = "/" + seg
					if !op.collection {
						uri += "/{id}"
					}
					rt.Derived = true
					rt.Note = "no uriTemplate: path derived from the shortName (tableize + pluralize); check with debug:router"
					if dash := pathSegment(short, "-"); dash != seg {
						rt.Note += "; with the dash path segment generator it is /" + dash
					}
				}
				// API Platform adds "{._format}" only to a derived uriTemplate.
				// The name uses the template; the path shows the optional
				// format as ".{_format}", as debug:router does.
				if rt.Derived {
					uri += "{._format}"
				}
				rt.Path = "/api/v2" + strings.ReplaceAll(uri, "{._format}", ".{_format}")
				// MainControllerResourceMetadataCollectionFactory sets the main
				// controller only when the operation has no controller.
				rt.Controller = "api_platform.symfony.main_controller"
				if cv, ok := inherited("controller"); ok {
					rt.Controller = repo.StrOr(cv)
				}
				rt.Name = "_api_" + uri + "_" + strings.ToLower(op.method)
				if op.collection && op.method == "GET" {
					rt.Name += "_collection"
				}
				rt.Requirements = nil
				// ApiLoader: _stateless is Operation::getStateless() (null
				// unless set), and "_format" => null makes the suffix optional.
				var stateless any
				if sv, ok := inherited("stateless"); ok {
					stateless = sv
				}
				rt.Defaults = map[string]any{"_controller": rt.Controller, "_stateless": stateless, "_api_resource_class": c.FQCN, "_api_operation_name": rt.Name}
				if dv, ok := inherited("defaults"); ok {
					for k, v := range toMap(dv) {
						if _, set := rt.Defaults[k]; !set {
							rt.Defaults[k] = v
						}
					}
				}
				if _, set := rt.Defaults["_format"]; !set {
					rt.Defaults["_format"] = nil
				}
				extra := map[string]any{}
				if sv, ok := r.ArgVal(n.Args, "security", argPos(apiOperationPos, "security"), ctx); ok {
					extra["security"] = sv
				}
				if norm != nil {
					extra["normalizationContext"] = norm
				}
				if denorm != nil && op.method != "GET" && op.method != "DELETE" {
					extra["denormalizationContext"] = denorm
				}
				for _, ar := range n.Args {
					if ar.Name != "" && ar.Name != "uriTemplate" && ar.Name != "security" {
						extra[ar.Name] = r.Eval(ar.Val, ctx)
					}
				}
				rt.Extra = extra
				out = append(out, rt)
			}
		}
	}
	res.Gaps = append(res.Gaps, Gap{"routes", Source{File: "app/config/routing.php"}, "API Platform also adds docs, entrypoint, contexts and genid routes under /api/v2; these are vendor routes and are not listed"})
	return out
}

// pathSegment mimics API Platform's path segment generators: tableize the
// shortName with sep, then pluralize. The pluralizer is a simple English rule,
// not Doctrine Inflector, so irregular words can differ.
func pathSegment(short, sep string) string {
	short = strings.ReplaceAll(short, " ", "")
	var b strings.Builder
	for i, ch := range short {
		if ch >= 'A' && ch <= 'Z' {
			if i > 0 {
				b.WriteString(sep)
			}
			b.WriteRune(ch + 32)
		} else {
			b.WriteRune(ch)
		}
	}
	return pluralize(b.String())
}

func pluralize(s string) string {
	switch {
	case s == "sms": // Doctrine Inflector lists it as uninflected (Rules/English/Uninflected.php)
		return s
	case strings.HasSuffix(s, "s") || strings.HasSuffix(s, "x") || strings.HasSuffix(s, "ch") || strings.HasSuffix(s, "sh"):
		return s + "es"
	case strings.HasSuffix(s, "y") && len(s) > 1 && !strings.ContainsRune("aeiou", rune(s[len(s)-2])):
		return s[:len(s)-1] + "ies"
	}
	return s + "s"
}
