package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/exporters"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/interfaces"
	"github.com/jkop-xyz/flowmon/internal/series"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

// wanRig is two routers polled over SNMP, with the real stores, registry and handlers. On
// the first, number 1 is ether1, its WAN; on the second it is a LAN port.
type wanRig struct {
	t     *testing.T
	h     http.Handler
	now   time.Time
	store *storetest.Stores
	reg   *interfaces.Registry
}

const mib = 1 << 20

func newWANRig(t *testing.T) *wanRig {
	ctx := context.Background()
	store, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	reg, err := interfaces.Load(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	r := &wanRig{t: t, now: time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC), store: store, reg: reg}
	exps, err := exporters.Load(ctx, exporters.Options{Persister: store})
	if err != nil {
		t.Fatal(err)
	}
	sources := fakeSourceList{
		{Source: datasource.Source{ID: "sw1", Kind: "snmp", Name: "Router", Enabled: true, Settings: datasource.Settings{"address": "192.168.88.1"}}},
		{Source: datasource.Source{ID: "sw2", Kind: "snmp", Name: "Switch", Enabled: true, Settings: datasource.Settings{"address": "192.168.88.2"}}},
	}
	counters := Counters{store.Data(), store.State()}
	r.h = New(Options{UI: builtUI, Now: func() time.Time { return r.now }, Sources: sources, InterfaceCounters: counters, Exporters: exps,
		Interfaces: &InterfaceOptions{Registry: reg, RawRetention: func() time.Duration { return 7 * 24 * time.Hour }},
		SNMP: &SNMPOptions{WAN: reg.WAN, Store: counters, SourceFor: func(a netip.Addr) (datasource.Status, bool) {
			for _, s := range sources {
				if s.Settings["address"] == a.String() {
					return s, true
				}
			}
			return datasource.Status{}, false
		}}})
	return r
}

// poll is an hour of SNMP: each number's name, and how many MiB came in over it. Flows say
// the same of the first router.
func (r *wanRig) poll(source string, hour time.Time, names map[uint32]string, in map[uint32]uint64) {
	r.t.Helper()
	ctx, exp := context.Background(), netip.MustParseAddr(map[string]string{"sw1": "192.168.88.1", "sw2": "192.168.88.2"}[source])
	var ifs []series.Interface
	var samples []series.InterfaceSample
	for index, name := range names {
		if _, err := r.reg.SetName(ctx, exp, index, name, interfaces.SourceSNMP, hour); err != nil {
			r.t.Fatal(err)
		}
		ifs = append(ifs, series.Interface{Source: source, IfIndex: index, Name: name, Speed: 1_000_000_000, Up: true})
		for m := 0; m < 60; m++ {
			samples = append(samples, series.InterfaceSample{Source: source, IfIndex: index, At: hour.Add(time.Duration(m+1) * time.Minute), Seconds: 60, InOctets: in[index] * mib / 60})
		}
		at := hour.Add(30 * time.Minute)
		f := flow.Flow{Exporter: exp, Start: at, End: at, Received: at, ExportTime: at, Src: netip.MustParseAddr("198.51.100.1"), Dst: netip.MustParseAddr("192.168.88.44"),
			Bytes: in[index] * mib, IngressInterface: index, EgressInterface: 9, Direction: flow.DirectionInbound, Local: netip.MustParseAddr("192.168.88.44"), Fields: []byte{0}}
		if err := r.store.Write(ctx, []flow.Flow{f}); err != nil {
			r.t.Fatal(err)
		}
	}
	if err := r.store.WriteInterfaces(ctx, hour.Add(59*time.Minute), ifs, samples); err != nil {
		r.t.Fatal(err)
	}
}

// load is the WAN card for the hours from to now: each WAN Interface with its number, the
// line speed, and the MiB that came in.
func (r *wanRig) load(from time.Time) (names map[string]uint32, speed uint64, in float64) {
	r.t.Helper()
	var res struct {
		WAN *struct {
			Interfaces []struct {
				Name    string
				IfIndex uint32
			}
			Line  struct{ DownBps uint64 }
			Total struct{ InBytes float64 }
		}
	}
	if err := json.Unmarshal(get(r.t, r.h, "/api/overview/network?from="+from.Format(time.RFC3339)+"&to="+r.now.Format(time.RFC3339)).Body.Bytes(), &res); err != nil {
		r.t.Fatal(err)
	}
	names = map[string]uint32{}
	if res.WAN == nil {
		return names, 0, 0
	}
	for _, i := range res.WAN.Interfaces {
		names[i.Name] = i.IfIndex
	}
	return names, res.WAN.Line.DownBps, float64(int(res.WAN.Total.InBytes/mib + 0.5))
}

