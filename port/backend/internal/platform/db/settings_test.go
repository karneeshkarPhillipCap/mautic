package db

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mauticgo/internal/platform/config"
)

// testPassword is a fake password. The tests check that it never shows.
const testPassword = "s3cr3t-Pw!"

// mauticRoot makes the smallest Mautic root that config.Load accepts, with
// the given config/local.php body (the PHP code after "<?php").
func mauticRoot(t *testing.T, local string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"composer.json": `{}`,
		".env":          "APP_ENV=prod\n",
		"app/bundles/CoreBundle/Config/config.php": `<?php
return ['parameters' => [
    'db_host'         => '127.0.0.1',
    'db_port'         => 3306,
    'db_name'         => '',
    'db_user'         => '',
    'db_password'     => '',
    'db_table_prefix' => '',
    'db_host_ro'      => null,
]];`,
		"plugins/FooBundle/Config/.keep": "",
		"config/local.php":               "<?php\n" + local,
	}
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func settingsFor(t *testing.T, local string, env ...string) Settings {
	t.Helper()
	c, err := config.Load(mauticRoot(t, local), config.LoadOptions{Environ: append([]string{}, env...)})
	if err != nil {
		t.Fatal(err)
	}
	s, err := SettingsFrom(c)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const baseLocal = `$parameters = [
    'db_host'     => 'db.example',
    'db_port'     => 3307,
    'db_name'     => 'mautic',
    'db_user'     => 'mautic',
    'db_password' => '` + testPassword + `',
];`

func TestSettingsFromLocal(t *testing.T) {
	got := settingsFor(t, baseLocal)
	want := Settings{Host: "db.example", Port: 3307, Name: "mautic", User: "mautic", Password: testPassword}
	if got != want {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestSettingsFromEnvOverride(t *testing.T) {
	// ParameterLoader: a MAUTIC_<KEY> value in the environment wins over
	// local.php, and Doctrine gets %mautic.db_host%.
	got := settingsFor(t, baseLocal, "MAUTIC_DB_HOST=env-db", "MAUTIC_DB_PORT=3310")
	if got.Host != "env-db" || got.Port != 3310 {
		t.Fatalf("got host %q port %d, want env-db 3310", got.Host, got.Port)
	}
}

func TestSettingsFromPortNotSet(t *testing.T) {
	// db_port null or '' becomes "" in the env, and the intNullable
	// processor gives (int) "" = 0. Doctrine then writes "port=0;" and
	// mysqlnd uses 3306 (checked in the PHP 8.4 container: a PDO DSN
	// with port=0 connects to db:3306).
	for _, v := range []string{"null", "''"} {
		got := settingsFor(t, `$parameters = ['db_host' => 'h', 'db_port' => `+v+`];`)
		if got.Port != 0 {
			t.Errorf("db_port %s: got port %d, want 0", v, got.Port)
		}
		if _, addr := got.Addr(got.Host); addr != "h:3306" {
			t.Errorf("db_port %s: got addr %q, want h:3306", v, addr)
		}
	}
}

func TestSettingsFromBadPort(t *testing.T) {
	c, err := config.Load(mauticRoot(t, `$parameters = ['db_port' => 70000];`), config.LoadOptions{Environ: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SettingsFrom(c); err == nil {
		t.Fatal("want an error for port 70000")
	}
}

func TestSettingsFromReplicaRule(t *testing.T) {
	cases := []struct {
		name  string
		local string
		env   []string
		want  string
	}{
		{"local empty", `$parameters = ['db_host_ro' => ''];`, nil, ""},
		{"local null", `$parameters = ['db_host_ro' => null];`, nil, ""},
		{"local '0' is empty() in PHP", `$parameters = ['db_host_ro' => '0'];`, nil, ""},
		{"local not set", `$parameters = [];`, nil, ""},
		{"local set", `$parameters = ['db_host_ro' => 'ro.example'];`, nil, "ro.example"},
		// config.php decides with the local bag only, so the env value
		// alone does not turn the replica on.
		{"env only", `$parameters = ['db_host_ro' => ''];`, []string{"MAUTIC_DB_HOST_RO=ro-env"}, ""},
		// When local turns it on, the host is %mautic.db_host_ro%, so the
		// env value wins.
		{"local set, env host", `$parameters = ['db_host_ro' => 'ro.example'];`, []string{"MAUTIC_DB_HOST_RO=ro-env"}, "ro-env"},
		// The env value "" resolves to null: no host in the PDO DSN, so
		// mysqlnd uses the local socket.
		{"local set, env empty", `$parameters = ['db_host_ro' => 'ro.example'];`, []string{"MAUTIC_DB_HOST_RO="}, "localhost"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := settingsFor(t, tc.local, tc.env...)
			if got.ReplicaHost != tc.want {
				t.Fatalf("got replica %q, want %q", got.ReplicaHost, tc.want)
			}
		})
	}
}

func TestSettingsFromPrefix(t *testing.T) {
	local := `$parameters = ['db_table_prefix' => 'loc_'];`
	if got := settingsFor(t, local).Prefix; got != "loc_" {
		t.Errorf("local prefix: got %q, want loc_", got)
	}
	// ConfigEnvVars exports local db_table_prefix as MAUTIC_DB_TABLE_PREFIX,
	// so Doctrine keeps loc_ although the AppKernel constant is env_.
	if got := settingsFor(t, local, "MAUTIC_TABLE_PREFIX=env_").Prefix; got != "loc_" {
		t.Errorf("env constant with local prefix: got %q, want loc_", got)
	}
	if got := settingsFor(t, local, "MAUTIC_TABLE_PREFIX=").Prefix; got != "loc_" {
		t.Errorf("empty env prefix: got %q, want loc_", got)
	}
	// Doctrine reads mautic.db_table_prefix (env MAUTIC_DB_TABLE_PREFIX)
	// first and uses the MAUTIC_TABLE_PREFIX constant only when it is empty.
	if got := settingsFor(t, local, "MAUTIC_DB_TABLE_PREFIX=dbenv_", "MAUTIC_TABLE_PREFIX=env_").Prefix; got != "dbenv_" {
		t.Errorf("db env prefix: got %q, want dbenv_", got)
	}
	noLocal := `$parameters = [];`
	if got := settingsFor(t, noLocal, "MAUTIC_DB_TABLE_PREFIX=dbenv_").Prefix; got != "dbenv_" {
		t.Errorf("db env prefix without local: got %q, want dbenv_", got)
	}
	if got := settingsFor(t, noLocal, "MAUTIC_TABLE_PREFIX=env_").Prefix; got != "env_" {
		t.Errorf("constant fallback: got %q, want env_", got)
	}
}

func TestMySQLConfig(t *testing.T) {
	s := Settings{Host: "db.example", Port: 3307, Name: "mautic", User: "u", Password: testPassword, ReplicaHost: "ro.example"}
	c := s.MySQLConfig(s.Host)
	if c.Net != "tcp" || c.Addr != "db.example:3307" || c.DBName != "mautic" || c.User != "u" || c.Passwd != testPassword {
		t.Errorf("primary: got %s %s %s %s", c.Net, c.Addr, c.DBName, c.User)
	}
	if c.Collation != "utf8mb4_general_ci" {
		t.Errorf("collation %q", c.Collation)
	}
	if !c.InterpolateParams {
		t.Error("InterpolateParams must be true (PDO emulated prepares)")
	}
	if c.ParseTime {
		t.Error("ParseTime must be false (PHP reads datetimes as strings)")
	}
	if c.Loc != time.UTC {
		t.Errorf("Loc %v, want UTC", c.Loc)
	}
	if c.MultiStatements || c.ClientFoundRows || c.AllowAllFiles || c.TLS != nil || c.TLSConfig != "" {
		t.Error("unexpected client flag")
	}
	if c.Timeout != DefaultDialTimeout || c.ReadTimeout != DefaultReadTimeout || c.WriteTimeout != DefaultWriteTimeout {
		t.Errorf("timeouts %v %v %v", c.Timeout, c.ReadTimeout, c.WriteTimeout)
	}
	// The DSN form: no charset param (that would send SET NAMES), and the
	// collation goes in the handshake.
	dsn := c.FormatDSN()
	for _, want := range []string{"collation=utf8mb4_general_ci", "interpolateParams=true", "timeout=30s", "readTimeout=24h0m0s", "writeTimeout=24h0m0s"} {
		if !strings.Contains(dsn, want) {
			t.Errorf("DSN has no %q", want)
		}
	}
	for _, bad := range []string{"charset=", "parseTime"} {
		if strings.Contains(dsn, bad) {
			t.Errorf("DSN has %q", bad)
		}
	}

	r := s.MySQLConfig(s.ReplicaHost)
	if r.Addr != "ro.example:3307" || r.DBName != "mautic" || r.Collation != Collation {
		t.Errorf("replica: got %s %s %s", r.Addr, r.DBName, r.Collation)
	}

	o := s.MySQLConfigWith(s.Host, Options{DialTimeout: 2 * time.Second, ReadTimeout: -1, WriteTimeout: -1})
	if o.Timeout != 2*time.Second || o.ReadTimeout != 0 || o.WriteTimeout != 0 {
		t.Errorf("options: got %v %v %v", o.Timeout, o.ReadTimeout, o.WriteTimeout)
	}
}

func TestAddrLocalhostSocket(t *testing.T) {
	// mysqlnd: host "localhost" (any case) or no host uses the unix socket.
	for _, h := range []string{"", "localhost", "LocalHost"} {
		n, a := Settings{Port: 3307}.Addr(h)
		if n != "unix" || a != DefaultSocket {
			t.Errorf("%q: got %s %s", h, n, a)
		}
	}
	n, a := Settings{Socket: "/run/mysqld/mysqld.sock"}.Addr("localhost")
	if n != "unix" || a != "/run/mysqld/mysqld.sock" {
		t.Errorf("socket: got %s %s", n, a)
	}
	if _, a := (Settings{}).Addr("::1"); a != "[::1]:3306" {
		t.Errorf("ipv6: got %s", a)
	}
}

func TestNoPasswordInText(t *testing.T) {
	s := Settings{Host: "db", Name: "m", User: "u", Password: testPassword, ReplicaHost: "ro", Prefix: "mt_"}
	var logBuf strings.Builder
	slog.New(slog.NewTextHandler(&logBuf, nil)).Info("db", "settings", s)
	texts := map[string]string{
		"String":   s.String(),
		"%v":       fmt.Sprintf("%v", s),
		"%+v":      fmt.Sprintf("%+v", s),
		"%#v":      fmt.Sprintf("%#v", s),
		"slog":     logBuf.String(),
		"redacted": errNoPassword(errors.New("bad "+testPassword), testPassword).Error(),
	}
	for name, text := range texts {
		if strings.Contains(text, testPassword) {
			t.Errorf("%s shows the password: %s", name, text)
		}
	}
	if want := "mysql://u:xxxxx@db:3306/m replica=ro:3306 prefix=mt_"; s.String() != want {
		t.Errorf("String: got %q, want %q", s.String(), want)
	}
}

func TestTable(t *testing.T) {
	if got := Table("mt_", "leads"); got != "mt_leads" {
		t.Errorf("got %q", got)
	}
	if got := Table("", "leads"); got != "leads" {
		t.Errorf("got %q", got)
	}
}
