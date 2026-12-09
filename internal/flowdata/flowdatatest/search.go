package flowdatatest

import (
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var searchCases = []testCase{
	{"SeenRemoteFromTheTopRemoteIPs", testSeenRemote},
	{"SearchDomainsAndASNOwners", testSearchDomainsAndASNs},
}

// A Remote IP is seen once a Top Remote IPs list holds it, with what its Flows were stored with.
func testSeenRemote(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, withGeo(peerFlow("198.51.100.9", t0, t0, 500), "NL", 64500, "Example Networks"))
	_, err := s.BuildTopRemote(ctx, t0.Add(2*time.Hour), 5*time.Minute)
	must(t, err)
	got, ok, err := s.SeenRemote(ctx, addr("198.51.100.9"))
	must(t, err)
	eq(t, "seen", ok, true)
	eq(t, "a Peer", [3]any{got.Country, got.ASN, got.ASNOrg}, [3]any{"NL", uint32(64500), "Example Networks"})
	if got.LastSeen.IsZero() || got.LastSeen.After(t0) {
		t.Errorf("last seen %v, want the period that holds %v", got.LastSeen, t0)
	}
	_, ok, err = s.SeenRemote(ctx, addr("198.51.100.10"))
	must(t, err)
	eq(t, "an address never seen", ok, false)
}

func testSearchDomainsAndASNs(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	_, err := s.BuildDomainRollups(ctx, t0)
	must(t, err)
	flows := []flow.Flow{
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.88.10", "www.example.net", phoneMAC),
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 9000, "192.168.88.10", "cdn.example.org", phoneMAC),
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 100, "192.168.88.10", "myexample.com", phoneMAC),
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 5, "192.168.88.10", "", phoneMAC),
	}
	for i := range flows {
		flows[i] = withGeo(flows[i], "", 64500+uint32(i), []string{"Example Networks", "Sample Hosting", "Exampleco", ""}[i])
	}
	must(t, s.Write(ctx, flows))
	_, err = s.BuildDomainRollups(ctx, t0.Add(10*time.Minute))
	must(t, err)

	// Registrable Domains: a match at the start before one inside, then the busiest.
	got, err := s.SearchDomains(ctx, "example", 10)
	must(t, err)
	// Bytes are sums of each minute's share of a Flow, so they are compared as near.
	names, near3 := make([]string, len(got)), len(got) == 3
	for i, h := range got {
		names[i] = h.Domain
		near3 = near3 && near(h.Bytes, []float64{9000, 1000, 100}[i])
	}
	eq(t, "domains", names, []string{"example.org", "example.net", "myexample.com"})
	if !near3 {
		t.Errorf("domain bytes %+v, want 9000, 1000 and 100", got)
	}
	got, err = s.SearchDomains(ctx, "example.net", 10)
	must(t, err)
	if len(got) != 1 || got[0].Domain != "example.net" || !near(got[0].Bytes, 1000) {
		t.Errorf("an exact match: %+v", got)
	}
	got, err = s.SearchDomains(ctx, "example", 1)
	must(t, err)
	eq(t, "limit", len(got), 1)
	got, err = s.SearchDomains(ctx, "nothing", 10)
	must(t, err)
	eq(t, "no match", len(got), 0)

	// ASN Owners: a name that starts with the text before one that has it inside, then by number.
	eq(t, "by name", s.SearchASNs("example", 10), []flowdata.ASNHit{{ASN: 64500, Name: "Example Networks"}, {ASN: 64502, Name: "Exampleco"}})
	eq(t, "by number", s.SearchASNs("AS64501", 10), []flowdata.ASNHit{{ASN: 64501, Name: "Sample Hosting"}})
	eq(t, "by bare number", s.SearchASNs("64501", 10), []flowdata.ASNHit{{ASN: 64501, Name: "Sample Hosting"}})
	eq(t, "limit", len(s.SearchASNs("e", 1)), 1)
}
