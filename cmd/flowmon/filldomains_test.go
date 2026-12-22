package main

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jkop-xyz/flowmon/internal/domains"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// fillStore is Flow Data that can be away, and remembers from when on domains were filled in.
type fillStore struct {
	flowdata.Store
	away  atomic.Bool
	since atomic.Pointer[time.Time]
}

func (s *fillStore) FillDomains(_ context.Context, since time.Time, _ func(local, remote netip.Addr, start time.Time) string) (int, error) {
	if s.away.Load() {
		return 0, errors.New("connection refused")
	}
	s.since.Store(&since)
	return 0, nil
}

func (s *fillStore) BuildDomainRollups(context.Context, time.Time) (int, error) { return 0, nil }

// Flows that waited for the Flow Store are stored long after they ended, and so are the DNS
// Queries that name them.
func TestFlowsThatWaitedGetTheirLateDomain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &fillStore{}
		var waiting atomic.Pointer[time.Time]
		waiting.Store(&time.Time{})
		ctx, cancel := context.WithCancel(t.Context())
		go fillDomains(ctx, slog.New(slog.DiscardHandler), st, domains.NewAttributor(), func() time.Time { return *waiting.Load() })
		// The ticks are at whole minutes; look at what they did half a minute after.
		time.Sleep(90 * time.Second)
		if since, want := *st.since.Load(), time.Now().Add(-30*time.Second-lateDNS); !since.Equal(want) {
			t.Errorf("filled in from %v, want %v", since, want)
		}

		oldest := time.Now()
		waiting.Store(&oldest)
		st.away.Store(true)
		time.Sleep(2 * time.Hour)
		st.away.Store(false) // the Flow Store is back, and takes the Flows before the next tick
		waiting.Store(&time.Time{})
		time.Sleep(time.Minute)
		if since, want := *st.since.Load(), oldest.Add(-lateDNS); !since.Equal(want) {
			t.Errorf("after the outage filled in from %v, want %v", since, want)
		}
		time.Sleep(time.Minute)
		if since, want := *st.since.Load(), time.Now().Add(-30*time.Second-lateDNS); !since.Equal(want) {
			t.Errorf("a minute later filled in from %v, want %v", since, want)
		}
		cancel()
	})
}
