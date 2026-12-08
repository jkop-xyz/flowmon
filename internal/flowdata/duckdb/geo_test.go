package duckdb

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

func geoFlow(dir flow.Direction, peer, country string, asn uint32, org string, bytes uint64) flow.Flow {
	f := mkFlow(dir, t0, t0, bytes)
	f.Peer = netip.MustParseAddr(peer)
	f.Dst = f.Peer
	f.PeerCountry, f.PeerASN, f.PeerASNOrg = country, asn, org
	return f
}

// ASN Owner names are kept in a table of their own, which a restart keeps.
func TestASNOwnerNamesSurviveARestart(t *testing.T) {
	s := open(t)
	if err := s.Write(ctx, []flow.Flow{geoFlow(flow.DirectionOutbound, "198.51.100.1", "AU", 64496, "Org A", 1)}); err != nil {
		t.Fatal(err)
	}
	path := s.file.Path()
	s.Close()
	s2, err := openAt2(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := s2.ASNName(64496); got != "Org A" {
		t.Errorf("after restart: %q", got)
	}
}

func TestGeoColumnsAddedToExistingDayTables(t *testing.T) {
	// Build a store as schema 8 left it: a day table without the GeoIP columns.
	s := open(t)
	if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, t0, t0, 100)}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`ALTER TABLE flows_20261118 DROP COLUMN domain`, // the shape before migrations 16 and 17
		`ALTER TABLE flows_20261118 DROP COLUMN local_mac`,
		`ALTER TABLE flows_20261118 DROP COLUMN peer_mac`,
		`ALTER TABLE rollup_minute_20261118 DROP COLUMN local_mac`,
		`ALTER TABLE flows_20261118 DROP COLUMN sampling_rate`,
		`ALTER TABLE flows_20261118 DROP COLUMN peer_country`,
		`ALTER TABLE flows_20261118 DROP COLUMN peer_asn`,
		`DROP TABLE asn_names`,
		`DROP TABLE top_remote`,
		`DROP TABLE top_remote_built`,
		`DROP TABLE settings`,
		`DELETE FROM flowmon_migrations WHERE version >= 9`,
		`DELETE FROM flowdata_migrations WHERE version >= 9`,
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	path := s.file.Path()
	s.Close()

	s2, err := openAt2(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.Write(ctx, []flow.Flow{geoFlow(flow.DirectionOutbound, "8.8.8.8", "US", 15169, "Google LLC", 50)}); err != nil {
		t.Fatal(err)
	}
	var unknown, us int
	if err := s2.db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE peer_country = '' AND peer_asn = 0),
		count(*) FILTER (WHERE peer_country = 'US' AND peer_asn = 15169) FROM flows_20261118`).Scan(&unknown, &us); err != nil {
		t.Fatal(err)
	}
	if unknown != 1 || us != 1 {
		t.Errorf("old rows unknown %d, new rows %d", unknown, us)
	}
	// Reprocessing keeps what each Flow was enriched with.
	n, _, err := s2.Reprocess(ctx, exporter, t0, func(*flow.Flow) {}, nil)
	if err != nil || n != 2 {
		t.Fatalf("reprocess %d %v", n, err)
	}
	res, err := s2.Top(ctx, flowdata.TopQuery{Dimension: flowdata.TopCountries, From: t0.Add(-time.Hour), To: t0.Add(time.Hour)})
	if err != nil || len(res.Items) != 2 || res.Items[0].Country != "" || res.Items[1].Country != "US" {
		t.Errorf("after reprocessing %+v %v", res.Items, err)
	}
}
