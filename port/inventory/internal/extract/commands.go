package extract

import (
	"sort"
	"strings"

	"mauticinventory/internal/php"
	"mauticinventory/internal/repo"
)

type CmdOption struct {
	Name        string   `json:"name"`
	Shortcut    string   `json:"shortcut,omitempty"`
	Mode        []string `json:"mode,omitempty"` // none, required, optional, array, negatable
	Description string   `json:"description,omitempty"`
	Default     any      `json:"default,omitempty"`
	From        string   `json:"from,omitempty"` // class that declares it, when inherited
}

type CmdArgument struct {
	Name        string   `json:"name"`
	Mode        []string `json:"mode,omitempty"` // required, optional, array
	Description string   `json:"description,omitempty"`
	Default     any      `json:"default,omitempty"`
}

type Command struct {
	Name        string        `json:"name"`
	Aliases     []string      `json:"aliases,omitempty"`
	Class       string        `json:"class"`
	Parent      string        `json:"parent,omitempty"`
	Description string        `json:"description,omitempty"`
	Help        string        `json:"help,omitempty"`
	Invokable   bool          `json:"invokable,omitempty"`
	Moderated   bool          `json:"moderated,omitempty"` // extends ModeratedCommand (locking)
	Options     []CmdOption   `json:"options"`
	Arguments   []CmdArgument `json:"arguments"`
	TestOnly    bool          `json:"test_only,omitempty"`
	Bundle      string        `json:"bundle"`
	Source      Source        `json:"source"`
}

const moderated = "Mautic\\CoreBundle\\Command\\ModeratedCommand"

func optMode(v repo.Value) []string {
	n, ok := v.(int64)
	if !ok {
		if v == nil {
			return nil
		}
		return []string{repo.StrOr(v)}
	}
	var out []string
	for _, m := range []struct {
		bit  int64
		name string
	}{{1, "none"}, {2, "required"}, {4, "optional"}, {8, "array"}, {16, "negatable"}} {
		if n&m.bit != 0 {
			out = append(out, m.name)
		}
	}
	return out
}

func argMode(v repo.Value) []string {
	n, ok := v.(int64)
	if !ok {
		if v == nil {
			return []string{"optional"}
		}
		return []string{repo.StrOr(v)}
	}
	var out []string
	if n&1 != 0 {
		out = append(out, "required")
	}
	if n&2 != 0 {
		out = append(out, "optional")
	}
	if n&4 != 0 {
		out = append(out, "array")
	}
	return out
}

