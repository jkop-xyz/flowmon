package duckdb

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// A file from before DNS Names gets them built from the DNS days it has, so the search
// finds what was looked up before the upgrade.
func TestDNSNamesAreBuiltForOldDays(t *testing.T) {
	s := open(t)
	q := flowdata.DNSQuery{Time: t0, Source: "adguard", Client: netip.MustParseAddr("192.168.88.44"), Name: "old.example", Registrable: "old.example", Blocked: true}
	if err := s.WriteDNS(ctx, []flowdata.DNSQuery{q, q}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`DROP TABLE ` + dnsNamesTable(t0),
		fmt.Sprintf(`DELETE FROM %s WHERE version = %d`, dataTable, len(migrations)),
	} {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(stmt, err)
		}
	}
	path := s.file.Path()
	s.Close()

	r := openAt(t, path)
	got, err := r.SearchDNSNames(ctx, "old", t0.Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if want := []flowdata.DNSNameHit{{Name: "old.example", Lookups: 2, Blocked: 2}}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
