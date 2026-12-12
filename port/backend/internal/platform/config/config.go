// Package config reads the Mautic configuration the way the PHP app does,
// without running PHP.
//
// The order is the one of app/config/bootstrap.php, ParameterLoader and
// app/config/parameters.php:
//
//  1. The process environment plus the .env files (bootstrap.php).
//  2. The bundle defaults: the 'parameters' of app/bundles/*/Config/config.php
//     and plugins/*/Config/config.php.
//  3. The local parameters: config/local.php, parameters_local.php,
//     the MAUTIC_CONFIG_PARAMETERS JSON, then db_driver = pdo_mysql.
//  4. MAUTIC_<KEY> environment values from the merged parameters. A
//     MAUTIC_<KEY> that is already in the environment wins, so MAUTIC_*
//     variables override local.php, as in PHP.
//  5. Each bundle default key becomes the typed container parameter
//     mautic.<key>, resolved with the env processor of its default type.
//
// The PHP files are read with a strict parser of a small PHP subset. A file
// outside that subset is an error with the file and line; the loader never
// guesses.
package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Config is one loaded configuration. It does not change after Load.
type Config struct {
	Paths Paths
	// AppEnv and Debug are APP_ENV and APP_DEBUG after bootstrap.php.
	AppEnv string
	Debug  bool
	// TablePrefix is the MAUTIC_TABLE_PREFIX constant of AppKernel.
	TablePrefix string
	// CacheDir and LogDir are AppKernel::getCacheDir and getLogDir.
	CacheDir string
	LogDir   string

	defaults *Array
	files    *Array
	local    *Array
	params   *Array
	env      map[string]Value
	values   map[string]Value
	errs     map[string]error
}

// LoadOptions changes where Load reads from. The zero value reads the
// process environment.
type LoadOptions struct {
	// Environ is the process environment as KEY=VALUE pairs. Nil means
	// os.Environ().
	Environ []string
}

// Load reads the configuration of the Mautic install at root (the dir that
// holds app/, normally the project root).
func Load(root string, opt LoadOptions) (*Config, error) {
	environ := opt.Environ
	if environ == nil {
		environ = os.Environ()
	}
	osEnv := make(map[string]string, len(environ))
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			osEnv[k] = v
		}
	}
	getenv := lookupIn(osEnv)

	paths, err := ResolvePaths(root, getenv)
	if err != nil {
		return nil, err
	}
	boot, err := dotenvEnv(paths.ProjectRoot, osEnv)
	if err != nil {
		return nil, err
	}
	defaults, err := LoadDefaults(paths, getenv)
	if err != nil {
		return nil, err
	}
	files, err := localFiles(paths, getenv)
	if err != nil {
		return nil, err
	}
	local, err := localParameters(files, getenv)
	if err != nil {
		return nil, err
	}
	params := Merge(defaults, local)

	derived, err := derivedEnv(params, defaults, getenv)
	if err != nil {
		return nil, err
	}
	env := populateEnv(boot, derived)

	c := &Config{
		Paths:    paths,
		defaults: defaults,
		files:    files,
		local:    local,
		params:   params,
		env:      env,
		values:   map[string]Value{},
		errs:     map[string]error{},
	}
	c.AppEnv, _ = ToPHPString(env["APP_ENV"])
	c.Debug = env["APP_DEBUG"] == "1"

	// AppKernel: $_SERVER['MAUTIC_TABLE_PREFIX'], else local db_table_prefix.
	prefix, _ := ToPHPString(env["MAUTIC_TABLE_PREFIX"])
	if !Truthy(prefix) {
		v, _ := local.GetStr("db_table_prefix")
		if prefix, err = phpStr("db_table_prefix", v); err != nil {
			return nil, err
		}
	}
	c.TablePrefix = prefix

	c.CacheDir = filepath.Join(paths.ProjectRoot, "var", "cache", c.AppEnv)
	if v, _ := local.GetStr("cache_path"); Truthy(v) {
		s, err := phpStr("cache_path", v)
		if err != nil {
			return nil, err
		}
		if !strings.HasSuffix(s, "/") {
			s += "/"
		}
		c.CacheDir = strings.ReplaceAll(s+c.AppEnv, "%kernel.project_dir%", paths.ProjectRoot)
	}
	c.LogDir = filepath.Join(paths.ProjectRoot, "var", "logs")
	if v, _ := local.GetStr("log_path"); Truthy(v) {
		s, err := phpStr("log_path", v)
		if err != nil {
			return nil, err
		}
		c.LogDir = strings.ReplaceAll(s, "%kernel.project_dir%", paths.ProjectRoot)
	}

	r := &resolver{
		env:   env,
		kinds: map[string]procKind{},
		kernel: map[string]Value{
			"kernel.project_dir":     paths.ProjectRoot,
			"kernel.environment":     c.AppEnv,
			"kernel.debug":           c.Debug,
			"kernel.cache_dir":       c.CacheDir,
			"kernel.build_dir":       c.CacheDir,
			"kernel.logs_dir":        c.LogDir,
			"kernel.charset":         "UTF-8",
			"mautic.application_dir": filepath.Dir(paths.AppRoot),
		},
		values: c.values,
		busy:   map[string]bool{},
	}
	// parameters.php makes container parameters from the bundle metadata
	// 'parameters', so the two keys that the loader adds are not in it.
	defaults.Each(func(k Key, v Value) {
		if k.String() != "local_config_path" && k.String() != "local_root" {
			r.kinds[k.String()] = procFor(k.String(), v)
		}
	})
	// PHP resolves a parameter when code reads it, so a bad value breaks
	// only its readers. Keep the error per key, the same way.
	for k := range r.kinds {
		if _, err := r.param(k); err != nil {
			c.errs[k] = err
		}
	}
	// app/config/security.php replaces two parameters with plain env reads.
	c.values["saml_idp_entity_id"], _ = ToPHPString(env["MAUTIC_SAML_ENTITY_ID"])
	samlEnabled, _ := ToPHPString(env["MAUTIC_SAML_ENABLED"])
	c.values["saml_enabled"] = envBool(samlEnabled)
	delete(c.errs, "saml_idp_entity_id")
	return c, nil
}

