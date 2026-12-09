package collector

import (
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/ownlog"
	"github.com/jkop-xyz/flowmon/internal/ownlog/ownlogtest"
)

// Debug logging says what arrived once a minute, not once per datagram.
func TestDebugSummarisesDatagramsPerMinute(t *testing.T) {
	logger, ring, _ := ownlogtest.New()
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	c := New(Options{Logger: logger, Now: func() time.Time { return now }})
	src := netip.MustParseAddrPort("192.0.2.1:2055")
	local := netip.MustParseAddrPort("192.0.2.254:2055")
	for i := 0; i < 50; i++ {
		c.HandleDatagram(src, local, []byte{0, 99, 0, 0})
		now = now.Add(time.Second)
	}
	var got []string
	for _, l := range ring.Snapshot() {
		if l.Severity == 7 && l.Message == "datagrams in the last minute" {
			got = append(got, l.Fields["datagrams"]+"/"+l.Fields["exporters"])
		}
	}
	// 50 datagrams over 50 seconds: the minute is still open, so nothing is logged for it yet.
	if len(got) != 0 {
		t.Fatalf("a record per datagram or per partial minute: %v", got)
	}
	now = now.Add(time.Minute)
	c.HandleDatagram(src, local, []byte{0, 99, 0, 0})
	for _, l := range ring.Snapshot() {
		if l.Message == "datagrams in the last minute" {
			got = append(got, l.Fields["datagrams"]+"/"+l.Fields["exporters"])
		}
	}
	if len(got) != 1 || got[0] != "50/1" {
		t.Errorf("summaries %v, want one of 50 datagrams from 1 exporter", got)
	}
}

// Turning Debug off drops the open window, so turning it on again never reports a stale one.
func TestDebugWindowIsDroppedWhileDebugIsOff(t *testing.T) {
	lv := new(slog.LevelVar)
	lv.Set(slog.LevelDebug)
	ring := ownlog.NewRing(1000)
	logger := slog.New(ownlog.NewHandler(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: lv}), lv, ring, "t"))
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	c := New(Options{Logger: logger, Now: func() time.Time { return now }})
	src := netip.MustParseAddrPort("192.0.2.1:2055")
	local := netip.MustParseAddrPort("192.0.2.254:2055")
	send := func() { c.HandleDatagram(src, local, []byte{0, 99, 0, 0}) }
	send()
	send() // two datagrams in an open window
	lv.Set(slog.LevelInfo)
	now = now.Add(10 * time.Minute)
	send() // Debug is off: dropped, nothing reported
	lv.Set(slog.LevelDebug)
	now = now.Add(time.Second)
	send()
	for _, l := range ring.Snapshot() {
		if l.Message == "datagrams in the last minute" {
			t.Fatalf("a stale window was reported: %v", l.Fields)
		}
	}
	now = now.Add(time.Minute)
	send()
	var got []string
	for _, l := range ring.Snapshot() {
		if l.Message == "datagrams in the last minute" {
			got = append(got, l.Fields["datagrams"])
		}
	}
	if len(got) != 1 || got[0] != "1" {
		t.Errorf("windows %v, want one of the single datagram counted since Debug came back", got)
	}
}