type reconciled struct {
	name       string
	index      uint32
	hours, bad int
}

// reconcile is each WAN Interface's Reconciliation: how many hours it has, and in how many
// Flows and counters differ.
func (r *wanRig) reconcile() []reconciled {
	r.t.Helper()
	var res reconciliationView
	if err := json.Unmarshal(get(r.t, r.h, "/api/exporters/192.168.88.1/reconciliation").Body.Bytes(), &res); err != nil {
		r.t.Fatal(err)
	}
	var out []reconciled
	for _, i := range res.Interfaces {
		c := reconciled{i.Name, i.Index, len(i.Hours), 0}
		for _, h := range i.Hours {
			if h.In.Gap == nil || *h.In.Gap > 0.01 || *h.In.Gap < -0.01 {
				c.bad++
			}
		}
		out = append(out, c)
	}
	return out
}

func (r *wanRig) check(what string, from time.Time, name string, index uint32, in float64, rec reconciled) {
	r.t.Helper()
	names, speed, got := r.load(from)
	if len(names) != 1 || names[name] != index || speed != 1_000_000_000 || got != in {
		r.t.Errorf("%s: WAN %v at %d bit/s with %v MiB, want %s (%d) at 1000000000 with %v", what, names, speed, got, name, index, in)
	}
	if rs := r.reconcile(); len(rs) != 1 || rs[0] != rec {
		r.t.Errorf("%s: Reconciliation %+v, want %+v", what, rs, rec)
	}
}

func TestAWANTheUserNamedKeepsItsRoleLoadAndReconciliation(t *testing.T) {
	r := newWANRig(t)
	router := netip.MustParseAddr("192.168.88.1")
	start := r.now
	r.poll("sw1", start, map[uint32]string{1: "ether1", 2: "ether2"}, map[uint32]uint64{1: 60, 2: 600})
	r.poll("sw2", start, map[uint32]string{1: "port1"}, map[uint32]uint64{1: 6000})
	if err := r.reg.SetRoles(context.Background(), router, nil, map[uint32]interfaces.Role{1: interfaces.RoleWAN}); err != nil {
		t.Fatal(err)
	}
	r.now = start.Add(time.Hour)
	r.check("as SNMP names it", start, "ether1", 1, 60, reconciled{"ether1", 1, 1, 0})

	c := &client{t: t, h: r.h}
	if w := c.do("PUT", "/api/exporters/192.168.88.1/interfaces/1", `{"name":"Fiber"}`); w.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	if role := r.reg.RoleOf(router, 1); role != interfaces.RoleWAN {
		t.Errorf("role after the rename: %q", role)
	}
	r.check("renamed", start, "Fiber", 1, 60, reconciled{"Fiber", 1, 1, 0})

	// The router gives ether1 another number, and its old number to ether9.
	r.poll("sw1", r.now, map[uint32]string{5: "ether1", 1: "ether9", 2: "ether2"}, map[uint32]uint64{5: 120, 1: 240, 2: 600})
	r.now = r.now.Add(time.Hour)
	r.check("renumbered", r.now.Add(-time.Hour), "ether1", 5, 120, reconciled{"ether1", 5, 1, 0})

	// The user says which is which: number 5 isn't the WAN any more, and number 1 is.
	if err := r.reg.SetRoles(context.Background(), router, nil, map[uint32]interfaces.Role{1: interfaces.RoleWAN}); err != nil {
		t.Fatal(err)
	}
	names, _, in := r.load(r.now.Add(-time.Hour))
	if len(names) != 1 || names["Fiber"] != 1 || in != 240 {
		t.Errorf("after choosing number 1: %v with %v MiB", names, in)
	}
}

