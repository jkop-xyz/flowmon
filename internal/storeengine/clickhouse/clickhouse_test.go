package clickhouse_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

func TestAtLeast(t *testing.T) {
	for _, c := range []struct {
		version string
		want    bool
	}{
		{"25.8.33.6", true}, {"24.8.1.1", true}, {"24.8", true}, {"24.10.2.5", true},
		{"24.7.9.9", false}, {"23.8.16.16", false}, {"9.9", false}, {"", false}, {"nightly", false},
	} {
		if got := clickhouse.AtLeast(c.version, clickhouse.MinVersion); got != c.want {
			t.Errorf("AtLeast(%q, %s) = %v", c.version, clickhouse.MinVersion, got)
		}
	}
}

func ping(t *testing.T, v storeengine.Values) storeengine.Result {
	t.Helper()
	rv, err := clickhouse.Engine().Resolve(v)
	if err != nil {
		t.Fatal(err)
	}
	return clickhouse.Ping(context.Background(), rv)
}

func TestServerAnswersAQuery(t *testing.T) {
	conn := clickhousetest.Open(t, clickhousetest.Server(t))
	var one uint8
	if err := conn.QueryRow(context.Background(), "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("SELECT 1: %d, %v", one, err)
	}
}

func TestPingSucceeds(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	r := ping(t, v)
	if r.Outcome != storeengine.OK || r.Version == "" || !strings.Contains(r.Message, "Connected to ClickHouse") {
		t.Fatalf("%+v", r)
	}
	// The scratch table is gone.
	var n uint64
	q := "SELECT count() FROM system.tables WHERE database = '" + v[clickhouse.Database] + "'"
	if err := clickhousetest.Open(t, v).QueryRow(context.Background(), q).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tables left behind: %d, %v", n, err)
	}
}

func TestPingCreatesTheDatabase(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	v[clickhouse.Database] += "_new"
	t.Cleanup(func() {
		_ = clickhousetest.Open(t, v).Exec(context.Background(), "DROP DATABASE IF EXISTS "+v[clickhouse.Database]+" SYNC")
	})
	if r := ping(t, v); r.Outcome != storeengine.OK {
		t.Fatalf("%+v", r)
	}
}

