package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDefaultsGolden compares the bundle defaults with the PHP output of
// ParameterLoader::getDefaultParameters() on the same checkout
// (testdata/defaults.golden.json, made in the PHP 8.4 reference container).
func TestDefaultsGolden(t *testing.T) {
	root := repoRoot(t)
	p, err := ResolvePaths(root, lookupIn(nil))
	if err != nil {
		t.Fatal(err)
	}
	d, err := LoadDefaults(p, lookupIn(nil))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/defaults.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	want, err := JSONDecode(strings.ReplaceAll(string(raw), "%PROJECT_ROOT%", p.ProjectRoot))
	if err != nil {
		t.Fatal(err)
	}
	wa := want.(*Array)
	if d.Len() != wa.Len() {
		t.Errorf("got %d keys, want %d", d.Len(), wa.Len())
	}
	gk, wk := d.Keys(), wa.Keys()
	for i := range wk {
		if i >= len(gk) || gk[i] != wk[i] {
			t.Fatalf("key %d: order differs from PHP (want %s)", i, wk[i])
		}
		gv, _ := d.Get(wk[i])
		wv, _ := wa.Get(wk[i])
		if !Equal(gv, wv) {
			t.Errorf("%s: got %s, want %s", wk[i], mustJSON(t, gv), mustJSON(t, wv))
		}
	}
}