// Commands reads #[AsCommand] classes. Options and arguments come from
// configure() (addOption/addArgument/setDefinition, including parent::configure())
// and, for invokable commands, from #[Option]/#[Argument] on __invoke parameters.
func Commands(r *repo.Repo) *Result {
	res := &Result{Kind: "commands"}
	var items []Command
	for _, c := range r.SortedClasses() {
		attrs := findAttrs(c.Attrs, "Symfony\\Component\\Console\\Attribute\\AsCommand")
		if len(attrs) == 0 {
			continue
		}
		if strings.Contains(c.File.Path, "/Tests/") {
			continue
		}
		a := attrs[0]
		ctx := repo.Ctx{File: c.File, Class: c}
		cmd := Command{Class: c.FQCN, Parent: c.Parent(), Bundle: bundleOf(r, c.File.Path), Source: classSource(c)}
		cmd.TestOnly = repo.IsTest(c.File.Path)
		nv, _ := r.ArgVal(a.Args, "name", 0, ctx)
		cmd.Name = repo.StrOr(nv)
		// Symfony splits "name|alias1|alias2".
		if parts := strings.Split(cmd.Name, "|"); len(parts) > 1 {
			cmd.Name = parts[0]
			cmd.Aliases = append(cmd.Aliases, parts[1:]...)
		}
		if v, ok := r.ArgVal(a.Args, "description", 1, ctx); ok {
			cmd.Description = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(a.Args, "aliases", 2, ctx); ok {
			cmd.Aliases = append(cmd.Aliases, repo.Strings(v)...)
		}
		if v, ok := r.ArgVal(a.Args, "help", 4, ctx); ok {
			cmd.Help = repo.StrOr(v)
		}
		cmd.Moderated = r.IsSubclass(c, moderated)
		if inv := c.Method("__invoke"); inv != nil {
			cmd.Invokable = true
			for _, p := range inv.Params {
				for _, pa := range p.Attrs {
					switch pa.Short {
					case "Option":
						o := CmdOption{Name: kebab(p.Name)}
						if v, ok := r.ArgVal(pa.Args, "name", -1, ctx); ok {
							o.Name = repo.StrOr(v)
						}
						if v, ok := r.ArgVal(pa.Args, "description", 0, ctx); ok {
							o.Description = repo.StrOr(v)
						}
						if v, ok := r.ArgVal(pa.Args, "shortcut", -1, ctx); ok {
							o.Shortcut = repo.StrOr(v)
						}
						t := strings.TrimPrefix(p.Type, "?")
						switch {
						case t == "bool":
							o.Mode = []string{"none"}
						case strings.HasPrefix(t, "array"):
							o.Mode = []string{"optional", "array"}
						default:
							o.Mode = []string{"optional"}
						}
						if p.Default != nil {
							o.Default = r.Eval(p.Default, ctx)
						}
						cmd.Options = append(cmd.Options, o)
					case "Argument":
						ar := CmdArgument{Name: p.Name}
						if v, ok := r.ArgVal(pa.Args, "name", -1, ctx); ok {
							ar.Name = repo.StrOr(v)
						}
						if v, ok := r.ArgVal(pa.Args, "description", 0, ctx); ok {
							ar.Description = repo.StrOr(v)
						}
						if p.Default != nil || strings.HasPrefix(p.Type, "?") {
							ar.Mode = []string{"optional"}
							ar.Default = r.Eval(p.Default, ctx)
						} else {
							ar.Mode = []string{"required"}
						}
						cmd.Arguments = append(cmd.Arguments, ar)
					}
				}
			}
		}
		opts, args, gaps := configureDefs(r, c, map[string]bool{})
		cmd.Options = append(cmd.Options, opts...)
		cmd.Arguments = append(cmd.Arguments, args...)
		res.Gaps = append(res.Gaps, gaps...)
		if cmd.Options == nil {
			cmd.Options = []CmdOption{}
		}
		if cmd.Arguments == nil {
			cmd.Arguments = []CmdArgument{}
		}
		items = append(items, cmd)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	res.Items = items
	res.Count = len(items)
	res.PerBundle = countBy(items, func(c Command) string { return c.Bundle })
	res.Gaps = append(res.Gaps, Gap{"commands", Source{File: "app/bundles/CoreBundle"}, "vendor commands (doctrine:*, messenger:*, cache:*, debug:*, and so on) are not listed; the extractor does not read vendor/, so it works when vendor/ is missing"})
	return res
}

func kebab(s string) string {
	var b strings.Builder
	for i, ch := range s {
		if ch >= 'A' && ch <= 'Z' {
			if i > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(ch + 32)
		} else {
			b.WriteRune(ch)
		}
	}
	return b.String()
}

// configureDefs scans configure() of c. A parent::configure() call adds the parent's definitions.
// Symfony lets a later definition replace an earlier one with the same name; setDefinition replaces all.
func configureDefs(r *repo.Repo, c *php.Class, seen map[string]bool) ([]CmdOption, []CmdArgument, []Gap) {
	if c == nil || seen[c.FQCN] {
		return nil, nil, nil
	}
	seen[c.FQCN] = true
	m := c.Method("configure")
	if m == nil {
		return configureDefs(r, r.Class(c.Parent()), seen)
	}
	var opts []CmdOption
	var args []CmdArgument
	var gaps []Gap
	ctx := repo.Ctx{File: c.File, Class: c}
	p := php.NewParser(c.File, c)
	toks := c.File.Toks
	addOpt := func(o CmdOption) {
		for i := range opts {
			if opts[i].Name == o.Name {
				opts[i] = o
				return
			}
		}
		opts = append(opts, o)
	}
	addArg := func(a CmdArgument) {
		for i := range args {
			if args[i].Name == a.Name {
				args[i] = a
				return
			}
		}
		args = append(args, a)
	}
	optFrom := func(av []php.Arg, from string) CmdOption {
		o := CmdOption{}
		v, _ := r.ArgVal(av, "name", 0, ctx)
		o.Name = strings.TrimLeft(repo.StrOr(v), "-")
		if v, ok := r.ArgVal(av, "shortcut", 1, ctx); ok && v != nil {
			o.Shortcut = strings.TrimLeft(repo.StrOr(v), "-")
		}
		mv, _ := r.ArgVal(av, "mode", 2, ctx)
		o.Mode = optMode(mv)
		if o.Mode == nil {
			o.Mode = []string{"none"}
		}
		if v, ok := r.ArgVal(av, "description", 3, ctx); ok {
			o.Description = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(av, "default", 4, ctx); ok {
			o.Default = v
		}
		if from != c.FQCN {
			o.From = from
		}
		return o
	}
	argFrom := func(av []php.Arg) CmdArgument {
		a := CmdArgument{}
		v, _ := r.ArgVal(av, "name", 0, ctx)
		a.Name = repo.StrOr(v)
		mv, _ := r.ArgVal(av, "mode", 1, ctx)
		a.Mode = argMode(mv)
		if v, ok := r.ArgVal(av, "description", 2, ctx); ok {
			a.Description = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(av, "default", 3, ctx); ok {
			a.Default = v
		}
		return a
	}
	for i := m.BodyStart; i < m.BodyEnd; i++ {
		t := toks[i]
		if t.Kind != php.Ident || i+1 >= m.BodyEnd || !toks[i+1].Is(php.Punct, "(") {
			continue
		}
		prev := toks[i-1]
		switch {
		case t.Text == "configure" && prev.Is(php.Punct, "::") && strings.EqualFold(toks[i-2].Text, "parent"):
			po, pa, pg := configureDefs(r, r.Class(c.Parent()), seen)
			for _, o := range po {
				if o.From == "" {
					o.From = c.Parent()
				}
				addOpt(o)
			}
			for _, a := range pa {
				addArg(a)
			}
			gaps = append(gaps, pg...)
		case (t.Text == "addOption" || t.Text == "addArgument" || t.Text == "setDefinition") && prev.Is(php.Punct, "->"):
			av, _, end := p.ParseArgsAt(i + 1)
			switch t.Text {
			case "addOption":
				addOpt(optFrom(av, c.FQCN))
			case "addArgument":
				addArg(argFrom(av))
			case "setDefinition":
				opts, args = nil, nil
				list, _ := php.FindArg(av, "definition", 0).(*php.ArrayLit)
				if list == nil {
					gaps = append(gaps, Gap{"commands", Source{c.File.Path, t.Line}, "setDefinition argument is not a literal array"})
				}
				if list != nil {
					for _, it := range list.Items {
						n, ok := it.Val.(*php.New)
						if !ok {
							gaps = append(gaps, Gap{"commands", Source{c.File.Path, it.Val.Line()}, "setDefinition item is not new InputOption/InputArgument"})
							continue
						}
						switch shortName(n.Class) {
						case "InputOption":
							addOpt(optFrom(n.Args, c.FQCN))
						case "InputArgument":
							addArg(argFrom(n.Args))
						}
					}
				}
			}
			i = end - 1
		}
	}
	return opts, args, gaps
}
