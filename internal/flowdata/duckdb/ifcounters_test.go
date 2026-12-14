package duckdb

import (
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// Interfaces are state, as polled last; counters follow the minute and hour retention.
func TestInterfaceStateAndRetention(t *testing.T) {
	s := open(t)
	wan := series.Interface{Source: "sw1", IfIndex: 1, Name: "ether1", Alias: "WAN", Speed: 1_000_000_000, Up: true}
	sample := func(at time.Time, in uint64) series.InterfaceSample {
		return series.InterfaceSample{Source: "sw1", IfIndex: 1, At: at, Seconds: 60, InOctets: in, OutOctets: in / 10, InErrors: 1}
	}
	// Two polls in one minute's bucket would be odd; one per minute, then a gap.
	if err := s.WriteInterfaces(ctx, t0, []series.Interface{wan}, []series.InterfaceSample{
		sample(t0.Add(30*time.Second), 7_500_000), sample(t0.Add(90*time.Second), 15_000_000),
	}); err != nil {
		t.Fatal(err)
	}
	wan.Up = false
	if err := s.WriteInterfaces(ctx, t0.Add(time.Hour), []series.Interface{wan}, nil); err != nil {
		t.Fatal(err)
	}
	ifs, err := s.SNMPInterfaces(ctx, "sw1")
	if err != nil || len(ifs) != 1 || ifs[0].Up || ifs[0].Alias != "WAN" || !ifs[0].LastSeen.Equal(t0.Add(time.Hour)) {
		t.Errorf("interfaces %+v %v; want the latest state", ifs, err)
	}

	r := flowdata.DefaultRetention()
	r.Minute = 24 * time.Hour
	dropped, err := s.ApplyRetention(ctx, r, t0.Add(3*24*time.Hour), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range dropped {
		found = found || d == "iface_minute_20261118"
		if d == "iface_hour_202611" {
			t.Error("dropped the hour table")
		}
	}
	if !found {
		t.Errorf("dropped %v", dropped)
	}
}
