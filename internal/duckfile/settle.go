package duckfile

import (
	"context"
	"database/sql/driver"

	duck "github.com/duckdb/duckdb-go/v2"
)

// Settle wraps a DuckDB connector so its connections run one plain query before they close.
//
// A query that its context cancelled is interrupted inside DuckDB. If the connection is
// closed straight after, DuckDB never lets go of the database: its instance cache then
// spins forever on the next open of the same file in the same process. A query run after
// the interruption clears that state. Flowmon opens a file again when a store moves to
// another engine and back, and a search that ran into its deadline or a browser that went
// away is enough to interrupt a query, so every connection settles when it closes.
func Settle(c *duck.Connector) driver.Connector { return settleConnector{c} }

type settleConnector struct{ *duck.Connector }

func (c settleConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &settleConn{conn.(*duck.Conn)}, nil
}

// settleConn is a DuckDB connection whose Close settles first. The embedded connection's
// methods are promoted, so database/sql still sees everything the driver offers.
type settleConn struct{ *duck.Conn }

func (c *settleConn) Close() error {
	_, _ = c.Conn.ExecContext(context.Background(), `SELECT 1`, nil)
	return c.Conn.Close()
}

// Native is the driver's own connection inside what sql.Conn.Raw hands out, which an
// appender needs.
func Native(raw any) driver.Conn { return raw.(*settleConn).Conn }
