package duckdb

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// These give the tests' combined store the operations that join state and Flow Data, the
// way the application's callers do: state is read first and passed to the Flow Data.

func (s *stores) Write(ctx context.Context, flows []flow.Flow) error {
	if err := s.engine.Write(ctx, flows); err != nil {
		return err
	}
	return s.state.SaveDeviceAddresses(ctx, flows)
}

func (s *stores) Reprocess(ctx context.Context, exporter netip.Addr, from time.Time, classify func(*flow.Flow), progress func(time.Time, int)) (int, time.Time, error) {
	return flowdata.Reprocess(ctx, s.engine, exporter, from, classify, progress, s.state.SaveDeviceAddressesLocked)
}

func (s *stores) ApplyRetention(ctx context.Context, r flowdata.Retention, now time.Time, safeAfter time.Duration) ([]string, error) {
	return flowdata.ApplyRetention(ctx, s.engine, r, now, safeAfter)
}

func (s *stores) EnforceCap(ctx context.Context, max int64, now time.Time, safeAfter time.Duration) ([]string, error) {
	return s.cap.Enforce(ctx, s.engine, max, now, safeAfter)
}

func (s *stores) CapStatus() flowdata.CapStatus { return s.cap.Status() }

func (s *stores) DNSDays() []time.Time {
	d, _ := s.engine.Days(context.Background(), flowdata.TableDNS)
	return d
}

func (s *stores) RawDays(from time.Time) []time.Time { return s.engine.rawDays(from) }

func (s *stores) DNSUses(ctx context.Context, from, to time.Time) ([]flowdata.DNSUse, error) {
	devs, err := s.state.DeviceState(ctx)
	if err != nil {
		return nil, err
	}
	return s.engine.DNSUses(ctx, from, to, devs)
}

func (s *stores) ObserveSeen(ctx context.Context, src flowdata.SeenSource, g flowdata.Granularity, from, to time.Time) ([]flowdata.Seen, error) {
	devs, err := s.state.DeviceState(ctx)
	if err != nil {
		return nil, err
	}
	return s.engine.ObserveSeen(ctx, src, g, from, to, devs)
}

func (s *stores) SeenOf(ctx context.Context, mac string, limit int) ([]flowdata.Seen, error) {
	merged, err := s.state.MergedMACs(ctx, mac)
	if err != nil {
		return nil, err
	}
	return s.engine.SeenOf(ctx, mac, merged, limit)
}

func (s *stores) MinuteTraffic(ctx context.Context, kind flowdata.TrafficKind, from, to time.Time, byPeer bool, only string) ([]flowdata.TrafficRow, error) {
	devs, err := s.state.DeviceState(ctx)
	if err != nil {
		return nil, err
	}
	return s.engine.MinuteTraffic(ctx, kind, from, to, byPeer, only, devs)
}

func (s *stores) Top(ctx context.Context, q flowdata.TopQuery) (flowdata.TopResult, error) {
	devs, err := s.state.DeviceState(ctx)
	if err != nil {
		return flowdata.TopResult{}, err
	}
	q.Devices = devs
	return s.engine.Top(ctx, q)
}

func (s *stores) UsageNow(ctx context.Context, from, to time.Time, groups []netip.Prefix, limit int) (flowdata.NowResult, error) {
	devs, err := s.state.DeviceState(ctx)
	if err != nil {
		return flowdata.NowResult{}, err
	}
	return s.engine.UsageNow(ctx, from, to, groups, limit, devs)
}

func (s *stores) WriteInterfaces(ctx context.Context, now time.Time, ifaces []series.Interface, samples []series.InterfaceSample) error {
	if err := s.state.SaveInterfaces(ctx, now, ifaces); err != nil {
		return err
	}
	return s.engine.WriteInterfaceSamples(ctx, samples)
}

func (s *stores) WriteHealth(ctx context.Context, h series.Health) (time.Time, error) {
	if err := s.engine.WriteHealth(ctx, h); err != nil {
		return time.Time{}, err
	}
	return s.state.NoteHealth(ctx, h)
}

func (s *stores) ReconciliationHours(ctx context.Context, source string, exporter netip.Addr, ifName string, from, to time.Time) ([]flowdata.SNMPHour, error) {
	ix, err := s.state.InterfaceNumbers(ctx, source, ifName)
	if err != nil {
		return nil, err
	}
	return s.engine.ReconciliationHours(ctx, source, exporter, ifName, ix, from, to)
}

func (s *stores) LatestHealth(ctx context.Context, source string) (map[string]flowdata.HealthNow, error) {
	latest, err := s.engine.LatestHealth(ctx, source)
	if err != nil {
		return nil, err
	}
	boots, err := s.state.Boots(ctx)
	if err != nil {
		return nil, err
	}
	for src, h := range latest {
		if b, ok := boots[src]; ok {
			h.Boot = &b
			latest[src] = h
		}
	}
	return latest, nil
}

func (s *stores) QuietDevices(ctx context.Context, from, to time.Time) ([]flowstore.QuietDevice, error) {
	busy, err := s.engine.BusyMACs(ctx, from, to)
	if err != nil {
		return nil, err
	}
	return s.state.QuietDevices(ctx, from, to, busy)
}

// HostAddresses and Flows by Device read the merges first.
func (s *stores) HostAddresses(ctx context.Context, q flowdata.HostQuery) ([]string, error) {
	if q.MAC != "" {
		q.MACs, _ = s.state.MergedMACs(ctx, q.MAC)
	}
	return s.engine.HostAddresses(ctx, q)
}

func (s *stores) Flows(ctx context.Context, q flowdata.FlowQuery) (flowdata.FlowPage, error) {
	if q.Device != "" {
		q.DeviceMACs, _ = s.state.MergedMACs(ctx, q.Device)
	}
	return s.engine.Flows(ctx, q)
}

func (s *stores) Close() error { return s.file.Close() }

// openAt2 reopens a file the way a restart does, returning the error as Open did.
func openAt2(t *testing.T, path string) (*stores, error) {
	t.Helper()
	return openAt(t, path), nil
}

func (s *stores) applyHealthRetention(ctx context.Context, now time.Time, r flowdata.Retention) error {
	if _, err := flowdata.ApplyRetention(ctx, s.engine, r, now, 0); err != nil {
		return err
	}
	return s.state.PruneState(ctx, now, r.Hour)
}

func (s *stores) Disk(ctx context.Context) (duckfile.Disk, error) { return s.file.Disk(ctx) }

func (s *stores) Snapshot(ctx context.Context) (*duckfile.Snapshot, error) {
	return s.file.Snapshot(ctx)
}

func (s *stores) SchemaVersion(ctx context.Context) (int, error) { return s.state.SchemaVersion(ctx) }
