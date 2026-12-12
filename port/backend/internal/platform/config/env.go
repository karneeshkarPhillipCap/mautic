package config

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
)

// envSet is an ordered set of environment values. A later Set of the same
// name replaces the value, as ParameterBag::set does.
type envSet struct {
	order []string
	vals  map[string]Value
}

func newEnvSet() *envSet { return &envSet{vals: map[string]Value{}} }

func (e *envSet) Set(k string, v Value) {
	if _, ok := e.vals[k]; !ok {
		e.order = append(e.order, k)
	}
	e.vals[k] = v
}

// bag is a read view of a ParameterBag: get() gives null for a missing key.
type bag struct{ a *Array }

func (b bag) get(k string) Value { v, _ := b.a.GetStr(k); return v }

var getenvInValueRe = regexp.MustCompile(`getenv\((.*?)\)`)

// derivedEnv copies ParameterLoader::loadIntoEnvironment up to populate():
// ConfigEnvVars, then the special loaders in the PHP order.
// getenv is the PHP getenv() (the process environment).
func derivedEnv(config, defaults *Array, getenv func(string) (string, bool)) (*envSet, error) {
	cfg, def := bag{config}, bag{defaults}
	env := newEnvSet()

	// ConfigEnvVars
	config.Each(func(k Key, v Value) {
		if s, ok := v.(string); ok && Truthy(s) {
			if m := getenvInValueRe.FindStringSubmatch(s); m != nil {
				// PHP passes the raw text between the parens, quotes and all.
				x, _ := getenv(m[1])
				v = x
			}
		}
		dv := def.get(k.String())
		_, vArr := v.(*Array)
		_, dArr := dv.(*Array)
		if vArr || dArr {
			j := v
			if !Truthy(v) {
				j = dv
			}
			enc, e := JSONEncode(j)
			if e != nil {
				v = false // json_encode() returns false
			} else {
				v = enc
			}
		}
		env.Set("MAUTIC_"+strings.ToUpper(k.String()), v)
	})

	// ApiEnvVars
	if i, ok := cfg.get("api_oauth2_access_token_lifetime").(int64); ok {
		env.Set("MAUTIC_API_OAUTH2_ACCESS_TOKEN_LIFETIME", phpMul(i, 60))
	} else {
		env.Set("MAUTIC_API_OAUTH2_ACCESS_TOKEN_LIFETIME", int64(3600))
	}
	if i, ok := cfg.get("api_oauth2_refresh_token_lifetime").(int64); ok {
		env.Set("MAUTIC_API_OAUTH2_REFRESH_TOKEN_LIFETIME", phpMul(i, 86400))
	} else {
		env.Set("MAUTIC_API_OAUTH2_REFRESH_TOKEN_LIFETIME", int64(1209600))
	}

	// ElFinderEnvVars
	localRoot, err := phpStr("local_root", def.get("local_root"))
	if err != nil {
		return nil, err
	}
	root := strings.TrimRight(localRoot, "/")
	if !Truthy(root) {
		root = "%kernel.project_dir%"
	}
	imagePath, err := phpStr("image_path", cfg.get("image_path"))
	if err != nil {
		return nil, err
	}
	rel := strings.Trim(imagePath, "/")
	env.Set("MAUTIC_EL_FINDER_PATH", root+"/"+rel)
	siteURL, err := phpStr("site_url", cfg.get("site_url"))
	if err != nil {
		return nil, err
	}
	env.Set("MAUTIC_EL_FINDER_URL", strings.TrimRight(siteURL, "/")+"/"+rel)

	// MigrationsEnvVars
	prefix, err := phpStr("db_table_prefix", cfg.get("db_table_prefix"))
	if err != nil {
		return nil, err
	}
	env.Set("MAUTIC_MIGRATIONS_TABLE_NAME", prefix+"migrations")

	// SAMLEnvVars
	var entityID Value = "mautic"
	if id := cfg.get("saml_idp_entity_id"); Truthy(id) {
		entityID = id
	} else if su := cfg.get("site_url"); Truthy(su) {
		s, err := phpStr("site_url", su)
		if err != nil {
			return nil, err
		}
		if u, ok := parseURL(s); ok && u.Host != nil && Truthy(*u.Host) {
			scheme := "http"
			if u.Scheme != nil && Truthy(*u.Scheme) {
				scheme = *u.Scheme
			}
			entityID = scheme + "://" + *u.Host
		}
	}
	env.Set("MAUTIC_SAML_ENTITY_ID", entityID)
	env.Set("MAUTIC_SAML_ENABLED", Truthy(cfg.get("saml_idp_metadata")))
	env.Set("MAUTIC_SAML_LOGIN_PATH", "/s/saml/login")
	env.Set("MAUTIC_SAML_LOGIN_CHECK_PATH", "/s/saml/login_check")

	// SessionEnvVars
	lcp, err := phpStr("local_config_path", def.get("local_config_path"))
	if err != nil {
		return nil, err
	}
	key := "mautic"
	if sk := cfg.get("secret_key"); Truthy(sk) {
		if key, err = phpStr("secret_key", sk); err != nil {
			return nil, err
		}
	}
	env.Set("MAUTIC_SESSION_NAME", md5hex(md5hex(lcp)+key))

	// SiteUrlEnvVars
	env.Set("MAUTIC_REQUEST_CONTEXT_HOST", nil)
	env.Set("MAUTIC_REQUEST_CONTEXT_SCHEME", nil)
	env.Set("MAUTIC_REQUEST_CONTEXT_BASE_URL", nil)
	env.Set("MAUTIC_REQUEST_CONTEXT_HTTP_PORT", int64(80))
	env.Set("MAUTIC_REQUEST_CONTEXT_HTTPS_PORT", int64(443))
	if su := cfg.get("site_url"); Truthy(su) {
		s, err := phpStr("site_url", su)
		if err != nil {
			return nil, err
		}
		if u, ok := parseURL(s); ok && u.Host != nil && Truthy(*u.Host) {
			env.Set("MAUTIC_REQUEST_CONTEXT_HOST", *u.Host)
			scheme := "http"
			if u.Scheme != nil && Truthy(*u.Scheme) {
				scheme = *u.Scheme
			}
			env.Set("MAUTIC_REQUEST_CONTEXT_SCHEME", scheme)
			if u.Path != nil && Truthy(*u.Path) {
				p := strings.ReplaceAll(*u.Path, "index.php", "")
				p = strings.TrimSuffix(p, "/")
				env.Set("MAUTIC_REQUEST_CONTEXT_BASE_URL", p)
			}
			if u.Port != nil && *u.Port != 0 {
				if scheme == "http" {
					env.Set("MAUTIC_REQUEST_CONTEXT_HTTP_PORT", *u.Port)
				} else {
					env.Set("MAUTIC_REQUEST_CONTEXT_HTTPS_PORT", *u.Port)
				}
			}
		}
	}

	// TwigEnvVars
	tmp, err := phpStr("tmp_path", cfg.get("tmp_path"))
	if err != nil {
		return nil, err
	}
	env.Set("MAUTIC_TWIG_CACHE_DIR", tmp+"/twig")
	return env, nil
}

