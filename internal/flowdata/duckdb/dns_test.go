package duckdb

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

func dnsQuery(at time.Time, client, name string, answers ...string) flowdata.DNSQuery {
	q := flowdata.DNSQuery{Time: at, Source: "a1", Client: netip.MustParseAddr(client), Name: name, Registrable: name,
		Type: "A", Status: "NOERROR", Upstream: "https://dns.quad9.net/dns-query", Elapsed: 12500 * time.Microsecond}
	for _, a := range answers {
		q.Answers = append(q.Answers, netip.MustParseAddr(a))
	}
	return q
}

func TestDNSRetentionAndCapGoFirst(t *testing.T) {
	s := open(t)
	today := t0.Truncate(24 * time.Hour)
	var qs []flowdata.DNSQuery
	for d := 4; d >= 0; d-- {
		qs = append(qs, dnsQuery(today.AddDate(0, 0, -d).Add(time.Hour), "192.168.10.44", "example.com"))
	}
	if err := s.WriteDNS(ctx, qs); err != nil {
		t.Fatal(err)
	}
	writeDays(t, s, []time.Time{today.AddDate(0, 0, -2), today}, 2000)

	r := flowdata.DefaultRetention()
	r.DNS = 2 * 24 * time.Hour
	dropped, err := s.ApplyRetention(ctx, r, t0, 37*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(dropped, []string{"dns_20261114", "dns_20261115"}) {
		t.Errorf("retention dropped %v; want the DNS days that ended over 2 days ago", dropped)
	}

	// Over the cap, DNS days go before any raw Flow day, but never today's.
	dropped, err = s.EnforceCap(ctx, 1, t0, 37*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) < 3 || !slices.Equal(dropped[:3], []string{"dns_20261116", "dns_20261117", "flows_20261116"}) {
		t.Errorf("cap dropped %v; want DNS days first", dropped)
	}
	if got := s.DNSDays(); len(got) != 1 || !got[0].Equal(today) {
		t.Errorf("DNS days left %v; want today's", got)
	}
}
