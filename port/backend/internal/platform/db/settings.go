// Package db opens the MySQL/MariaDB connections of the Go backend. It uses
// the same database and the same session settings as the PHP app.
//
// The settings come from app/config/config.php ($connectionSettings, lines
// ~148-185) and from the Doctrine pdo_mysql driver
// (vendor/doctrine/dbal/src/Driver/PDO/MySQL/Driver.php, constructPdoDsn).
//
// The package has no global state and no init() of its own. The goqu mysql
// dialect package registers its dialects in its own init(); this package
// imports it for that side effect only.
package db

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"

	"mauticgo/internal/platform/config"
)

// DefaultSocket is the unix socket that PHP mysqlnd uses when the host is
// not set or is "localhost" (any case) and pdo_mysql.default_socket is empty.
// This was checked in the PHP 8.4 reference container: a listener on
// /tmp/mysql.sock accepted the PDO connection for host=LocalHost.
const DefaultSocket = "/tmp/mysql.sock"

// DefaultPort is the port that mysqlnd uses when the DSN has no port or
// has port=0.
const DefaultPort = 3306

// Collation is the connection collation. PHP gives charset=utf8mb4 in the
// PDO DSN. mysqlnd sends it in the handshake as collation id 45
// (utf8mb4_general_ci) and sends no SET NAMES. The Go driver sends the same
// id in the handshake when Collation is set and no charset param is set.
const Collation = "utf8mb4_general_ci"

// Settings are the connection values of the Mautic install.
type Settings struct {
	// Host is %mautic.db_host%. "" means no host in the PDO DSN, so mysqlnd
	// connects to the unix socket, the same as "localhost".
	Host string
	// Port is %mautic.db_port%. 0 means not set: the default port 3306.
	Port int
	// Name, User and Password are %mautic.db_name%, %mautic.db_user% and
	// %mautic.db_password%. "" means not set.
	Name     string
	User     string
	Password string `json:"-"`
	// ReplicaHost is %mautic.db_host_ro%. "" means no replica.
	ReplicaHost string
	// Prefix is the table prefix (the MAUTIC_TABLE_PREFIX constant).
	Prefix string
	// Socket is the unix socket for the host "" or "localhost".
	// "" means DefaultSocket.
	Socket string
}

// SettingsFrom reads the connection values from the config, as
// app/config/config.php does.
//
// The replica rule is the one of config.php line ~172:
// `!empty($localConfigParameterBag->get('db_host_ro'))`. The decision uses
// the local parameter bag (local.php, parameters_local.php,
// MAUTIC_CONFIG_PARAMETERS) with no env override. So a MAUTIC_DB_HOST_RO
// env value alone does not turn the replica on. When the replica is on, its
// host is %mautic.db_host_ro%, so a MAUTIC_DB_HOST_RO env value does
// replace the local value.
//
// When the replica is on but %mautic.db_host_ro% resolves to null (for
// example MAUTIC_DB_HOST_RO=""), PHP gives no host to the replica DSN and
// mysqlnd connects to the local unix socket. ReplicaHost is then
// "localhost", which has the same effect and keeps "" for "no replica".
func SettingsFrom(c *config.Config) (Settings, error) {
	var s Settings
	var err error
	str := func(key string) string {
		if err != nil {
			return ""
		}
		var v config.Value
		v, _, err = c.Lookup(key)
		if err != nil {
			err = fmt.Errorf("db: %s: %w", key, err)
			return ""
		}
		var out string
		out, err = config.ToPHPString(v)
		if err != nil {
			err = fmt.Errorf("db: %s: %w", key, err)
		}
		return out
	}
	s.Host = str("db_host")
	port := str("db_port")
	s.Name = str("db_name")
	s.User = str("db_user")
	s.Password = str("db_password")
	if config.Truthy(c.Local("db_host_ro")) {
		s.ReplicaHost = str("db_host_ro")
		if s.ReplicaHost == "" {
			s.ReplicaHost = "localhost"
		}
	}
	if err != nil {
		return Settings{}, err
	}
	// mautic.db_port uses the intNullable env processor, so it is an int
	// ((int) cast; null and "" give 0). Doctrine adds "port=0;" to the DSN
	// and mysqlnd then uses the default port, so 0 is "not set" here.
	if port != "" {
		p, perr := strconv.Atoi(port)
		if perr != nil || p < 0 || p > 65535 {
			// PHP would fail later, at connect time. We fail early.
			return Settings{}, fmt.Errorf("db: db_port %q is not a port number", port)
		}
		s.Port = p
	}
	if s.Prefix, err = c.DoctrineTablePrefix(); err != nil {
		return Settings{}, fmt.Errorf("db: db_table_prefix: %w", err)
	}
	return s, nil
}

