package clickhouse_test

import (
	"context"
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
		{"CREATE TABLE, INSERT, SELECT", "drop tables"},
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