func TestAWANNamedByHandBeforeSNMPIsFoundByItsNumber(t *testing.T) {
	r := newWANRig(t)
	router, start := netip.MustParseAddr("192.168.88.1"), r.now
	if _, err := r.reg.SetName(context.Background(), router, 1, "Fiber", interfaces.SourceUser, start.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := r.reg.SetRoles(context.Background(), router, nil, map[uint32]interfaces.Role{1: interfaces.RoleWAN}); err != nil {
		t.Fatal(err)
	}
	r.poll("sw1", start, map[uint32]string{1: "ether1", 2: "ether2"}, map[uint32]uint64{1: 60, 2: 600})
	r.poll("sw2", start, map[uint32]string{1: "port1"}, map[uint32]uint64{1: 6000})
	r.now = start.Add(time.Hour)
	r.check("named by hand", start, "Fiber", 1, 60, reconciled{"Fiber", 1, 1, 0})
}

// "Fiber" was typed on the wrong row and that number marked WAN. Correcting both names leaves
// one WAN, with its own load.
func TestCorrectedNamesLeaveOneWANLoad(t *testing.T) {
	r := newWANRig(t)
	router, start := netip.MustParseAddr("192.168.88.1"), r.now
	names := map[uint32]string{1: "ether1", 2: "ether2"}
	r.poll("sw1", start.Add(-time.Hour), names, map[uint32]uint64{1: 60, 2: 600})
	name := func(index uint32, name string, at time.Time) {
		if _, err := r.reg.SetName(context.Background(), router, index, name, interfaces.SourceUser, at); err != nil {
			t.Fatal(err)
		}
	}
	name(1, "Fiber", start.Add(-30*time.Minute))
	if err := r.reg.SetRoles(context.Background(), router, nil, map[uint32]interfaces.Role{1: interfaces.RoleWAN}); err != nil {
		t.Fatal(err)
	}
	name(1, "Office", start.Add(-20*time.Minute))
	name(2, "Fiber", start.Add(-10*time.Minute))
	r.poll("sw1", start, names, map[uint32]uint64{1: 60, 2: 600})
	r.now = start.Add(time.Hour)
	got, speed, in := r.load(start)
	if len(got) != 1 || got["Office"] != 1 || speed != 1_000_000_000 || in != 60 {
		t.Errorf("WAN %v at %d bit/s with %v MiB, want Office (1) at 1000000000 with 60", got, speed, in)
	}
}

// Once the minutes of the Interface Counters are gone, the WAN card and an interface's chart
// show the hours, and say so.
func TestWANLoadFromHoursWhenTheMinutesAreGone(t *testing.T) {
	r := newWANRig(t)
	router, start := netip.MustParseAddr("192.168.88.1"), r.now
	r.poll("sw1", start, map[uint32]string{1: "ether1", 2: "ether2"}, map[uint32]uint64{1: 60, 2: 600})
	if err := r.reg.SetRoles(context.Background(), router, nil, map[uint32]interfaces.Role{1: interfaces.RoleWAN}); err != nil {
		t.Fatal(err)
	}
	r.now = start.Add(time.Hour)
	for _, want := range []struct{ step, points int }{{60, 60}, {3600, 1}} {
		if _, _, in := r.load(start); in != 60 {
			t.Errorf("step %d: %v MiB, want 60", want.step, in)
		}
		type charted struct {
			StepSeconds int
			Points      []struct{ T time.Time }
		}
		var card struct{ WAN charted }
		var chart charted
		window := "?from=" + start.Format(time.RFC3339) + "&to=" + r.now.Format(time.RFC3339)
		for path, into := range map[string]any{"/api/overview/network": &card, "/api/snmp-devices/sw1/interfaces/1": &chart} {
			if err := json.Unmarshal(get(t, r.h, path+window).Body.Bytes(), into); err != nil {
				t.Fatal(err)
			}
		}
		for what, c := range map[string]charted{"the WAN card": card.WAN, "the interface's chart": chart} {
			if c.StepSeconds != want.step || len(c.Points) != want.points {
				t.Errorf("%s: %d points of %d s, want %d of %d s", what, len(c.Points), c.StepSeconds, want.points, want.step)
			}
		}
		if _, err := r.store.Data().DropDay(context.Background(), flowdata.TableIfaceMinute, start.Truncate(24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
}
