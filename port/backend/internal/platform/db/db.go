package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/doug-martin/goqu/v9"
	// The mysql dialect registers "mysql" in goqu in its own init().
	// goqu.New with a dialect that is not registered falls back to the
	// default dialect (double quotes) with no error, so this import is
	// required.
	_ "github.com/doug-martin/goqu/v9/dialect/mysql"
	"github.com/go-sql-driver/mysql"
)

// Options are the pool and timeout settings. The zero value gives the
// defaults below. A negative duration turns that limit off.
type Options struct {
	// MaxOpenConns is the limit of open connections per pool (primary and
	// replica each have one pool). Default 50. Negative means no limit.
	// PHP opens one connection per PHP worker, so the PHP limit is the
	// FPM pool size. Keep the sum of all pools under max_connections
	// (151 on a default MariaDB).
	MaxOpenConns int
	// MaxIdleConns is the number of idle connections kept per pool.
	// Default 10. Negative means none.
	MaxIdleConns int
	// ConnMaxLifetime closes a connection after this time. Default 30
	// minutes. It must be shorter than the server wait_timeout (default
	// 28800 s), and also shorter than the idle timeout of a proxy or a
	// load balancer in front of the database.
	ConnMaxLifetime time.Duration
	// ConnMaxIdleTime closes a connection that was idle this long.
	// Default 5 minutes. DoctrineBundle closes connections idle for more
	// than idle_connection_ttl (default 600 s) in long workers.
	ConnMaxIdleTime time.Duration
	// DialTimeout is the TCP connect and handshake limit. Default 30 s.
	// This is the PDO connect timeout that Mautic gets: pdo_mysql uses
	// PDO::ATTR_TIMEOUT (default 30) when driver options are given, and
	// Doctrine always gives PDO::ATTR_STRINGIFY_FETCHES. It is not
	// default_socket_timeout (60 s): a connect to a black-hole address
	// failed after 30.0 s in the PHP 8.4 reference container.
	DialTimeout time.Duration
	// ReadTimeout is the limit for one network read. Default 24 h, the
	// mysqlnd.net_read_timeout of PHP (86400 s). Long reports and segment
	// builds wait this long for the first row. Use a context deadline
	// to limit one query.
	ReadTimeout time.Duration
	// WriteTimeout is the limit for one network write. Default 24 h, the
	// same mysqlnd stream timeout.
	WriteTimeout time.Duration
	// Logger gets the driver messages (for example "unexpected EOF").
	// Nil means the driver default logger (stderr).
	Logger *slog.Logger
}

// The defaults of Options.
const (
	DefaultMaxOpenConns    = 50
	DefaultMaxIdleConns    = 10
	DefaultConnMaxLifetime = 30 * time.Minute
	DefaultConnMaxIdleTime = 5 * time.Minute
	DefaultDialTimeout     = 30 * time.Second
	DefaultReadTimeout     = 24 * time.Hour
	DefaultWriteTimeout    = 24 * time.Hour
)

func (o Options) withDefaults() Options {
	if o.MaxOpenConns == 0 {
		o.MaxOpenConns = DefaultMaxOpenConns
	}
	if o.MaxIdleConns == 0 {
		o.MaxIdleConns = DefaultMaxIdleConns
	}
	if o.ConnMaxLifetime == 0 {
		o.ConnMaxLifetime = DefaultConnMaxLifetime
	}
	if o.ConnMaxIdleTime == 0 {
		o.ConnMaxIdleTime = DefaultConnMaxIdleTime
	}
	if o.DialTimeout == 0 {
		o.DialTimeout = DefaultDialTimeout
	}
	if o.ReadTimeout == 0 {
		o.ReadTimeout = DefaultReadTimeout
	}
	if o.WriteTimeout == 0 {
		o.WriteTimeout = DefaultWriteTimeout
	}
	return o
}

// positive gives d, or 0 (no limit) for a negative d.
func positive(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return d
}

