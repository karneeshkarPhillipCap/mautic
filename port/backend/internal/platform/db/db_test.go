package db

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/doug-martin/goqu/v9"
)

func TestOpenNoNetwork(t *testing.T) {
	// Open does no I/O, so an address that does not answer is fine here.
	d, err := Open(Settings{Host: "192.0.2.1", Name: "m", User: "u", Password: testPassword, Prefix: "mt_"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if d.HasReplica() || d.Reader() != d.Writer() || d.GoquReader() != d.Goqu() {
		t.Error("with no replica, Reader must be Writer")
	}
	if d.Prefix() != "mt_" || d.T("leads") != "mt_leads" {
		t.Errorf("prefix: got %q %q", d.Prefix(), d.T("leads"))
	}
	st := d.Writer().Stats()
	if st.MaxOpenConnections != DefaultMaxOpenConns || st.OpenConnections != 0 {
		t.Errorf("stats: %+v", st)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestOpenReplica(t *testing.T) {
	d, err := Open(Settings{Host: "192.0.2.1", ReplicaHost: "192.0.2.2"}, Options{MaxOpenConns: 7})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if !d.HasReplica() || d.Reader() == d.Writer() || d.GoquReader() == d.Goqu() {
		t.Error("with a replica, Reader must be a second pool")
	}
	if d.Reader().Stats().MaxOpenConnections != 7 {
		t.Error("replica pool must use the same Options")
	}
}

func TestPingErrorNamesNode(t *testing.T) {
	// Port 1 on loopback refuses the connection at once.
	s := Settings{Host: "127.0.0.1", Port: 1, User: "u", Password: testPassword}
	d, err := Open(s, Options{DialTimeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	err = d.Ping(context.Background())
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "ping primary 127.0.0.1:1") || strings.Contains(err.Error(), testPassword) {
		t.Errorf("got %v", err)
	}
}

func TestGoquSQL(t *testing.T) {
	d, err := Open(Settings{Host: "192.0.2.1", Prefix: "mt_"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	for _, g := range []*goqu.Database{d.Goqu(), d.GoquReader()} {
		q, args, err := g.From(goqu.T(d.T("leads")).As("l")).
			Select("l.id", "l.email").
			Where(goqu.I("l.email").Eq("a'b@example.com")).
			Limit(10).ToSQL()
		if err != nil {
			t.Fatal(err)
		}
		want := "SELECT `l`.`id`, `l`.`email` FROM `mt_leads` AS `l` WHERE (`l`.`email` = 'a\\'b@example.com') LIMIT 10"
		if q != want || len(args) != 0 {
			t.Errorf("got %s %v\nwant %s", q, args, want)
		}
		q, args, err = g.From(d.T("leads")).Prepared(true).Where(goqu.C("id").Eq(5)).ToSQL()
		if err != nil {
			t.Fatal(err)
		}
		if want := "SELECT * FROM `mt_leads` WHERE (`id` = ?)"; q != want || len(args) != 1 {
			t.Errorf("prepared: got %s %v", q, args)
		}
	}
}

// TestIntegrationSession connects to the reference MariaDB 10.11 and checks
// the session. Run it with MAUTIC_GO_TEST_DB=1.
//
// The expected values were read on 2026-12-11 from a PHP 8.4 PDO connection
// in container mautic-ref-web-1, with the DSN that Doctrine builds
// ("mysql:host=db;port=3306;dbname=mautic;charset=utf8mb4;") and
// PDO::ATTR_STRINGIFY_FETCHES true. The Go connection gives the same:
//
//	variable                  PHP PDO                 Go (this package)
//	character_set_client      utf8mb4                 utf8mb4
//	character_set_connection  utf8mb4                 utf8mb4
//	character_set_results     utf8mb4                 utf8mb4
//	collation_connection      utf8mb4_general_ci      utf8mb4_general_ci
//	sql_mode                  STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,
//	                          NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION (same)
//	time_zone                 +00:00                  +00:00
//	autocommit                1                       1
//	tx_isolation              REPEATABLE-READ         REPEATABLE-READ
//	wait_timeout              28800                   28800
//	Com_stmt_prepare          0 (emulated prepares)   0 (interpolateParams)
//	Com_set_option            0 (no SET NAMES)        0 (no SET NAMES)
//	Ssl_version               "" (no TLS)             "" (no TLS)
//
// sql_mode and time_zone are the server defaults: neither PHP nor Go sets
// them. The test reads the server globals, so it holds on any server.
func TestIntegrationSession(t *testing.T) {
	if os.Getenv("MAUTIC_GO_TEST_DB") != "1" {
		t.Skip("set MAUTIC_GO_TEST_DB=1 to run against 127.0.0.1:13306")
	}
	s := Settings{Host: "127.0.0.1", Port: 13306, Name: "mautic", User: "mautic", Password: "mautic", Prefix: ""}
	d, err := Open(s, Options{DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := d.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	// One connection, so the status counters below are of this session.
	conn, err := d.Reader().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	var cl, cc, cr, coll, mode, gmode, tz, gtz, ac, iso string
	err = conn.QueryRowContext(ctx, `SELECT @@character_set_client, @@character_set_connection,
		@@character_set_results, @@collation_connection, @@sql_mode, @@global.sql_mode,
		@@time_zone, @@global.time_zone, @@autocommit, @@tx_isolation`).
		Scan(&cl, &cc, &cr, &coll, &mode, &gmode, &tz, &gtz, &ac, &iso)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{
		"character_set_client":     {cl, "utf8mb4"},
		"character_set_connection": {cc, "utf8mb4"},
		"character_set_results":    {cr, "utf8mb4"},
		"collation_connection":     {coll, "utf8mb4_general_ci"},
		"sql_mode":                 {mode, gmode},
		"time_zone":                {tz, gtz},
		"autocommit":               {ac, "1"},
		"tx_isolation":             {iso, "REPEATABLE-READ"},
	}
	for k, v := range got {
		t.Logf("%s = %q", k, v[0])
		if v[0] != v[1] {
			t.Errorf("%s: got %q, want %q", k, v[0], v[1])
		}
	}

	// A query with args goes as text: no server-side prepare, as with
	// PDO emulated prepares. The quote and the backslash round-trip.
	var echo string
	if err := conn.QueryRowContext(ctx, "SELECT ?", `it's \ x`).Scan(&echo); err != nil {
		t.Fatal(err)
	}
	if echo != `it's \ x` {
		t.Errorf("echo: got %q", echo)
	}
	var name, prepares string
	if err := conn.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_stmt_prepare'").Scan(&name, &prepares); err != nil {
		t.Fatal(err)
	}
	if prepares != "0" {
		t.Errorf("Com_stmt_prepare: got %s, want 0", prepares)
	}
	// The collation goes in the handshake, so there is no SET NAMES.
	var setOpt string
	if err := conn.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_set_option'").Scan(&name, &setOpt); err != nil {
		t.Fatal(err)
	}
	if setOpt != "0" {
		t.Errorf("Com_set_option: got %s, want 0 (no SET NAMES)", setOpt)
	}
	var ssl string
	if err := conn.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Ssl_version'").Scan(&name, &ssl); err != nil {
		t.Fatal(err)
	}
	if ssl != "" {
		t.Errorf("Ssl_version: got %q, want no TLS", ssl)
	}

	// With parseTime off, a DATETIME comes as the string PHP reads.
	var dt any
	if err := conn.QueryRowContext(ctx, "SELECT CAST('2026-01-02 03:04:05' AS DATETIME)").Scan(&dt); err != nil {
		t.Fatal(err)
	}
	if b, ok := dt.([]byte); !ok || string(b) != "2026-01-02 03:04:05" {
		t.Errorf("datetime: got %T %v", dt, dt)
	}
}
