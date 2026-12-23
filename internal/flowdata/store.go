// Package flowdata is the Flow Store's bulk data: raw Flows, Rollups, Domain Rollups, Top
// Remote IPs, DNS Queries, Interface Counters, Device Health readings and first-seen
// records. It is an interface of named operations, one per screen or job, that take and
// return Flowmon's own types and hold no SQL, so an engine can be swapped: the embedded
// DuckDB engine in flowdata/duckdb is the one that exists. Settings and state stay in
// internal/flowstore, which no engine replaces. Where a query needs state (Devices, an
// interface's number), the caller reads it first and passes it in.
//
// "Flow Data" is a code term. Nothing user-facing says it: users meet the Flow Store.
package flowdata

import (
	"context"
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// Store is the Flow Data interface.
type Store interface {
	Days
	Sets

	// Collection.

	// Write appends Flows and their Rollup contributions. While the engine is busy or away it
	// goes on trying, without counting anything twice, until ctx ends (KeepTrying). An error
	// means that it gave the Flows up, and the caller must not write them again: an engine
	// without transactions may have stored some of their rows.
	Write(ctx context.Context, flows []flow.Flow) error
	WriteDNS(ctx context.Context, qs []DNSQuery) error
	WriteInterfaceSamples(ctx context.Context, samples []series.InterfaceSample) error
	// WriteHealth records a poll's Device Health readings.
	WriteHealth(ctx context.Context, h series.Health) error
	AddSNMPDelta(ctx context.Context, exporter netip.Addr, ifName string, d SNMPHour) error
	RecordSeen(ctx context.Context, obs []Seen) error

	// Upkeep.

	// Compact merges the partial Rollup rows each write batch appends.
	Compact(ctx context.Context) error
	BuildTopRemote(ctx context.Context, now time.Time, watermark time.Duration) (int, error)
	BuildDomainRollups(ctx context.Context, now time.Time) (int, error)
	// TopRemoteState lists the built Top Remote IPs periods that start in [from, to), and
	// which are stale. SetTopRemoteState makes the engine's periods in that range exactly
	// these: a copy of a list is as built, and as stale, as the one it was copied from. Flows
	// written meanwhile that make a period stale keep it so.
	TopRemoteState(ctx context.Context, from, to time.Time) ([]TopState, error)
	SetTopRemoteState(ctx context.Context, from, to time.Time, states []TopState) error
	// DomainRollupsBuilt is how far Domain Rollups are built: every Flow received before it
	// is counted. Zero until the first build.
	DomainRollupsBuilt(ctx context.Context) (time.Time, error)
	FillDomains(ctx context.Context, since time.Time, name func(local, remote netip.Addr, start time.Time) string) (int, error)

	// Reads.

	Bandwidth(ctx context.Context, q BandwidthQuery) (BandwidthResult, error)
	Top(ctx context.Context, q TopQuery) (TopResult, error)
	// UsageNow ranks who is using the internet in [from, to).
	UsageNow(ctx context.Context, from, to time.Time, groups []netip.Prefix, limit int, devs Devices) (NowResult, error)
	MinuteTraffic(ctx context.Context, kind TrafficKind, from, to time.Time, byPeer bool, only string, devs Devices) ([]TrafficRow, error)
	Flows(ctx context.Context, q FlowQuery) (FlowPage, error)
	// FlowGroups sums the Flows q matches by, and returns the q.Limit groups with the most
	// bytes (100 when unset, at most MaxFlowGroups). q's sort and offset don't apply.
	FlowGroups(ctx context.Context, q FlowQuery, by FlowGroupBy) (FlowGroupPage, error)
	Flow(ctx context.Context, id string) (FlowDetail, error)
	// DeviceTraffic says which traffic counts as a Device's, for the reads that take one.
	DeviceTraffic(ctx context.Context, q DeviceQuery) (DeviceTraffic, error)
	HostAddresses(ctx context.Context, q HostQuery) ([]string, error)
	HostTraffic(ctx context.Context, q HostQuery) (HostTrafficResult, error)
	HostDetail(ctx context.Context, q HostQuery) (HostSummary, error)
	// HostPeers lists who a Local Host or Device talked to, per service, from raw Flows.
	HostPeers(ctx context.Context, q PeersQuery) (PeersResult, error)
	// RemoteCoverage is the Coverage of an answer to q, which depends only on its times: a
	// caller that sets the answer beside another one asks that one for the same time.
	RemoteCoverage(ctx context.Context, q RemoteQuery) (Coverage, error)
	TopRemoteIPs(ctx context.Context, q RemoteQuery) (RemoteResult, error)
	RemoteIP(ctx context.Context, ip netip.Addr, q RemoteQuery) (RemoteDetail, error)
	TopDomains(ctx context.Context, q DomainQuery) (DomainResult, error)
	LatestDNS(ctx context.Context, source string, within time.Duration) (time.Time, []DNSQuery, error)
	DNSQueries(ctx context.Context, from, to time.Time, limit int) ([]DNSQuery, error)
	DNSSummary(ctx context.Context, f DNSFilter) (DNSSummary, error)
	// DNSServers lists the servers a Local Host or Device sent DNS to, busiest first, from raw
	// Flows.
	DNSServers(ctx context.Context, q DNSServersQuery) ([]DNSServer, error)
	DNSUses(ctx context.Context, from, to time.Time, devs Devices) ([]DNSUse, error)
	RemoteNames(ctx context.Context, ip netip.Addr, from, to time.Time, limit int) ([]RemoteName, error)
	// ASNName is the ASN Owner stored for asn, or "".
	ASNName(asn uint32) string

	// The search box (search.go).

	// SeenRemote reports whether ip is in the Top Remote IPs, and what they keep of it.
	SeenRemote(ctx context.Context, ip netip.Addr) (RemoteSighting, bool, error)
	// SearchDomains returns up to limit Registrable Domains containing needle: an exact
	// match, then those that start with it, then by bytes.
	SearchDomains(ctx context.Context, needle string, limit int) ([]DomainHit, error)
	// SearchDNSNames returns up to limit names looked up since the start of since's UTC day
	// that contain needle: full names, and Registrable Domains, which count the lookups of
	// the names under them too. An exact match first, then those that start with needle,
	// then the most looked up. It reads per-day counts, never raw DNS Queries.
	SearchDNSNames(ctx context.Context, needle string, since time.Time, limit int) ([]DNSNameHit, error)
	// SearchASNs returns up to limit ASN Owners matching needle, ranked as MatchASNs does.
	SearchASNs(needle string, limit int) []ASNHit
	// BusyMACs are the MACs Flows had in [from, to), hours at a time.
	BusyMACs(ctx context.Context, from, to time.Time) ([]string, error)
	// InterfaceSeries is an interface's Interface Counters over [from, to), in buckets of step.
	InterfaceSeries(ctx context.Context, source string, ifIndex uint32, from, to time.Time) (points []InterfacePoint, step time.Duration, err error)
	// ReconciliationHours returns an interface's hours; ifIndexes are the numbers the
	// interface named ifName has on source, which the caller reads from state.
	ReconciliationHours(ctx context.Context, source string, exporter netip.Addr, ifName string, ifIndexes []uint32, from, to time.Time) ([]SNMPHour, error)
	InterfacesNow(ctx context.Context, source string, now time.Time) (map[uint32]InterfaceNow, error)
	InterfacePeaks(ctx context.Context, ifaces []InterfaceRef, from, to time.Time, step time.Duration) ([]InterfacePeak, error)
	// LatestHealth leaves HealthNow.Boot nil: when a device booted is state.
	LatestHealth(ctx context.Context, source string) (map[string]HealthNow, error)
	// HealthSeries is a device's readings over [from, to), in buckets of step.
	HealthSeries(ctx context.Context, source string, from, to time.Time) (points []HealthPoint, step time.Duration, err error)
	SNMPHours(ctx context.Context, exporter netip.Addr, ifName string, from, to time.Time) ([]SNMPHour, error)
	FlowBytesByInterface(ctx context.Context, exporter netip.Addr, index uint32, from, to time.Time) (map[time.Time]InterfaceHour, error)
	ObserveSeen(ctx context.Context, src SeenSource, g Granularity, from, to time.Time, devs Devices) ([]Seen, error)
	OldestRollup(ctx context.Context) (time.Time, error)
	// UnseenOf counts by Device: obs are rows under the MACs they were seen with, unseen and
	// known have the MAC a merged one counts as.
	UnseenOf(ctx context.Context, obs []Seen, knownBy time.Time, devs Devices) (unseen []Seen, known map[string]bool, err error)
	// SeenOf lists what a Device did first; merged are the MACs merged into mac.
	SeenOf(ctx context.Context, mac string, merged []string, limit int) ([]Seen, error)
}

// WriteTimeout is how long an engine lets one try of a Write take once it has its turn.
// Waiting for the turn (a lock another job holds) is bounded by the caller's context alone,
// so a batch doesn't run out of time before it is tried.
const WriteTimeout = 30 * time.Second