// populateEnv copies the end of loadIntoEnvironment: null becomes "", and a
// name that is already in the environment ($_ENV or $_SERVER: the process
// environment, the .env files and bootstrap.php) keeps its value.
func populateEnv(boot map[string]Value, derived *envSet) map[string]Value {
	out := make(map[string]Value, len(boot)+len(derived.order))
	for k, v := range boot {
		out[k] = v
	}
	for _, k := range derived.order {
		if _, set := boot[k]; set {
			continue
		}
		v := derived.vals[k]
		if v == nil {
			v = ""
		}
		out[k] = v
	}
	return out
}

func phpStr(name string, v Value) (string, error) {
	s, err := ToPHPString(v)
	if err != nil {
		return "", fmt.Errorf("config: parameter %s: %w", name, err)
	}
	return s, nil
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// phpMul is int * int with the PHP overflow to float.
func phpMul(a, b int64) Value {
	if a == 0 || b == 0 {
		return int64(0)
	}
	c := a * b
	if c/b != a || (a == -1 && b == math.MinInt64) || (b == -1 && a == math.MinInt64) {
		return float64(a) * float64(b)
	}
	return c
}

// procKind is the env processor that app/config/parameters.php gives a
// mautic.<key> container parameter, from the type of the default value.
type procKind int

const (
	procNullable    procKind = iota // nullable:resolve: ('' gives null)
	procBool                        // bool:resolve:
	procIntNullable                 // intNullable:resolve: ((int) cast)
	procInt                         // int:resolve: (rememberme_lifetime only)
	procJSON                        // json:resolve:
	procFloat                       // float:resolve:
)

func procFor(key string, def Value) procKind {
	switch def.(type) {
	case bool:
		return procBool
	case int64:
		if key == "rememberme_lifetime" {
			return procInt
		}
		return procIntNullable
	case *Array:
		return procJSON
	case float64:
		return procFloat
	}
	return procNullable
}

// resolver computes the container parameters mautic.<key>, as the
// Symfony EnvVarProcessor and the Mautic NullableProcessor and
// IntNullableProcessor do at run time.
type resolver struct {
	env    map[string]Value
	kinds  map[string]procKind // bundle default keys
	kernel map[string]Value    // the non-mautic container parameters that config values may name
	values map[string]Value
	busy   map[string]bool
}

// envString is %env(NAME)%: the PHP string of the environment value.
func (r *resolver) envString(name string) (string, error) {
	v, ok := r.env[name]
	if !ok {
		return "", fmt.Errorf("environment variable not found: %q", name)
	}
	return ToPHPString(v)
}

// containerParam is $container->getParameter(name) for the names that a
// resolve: value can hold.
func (r *resolver) containerParam(name string) (Value, error) {
	if v, ok := r.kernel[name]; ok {
		return v, nil
	}
	if k, ok := strings.CutPrefix(name, "mautic."); ok {
		if _, isDefault := r.kinds[k]; isDefault {
			return r.param(k)
		}
	}
	return nil, errUnknownRef
}

// errUnknownRef does not name the reference: the "%...%" text can be part of
// a secret value (a password with two "%" signs), and errors reach logs.
var errUnknownRef = errors.New("a %...% reference in the value is not known to the Go config loader (the PHP container may have it)")

// PCRE \s without the u flag: space, \t, \n, \v, \f, \r.
var resolveRe = regexp.MustCompile("%%|%([^%\t\n\v\f\r ]+)%")

func (r *resolver) resolve(env, s string) (string, error) {
	var err error
	out := resolveRe.ReplaceAllStringFunc(s, func(m string) string {
		if err != nil {
			return m
		}
		if m == "%%" {
			return "%"
		}
		name := m[1 : len(m)-1]
		var v Value
		if strings.HasPrefix(name, "env(") && strings.HasSuffix(name, ")") && name != "env()" {
			inner := name[4 : len(name)-1]
			if strings.Contains(inner, ":") {
				err = errors.New("an %env(...)% reference with a processor prefix is not supported")
				return m
			}
			str, ok := r.env[inner]
			if !ok {
				err = errUnknownRef
				return m
			}
			v, err = ToPHPString(str)
		} else {
			v, err = r.containerParam(name)
		}
		if err != nil {
			return m
		}
		switch v.(type) {
		case bool, int64, float64, string:
		default:
			err = fmt.Errorf("parameter %q found when resolving env var %q must be scalar, %q given", name, env, TypeName(v))
			return m
		}
		str, _ := ToPHPString(v)
		return str
	})
	return out, err
}

// param returns the resolved value of mautic.<key>.
func (r *resolver) param(key string) (Value, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	if r.busy[key] {
		return nil, fmt.Errorf("circular reference in parameter mautic.%s", key)
	}
	r.busy[key] = true
	defer delete(r.busy, key)

	name := "MAUTIC_" + strings.ToUpper(key)
	raw, err := r.envString(name)
	if err != nil {
		return nil, fmt.Errorf("config: mautic.%s: %w", key, err)
	}
	s, err := r.resolve(name, raw)
	if err != nil {
		return nil, fmt.Errorf("config: mautic.%s: %w", key, err)
	}
	var v Value
	switch r.kinds[key] {
	case procNullable:
		if s != "" {
			v = s
		}
	case procBool:
		v = envBool(s)
	case procIntNullable:
		v = phpIntCast(s)
	case procInt:
		n, ok := envNumber(s)
		if !ok {
			return nil, fmt.Errorf("config: mautic.%s: non-numeric env var %q cannot be cast to int", key, name)
		}
		v = phpIntCast(n)
	case procFloat:
		f, ok := filterFloat(s)
		if !ok {
			return nil, fmt.Errorf("config: mautic.%s: non-numeric env var %q cannot be cast to float", key, name)
		}
		v = f
	case procJSON:
		j, err := JSONDecode(s)
		if err != nil {
			return nil, fmt.Errorf("config: mautic.%s: invalid JSON in env var %q: %w", key, name, err)
		}
		if _, isArr := j.(*Array); j != nil && !isArr {
			return nil, fmt.Errorf("config: mautic.%s: invalid JSON env var %q: array or null expected, %q given", key, name, TypeName(j))
		}
		v = j
	}
	r.values[key] = v
	return v, nil
}

// envBool is (bool) (filter_var BOOL ?: filter_var INT ?: filter_var FLOAT).
func envBool(s string) bool {
	if filterBool(s) {
		return true
	}
	if i, ok := filterInt(s); ok && i != 0 {
		return true
	}
	f, ok := filterFloat(s)
	return ok && f != 0
}

// envNumber is filter_var INT ?: filter_var FLOAT for the int: processor.
// An int 0 is falsy, so "0" goes on to the float filter, which accepts it.
func envNumber(s string) (Value, bool) {
	if i, ok := filterInt(s); ok && i != 0 {
		return i, true
	}
	if f, ok := filterFloat(s); ok {
		return f, true
	}
	return nil, false
}
