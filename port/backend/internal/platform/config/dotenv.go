package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// dotenvEnv copies app/config/bootstrap.php: Symfony Dotenv::loadEnv() of
// <projectRoot>/.env with the default env "prod", or the compiled
// .env.local.php. It returns the environment that PHP sees after bootstrap
// ($_ENV + $_SERVER): the process environment with the .env values added.
// A real environment variable wins over a .env value, as in Symfony.
//
// Supported .env syntax: KEY=VALUE, "export KEY=VALUE", comments, single
// and double quotes, \" \r \n escapes, and $VAR, ${VAR}, ${VAR:-default}
// and ${VAR:=default}. Command substitution $(...) is an error.
func dotenvEnv(projectRoot string, osEnv map[string]string) (map[string]Value, error) {
	env := map[string]Value{}
	for k, v := range osEnv {
		env[k] = v
	}
	base := filepath.Join(projectRoot, ".env")

	if compiled := base + ".local.php"; isFile(compiled) {
		vars := map[string]Value{}
		v, err := includeReturn(compiled, vars, lookupIn(osEnv))
		if err != nil {
			return nil, err
		}
		if arr, ok := v.(*Array); ok {
			appEnv, hasAppEnv := arr.GetStr("APP_ENV")
			cur, curSet := env["APP_ENV"]
			if !hasAppEnv || !curSet || Equal(cur, appEnv) {
				arr.Each(func(k Key, v Value) {
					if _, set := env[k.String()]; !set {
						env[k.String()] = v
					}
				})
				return finishBootstrap(env)
			}
		}
	}

	d := &dotenv{env: env, external: map[string]bool{}}
	for k := range osEnv {
		d.external[k] = true
	}
	switch {
	case isFile(base):
		if err := d.load(base); err != nil {
			return nil, err
		}
	case isFile(base + ".dist"):
		if err := d.load(base + ".dist"); err != nil {
			return nil, err
		}
	default:
		// Dotenv throws PathException for a missing .env.
		return nil, fmt.Errorf("config: %s is not found", base)
	}
	appEnv, ok := d.env["APP_ENV"]
	if !ok {
		appEnv = "prod"
		d.set("APP_ENV", "prod")
	}
	name, err := d.envKey(appEnv)
	if err != nil {
		return nil, err
	}
	if name != "test" && isFile(base+".local") {
		if err := d.load(base + ".local"); err != nil {
			return nil, err
		}
		if v, ok := d.env["APP_ENV"]; ok {
			if name, err = d.envKey(v); err != nil {
				return nil, err
			}
		}
	}
	if name != "local" {
		for _, f := range []string{base + "." + name, base + "." + name + ".local"} {
			if isFile(f) {
				if err := d.load(f); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := d.resolve(); err != nil {
		return nil, err
	}
	return finishBootstrap(d.env)
}

// finishBootstrap copies the end of bootstrap.php.
func finishBootstrap(env map[string]Value) (map[string]Value, error) {
	orEmpty := func(k, def string) {
		if v, ok := env[k]; !ok || !Truthy(v) {
			env[k] = def
		}
	}
	orEmpty("MAUTIC_TABLE_PREFIX", "")
	orEmpty("APP_ENV", "prod")
	appEnv, _ := ToPHPString(env["APP_ENV"])
	dbg, ok := env["APP_DEBUG"]
	if !ok {
		dbg = appEnv != "prod"
	}
	s, _ := ToPHPString(dbg)
	if phpIntCast(dbg) != 0 || filterBool(s) {
		env["APP_DEBUG"] = "1"
	} else {
		env["APP_DEBUG"] = "0"
	}
	orEmpty("IPS_ALLOWED", "127.0.0.1,::1,172.17.0.1")
	return env, nil
}

type dotenv struct {
	env      map[string]Value
	external map[string]bool // set by the process, so .env does not override
	loaded   []string        // names set from .env files, in order
	isLoaded map[string]bool
}

func (d *dotenv) set(k string, v Value) {
	if d.isLoaded == nil {
		d.isLoaded = map[string]bool{}
	}
	d.env[k] = v
	if !d.isLoaded[k] {
		d.isLoaded[k] = true
		d.loaded = append(d.loaded, k)
	}
}

func (d *dotenv) load(file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if strings.HasPrefix(string(data), "\xEF\xBB\xBF") {
		return fmt.Errorf("config: %s: a byte-order-mark is not supported", file)
	}
	if strings.ContainsRune(string(data), 0) {
		return fmt.Errorf("config: %s: NUL bytes are not supported", file)
	}
	vals, err := parseDotenv(file, string(data))
	if err != nil {
		return err
	}
	for _, kv := range vals {
		if d.external[kv[0]] {
			continue
		}
		d.set(kv[0], kv[1])
	}
	return nil
}

// envKey is the APP_ENV value that Dotenv::loadEnv uses to pick the
// .env.<env> files: resolveEnvKey expands it when it has "$", NUL or "\\".
// The stored APP_ENV is expanded later, with the other variables.
// resolveEnvKey works on a cleared value list, so a ${X:=default}
// assignment is visible only inside this expansion: it runs on a copy.
func (d *dotenv) envKey(v Value) (string, error) {
	s, _ := ToPHPString(v)
	if !strings.ContainsAny(s, "$\x00\\") {
		return s, nil
	}
	tmp := &dotenv{env: map[string]Value{}, external: d.external, isLoaded: map[string]bool{}}
	for k, x := range d.env {
		tmp.env[k] = x
	}
	for k, x := range d.isLoaded {
		tmp.isLoaded[k] = x
	}
	out, err := tmp.expand("APP_ENV", s)
	if err != nil {
		return "", err
	}
	return strings.NewReplacer("\x00", "$", `\\`, `\`).Replace(out), nil
}

var dotenvVarRe = regexp.MustCompile(`(\\*)\$(\{)?((?i:_*[A-Z][A-Z0-9_]*))?(:[-=][^}]*)?(\})?`)

// resolve expands variable references of the loaded values, as
// Dotenv::resolveLoadedVars does after all files are read.
func (d *dotenv) resolve() error {
	for pass := 0; ; pass++ {
		changed := false
		for _, name := range d.loaded {
			v, _ := d.env[name].(string)
			if !strings.Contains(v, "$") {
				continue
			}
			out, err := d.expand(name, v)
			if err != nil {
				return err
			}
			if out != v {
				d.env[name] = out
				changed = true
			}
		}
		if !changed {
			break
		}
		if pass == 4 {
			return fmt.Errorf("config: .env: too many levels of variable indirection")
		}
	}
	for _, name := range d.loaded {
		if v, ok := d.env[name].(string); ok {
			d.env[name] = strings.NewReplacer("\x00", "$", `\\`, `\`).Replace(v)
		}
	}
	return nil
}

func (d *dotenv) expand(self, v string) (string, error) {
	var err error
	out := dotenvVarRe.ReplaceAllStringFunc(v, func(m string) string {
		g := dotenvVarRe.FindStringSubmatch(m)
		bs, open, name, def, closeB := g[1], g[2], g[3], g[4], g[5]
		if len(bs)%2 == 1 {
			return m[1:]
		}
		if name == "" {
			if strings.HasPrefix(v[strings.Index(v, m)+len(bs)+1:], "(") {
				err = fmt.Errorf("config: .env: command substitution $(...) is not supported")
			}
			return m
		}
		if open != "" && closeB == "" {
			err = fmt.Errorf("config: .env: unclosed braces on variable expansion of $%s", name)
			return m
		}
		var val string
		if name == self {
			// A self reference reads the value from before the .env files.
			if d.external[name] {
				val, _ = ToPHPString(d.env[name])
			}
		} else if x, ok := d.env[name]; ok {
			val, _ = ToPHPString(x)
		}
		if !d.isLoaded[name] && val != "" {
			val = strings.ReplaceAll(strings.ReplaceAll(val, `\`, `\\`), "$", "\x00")
		}
		if val == "" && def != "" {
			if strings.ContainsAny(def, `'"{$`) {
				err = fmt.Errorf("config: .env: unsupported character in the default value of $%s", name)
				return m
			}
			val = def[2:]
			if def[1] == '=' {
				d.set(name, val)
			}
		}
		if open == "" && closeB != "" {
			val += "}"
		}
		return bs + val
	})
	return out, err
}