// fakeRoot makes a small Mautic install: app/, one bundle config and the
// given files (path -> content).
func fakeRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	base := map[string]string{
		"composer.json":                  `{"extra": {"public-dir": "."}}`,
		"app/composer.json":              `{}`,
		"app/plugins/.keep":              "",
		"plugins/FooBundle/Config/.keep": "",
		".env":                           "APP_ENV=prod\nAPP_DEBUG=0\n",
		"app/bundles/CoreBundle/Config/config.php": `<?php
return [
    'routes' => ['main' => ['x' => fn () => new Foo()]],
    'parameters' => [
        'site_url'         => '',
        'db_host'          => '127.0.0.1',
        'db_port'          => 3306,
        'db_table_prefix'  => '',
        'db_host_ro'       => null,
        'api_enabled'      => false,
        'rememberme_lifetime' => 7776000,
        'ratio'            => 1.5,
        'trusted_hosts'    => [],
        'cors_valid_domains' => ['a.test'],
        'tmp_path'         => '%kernel.project_dir%/var/tmp',
        'image_path'       => 'media/images',
        'secret_key'       => 'temp',
        'cache_path'       => '%kernel.project_dir%/var/cache',
        'log_path'         => '%kernel.project_dir%/var/logs',
        'api_oauth2_access_token_lifetime' => 60,
        'api_oauth2_refresh_token_lifetime' => 14,
        'saml_idp_entity_id' => '',
        'saml_idp_metadata' => '',
        'mailer_dsn'       => 'null://null',
        'escaped'          => '100%%',
    ],
];`,
	}
	for k, v := range files {
		base[k] = v
	}
	for k, v := range base {
		f := filepath.Join(root, k)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func load(t *testing.T, root string, env ...string) *Config {
	t.Helper()
	c, err := Load(root, LoadOptions{Environ: append([]string{}, env...)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLoadTypedValues(t *testing.T) {
	root := fakeRoot(t, map[string]string{"config/local.php": `<?php
$parameters = [
    'db_host'     => 'db.local',
    'db_port'     => '3307',
    'api_enabled' => 'yes',
    'site_url'    => 'https://m.example.com:8443/sub/index.php',
    'extra_key'   => 'kept',
];`})
	c := load(t, root)
	checks := map[string]string{
		"db_host":             `"db.local"`,
		"db_port":             `3307`, // intNullable: (int) cast
		"api_enabled":         `true`, // bool: FILTER_VALIDATE_BOOL
		"rememberme_lifetime": `7776000`,
		"ratio":               `1.5`,
		"trusted_hosts":       `[]`,
		"cors_valid_domains":  `["a.test"]`, // json: of the default when local is empty
		"db_host_ro":          `null`,       // nullable: '' gives null
		"extra_key":           `"kept"`,     // not a default: the raw parameter
		"db_driver":           `"pdo_mysql"`,
		"escaped":             `"100%"`, // resolve: %% gives %
		"tmp_path":            `"` + strings.ReplaceAll(root, "/", `\/`) + `\/var\/tmp"`,
	}
	for k, want := range checks {
		v, ok, err := c.Lookup(k)
		if err != nil || !ok {
			t.Errorf("%s: ok=%v err=%v", k, ok, err)
			continue
		}
		if got := mustJSON(t, v); got != want {
			t.Errorf("%s = %s, want %s", k, got, want)
		}
	}
	envChecks := map[string]string{
		"MAUTIC_REQUEST_CONTEXT_HOST":              "m.example.com",
		"MAUTIC_REQUEST_CONTEXT_SCHEME":            "https",
		"MAUTIC_REQUEST_CONTEXT_BASE_URL":          "/sub",
		"MAUTIC_REQUEST_CONTEXT_HTTP_PORT":         "80",
		"MAUTIC_REQUEST_CONTEXT_HTTPS_PORT":        "8443",
		"MAUTIC_SAML_ENTITY_ID":                    "https://m.example.com",
		"MAUTIC_SAML_ENABLED":                      "",
		"MAUTIC_API_OAUTH2_ACCESS_TOKEN_LIFETIME":  "3600",
		"MAUTIC_API_OAUTH2_REFRESH_TOKEN_LIFETIME": "1209600",
		"MAUTIC_MIGRATIONS_TABLE_NAME":             "migrations",
		"MAUTIC_EL_FINDER_PATH":                    "%kernel.project_dir%/media/images",
		"MAUTIC_EL_FINDER_URL":                     "https://m.example.com:8443/sub/index.php/media/images",
		"MAUTIC_TWIG_CACHE_DIR":                    "%kernel.project_dir%/var/tmp/twig",
		"MAUTIC_TRUSTED_HOSTS":                     "[]",
		"MAUTIC_CORS_VALID_DOMAINS":                `["a.test"]`,
		"MAUTIC_DB_HOST_RO":                        "",
	}
	for k, want := range envChecks {
		if got, _ := c.Env(k); got != want {
			t.Errorf("env %s = %q, want %q", k, got, want)
		}
	}
	if c.Local("db_port") != "3307" {
		t.Errorf("Local gives the raw value, got %#v", c.Local("db_port"))
	}
	if c.AppEnv != "prod" || c.Debug {
		t.Errorf("AppEnv=%q Debug=%v", c.AppEnv, c.Debug)
	}
	// The session name is md5(md5(local_config_path).secret_key).
	want := md5hex(md5hex(filepath.Join(c.Paths.ProjectRoot, "config", "local.php")) + "temp")
	if got, _ := c.Env("MAUTIC_SESSION_NAME"); got != want {
		t.Errorf("session name %q, want %q", got, want)
	}
}

func TestEnvOverrides(t *testing.T) {
	root := fakeRoot(t, map[string]string{"config/local.php": `<?php
$parameters = ['db_host' => 'from-local', 'api_enabled' => true, 'db_port' => 3306];`})
	c := load(t, root,
		"MAUTIC_DB_HOST=from-env",
		"MAUTIC_API_ENABLED=0",
		"MAUTIC_DB_PORT=abc", // intNullable: (int)'abc' = 0, no error
		"MAUTIC_TRUSTED_HOSTS=[\"x\\\\.test\"]",
		"MAUTIC_CONFIG_PARAMETERS={\"mailer_dsn\":\"smtp://env\"}",
	)
	want := map[string]string{
		"db_host":       `"from-env"`,
		"api_enabled":   `false`,
		"db_port":       `0`,
		"trusted_hosts": `["x\\.test"]`,
		"mailer_dsn":    `"smtp:\/\/env"`,
	}
	for k, w := range want {
		if got := mustJSON(t, c.Get(k)); got != w {
			t.Errorf("%s = %s, want %s", k, got, w)
		}
	}
	// The local bag holds local.php, not the env override.
	if c.Local("db_host") != "from-local" {
		t.Errorf("local db_host = %#v", c.Local("db_host"))
	}

	// Bad typed values break only their own key, as in PHP.
	c = load(t, root, "MAUTIC_TRUSTED_HOSTS=not json", "MAUTIC_RATIO=x", "MAUTIC_REMEMBERME_LIFETIME=x")
	for _, k := range []string{"trusted_hosts", "ratio", "rememberme_lifetime"} {
		if _, _, err := c.Lookup(k); err == nil {
			t.Errorf("%s: want an error", k)
		}
	}
	if c.String("db_host") != "from-local" {
		t.Errorf("other keys still work, db_host = %q", c.String("db_host"))
	}
}

func TestEnvResolvePlaceholders(t *testing.T) {
	root := fakeRoot(t, map[string]string{"config/local.php": `<?php
$parameters = ['mailer_dsn' => 'smtp://%env(SMTP_HOST)%:25', 'site_url' => '%unknown.param%'];`})
	c := load(t, root, "SMTP_HOST=mx")
	if got := c.String("mailer_dsn"); got != "smtp://mx:25" {
		t.Errorf("mailer_dsn = %q", got)
	}
	if _, _, err := c.Lookup("site_url"); err == nil {
		t.Errorf("an unknown container parameter must be an error")
	}
}

func TestGetenvInValue(t *testing.T) {
	// ConfigEnvVars: a string value with getenv(X) becomes getenv of the raw X.
	root := fakeRoot(t, map[string]string{"config/local.php": `<?php
$parameters = ['db_host' => 'getenv(DBH)', 'mailer_dsn' => "getenv('DBH')"];`})
	c := load(t, root, "DBH=real-host")
	if got := c.String("db_host"); got != "real-host" {
		t.Errorf("db_host = %q", got)
	}
	// The quotes are part of the name, so no variable is found: '' gives null.
	if got := c.Get("mailer_dsn"); got != nil {
		t.Errorf("mailer_dsn = %#v, want nil", got)
	}
}

func TestTablePrefix(t *testing.T) {
	root := fakeRoot(t, map[string]string{"config/local.php": `<?php $parameters = ['db_table_prefix' => 'mt_'];`})
	if c := load(t, root); c.TablePrefix != "mt_" || c.Get("db_table_prefix") != "mt_" {
		t.Errorf("local prefix: %q", c.TablePrefix)
	}
	if c := load(t, root, "MAUTIC_TABLE_PREFIX=env_"); c.TablePrefix != "env_" {
		t.Errorf("env prefix wins: %q", c.TablePrefix)
	}
	// An empty env value falls back to local.php (empty() in AppKernel).
	if c := load(t, root, "MAUTIC_TABLE_PREFIX="); c.TablePrefix != "mt_" {
		t.Errorf("empty env prefix: %q", c.TablePrefix)
	}
	// The migrations table name uses the merged parameter.
	if got, _ := load(t, root).Env("MAUTIC_MIGRATIONS_TABLE_NAME"); got != "mt_migrations" {
		t.Errorf("migrations table: %q", got)
	}
}

func TestParametersLocalAndOldPath(t *testing.T) {
	// local.php in app/config (old installs), and parameters_local.php next to it.
	root := fakeRoot(t, map[string]string{
		"app/config/local.php":            `<?php $parameters = ['db_host' => 'old', 'db_port' => 1];`,
		"app/config/parameters_local.php": `<?php $parameters = ['db_port' => 2];`,
	})
	c := load(t, root)
	if c.Paths.LocalConfig != filepath.Join(c.Paths.AppRoot, "config", "local.php") {
		t.Errorf("LocalConfig = %s", c.Paths.LocalConfig)
	}
	if c.String("db_host") != "old" || c.Int("db_port") != 2 {
		t.Errorf("db_host=%q db_port=%d", c.String("db_host"), c.Int("db_port"))
	}
}

func TestPathsLocal(t *testing.T) {
	root := fakeRoot(t, map[string]string{
		"config/paths_local.php": `<?php
$paths['local_config'] = '%kernel.project_dir%/custom/my.php';
$paths['local_root'] = '%kernel.project_dir%/docroot';`,
		"custom/my.php": `<?php $parameters = ['db_host' => 'custom'];`,
	})
	c := load(t, root)
	if c.String("db_host") != "custom" {
		t.Errorf("db_host = %q", c.String("db_host"))
	}
	if c.Default("local_root") != filepath.Join(c.Paths.ProjectRoot, "docroot") {
		t.Errorf("local_root = %#v", c.Default("local_root"))
	}
	if got, _ := c.Env("MAUTIC_EL_FINDER_PATH"); got != filepath.Join(c.Paths.ProjectRoot, "docroot", "media", "images") {
		t.Errorf("el finder path = %q", got)
	}
}

func TestWebrootFromComposer(t *testing.T) {
	root := fakeRoot(t, map[string]string{
		"composer.json": `{"extra": {"mautic-scaffold": {"locations": {"web-root": "docroot/"}}}}`,
		"docroot/.keep": "",
	})
	c := load(t, root)
	if c.Default("local_root") != filepath.Join(c.Paths.ProjectRoot, "docroot") {
		t.Errorf("local_root = %#v", c.Default("local_root"))
	}
}

func TestTestTokenConfigFile(t *testing.T) {
	root := fakeRoot(t, map[string]string{"w1.php": `<?php $parameters = ['db_host' => 'worker'];`})
	c := load(t, root, "TEST_TOKEN=1", "MAUTIC_LOCAL_CONFIG_FILE="+filepath.Join(root, "w1.php"))
	if c.String("db_host") != "worker" {
		t.Errorf("db_host = %q", c.String("db_host"))
	}
	c = load(t, root, "MAUTIC_LOCAL_CONFIG_FILE="+filepath.Join(root, "w1.php"))
	if c.String("db_host") != "127.0.0.1" {
		t.Errorf("without TEST_TOKEN the file is not used, db_host = %q", c.String("db_host"))
	}
}

func TestLocalErrors(t *testing.T) {
	root := fakeRoot(t, map[string]string{"config/local.php": `<?php $parameters = system('id');`})
	if _, err := Load(root, LoadOptions{Environ: []string{}}); err == nil || !strings.Contains(err.Error(), "local.php:1:") {
		t.Errorf("want a positioned error, got %v", err)
	}
	root = fakeRoot(t, map[string]string{"config/local.php": `<?php $parameters = 'x';`})
	if _, err := Load(root, LoadOptions{Environ: []string{}}); err == nil {
		t.Errorf("a non-array $parameters must be an error")
	}
	if _, err := Load(root, LoadOptions{Environ: []string{"MAUTIC_CONFIG_PARAMETERS=[1"}}); err == nil {
		t.Errorf("bad MAUTIC_CONFIG_PARAMETERS must be an error")
	}
}

func TestDotenv(t *testing.T) {
	root := fakeRoot(t, map[string]string{
		".env": `# defaults
APP_ENV=prod
APP_DEBUG=0
export A=1
B='single $A \n'
C="double ${A} \"q\"\n"
D=$A-${MISSING:-dflt}
E=   # empty
F=keep#not-comment
G=x # comment
`,
		".env.local":      "A=2\n",
		".env.prod":       "H=prod-only\n",
		".env.prod.local": "H=prod-local\n",
	})
	c := load(t, root, "B=from-os")
	want := map[string]string{
		"A": "2", "B": "from-os", "C": "double 2 \"q\"\n", "D": "2-dflt",
		"E": "", "F": "keep#not-comment", "G": "x", "H": "prod-local",
		"APP_ENV": "prod", "APP_DEBUG": "0", "IPS_ALLOWED": "127.0.0.1,::1,172.17.0.1",
	}
	for k, w := range want {
		if got, _ := c.Env(k); got != w {
			t.Errorf("%s = %q, want %q", k, got, w)
		}
	}
	// .env.local is not read in the test env.
	root = fakeRoot(t, map[string]string{".env": "APP_ENV=test\nX=1\n", ".env.local": "X=2\n"})
	if got, _ := load(t, root).Env("X"); got != "1" {
		t.Errorf("X = %q, want 1", got)
	}
	// Dotenv expands APP_ENV before it picks .env.<env> (PHP 8.4 Symfony
	// Dotenv gives APP_ENV=staged, FOO=from-staged for these files).
	root = fakeRoot(t, map[string]string{".env": "BASE=stage\nAPP_ENV=${BASE}d\nFOO=base\n", ".env.staged": "FOO=from-staged\n", ".env.${BASE}d": "FOO=from-literal\n"})
	if got, _ := load(t, root).Env("FOO"); got != "from-staged" {
		t.Errorf("FOO = %q, want from-staged", got)
	}
	// A ${X:=v} assignment in APP_ENV only picks the file; Symfony drops it.
	root = fakeRoot(t, map[string]string{".env": "APP_ENV=${PICKED:=prod}\n", ".env.prod": "APP_ENV=prod\n"})
	if got, ok := load(t, root).Env("PICKED"); ok {
		t.Errorf("PICKED = %q, want unset", got)
	}
	// A .env value sets MAUTIC_*, and so overrides local.php.
	root = fakeRoot(t, map[string]string{".env": "MAUTIC_DB_HOST=dotenv\n", "config/local.php": `<?php $parameters = ['db_host' => 'local'];`})
	if got := load(t, root).String("db_host"); got != "dotenv" {
		t.Errorf("db_host = %q", got)
	}
	for _, bad := range []string{"A =1\n", "A= 1\n", "A=a b\n", "A=$(id)\n", "A='x\n", "1A=x\n"} {
		root = fakeRoot(t, map[string]string{".env": bad})
		if _, err := Load(root, LoadOptions{Environ: []string{}}); err == nil {
			t.Errorf(".env %q: want an error", bad)
		}
	}
}

func TestDebugFlag(t *testing.T) {
	root := fakeRoot(t, map[string]string{".env": "APP_ENV=dev\n"})
	if c := load(t, root); !c.Debug || c.AppEnv != "dev" {
		t.Errorf("dev without APP_DEBUG is debug: %v", c.Debug)
	}
	if c := load(t, root, "APP_DEBUG=off"); c.Debug {
		t.Errorf("APP_DEBUG=off")
	}
}

func TestKernelDirs(t *testing.T) {
	root := fakeRoot(t, map[string]string{"config/local.php": `<?php $parameters = ['cache_path' => '%kernel.project_dir%/c/', 'log_path' => '/l'];`})
	c := load(t, root)
	if c.CacheDir != filepath.Join(c.Paths.ProjectRoot, "c", "prod") || c.LogDir != "/l" {
		t.Errorf("cache=%s log=%s", c.CacheDir, c.LogDir)
	}
}

// TestParseURLGolden compares parseURL with PHP 8.4 parse_url() output.
func TestParseURLGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/parse_url.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases [][2]json.RawMessage
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		var in string
		if err := json.Unmarshal(c[0], &in); err != nil {
			t.Fatal(err)
		}
		u, ok := parseURL(in)
		got := "false"
		if ok {
			m := map[string]any{}
			for k, p := range map[string]*string{"scheme": u.Scheme, "host": u.Host, "user": u.User, "pass": u.Pass, "path": u.Path, "query": u.Query, "fragment": u.Fragment} {
				if p != nil {
					m[k] = *p
				}
			}
			if u.Port != nil {
				m["port"] = *u.Port
			}
			b, _ := json.Marshal(m)
			got = string(b)
		}
		var w any
		_ = json.Unmarshal(c[1], &w)
		wb, _ := json.Marshal(w)
		if string(wb) != got {
			t.Errorf("parse_url(%q) = %s, want %s", in, got, wb)
		}
	}
}

func TestJSONEncode(t *testing.T) {
	a := NewArray()
	a.SetStr("s", "a/b\"é\x7f\b\f")
	a.SetStr("f", 0.30000000000000004)
	a.SetStr("big", 1e100)
	a.SetStr("e", NewArray())
	l := NewArray()
	l.Set(IntKey(1), int64(1))
	a.SetStr("l", l)
	want := `{"s":"a\/b\"\u00e9` + "\x7f" + `\b\f","f":0.30000000000000004,"big":1.0e+100,"e":[],"l":{"1":1}}`
	if got := mustJSON(t, a); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if _, err := JSONEncode("\xff"); err == nil {
		t.Errorf("invalid UTF-8 must fail")
	}
}

func TestStoreReload(t *testing.T) {
	root := fakeRoot(t, map[string]string{"config/local.php": `<?php $parameters = ['db_host' => 'one'];`})
	s, err := NewStore(root, LoadOptions{Environ: []string{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	changed := make(chan string, 4)
	s.OnChange(func(_, cur *Config) { changed <- cur.String("db_host") })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Watch(ctx, 50*time.Millisecond)
	time.Sleep(100 * time.Millisecond)

	write := func(src string) {
		f := filepath.Join(root, "config", "local.php")
		tmp := f + ".tmp"
		if err := os.WriteFile(tmp, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, f); err != nil { // atomic replace, as editors do
			t.Fatal(err)
		}
	}
	write(`<?php $parameters = ['db_host' => 'two'];`)
	select {
	case got := <-changed:
		if got != "two" || s.Current().String("db_host") != "two" {
			t.Errorf("after reload db_host = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reload")
	}

	// A broken file keeps the old config.
	write(`<?php $parameters = [`)
	time.Sleep(Debounce + 300*time.Millisecond)
	if s.Current().String("db_host") != "two" {
		t.Errorf("a broken file must keep the old config")
	}
}

func TestConfigFormatHidesSecrets(t *testing.T) {
	c := &Config{Paths: Paths{LocalConfig: "/x/local.php"}, files: NewArray()}
	c.files.SetStr("secret_key", "s3cr3t")
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, v := range []any{c, *c} {
			if got := fmt.Sprintf(f, v); strings.Contains(got, "s3cr3t") {
				t.Errorf("%s of %T prints the secret: %s", f, v, got)
			}
		}
	}
}

// TestResolveErrorHidesValue: a password with two "%" signs looks like a
// parameter reference. The error must not repeat any part of it.
func TestResolveErrorHidesValue(t *testing.T) {
	const secret = "pa%ss-SECRET-wo%rd"
	for _, pw := range []string{secret, "x%env(SECRET-wo)%y"} {
		root := fakeRoot(t, map[string]string{"config/local.php": `<?php $parameters = ['site_url' => '` + pw + `'];`})
		c := load(t, root)
		_, _, err := c.Lookup("site_url")
		if err == nil {
			t.Fatalf("%q: want an error", pw)
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("error leaks the value: %v", err)
		}
	}
}