// DB holds the primary pool and the replica pool (if configured).
//
// Which pool to use. PHP uses Doctrine PrimaryReadReplicaConnection with
// keep_replica true (vendor/doctrine/dbal/src/Connections/
// PrimaryReadReplicaConnection.php). It has one connection per request
// and picks the node like this:
//
//   - executeQuery and the fetch* helpers (all reads) use the connection
//     that is open. When none is open, they open the replica.
//   - executeStatement, insert, update, delete, beginTransaction, commit,
//     rollBack, the savepoint calls and prepare() switch to the primary.
//     All later reads of the request then go to the primary too, so a
//     request reads its own writes.
//   - Inside a transaction every query goes to the primary.
//   - Mautic switches back to the replica with ensureConnectedToReplica()
//     only for heavy reads: segment queries
//     (LeadBundle/Segment/Query/ContactSegmentQueryBuilder.php), reports
//     (ReportBundle/Model/ReportModel.php::getConnection) and campaign
//     batch queries (CampaignBundle/Entity/ReplicaConnectionTrait.php),
//     but not when the campaign limiter names specific contacts (a
//     real-time request).
//
// Go has no per-request connection, so the caller picks the pool:
//
//   - Writer: every write; every query in a transaction (use the *sql.Tx);
//     a read that must see a write just made (in this request or job);
//     a read that decides a write (check-then-insert, SELECT ... FOR
//     UPDATE); a real-time read for one known contact.
//   - Reader: reads that accept replica lag: segment builds, reports,
//     campaign batch selection, lists, counts, dashboards, exports.
//
// When no replica is configured, Reader and Writer give the same pool.
type DB struct {
	settings    Settings
	writer      *sql.DB
	reader      *sql.DB
	goquWriter  *goqu.Database
	goquReader  *goqu.Database
	writerAddr  string
	readerAddr  string
	hasReplica  bool
	closeOnce   sync.Once
	closeResult error
}

// Open makes the pools. It does no network I/O: the first query or Ping
// opens the first connection.
func Open(s Settings, opt Options) (*DB, error) {
	opt = opt.withDefaults()
	d := &DB{settings: s, hasReplica: s.ReplicaHost != ""}
	w, err := openPool(s, s.Host, opt)
	if err != nil {
		return nil, fmt.Errorf("db: primary: %w", errNoPassword(err, s.Password))
	}
	d.writer, d.reader = w, w
	_, d.writerAddr = s.Addr(s.Host)
	d.readerAddr = d.writerAddr
	if d.hasReplica {
		r, err := openPool(s, s.ReplicaHost, opt)
		if err != nil {
			_ = w.Close()
			return nil, fmt.Errorf("db: replica: %w", errNoPassword(err, s.Password))
		}
		d.reader = r
		_, d.readerAddr = s.Addr(s.ReplicaHost)
	}
	d.goquWriter = goqu.New("mysql", d.writer)
	d.goquReader = d.goquWriter
	if d.hasReplica {
		d.goquReader = goqu.New("mysql", d.reader)
	}
	return d, nil
}

func openPool(s Settings, host string, opt Options) (*sql.DB, error) {
	conn, err := mysql.NewConnector(s.MySQLConfigWith(host, opt))
	if err != nil {
		return nil, err
	}
	p := sql.OpenDB(conn)
	p.SetMaxOpenConns(max(opt.MaxOpenConns, 0))
	p.SetMaxIdleConns(max(opt.MaxIdleConns, 0))
	p.SetConnMaxLifetime(positive(opt.ConnMaxLifetime))
	p.SetConnMaxIdleTime(positive(opt.ConnMaxIdleTime))
	return p, nil
}

// Writer gives the primary pool.
func (d *DB) Writer() *sql.DB { return d.writer }

// Reader gives the replica pool, or the primary pool when no replica is
// configured. See DB for when a read must use Writer.
func (d *DB) Reader() *sql.DB { return d.reader }

// HasReplica reports if a replica is configured.
func (d *DB) HasReplica() bool { return d.hasReplica }

// Prefix gives the table prefix.
func (d *DB) Prefix() string { return d.settings.Prefix }

// T gives the prefixed table name: T("leads") is "mt_leads" for the
// prefix "mt_".
func (d *DB) T(table string) string { return Table(d.settings.Prefix, table) }

// Goqu gives a goqu database with the mysql dialect on Writer.
func (d *DB) Goqu() *goqu.Database { return d.goquWriter }

// GoquReader gives a goqu database with the mysql dialect on Reader.
func (d *DB) GoquReader() *goqu.Database { return d.goquReader }

// Ping checks the primary and then the replica (if any). The error names
// the node that failed and its address, never the password.
func (d *DB) Ping(ctx context.Context) error {
	if err := d.writer.PingContext(ctx); err != nil {
		return fmt.Errorf("db: ping primary %s: %w", d.writerAddr, errNoPassword(err, d.settings.Password))
	}
	if d.hasReplica {
		if err := d.reader.PingContext(ctx); err != nil {
			return fmt.Errorf("db: ping replica %s: %w", d.readerAddr, errNoPassword(err, d.settings.Password))
		}
	}
	return nil
}

// Close closes the pools. A second call gives the result of the first.
func (d *DB) Close() error {
	d.closeOnce.Do(func() {
		err := d.writer.Close()
		if d.hasReplica {
			err = errors.Join(err, d.reader.Close())
		}
		d.closeResult = err
	})
	return d.closeResult
}

// String gives the settings with no password.
func (d *DB) String() string { return d.settings.String() }