// Lookup is CoreParametersHelper::get(): the typed container value for a
// bundle default key, the table prefix for db_table_prefix, else the raw
// merged parameter. ok is false when the key is not known.
func (c *Config) Lookup(key string) (v Value, ok bool, err error) {
	key = strings.ReplaceAll(key, "mautic.", "")
	if key == "db_table_prefix" {
		return c.TablePrefix, true, nil
	}
	if err, bad := c.errs[key]; bad {
		return nil, true, err
	}
	if v, ok := c.values[key]; ok {
		return cloneValue(v), true, nil
	}
	v, ok = c.params.GetStr(key)
	return cloneValue(v), ok, nil
}

// DoctrineTablePrefix is the prefix that DoctrineEventsSubscriber puts on
// every Mautic table (app/bundles/CoreBundle/EventListener/
// DoctrineEventsSubscriber.php lines 25-39): the mautic.db_table_prefix
// parameter (env MAUTIC_DB_TABLE_PREFIX) when it is not empty, else the
// MAUTIC_TABLE_PREFIX constant. Lookup("db_table_prefix") gives only the
// constant, as CoreParametersHelper::get does.
func (c *Config) DoctrineTablePrefix() (string, error) {
	if err := c.errs["db_table_prefix"]; err != nil {
		return "", err
	}
	if v := c.values["db_table_prefix"]; Truthy(v) {
		return ToPHPString(v)
	}
	return c.TablePrefix, nil
}

// Get is Lookup without the error: a missing or broken key gives nil.
func (c *Config) Get(key string) Value {
	v, _, err := c.Lookup(key)
	if err != nil {
		return nil
	}
	return v
}

// String gives the PHP string cast of Get (an array gives "").
func (c *Config) String(key string) string {
	s, _ := ToPHPString(c.Get(key))
	return s
}

// Int gives the PHP int cast of Get.
func (c *Config) Int(key string) int64 { return phpIntCast(c.Get(key)) }

// Bool gives the PHP bool cast of Get.
func (c *Config) Bool(key string) bool { return Truthy(c.Get(key)) }

// Strings gives the string values of an array parameter, in order.
// A non-array gives nil.
func (c *Config) Strings(key string) []string {
	a, ok := c.Get(key).(*Array)
	if !ok {
		return nil
	}
	var out []string
	a.Each(func(_ Key, v Value) {
		s, err := ToPHPString(v)
		if err == nil {
			out = append(out, s)
		}
	})
	return out
}

// Local gives a raw parameter of the local bag (local.php,
// parameters_local.php, MAUTIC_CONFIG_PARAMETERS), with no env override,
// as ParameterLoader::getLocalParameterBag()->get() does.
func (c *Config) Local(key string) Value {
	v, _ := c.local.GetStr(key)
	return cloneValue(v)
}

// File gives a raw parameter of local.php and parameters_local.php only,
// as app/middlewares/ConfigAwareTrait::getConfig() reads them. It has no
// MAUTIC_CONFIG_PARAMETERS, no db_driver, no defaults and no env override.
// The HTTP middlewares (CORS, HSTS, Trust, IpRestrict) use this view.
func (c *Config) File(key string) (Value, bool) {
	v, ok := c.files.GetStr(key)
	return cloneValue(v), ok
}

// HasDefault reports whether a PHP bundle defines key in its 'parameters'.
// Such a key belongs to PHP: a Go module must not add its own default.
func (c *Config) HasDefault(key string) bool { return c.defaults.Has(key) }

// Default gives a bundle default value.
func (c *Config) Default(key string) Value {
	v, _ := c.defaults.GetStr(key)
	return cloneValue(v)
}

// Env gives an environment value as PHP sees it after the loader ran.
func (c *Config) Env(name string) (string, bool) {
	v, ok := c.env[name]
	if !ok {
		return "", false
	}
	s, _ := ToPHPString(v)
	return s, true
}

// Keys gives all parameter names, sorted.
func (c *Config) Keys() []string {
	var out []string
	c.params.Each(func(k Key, _ Value) { out = append(out, k.String()) })
	sort.Strings(out)
	return out
}

// Errors gives the keys whose container value PHP could not resolve
// either, with the reason.
func (c *Config) Errors() map[string]error {
	out := make(map[string]error, len(c.errs))
	for k, v := range c.errs {
		out[k] = v
	}
	return out
}

func cloneValue(v Value) Value {
	if a, ok := v.(*Array); ok {
		return a.Clone()
	}
	return v
}

// Format makes every fmt verb (%v, %+v, %s, %#v) print only the local
// config path, never the secret-bearing parameter maps.
func (c Config) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.GoString()) }

// GoString implements fmt.GoStringer. See Format.
func (c Config) GoString() string {
	return fmt.Sprintf("config.Config{LocalConfig: %q}", c.Paths.LocalConfig)
}
