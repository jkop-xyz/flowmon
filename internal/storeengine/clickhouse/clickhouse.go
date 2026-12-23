// Package clickhouse describes ClickHouse to the storage engine registry and opens
// connections to it (ADR 0010). Later tickets put Log Lines and Flow Data in it.
package clickhouse

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
)

// MinVersion is the oldest ClickHouse server Flowmon supports: 24.8, the first long-term
// support release the engine's SQL is written against (ADR 0010).
const MinVersion = "24.8"

// Setting keys, also the suffixes of the FLOWMON_CLICKHOUSE_* variables.
const (
	Host     = "host"
	Port     = "port"
	Database = "database"
	User     = "user"
	Password = "password"
	TLS      = "tls"
	SkipTLS  = "tls_skip_verify"
)

// Engine is ClickHouse as the registry knows it.
func Engine() storeengine.Engine {
	return storeengine.Engine{
		Name:  "clickhouse",
		Label: "ClickHouse",
		Fields: []storeengine.Field{
			{Key: Host, Label: "Host", Type: storeengine.Text, Required: true, Endpoint: true, Help: "Name or address of the server."},
			{Key: Port, Label: "Port", Type: storeengine.Number, Default: "9000", Min: 1, Max: 65535, Endpoint: true, Help: "The native protocol port: 9000, or 9440 with TLS. Not the HTTP port 8123."},
			{Key: Database, Label: "Database", Type: storeengine.Text, Default: "flowmon", Check: checkDatabase, Help: "Created if it doesn't exist. Flowmon's tables go here."},
			{Key: User, Label: "User", Type: storeengine.Text, Default: "default", Endpoint: true},
			{Key: Password, Label: "Password", Type: storeengine.Text, Secret: true},
			{Key: TLS, Label: "Use TLS", Type: storeengine.Bool, Default: "false", Endpoint: true},
			{Key: SkipTLS, Label: "Skip certificate check", Type: storeengine.Bool, Default: "false", Endpoint: true, Help: "Accepts any certificate. For a server with a self-signed one."},
		},
		Ping: Ping,
	}
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

func checkDatabase(v string) string {
	if !identifier.MatchString(v) {
		return "Database must start with a letter or underscore and use only letters, digits and underscores."
	}
	return ""
}

// ReadTimeout is how long a statement may take whose context has no deadline: the driver
// sets it once for the whole answer, not per packet. Statements that take longer go through
// a Patient. A variable so tests can shorten it.
var ReadTimeout = 30 * time.Second

// Open returns a pool of 4 connections to the server in v, which Engine().Resolve accepted.
// It doesn't contact the server. The caller closes it.
func Open(v storeengine.Values) (driver.Conn, error) { return open(v, 4, ReadTimeout) }

// OpenPools opens a pool of each size. A statement that finds every connection of its pool
// taken fails after 5 seconds, so jobs that must not wait for each other have their own.
func OpenPools(v storeengine.Values, sizes ...int) ([]driver.Conn, error) {
	var pools []driver.Conn
	for _, n := range sizes {
		p, err := open(v, n, ReadTimeout)
		if err != nil {
			for _, p := range pools {
				p.Close()
			}
			return nil, err
		}
		pools = append(pools, p)
	}
	return pools, nil
}

// OpenLong returns a pool of conns connections for a Patient, which ends its statements by
// itself. The caller closes it.
func OpenLong(v storeengine.Values, conns int) (driver.Conn, error) {
	return open(v, conns, longest+time.Minute)
}

func open(v storeengine.Values, conns int, readTimeout time.Duration) (driver.Conn, error) {
	if !identifier.MatchString(v[Database]) {
		return nil, fmt.Errorf("database name %q: use letters, digits and underscores", v[Database])
	}
	opts := &ch.Options{
		Addr:         []string{net.JoinHostPort(v[Host], v[Port])},
		Auth:         ch.Auth{Username: v[User], Password: v[Password]},
		DialTimeout:  5 * time.Second,
		ReadTimeout:  readTimeout,
		Compression:  &ch.Compression{Method: ch.CompressionLZ4},
		MaxOpenConns: conns,
	}
	if v[TLS] == "true" {
		opts.TLS = &tls.Config{ServerName: v[Host], InsecureSkipVerify: v[SkipTLS] == "true"} //nolint:gosec // the user asked for it
	}
	return ch.Open(opts)
}

// answerWithin is how long a server may stay silent before Ping gives up on it.
const answerWithin = 5 * time.Second

// ClickHouse error codes Ping tells apart.
const (
	codeAccessDenied = 497
	codeUnknownUser  = 192
	codeWrongLogin   = 516
)

// Ping connects, signs in, checks the version, then proves the user can create, write,
// read and drop a table in the database by doing it with a scratch table, and read the system
// tables Flowmon needs.
func Ping(ctx context.Context, v storeengine.Values) storeengine.Result {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	addr := net.JoinHostPort(v[Host], v[Port])
	conn, err := open(v, 4, answerWithin)
	if err != nil {
		return storeengine.Result{Outcome: storeengine.Failed, Message: err.Error(), Diagnosis: diagnosis.Of(err)}
	}
	defer conn.Close()

	if err := conn.Ping(ctx); err != nil {
		return connectFailure(err, v, addr)
	}
	var version string
	if err := conn.QueryRow(ctx, `SELECT version()`).Scan(&version); err != nil {
		return connectFailure(err, v, addr)
	}
	if !AtLeast(version, MinVersion) {
		return storeengine.Result{Outcome: storeengine.TooOld, Version: version,
			Message: fmt.Sprintf("ClickHouse %s is too old. Flowmon needs %s or newer.", version, MinVersion)}
	}
	db := v[Database]
	fail := func(step, rights string, err error) storeengine.Result {
		r := storeengine.Result{Outcome: storeengine.Failed, Version: version, Diagnosis: diagnosis.Of(err)}
		if isCode(err, codeAccessDenied) {
			r.Diagnosis = nil // the Message says which right to grant
			r.Outcome = storeengine.MissingRight
			r.Message = fmt.Sprintf("The user %q can sign in but isn't allowed to %s. Grant it %s.", v[User], step, rights)
			return r
		}
		var ex *ch.Exception
		var ne net.Error
		switch {
		case errors.As(err, &ex):
			r.Message = fmt.Sprintf("ClickHouse %s refused to %s: %s", version, step, ex.Message)
		case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
			r.Message = fmt.Sprintf("ClickHouse %s took too long to answer when asked to %s.", version, step)
		default:
			r.Message = fmt.Sprintf("The connection to ClickHouse %s broke when asked to %s.", version, step)
		}
		return r
	}
	// CREATE DATABASE IF NOT EXISTS needs the right even when the database exists, so a
	// user who only works inside it would be refused. Look first.
	var exists uint64
	if err := conn.QueryRow(ctx, "SELECT count() FROM system.databases WHERE name = ?", db).Scan(&exists); err != nil {
		return fail("look for the database", "access to it", err)
	}
	if exists == 0 {
		if err := conn.Exec(ctx, "CREATE DATABASE IF NOT EXISTS "+db); err != nil {
			return fail(fmt.Sprintf("create database %q", db), "CREATE DATABASE on it", err)
		}
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	table := db + ".flowmon_ping_" + hex.EncodeToString(b[:])
	// Registered before the CREATE: a timeout can fire after the server made the table.
	defer func() {
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer dcancel()
		_ = conn.Exec(dctx, "DROP TABLE IF EXISTS "+table)
	}()
	if err := conn.Exec(ctx, "CREATE TABLE "+table+" (n UInt8) ENGINE = MergeTree ORDER BY n"); err != nil {
		return fail(fmt.Sprintf("create tables in database %q", db), "CREATE TABLE", err)
	}
	if err := conn.Exec(ctx, "INSERT INTO "+table+" VALUES (1)"); err != nil {
		return fail(fmt.Sprintf("write to database %q", db), "INSERT", err)
	}
	var n uint64
	if err := conn.QueryRow(ctx, "SELECT count() FROM "+table).Scan(&n); err != nil {
		return fail(fmt.Sprintf("read from database %q", db), "SELECT", err)
	}
	// Flowmon swaps partitions, deletes rows, asks for merges and empties tables, which
	// each need a right of their own.
	for _, step := range []struct{ query, does, right string }{
		{"ALTER TABLE " + table + " DELETE WHERE n = 2", "alter tables (delete rows, swap partitions)", "ALTER"},
		{"OPTIMIZE TABLE " + table, "optimize tables (merge parts)", "OPTIMIZE"},
		{"TRUNCATE TABLE " + table, "truncate tables", "TRUNCATE"},
	} {
		if err := conn.Exec(ctx, step.query); err != nil {
			return fail(step.does+fmt.Sprintf(" in database %q", db), step.right, err)
		}
	}
	if err := conn.Exec(ctx, "DROP TABLE "+table); err != nil {
		return fail(fmt.Sprintf("drop tables in database %q", db), "DROP TABLE", err)
	}
	grants, err := missingGrants(ctx, conn, v[User])
	if err != nil {
		return fail("read system tables", "SELECT", err)
	}
	if len(grants) > 0 {
		return storeengine.Result{Outcome: storeengine.MissingRight, Version: version, Message: grantMessage(v[User], grants)}
	}
	return storeengine.Result{Outcome: storeengine.OK, Version: version,
		Message: fmt.Sprintf("Connected to ClickHouse %s. User %q can create, write, read, alter, optimize, truncate and drop tables in database %q.", version, v[User], db)}
}

func connectFailure(err error, v storeengine.Values, addr string) storeengine.Result {
	if isCode(err, codeWrongLogin) || isCode(err, codeUnknownUser) {
		err = diagnosis.Mark(diagnosis.CredentialsRejected, err)
	}
	r := connectResult(err, v, addr)
	r.Diagnosis = diagnosis.Of(err)
	return r
}

func connectResult(err error, v storeengine.Values, addr string) storeengine.Result {
	silent := storeengine.Result{Outcome: storeengine.Unreachable,
		Message: fmt.Sprintf("%s accepted the connection but didn't answer within %d seconds. Check that this is ClickHouse's native port (9000, or 9440 with TLS) and that the TLS setting matches the server.", addr, int(answerWithin/time.Second))}
	var oe *net.OpError
	var dns *net.DNSError
	var ne net.Error
	switch {
	case isCode(err, codeWrongLogin), isCode(err, codeUnknownUser):
		return storeengine.Result{Outcome: storeengine.WrongLogin,
			Message: fmt.Sprintf("ClickHouse at %s refused the user name or password for %q.", addr, v[User])}
	case errors.As(err, &dns):
		return storeengine.Result{Outcome: storeengine.Unreachable, Message: fmt.Sprintf("Couldn't find a server named %q.", v[Host])}
	case errors.As(err, &oe) && oe.Op == "dial":
		return storeengine.Result{Outcome: storeengine.Unreachable,
			Message: fmt.Sprintf("Couldn't reach %s. Check the host and port, and that the server is running and a firewall allows it.", addr)}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return silent
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET):
		return storeengine.Result{Outcome: storeengine.Failed,
			Message: fmt.Sprintf("%s closed the connection without answering. Check that this is ClickHouse's native port (9000, or 9440 with TLS), not the HTTP port, and that the TLS setting matches the server.", addr)}
	}
	var ex *ch.Exception
	if errors.As(err, &ex) {
		return storeengine.Result{Outcome: storeengine.Failed, Message: fmt.Sprintf("ClickHouse at %s answered with an error: %s", addr, ex.Message)}
	}
	return storeengine.Result{Outcome: storeengine.Failed,
		Message: fmt.Sprintf("Couldn't talk to ClickHouse at %s. Check that this is ClickHouse's native port (9000, or 9440 with TLS) and that the TLS setting matches the server.", addr)}
}

func isCode(err error, code int32) bool {
	var ex *ch.Exception
	return errors.As(err, &ex) && ex.Code == code
}

// AtLeast reports whether version, such as "25.8.33.6", is min or newer, comparing the
// numbers min names. A version it can't read counts as too old.
func AtLeast(version, min string) bool {
	have, want := numbers(version), numbers(min)
	if len(have) == 0 {
		return false
	}
	for i, w := range want {
		h := 0
		if i < len(have) {
			h = have[i]
		}
		if h != w {
			return h > w
		}
	}
	return true
}

func numbers(s string) []int {
	var out []int
	for _, p := range strings.Split(s, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		out = append(out, n)
	}
	return out
}
