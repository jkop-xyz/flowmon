// Package clickhousetest gives a test its own ClickHouse database on a real server. It
// reads the server from FLOWMON_TEST_CLICKHOUSE_ADDR (host:port, native protocol),
// FLOWMON_TEST_CLICKHOUSE_USER and FLOWMON_TEST_CLICKHOUSE_PASSWORD, and skips the test, or fails it when
// CI is set, when the address is not set. CI runs a ClickHouse service container (.github/workflows/ci.yml); ADR 0010 says how to
// run one locally.
//
// The user needs rights to create databases and users (access_management).
package clickhousetest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// Environment variables that point tests at a server.
const (
	EnvAddr     = "FLOWMON_TEST_CLICKHOUSE_ADDR"
	EnvUser     = "FLOWMON_TEST_CLICKHOUSE_USER"
	EnvPassword = "FLOWMON_TEST_CLICKHOUSE_PASSWORD"
	// EnvOldAddr is an optional server older than clickhouse.MinVersion, for the
	// too-old test, with the same user and password.
	EnvOldAddr = "FLOWMON_TEST_CLICKHOUSE_OLD_ADDR"
)

// ServerAt returns the settings for the server at the address in env, skipping the test, or failing it
// when CI is set, if it isn't set. No database is chosen.
func ServerAt(t testing.TB, env string) storeengine.Values {
	t.Helper()
	addr := os.Getenv(env)
	if addr == "" {
		// CI runs a ClickHouse service, so a missing address there is a broken job, not a skip.
		if env == EnvAddr && os.Getenv("CI") != "" {
			t.Fatal(env + " not set in CI: the ClickHouse run is required")
		}
		t.Skip(env + " not set")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("%s: %v", env, err)
	}
	v, err := clickhouse.Engine().Resolve(storeengine.Values{
		clickhouse.Host: host, clickhouse.Port: port,
		clickhouse.User: os.Getenv(EnvUser), clickhouse.Password: os.Getenv(EnvPassword),
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Server is ServerAt for the main test server.
func Server(t testing.TB) storeengine.Values { return ServerAt(t, EnvAddr) }

// Open connects to the server in v and closes the connection when the test ends.
func Open(t testing.TB, v storeengine.Values) driver.Conn {
	t.Helper()
	conn, err := clickhouse.Open(v)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// NewDatabase creates a database named for the test and drops it when the test ends. It
// returns the settings that connect to it.
func NewDatabase(t testing.TB) storeengine.Values {
	t.Helper()
	v := Server(t)
	v[clickhouse.Database] = "flowmon_test_" + randomHex()
	conn := Open(t, v)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := conn.Exec(ctx, "CREATE DATABASE "+v[clickhouse.Database]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+v[clickhouse.Database]+" SYNC"); err != nil {
			t.Error(err)
		}
	})
	return v
}

// NewUser creates a ClickHouse user with a password, dropped when the test ends, and
// returns the settings of v signing in as that user. The caller grants it rights.
func NewUser(t testing.TB, admin storeengine.Values, password string) storeengine.Values {
	t.Helper()
	name := "flowmon_test_" + randomHex()
	conn := Open(t, admin)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := conn.Exec(ctx, "CREATE USER "+name+" IDENTIFIED BY '"+password+"'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = conn.Exec(ctx, "DROP USER IF EXISTS "+name)
	})
	u := storeengine.Values{}
	for k, val := range admin {
		u[k] = val
	}
	u[clickhouse.User], u[clickhouse.Password] = name, password
	return u
}

func randomHex() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
