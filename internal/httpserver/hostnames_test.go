package httpserver

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/hosts"
)

func TestHostNamesNameTheDeviceThatUsedAnAddressLast(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{}, func(o *Options) {
		o.Devices = devicesAt(o.Now())
		o.Hosts = &HostOptions{Directory: hosts.NewDirectory(func() hosts.LabelStore { return nil }, fakeNames{})}
	})
	if err := s.holder.Get().SetDeviceLabel(context.Background(), macMail.String(), "Mail server", s.now); err != nil {
		t.Fatal(err)
	}
	var got struct{ Names map[string]hostNameJSON }
	q := url.Values{"host": {"192.168.88.20", "192.168.88.50", "192.168.88.31", "192.168.88.1", "192.0.2.9", "10.0.0.0/24"}}
	if code := s.get(s.viewer, "/api/host-names?"+q.Encode(), &got); code != http.StatusOK {
		t.Fatalf("host names: %d", code)
	}
	for host, want := range map[string]string{
		"192.168.88.20": macMail.String(),
		"192.168.88.50": macPhone.String(), // DHCP gave it to the phone after the laptop
		"192.168.88.31": macPod.String(),   // a merged MAC counts as its Device
		"192.168.88.1":  "",                // a router hop is never a Device
		"192.0.2.9":     "",
		"10.0.0.0/24":   "", // a prefix is no one Device
	} {
		n, ok := got.Names[host]
		switch {
		case !ok:
			t.Errorf("%s: no name", host)
		case want == "" && n.Device != nil:
			t.Errorf("%s: Device %+v, want none", host, n.Device)
		case want != "" && (n.Device == nil || n.Device.MAC != want):
			t.Errorf("%s: Device %+v, want %s", host, n.Device, want)
		}
	}
	if d := got.Names["192.168.88.20"].Device; d == nil || d.Label != "Mail server" {
		t.Errorf("the Device's name: %+v", d)
	}
	if n := got.Names["192.0.2.9"]; n.Name.Name != "host.192.0.2.9" || n.Source != "dns" {
		t.Errorf("reverse DNS stays: %+v", n)
	}
}

func TestHostNamesLeaveOutADeviceLastSeenLongAgo(t *testing.T) {
	var s *logServer
	s = newLogServer(t, LogSearchLimits{}, func(o *Options) {
		d := devicesAt(o.Now())
		d.rows = append(d.rows,
			flowstore.DeviceAddress{MAC: macMail, Address: netip.MustParseAddr("198.18.0.5"), FirstSeen: o.Now().Add(-90 * 24 * time.Hour), LastSeen: o.Now().Add(-deviceNameMaxAge - time.Hour)},
			flowstore.DeviceAddress{MAC: macMail, Address: netip.MustParseAddr("198.18.0.6"), FirstSeen: o.Now().Add(-90 * 24 * time.Hour), LastSeen: o.Now().Add(-deviceNameMaxAge + time.Hour)})
		o.Devices = d
		o.Hosts = &HostOptions{Directory: hosts.NewDirectory(func() hosts.LabelStore { return nil }, fakeNames{})}
	})
	var got struct{ Names map[string]hostNameJSON }
	if code := s.get(s.viewer, "/api/host-names?host=198.18.0.5&host=198.18.0.6", &got); code != http.StatusOK {
		t.Fatalf("host names: %d", code)
	}
	if d := got.Names["198.18.0.5"].Device; d != nil {
		t.Errorf("an address last held beyond the bound names %+v", d)
	}
	if d := got.Names["198.18.0.6"].Device; d == nil || d.MAC != macMail.String() {
		t.Errorf("an address last held within the bound: %+v", d)
	}
}

// countingDevices counts reloads and holds each one until release is closed.
type countingDevices struct {
	logDevices
	loads   *atomic.Int32
	release chan struct{}
}

func (c countingDevices) DeviceAddresses(ctx context.Context) ([]flowstore.DeviceAddress, error) {
	c.loads.Add(1)
	select {
	case <-c.release:
	case <-ctx.Done():
	}
	return c.rows, nil
}

func TestDeviceSnapshotIsServedStaleWhileOneReloadRuns(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := now
	at := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	release := make(chan struct{})
	close(release)
	dev := countingDevices{logDevices: devicesAt(now), loads: new(atomic.Int32), release: release}
	l := newLogLinks(Options{Devices: dev, Now: at, Logger: slog.New(slog.DiscardHandler)})
	first := l.snapshot(context.Background())
	if first == nil || dev.loads.Load() != 1 {
		t.Fatalf("first load: %v, %d loads", first, dev.loads.Load())
	}
	// The snapshot goes stale and the next reload blocks.
	dev.release = make(chan struct{})
	l.opts.Devices = dev
	mu.Lock()
	clock = now.Add(2 * logLinkTTL)
	mu.Unlock()
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := l.snapshot(context.Background()); got != first {
				t.Errorf("a request got %p while the reload ran, want the stale %p", got, first)
			}
		}()
	}
	wg.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for dev.loads.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := dev.loads.Load(); n != 2 {
		t.Fatalf("loads = %d, want one reload for all the requests", n)
	}
	close(dev.release)
	for l.snapshot(context.Background()) == first && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if l.snapshot(context.Background()) == first {
		t.Error("the reload never replaced the snapshot")
	}
	if n := dev.loads.Load(); n != 2 {
		t.Errorf("loads = %d after the reload, want 2", n)
	}
}
