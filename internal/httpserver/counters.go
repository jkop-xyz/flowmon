package httpserver

import (
	"context"
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// InterfaceData is the Flow Data behind the SNMP pages: Interface Counters, Device Health
// readings and the Flow bytes Reconciliation compares them with.
type InterfaceData interface {
	InterfacesNow(ctx context.Context, source string, now time.Time) (map[uint32]flowdata.InterfaceNow, error)
	InterfaceSeries(ctx context.Context, source string, ifIndex uint32, from, to time.Time) ([]flowdata.InterfacePoint, error)
	InterfacePeaks(ctx context.Context, ifaces []flowdata.InterfaceRef, from, to time.Time, step time.Duration) ([]flowdata.InterfacePeak, error)
	LatestHealth(ctx context.Context, source string) (map[string]flowdata.HealthNow, error)
	HealthSeries(ctx context.Context, source string, from, to time.Time) ([]flowdata.HealthPoint, error)
	ReconciliationHours(ctx context.Context, source string, exporter netip.Addr, ifName string, ifIndexes []uint32, from, to time.Time) ([]flowdata.SNMPHour, error)
	FlowBytesByInterface(ctx context.Context, exporter netip.Addr, index uint32, from, to time.Time) (map[time.Time]flowdata.InterfaceHour, error)
}

// InterfaceState is the state behind the SNMP pages: the interfaces as last polled, boots,
// restarts, Wi-Fi registrations and software.
type InterfaceState interface {
	SNMPInterfaces(ctx context.Context, source string) ([]flowstore.SNMPInterface, error)
	InterfaceNumbers(ctx context.Context, source, name string) ([]uint32, error)
	Boots(ctx context.Context) (map[string]time.Time, error)
	Restarts(ctx context.Context, source string, from, to time.Time) ([]time.Time, error)
	WifiClients(ctx context.Context, source string) ([]flowstore.WifiClient, error)
	Software(ctx context.Context) (map[string]flowstore.SoftwareNow, error)
}

// Counters reads the SNMP pages' data and state together. It is where the queries that
// need both are joined: each reads the state first and passes it to the Flow Data. It
// implements InterfaceStore, and SNMPOptions.Store.
type Counters struct {
	InterfaceData
	InterfaceState
}

// LatestHealth adds when each device last booted, which is state, to its latest readings.
func (c Counters) LatestHealth(ctx context.Context, source string) (map[string]flowdata.HealthNow, error) {
	latest, err := c.InterfaceData.LatestHealth(ctx, source)
	if err != nil || len(latest) == 0 {
		return latest, err
	}
	boots, err := c.Boots(ctx)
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

// ReconciliationHours returns an interface's hours from the interface numbers its name has
// on source, which are state.
func (c Counters) ReconciliationHours(ctx context.Context, source string, exporter netip.Addr, ifName string, from, to time.Time) ([]flowdata.SNMPHour, error) {
	var ix []uint32
	if source != "" {
		var err error
		if ix, err = c.InterfaceNumbers(ctx, source, ifName); err != nil {
			return nil, err
		}
	}
	return c.InterfaceData.ReconciliationHours(ctx, source, exporter, ifName, ix, from, to)
}
