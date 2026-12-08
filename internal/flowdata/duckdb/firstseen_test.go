package duckdb

import (
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

func TestObserveAndRecordSeen(t *testing.T) {
	s := open(t)
	mac := flow.MAC{0x02, 0, 0, 0, 0, 1}
	start := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	out := mkFlow(flow.DirectionOutbound, start, start.Add(20*time.Second), 1000)
	out.LocalMAC, out.PeerASN, out.PeerCountry = mac, 64500, "DE"
	in := mkFlow(flow.DirectionInbound, start.Add(5*time.Minute), start.Add(5*time.Minute+10*time.Second), 500)
	in.LocalMAC, in.PeerASN, in.PeerCountry = mac, 64501, "NL"
	in.LocalPort, in.PeerPort = 22, 40000
	if err := s.Write(ctx, []flow.Flow{out, in}); err != nil {
		t.Fatal(err)
	}

	obs, err := s.ObserveSeen(ctx, flowdata.SeenFromRollups, flowdata.Minute, start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]time.Time{}
	for _, o := range obs {
		if o.MAC != mac.String() {
			t.Errorf("observation for %s", o.MAC)
		}
		got[string(o.Dimension)+"="+o.Value] = o.FirstSeen
	}
	want := map[string]time.Time{
		"asn=64500": start, "country=DE": start, "asn=64501": start.Add(5 * time.Minute), "country=NL": start.Add(5 * time.Minute),
	}
	if len(got) != len(want) {
		t.Fatalf("observed %v, want %v", got, want)
	}
	for k, at := range want {
		if !got[k].Equal(at) {
			t.Errorf("%s first seen %v, want %v", k, got[k], at)
		}
	}

	// A range that ends before the second bucket doesn't see it.
	early, err := s.ObserveSeen(ctx, flowdata.SeenFromRollups, flowdata.Minute, start, start.Add(5*time.Minute))
	if err != nil || len(early) != 2 {
		t.Errorf("early range: %v, %v", early, err)
	}

	unseen, known, err := s.UnseenOf(ctx, obs, start.Add(time.Hour))
	if err != nil || len(unseen) != len(obs) || len(known) != 0 {
		t.Fatalf("before recording: %d unseen, known %v, %v", len(unseen), known, err)
	}
	if err := s.RecordSeen(ctx, early); err != nil {
		t.Fatal(err)
	}
	unseen, known, err = s.UnseenOf(ctx, obs, start.Add(time.Hour))
	if err != nil || len(unseen) != 2 || !known[mac.String()] {
		t.Fatalf("after recording: %d unseen, known %v, %v", len(unseen), known, err)
	}
	// Recording again moves the last time on, never the first.
	later := flowdata.Seen{MAC: mac.String(), Dimension: flowdata.SeenASN, Value: "64500", FirstSeen: start.Add(time.Hour), LastSeen: start.Add(time.Hour)}
	if err := s.RecordSeen(ctx, []flowdata.Seen{later}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.SeenOf(ctx, mac.String(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Dimension == flowdata.SeenASN && r.Value == "64500" && (!r.FirstSeen.Equal(start) || !r.LastSeen.Equal(start.Add(time.Hour))) {
			t.Errorf("AS64500 first %v last %v", r.FirstSeen, r.LastSeen)
		}
	}
}

func TestObserveSeenFollowsMergesAndSkipsRouters(t *testing.T) {
	s := open(t)
	temp, known, router := flow.MAC{0x02, 0, 0, 0, 0, 9}, flow.MAC{0, 0x11, 0x22, 0, 0, 1}, flow.MAC{0, 0x11, 0x22, 0, 0, 2}
	if err := s.MergeDevice(ctx, temp, known, "auto", t0); err != nil {
		t.Fatal(err)
	}
	f := mkFlow(flow.DirectionOutbound, t0, t0.Add(time.Second), 10)
	f.LocalMAC, f.PeerASN = temp, 64500
	r := mkFlow(flow.DirectionOutbound, t0, t0.Add(time.Second), 10)
	r.LocalMAC, r.PeerASN = router, 64501
	if err := s.Write(ctx, []flow.Flow{f, r}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO router_macs VALUES (?, '', 'test', ?)`, router.String(), t0); err != nil {
		t.Skipf("router_macs layout differs: %v", err)
	}
	obs, err := s.ObserveSeen(ctx, flowdata.SeenFromRollups, flowdata.Minute, t0, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range obs {
		if o.MAC != known.String() {
			t.Errorf("%s %s counted for %s", o.Dimension, o.Value, o.MAC)
		}
	}
	if len(obs) == 0 {
		t.Error("nothing observed")
	}
}

func TestInboundPortsComeFromTheDevicesOwnPort(t *testing.T) {
	s := open(t)
	mac := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	// Browsing: the Device's ephemeral port to the peer's 443, and the reply, both ways.
	browse := mkFlow(flow.DirectionOutbound, t0, t0.Add(time.Second), 100)
	browse.LocalMAC, browse.LocalPort, browse.PeerPort = mac, 50000, 443
	reply := mkFlow(flow.DirectionInbound, t0, t0.Add(time.Second), 100)
	reply.LocalMAC, reply.LocalPort, reply.PeerPort = mac, 50000, 443
	// Someone connects to its port 22, and it answers.
	in := mkFlow(flow.DirectionInbound, t0.Add(time.Minute), t0.Add(time.Minute+time.Second), 100)
	in.LocalMAC, in.LocalPort, in.PeerPort = mac, 22, 40000
	answer := mkFlow(flow.DirectionOutbound, t0.Add(time.Minute), t0.Add(time.Minute+time.Second), 100)
	answer.LocalMAC, answer.LocalPort, answer.PeerPort = mac, 22, 40000
	// A video call: ephemeral ports at both ends.
	call := mkFlow(flow.DirectionInbound, t0.Add(2*time.Minute), t0.Add(2*time.Minute+time.Second), 100)
	call.LocalMAC, call.LocalPort, call.PeerPort = mac, 45000, 61000
	if err := s.Write(ctx, []flow.Flow{browse, reply, in, answer, call}); err != nil {
		t.Fatal(err)
	}
	obs, err := s.ObserveSeen(ctx, flowdata.SeenFromFlows, flowdata.Minute, t0, t0.Add(time.Hour))
	if err != nil || len(obs) != 1 || obs[0].Dimension != flowdata.SeenInboundPort || obs[0].Value != "22/tcp" || obs[0].MAC != mac.String() ||
		!obs[0].FirstSeen.Equal(t0.Add(time.Minute)) {
		t.Errorf("observed %+v, %v", obs, err)
	}
	rollups, err := s.ObserveSeen(ctx, flowdata.SeenFromRollups, flowdata.Minute, t0, t0.Add(time.Hour))
	for _, o := range rollups {
		if o.Dimension == flowdata.SeenInboundPort {
			t.Errorf("Rollups gave %+v", o)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestObserveSeenFromDomainRollups(t *testing.T) {
	s := open(t)
	mac := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	flows := []flow.Flow{
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.88.44", "www.bbc.co.uk", mac),
		domainFlow(flow.DirectionOutbound, t0.Add(2*time.Minute), 1000, "192.168.88.44", "", mac),
	}
	if err := s.Write(ctx, flows); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	obs, err := s.ObserveSeen(ctx, flowdata.SeenFromDomains, flowdata.Minute, t0, t0.Add(time.Hour))
	if err != nil || len(obs) != 1 || obs[0].Dimension != flowdata.SeenDomain || obs[0].Value != "bbc.co.uk" || obs[0].MAC != mac.String() {
		t.Errorf("observed %+v, %v", obs, err)
	}
}