// Addr gives the network and the address that the driver dials for host.
// It copies mysqlnd: host "" or "localhost" (any case) uses the unix socket,
// and the port is then ignored. Other hosts use TCP.
func (s Settings) Addr(host string) (network, addr string) {
	if host == "" || strings.EqualFold(host, "localhost") {
		if s.Socket != "" {
			return "unix", s.Socket
		}
		return "unix", DefaultSocket
	}
	port := s.Port
	if port == 0 {
		port = DefaultPort
	}
	return "tcp", net.JoinHostPort(host, strconv.Itoa(port))
}

// MySQLConfig gives the driver config for host (s.Host or s.ReplicaHost),
// with the default Options. The result holds the password: do not log it.
func (s Settings) MySQLConfig(host string) *mysql.Config {
	return s.MySQLConfigWith(host, Options{})
}

// MySQLConfigWith gives the driver config for host with the timeouts and
// the logger of opt. The result holds the password: do not log it.
//
// The session matches a PHP PDO connection made with the DSN that Doctrine
// builds (see TestIntegrationSession for the compared values):
//   - Collation utf8mb4_general_ci goes in the handshake (id 45), with no
//     SET NAMES, as mysqlnd does for charset=utf8mb4.
//   - InterpolateParams is true. PDO emulates prepares by default
//     (ATTR_EMULATE_PREPARES is true), so PHP sends each query as text with
//     the values in the SQL. The Go driver then also uses the text protocol,
//     with one round trip and no server-side prepared statements.
//   - ParseTime is false. Mautic keeps UTC datetimes as strings and PHP
//     reads them as strings (ATTR_STRINGIFY_FETCHES). DATETIME values then
//     come as []byte "2006-01-02 15:04:05", and "0000-00-00 00:00:00"
//     does not fail. Loc stays UTC, so a time.Time argument is written in UTC.
//   - No TLS, no multi statements, no LOAD DATA LOCAL, no CLIENT_FOUND_ROWS:
//     the PDO defaults that Mautic does not change.
//   - time_zone, sql_mode and autocommit are not set: PHP does not set them
//     either, so both get the server defaults.
func (s Settings) MySQLConfigWith(host string, opt Options) *mysql.Config {
	opt = opt.withDefaults()
	c := mysql.NewConfig()
	c.Net, c.Addr = s.Addr(host)
	c.User = s.User
	c.Passwd = s.Password
	c.DBName = s.Name
	c.Collation = Collation
	c.InterpolateParams = true
	c.ParseTime = false
	c.Timeout = positive(opt.DialTimeout)
	c.ReadTimeout = positive(opt.ReadTimeout)
	c.WriteTimeout = positive(opt.WriteTimeout)
	if opt.Logger != nil {
		c.Logger = slogLogger{opt.Logger}
	}
	return c
}

// String gives the settings with no password, for logs.
func (s Settings) String() string {
	var b strings.Builder
	b.WriteString("mysql://")
	if s.User != "" {
		b.WriteString(s.User)
		if s.Password != "" {
			b.WriteString(":xxxxx")
		}
		b.WriteString("@")
	}
	_, addr := s.Addr(s.Host)
	b.WriteString(addr)
	b.WriteString("/")
	b.WriteString(s.Name)
	if s.ReplicaHost != "" {
		_, raddr := s.Addr(s.ReplicaHost)
		b.WriteString(" replica=")
		b.WriteString(raddr)
	}
	if s.Prefix != "" {
		b.WriteString(" prefix=")
		b.WriteString(s.Prefix)
	}
	return b.String()
}

// GoString makes %#v safe: it gives String.
func (s Settings) GoString() string { return "db.Settings{" + s.String() + "}" }

// LogValue makes slog safe: it gives String.
func (s Settings) LogValue() slog.Value { return slog.StringValue(s.String()) }

// Table gives the prefixed table name, as PHP MAUTIC_TABLE_PREFIX.'name'.
func Table(prefix, name string) string { return prefix + name }

// errNoPassword removes the password from an error text, as a last guard.
// The driver errors do not hold the password, but a wrapped error from
// another layer could.
func errNoPassword(err error, password string) error {
	if err == nil || password == "" || !strings.Contains(err.Error(), password) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), password, "xxxxx"))
}

type slogLogger struct{ l *slog.Logger }

func (s slogLogger) Print(v ...any) {
	s.l.Warn(strings.TrimSpace(fmt.Sprint(v...)), "component", "mysql")
}