// parseDotenv is Dotenv::parseRaw: the raw values, not yet expanded.
func parseDotenv(file, data string) ([][2]string, error) {
	data = strings.ReplaceAll(strings.ReplaceAll(data, "\r\n", "\n"), "\r", "\n")
	p := &dotenvParser{file: file, d: data}
	var out [][2]string
	p.skipEmptyLines()
	for p.c < len(p.d) {
		name, err := p.varname()
		if err != nil {
			return nil, err
		}
		val, err := p.value()
		if err != nil {
			return nil, err
		}
		out = append(out, [2]string{name, val})
	}
	return out, nil
}

type dotenvParser struct {
	file string
	d    string
	c    int
}

var (
	dotenvNameRe  = regexp.MustCompile(`^(export[ \t]+)?((?i:_*[A-Z][A-Z0-9_]*))`)
	dotenvEmptyRe = regexp.MustCompile(`^(?:\s*(?:#[^\n]*)?)*`)
	dotenvBlankRe = regexp.MustCompile(`^[ \t]*(?:#[^\n]*)?(?:\n|$)`)
	dotenvSpaceRe = regexp.MustCompile(`\s+`)
)

func (p *dotenvParser) errf(format string, args ...any) error {
	line := 1 + strings.Count(p.d[:p.c], "\n")
	return fmt.Errorf("config: %s:%d: %s", p.file, line, fmt.Sprintf(format, args...))
}

