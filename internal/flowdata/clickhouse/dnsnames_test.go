package clickhouse

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// A database from before DNS Names gets them filled from the DNS rows it has, so the search
// finds what was looked up before the upgrade, and running the migration again counts
// nothing twice.
func TestDNSNamesAreFilledForOldRows(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	at := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	s := open(t, v)
	q := flowdata.DNSQuery{Time: at, Source: "adguard", Client: netip.MustParseAddr("192.168.88.44"), Name: "old.example", Registrable: "old.example", Blocked: true}
	if err := s.WriteDNS(ctx, []flowdata.DNSQuery{q, q}); err != nil {
		t.Fatal(err)
	}
	last := len(s.migrations())
	reopen := func(stmts ...string) {
		t.Helper()
		stmts = append(stmts, fmt.Sprintf(`DELETE FROM %s WHERE version = %d`, s.qual("flowdata_migrations"), last))
		for _, stmt := range stmts {
			if err := s.write.Exec(ctx, stmt); err != nil {
				t.Fatal(stmt, err)
			}
		}
		s.Close()
		s = open(t, v)
		got, err := s.SearchDNSNames(ctx, "old", at.Add(-time.Hour), 10)
		if err != nil {
			t.Fatal(err)
		}
		if want := []flowdata.DNSNameHit{{Name: "old.example", Lookups: 2, Blocked: 2}}; fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
	reopen(`DROP VIEW `+s.qual(tblDNSNamesMV), `DROP TABLE `+s.qual(tblDNSNames))
	reopen()
}
