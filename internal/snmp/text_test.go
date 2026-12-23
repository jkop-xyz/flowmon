package snmp

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

// mibAgent is a device whose agent answers from a fakeMIB. Each poll moves the counters on.
type mibAgent struct {
	mib   fakeMIB
	polls uint64
}

func (a *mibAgent) Close() error { return nil }

func (a *mibAgent) Table(context.Context) (Table, error) {
	a.polls++
	for _, idx := range []string{".1", ".2"} {
		a.mib.set(oidIfHCInOctets+idx, gosnmp.Counter64, a.polls*7_500_000) // 1 Mbit/s over 60 s per poll
	}
	return ReadTable(a.mib)
}

func (a *mibAgent) Health(context.Context) (Health, error) { return ReadHealth(a.mib) }

// Every text of a device in Windows-1252 is kept with its letters, and none of them stops
// the interfaces, counters and health from being stored.
func TestTextInWindows1252IsStored(t *testing.T) {
	ctx := context.Background()
	store, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	mib := standard(mikrotikEnterprise + ".1")
	text := func(oid, s string) { mib.set(oid, gosnmp.OctetString, []byte(s)) }
	text(oidIfName+".1", "ether1")
	text(oidIfAlias+".1", "Büro") // UTF-8 stays as it is
	text(oidIfName+".2", "g\xe4st")
	text(oidIfAlias+".2", "K\xf6k \x80 \x81\x00") // 0x81 is no letter in Windows-1252
	text(oidMtxrGaugeName+".1", "sk\xe5p")
	mib.set(oidMtxrGaugeValue+".1", gosnmp.Integer, 45)
	mib.set(oidMtxrGaugeUnit+".1", gosnmp.Integer, 1)
	text(oidMtxrLicVersion, "7.24.5")
	text(oidMtxrBoardName, "Sk\xe5pet")

	t0 := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	now := t0
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); now = now.Add(time.Minute); return now }
	agent := &mibAgent{mib: mib}
	k := NewSourceKind(SourceOptions{Writer: store, Interfaces: store, Health: store.Data(), HealthState: store,
		Dial: func(Config) (TableReader, error) { return agent, nil }, Interval: 5 * time.Millisecond, Now: clock})
	rep := &reports{}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		k.Run(runCtx, datasource.Source{ID: "sw1", Settings: datasource.Settings{"address": "192.168.88.2", "version": "v2c", "community": "public"}}, rep)
		close(done)
	}()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		rep.mu.Lock()
		n := len(rep.successes) + len(rep.failures)
		rep.mu.Unlock()
		if n >= 3 {
			break
		}
	}
	cancel()
	<-done
	if len(rep.failures) > 0 || len(rep.warnings) > 0 {
		t.Fatalf("failures %v, warnings %v", rep.failures, rep.warnings)
	}
	ifs, err := store.SNMPInterfaces(ctx, "sw1")
	if err != nil || len(ifs) != 2 {
		t.Fatalf("interfaces %+v %v", ifs, err)
	}
	if ifs[0].Alias != "Büro" || ifs[1].Name != "gäst" || ifs[1].Alias != "Kök € \uFFFD" {
		t.Errorf("interfaces %+v", ifs)
	}
	for _, i := range []uint32{1, 2} {
		if pts, _, err := store.InterfaceSeries(ctx, "sw1", i, t0, t0.Add(time.Hour)); err != nil || len(pts) == 0 || pts[0].InBps != 1_000_000 {
			t.Errorf("interface %d: points %+v %v", i, pts, err)
		}
	}
	latest, err := store.LatestHealth(ctx, "sw1")
	if err != nil || latest["sw1"].Metrics["temperature:skåp"] != 45 {
		t.Errorf("health %+v %v", latest, err)
	}
	h, err := ReadHealth(mib)
	if err != nil || h.Software == nil || h.Software.Board != "Skåpet" {
		t.Errorf("software %+v %v", h.Software, err)
	}
}

// A device that cuts a long name to a number of bytes can cut a letter in two.
func TestTextCutInTheMiddleOfALetter(t *testing.T) {
	for in, want := range map[string]string{
		"Vardagsrum kök\xc3":   "Vardagsrum kök",
		"日本\xe6\x97":           "日本",
		"skåp \xf0\x9f\x98":    "skåp ",
		"skåp \xf0\x9f\x00":    "skåp ",
		"Vardagsrum k\xf6":     "Vardagsrum kö", // Windows-1252
		"K\xf6k k\xe5\xe4\xf6": "Kök kåäö",
		"skåp \xe5 1":          "skÃ¥p å 1", // not cut: both in one name, read as Windows-1252
	} {
		if got := text(gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte(in)}); got != want {
			t.Errorf("%q is read as %q, want %q", in, got, want)
		}
	}
}