func (p *dotenvParser) skipEmptyLines() {
	p.c += len(dotenvEmptyRe.FindString(p.d[p.c:]))
}

func (p *dotenvParser) varname() (string, error) {
	m := dotenvNameRe.FindStringSubmatch(p.d[p.c:])
	if m == nil {
		return "", p.errf("invalid character in variable name")
	}
	p.c += len(m[0])
	if p.c == len(p.d) || p.d[p.c] == '\n' || p.d[p.c] == '#' {
		if m[1] != "" {
			return "", p.errf("unable to unset an environment variable")
		}
		return "", p.errf("missing = in the environment variable declaration")
	}
	if p.d[p.c] == ' ' || p.d[p.c] == '\t' {
		return "", p.errf("whitespace characters are not supported after the variable name")
	}
	if p.d[p.c] != '=' {
		return "", p.errf("missing = in the environment variable declaration")
	}
	p.c++
	return m[2], nil
}

func (p *dotenvParser) value() (string, error) {
	if m := dotenvBlankRe.FindString(p.d[p.c:]); m != "" || p.c == len(p.d) {
		p.c += len(strings.TrimSuffix(m, "\n"))
		p.skipEmptyLines()
		return "", nil
	}
	if p.d[p.c] == ' ' || p.d[p.c] == '\t' {
		return "", p.errf("whitespace is not supported before the value")
	}
	var v strings.Builder
	for {
		switch p.d[p.c] {
		case '\'':
			end := strings.IndexByte(p.d[p.c+1:], '\'')
			if end < 0 {
				p.c = len(p.d)
				return "", p.errf("missing quote to end the value")
			}
			raw := p.d[p.c+1 : p.c+1+end]
			v.WriteString(strings.NewReplacer(`\`, `\\`, "$", "\x00").Replace(raw))
			p.c += end + 2
		case '"':
			p.c++
			start := p.c
			for {
				if p.c == len(p.d) {
					return "", p.errf("missing quote to end the value")
				}
				if p.d[p.c] == '"' && !(p.d[p.c-1] == '\\' && (p.c-2 < start-1 || p.d[p.c-2] != '\\')) {
					break
				}
				p.c++
			}
			raw := strings.NewReplacer(`\"`, `"`, `\r`, "\r", `\n`, "\n").Replace(p.d[start:p.c])
			p.c++
			v.WriteString(protectEscapedDollars(raw))
		default:
			var b strings.Builder
			prev := p.d[p.c-1]
			for p.c < len(p.d) {
				ch := p.d[p.c]
				if ch == '\n' || ch == '"' || ch == '\'' || ((prev == ' ' || prev == '\t') && ch == '#') {
					break
				}
				if ch == '\\' && p.c+1 < len(p.d) && (p.d[p.c+1] == '"' || p.d[p.c+1] == '\'') {
					p.c++
					ch = p.d[p.c]
				}
				if ch == '$' && p.c+1 < len(p.d) && p.d[p.c+1] == '(' {
					return "", p.errf("command substitution $(...) is not supported")
				}
				b.WriteByte(ch)
				prev = ch
				p.c++
			}
			raw := strings.TrimRight(b.String(), " \t\n\r\x00\x0B")
			res := protectEscapedDollars(raw)
			if res == raw && dotenvSpaceRe.MatchString(raw) && !strings.Contains(raw, "$") {
				return "", p.errf("a value containing spaces must be surrounded by quotes")
			}
			v.WriteString(res)
			if p.c < len(p.d) && p.d[p.c] == '#' {
				p.skipEmptyLines()
				return v.String(), nil
			}
		}
		if p.c >= len(p.d) || p.d[p.c] == '\n' {
			break
		}
	}
	p.skipEmptyLines()
	return v.String(), nil
}

var escapedDollarRe = regexp.MustCompile(`\\+\$`)

func protectEscapedDollars(v string) string {
	if !strings.Contains(v, "$") {
		return v
	}
	return escapedDollarRe.ReplaceAllStringFunc(v, func(m string) string {
		bs := m[:len(m)-1]
		if len(bs)%2 == 1 {
			return bs[:len(bs)-1] + "\x00"
		}
		return m
	})
}

func lookupIn(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}