func TestPingWrongPassword(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	v[clickhouse.Password] = "not-the-password"
	r := ping(t, v)
	if r.Outcome != storeengine.WrongLogin || !strings.Contains(r.Message, "refused the user name or password") {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(r.Message, "not-the-password") {
		t.Fatal("the message repeats the password")
	}
}

func TestPingUnreachable(t *testing.T) {
	for name, v := range map[string]storeengine.Values{
		"closed port":  {clickhouse.Host: "127.0.0.1", clickhouse.Port: "1"},
		"unknown host": {clickhouse.Host: "clickhouse.invalid", clickhouse.Port: "9000"},
	} {
		start := time.Now()
		r := ping(t, v)
		if r.Outcome != storeengine.Unreachable || !strings.Contains(r.Message, "Couldn't") {
			t.Errorf("%s: %+v", name, r)
		}
		if time.Since(start) > 10*time.Second {
			t.Errorf("%s: took %v", name, time.Since(start))
		}
	}
}

func TestPingMissingRight(t *testing.T) {
	admin := clickhousetest.NewDatabase(t)
	db := admin[clickhouse.Database]
	conn := clickhousetest.Open(t, admin)
	ctx := context.Background()
	for _, c := range []struct{ grants, want string }{
		{"SELECT, INSERT", "create tables"},
		{"CREATE TABLE, DROP TABLE, SELECT", "write to database"},
		{"CREATE TABLE, INSERT, DROP TABLE", "read from database"},
		{"CREATE TABLE, INSERT, SELECT, DROP TABLE", "alter tables"},
		{"CREATE TABLE, INSERT, SELECT, DROP TABLE, ALTER DELETE", "optimize tables"},
		{"CREATE TABLE, INSERT, SELECT, DROP TABLE, ALTER DELETE, OPTIMIZE", "truncate tables"},
		{"CREATE TABLE, INSERT, SELECT, ALTER DELETE, OPTIMIZE, TRUNCATE", "drop tables"},
	} {
		u := clickhousetest.NewUser(t, admin, "pw-for-"+c.want)
		u[clickhouse.Database] = db
		if err := conn.Exec(ctx, "GRANT "+c.grants+" ON "+db+".* TO "+u[clickhouse.User]); err != nil {
			t.Fatal(err)
		}
		r := ping(t, u)
		if r.Outcome != storeengine.MissingRight || !strings.Contains(r.Message, c.want) {
			t.Errorf("grants %q: %+v", c.grants, r)
		}
	}
}

// Each system table Flowmon reads needs a grant, and Test gives the ones to run.
func TestPingMissingSystemTables(t *testing.T) {
	admin := clickhousetest.NewDatabase(t)
	conn := clickhousetest.Open(t, admin)
	u := clickhousetest.NewUser(t, admin, "pw")
	exec := func(q string) {
		t.Helper()
		if err := conn.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec("GRANT ALL ON " + admin[clickhouse.Database] + ".* TO " + u[clickhouse.User])
	missing := []string{}
	for _, table := range []string{"processes", "mutations", "parts"} {
		missing = append(missing, "GRANT SELECT ON system."+table+" TO "+u[clickhouse.User])
	}
	for i := range missing {
		r := ping(t, u)
		if r.Outcome != storeengine.MissingRight {
			t.Fatalf("%+v", r)
		}
		for j, g := range missing {
			if strings.Contains(r.Message, g) != (j >= i) {
				t.Errorf("with %d granted the message is %q", i, r.Message)
			}
		}
		exec(missing[i])
	}
	if r := ping(t, u); r.Outcome != storeengine.OK {
		t.Errorf("with every grant: %+v", r)
	}
}

func TestPingMissingCreateDatabase(t *testing.T) {
	admin := clickhousetest.Server(t)
	u := clickhousetest.NewUser(t, admin, "pw")
	u[clickhouse.Database] = "flowmon_test_nodb_" + strings.ToLower(u[clickhouse.User][len(u[clickhouse.User])-6:])
	r := ping(t, u)
	if r.Outcome != storeengine.MissingRight || !strings.Contains(r.Message, "create database") {
		t.Fatalf("%+v", r)
	}
}

func TestPingTooOld(t *testing.T) {
	v := clickhousetest.ServerAt(t, clickhousetest.EnvOldAddr)
	r := ping(t, v)
	if r.Outcome != storeengine.TooOld || !strings.Contains(r.Message, "too old") || r.Version == "" {
		t.Fatalf("%+v", r)
	}
}

// A server that accepts the connection and never answers is reported in plain words,
// with and without TLS, and the driver's own text stays out of the message.
func TestPingSilentServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // held open until the test ends
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	for _, tls := range []string{"false", "true"} {
		start := time.Now()
		r := ping(t, storeengine.Values{clickhouse.Host: host, clickhouse.Port: port, clickhouse.TLS: tls})
		if r.Outcome != storeengine.Unreachable || !strings.Contains(r.Message, "accepted the connection but didn't answer within 5 seconds") {
			t.Errorf("tls=%s: %+v", tls, r)
		}
		for _, raw := range []string{"EOF", "handshake", "read:", "i/o timeout", "deadline"} {
			if strings.Contains(r.Message, raw) {
				t.Errorf("tls=%s: the message has driver text %q: %s", tls, raw, r.Message)
			}
		}
		if d := time.Since(start); d > 12*time.Second {
			t.Errorf("tls=%s: took %v", tls, d)
		}
	}
}

// A server that closes the connection at once (the HTTP port speaks another protocol).
func TestPingClosedByServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	r := ping(t, storeengine.Values{clickhouse.Host: host, clickhouse.Port: port})
	if r.Outcome == storeengine.OK || strings.Contains(r.Message, "EOF") || strings.Contains(r.Message, "handshake") || !strings.Contains(r.Message, "native port") {
		t.Fatalf("%+v", r)
	}
}

func TestResolveChecksPortAndDatabase(t *testing.T) {
	e := clickhouse.Engine()
	for field, in := range map[string]storeengine.Values{
		clickhouse.Port:     {clickhouse.Host: "h", clickhouse.Port: "0"},
		clickhouse.Database: {clickhouse.Host: "h", clickhouse.Database: "bad-name; DROP"},
	} {
		var inv *storeengine.InvalidError
		if _, err := e.Resolve(in); !errors.As(err, &inv) || inv.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
	for _, port := range []string{"65536", "+9000", "-1", "x"} {
		if _, err := e.Resolve(storeengine.Values{clickhouse.Host: "h", clickhouse.Port: port}); err == nil {
			t.Errorf("port %q accepted", port)
		}
	}
	if _, err := e.Resolve(storeengine.Values{clickhouse.Host: "h", clickhouse.Port: "65535"}); err != nil {
		t.Error(err)
	}
}
