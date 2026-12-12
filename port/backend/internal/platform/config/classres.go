package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// classResolver finds class constants and enum cases in PHP source files,
// without running PHP. It maps a class to its file with the composer PSR-4
// prefixes, like the composer autoloader, and reads only the constant
// declarations of that file.
type classResolver struct {
	psr4    []psr4Entry
	classes map[string]*classInfo // key: lower case FQCN
	// busy detects constant cycles (A::X = B::Y, B::Y = A::X).
	busy map[string]bool
	env  func(string) (string, bool)
}

type psr4Entry struct {
	prefix string // with trailing "\"
	dirs   []string
}

type classInfo struct {
	fqcn   string
	file   string
	src    string
	ns     string
	uses   map[string]string
	parent string
	isEnum bool
	consts map[string][]token // constant name -> value tokens
	cases  map[string][]token // enum case name -> value tokens (nil for a pure case)
	values map[string]Value   // evaluated constants
}

// defaultPSR4 is the part of vendor/composer/autoload_psr4.php that bundle
// config parameters need. The app root is the Mautic project root.
func defaultPSR4(projectRoot string) []psr4Entry {
	j := func(p ...string) string { return filepath.Join(append([]string{projectRoot}, p...)...) }
	e := []psr4Entry{
		{prefix: `Mautic\`, dirs: []string{j("app", "bundles")}},
		{prefix: `MauticPlugin\`, dirs: []string{j("plugins"), j("app", "plugins")}},
		{prefix: `Doctrine\DBAL\`, dirs: []string{j("vendor", "doctrine", "dbal", "src")}},
		{prefix: `Doctrine\Common\Collections\`, dirs: []string{j("vendor", "doctrine", "collections", "src")}},
	}
	// Longest prefix first, as composer does.
	sort.SliceStable(e, func(a, b int) bool { return len(e[a].prefix) > len(e[b].prefix) })
	return e
}

func newClassResolver(projectRoot string, env func(string) (string, bool)) *classResolver {
	return &classResolver{
		psr4:    defaultPSR4(projectRoot),
		classes: map[string]*classInfo{},
		busy:    map[string]bool{},
		env:     env,
	}
}

func (r *classResolver) classFile(fqcn string) (string, error) {
	for _, e := range r.psr4 {
		if !strings.HasPrefix(fqcn, e.prefix) {
			continue
		}
		rel := strings.ReplaceAll(fqcn[len(e.prefix):], `\`, string(filepath.Separator)) + ".php"
		for _, d := range e.dirs {
			f := filepath.Join(d, rel)
			if st, err := os.Stat(f); err == nil && !st.IsDir() {
				return f, nil
			}
		}
	}
	return "", fmt.Errorf("class %s is not found under the known PSR-4 prefixes", fqcn)
}

func (r *classResolver) load(fqcn string) (*classInfo, error) {
	key := strings.ToLower(fqcn)
	if c, ok := r.classes[key]; ok {
		return c, nil
	}
	file, err := r.classFile(fqcn)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	c, err := scanClass(file, string(data), fqcn)
	if err != nil {
		return nil, err
	}
	r.classes[key] = c
	return c, nil
}

// constant returns Class::NAME. For an enum case it returns an enumCase.
func (r *classResolver) constant(fqcn, name string) (Value, error) {
	c, err := r.load(fqcn)
	if err != nil {
		return nil, err
	}
	if v, ok := c.values[name]; ok {
		return v, nil
	}
	id := strings.ToLower(fqcn) + "::" + name
	if r.busy[id] {
		return nil, errors.New("constant refers to itself")
	}
	r.busy[id] = true
	defer delete(r.busy, id)

	sc := &scope{file: c.file, src: c.src, ns: c.ns, uses: c.uses, class: c, vars: map[string]Value{}, res: r, env: r.env}
	if toks, ok := c.cases[name]; ok {
		ec := enumCase{class: c.fqcn, name: name}
		if toks != nil {
			n, err := parseExprTokens(c.file, c.src, toks)
			if err != nil {
				return nil, err
			}
			if ec.value, err = sc.eval(n); err != nil {
				return nil, err
			}
		}
		c.values[name] = ec
		return ec, nil
	}
	toks, ok := c.consts[name]
	if !ok {
		if c.parent != "" {
			return r.constant(sc.resolveClass(c.parent), name)
		}
		return nil, fmt.Errorf("undefined constant (interfaces and traits are not searched)")
	}
	n, err := parseExprTokens(c.file, c.src, toks)
	if err != nil {
		return nil, err
	}
	v, err := sc.eval(n)
	if err != nil {
		return nil, err
	}
	c.values[name] = v
	return v, nil
}

// scanClass finds namespace, use, extends, "const" and "case" declarations
// at the class body level. Method bodies are skipped by brace depth.
func scanClass(file, src, fqcn string) (*classInfo, error) {
	toks, err := tokenizeLenient(file, src)
	if err != nil {
		return nil, err
	}
	c := &classInfo{
		fqcn: fqcn, file: file, src: src, uses: map[string]string{},
		consts: map[string][]token{}, cases: map[string][]token{}, values: map[string]Value{},
	}
	short := fqcn
	if i := strings.LastIndex(fqcn, `\`); i >= 0 {
		short = fqcn[i+1:]
	}
	isName := func(t token, s string) bool { return t.kind == tName && strings.EqualFold(t.str, s) }
	isP := func(t token, s string) bool { return t.kind == tPunct && t.str == s }
	depth := 0
	classDepth := -1 // brace depth of the class body
	found := false
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case isP(t, "{"):
			depth++
			continue
		case isP(t, "}"):
			depth--
			if depth < classDepth {
				classDepth = -1
			}
			continue
		}
		if classDepth < 0 {
			switch {
			case depth == 0 && isName(t, "namespace") && i+1 < len(toks) && toks[i+1].kind == tName:
				c.ns = strings.TrimPrefix(toks[i+1].str, `\`)
			case depth == 0 && isName(t, "use"):
				// A class-level "use" (trait) is inside the body, so only
				// imports are seen here.
				j := i + 1
				for j < len(toks) && !isP(toks[j], ";") {
					j++
				}
				p := &parser{file: file, src: src, toks: append(append([]token(nil), toks[i+1:j]...), token{kind: tEOF, pos: t.pos}), expr: true}
				if uses, err := p.useList(); err == nil {
					for k, v := range uses {
						c.uses[k] = v
					}
				}
				i = j
			case (isName(t, "class") || isName(t, "enum") || isName(t, "interface") || isName(t, "trait")) &&
				i+1 < len(toks) && toks[i+1].kind == tName && strings.EqualFold(toks[i+1].str, short) &&
				!(i > 0 && isP(toks[i-1], "::")):
				c.isEnum = isName(t, "enum")
				found = true
				j := i + 2
				for j < len(toks) && !isP(toks[j], "{") {
					if isName(toks[j], "extends") && j+1 < len(toks) && toks[j+1].kind == tName {
						c.parent = toks[j+1].str
					}
					j++
				}
				if j >= len(toks) {
					return nil, posError(file, src, t.pos, "class body of %s is not found", fqcn)
				}
				i = j - 1
				classDepth = depth + 1
			}
			continue
		}
		if depth != classDepth {
			continue
		}
		switch {
		case isName(t, "const"):
			// const [type] NAME = expr [, NAME2 = expr2];
			j := i + 1
			for {
				// The name is the last name before "=".
				k := j
				for k < len(toks) && !isP(toks[k], "=") && !isP(toks[k], ";") {
					k++
				}
				if k >= len(toks) || !isP(toks[k], "=") || toks[k-1].kind != tName {
					return nil, posError(file, src, t.pos, "cannot read the constant declaration")
				}
				name := toks[k-1].str
				end, err := valueEnd(toks, k+1)
				if err != nil {
					return nil, posError(file, src, t.pos, "%v", err)
				}
				c.consts[name] = toks[k+1 : end]
				if isP(toks[end], ",") {
					j = end + 1
					continue
				}
				i = end
				break
			}
		case isName(t, "case") && c.isEnum && i+1 < len(toks) && toks[i+1].kind == tName:
			name := toks[i+1].str
			if i+2 < len(toks) && isP(toks[i+2], "=") {
				end, err := valueEnd(toks, i+3)
				if err != nil {
					return nil, posError(file, src, t.pos, "%v", err)
				}
				c.cases[name] = toks[i+3 : end]
				i = end
			} else {
				c.cases[name] = nil
				i++
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("%s does not declare %s", file, fqcn)
	}
	return c, nil
}

// valueEnd returns the index of the "," or ";" that ends a constant value
// that starts at toks[i].
func valueEnd(toks []token, i int) (int, error) {
	depth := 0
	for j := i; j < len(toks); j++ {
		t := toks[j]
		if t.kind == tEOF {
			break
		}
		if t.kind != tPunct {
			continue
		}
		switch t.str {
		case "[", "(", "{":
			depth++
		case "]", ")", "}":
			depth--
		case ",", ";":
			if depth == 0 {
				return j, nil
			}
		}
	}
	return 0, errors.New("constant value is not closed")
}
