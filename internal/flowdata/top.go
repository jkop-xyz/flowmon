package flowdata

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/oui"
)

// TopDimension is what a top-N list ranks.
type TopDimension string

// Top dimensions on the Overview.
const (
	TopLocalHosts   TopDimension = "hosts"
	TopProtocols    TopDimension = "protocols"
	TopServicePorts TopDimension = "ports"
	// TopCountries and TopASNs rank Remote IPs' countries and ASN Owners. Traffic whose
	// Remote IP had no GeoIP data is one row with an empty country or ASN 0.
	TopCountries TopDimension = "countries"
	TopASNs      TopDimension = "asns"
	// TopRemoteIPs comes from Top Remote IPs, not from Rollups (see TopRemoteIPs).
	TopRemoteIPs TopDimension = "remotes"
	// TopDevices ranks Local Hosts by Device: the addresses one MAC used are one row,
	// named by its current address. Traffic without a known MAC stays by address.
	TopDevices TopDimension = "devices"
)

// MaxTopLimit is the most items a top-N list returns (enough for every country).
const MaxTopLimit = 300

// TopQuery asks for the busiest values of one dimension.
type TopQuery struct {
	Dimension TopDimension
	From, To  time.Time
	Exporter  netip.Addr
	Limit     int
	// Internet counts only traffic with Remote IPs, for every dimension: Internal
	// traffic (a NAS backup) is not what loads the line to the internet.
	Internet bool
	// HostGroups are Host Labels' prefixes: the addresses that count towards a wider one
	// (see HostKey) are one Local Host, ranked under the prefix. For TopLocalHosts, and for TopDevices traffic without a MAC.
	HostGroups []netip.Prefix
	// Devices is the Device state TopDevices counts by, read by the caller first.
	Devices Devices
}

// TopItem is one ranked value. For Local Hosts, Received/Sent are the host's own
// traffic (both sides of Internal traffic count). For protocols and Service Ports they
// are Network Totals: Received/Sent from and to Remote IPs, Internal counted once.
// Countries and ASN Owners only have traffic with Remote IPs.
type TopItem struct {
	// Host is a Local Host's address, or a host group's prefix.
	Host string `json:"host,omitempty"`
	// Addresses is how many addresses a host group's row merges.
	Addresses           int     `json:"addresses,omitempty"`
	LocalIsExporterHost bool    `json:"localIsExporterHost,omitempty"`
	Protocol            uint8   `json:"protocol"`
	ServicePort         uint16  `json:"servicePort"`
	RemoteIP            string  `json:"remoteIp,omitempty"`
	Country             string  `json:"country,omitempty"`
	ASN                 uint32  `json:"asn,omitempty"`
	ASNOrg              string  `json:"asnOrg,omitempty"`
	ReceivedBytes       float64 `json:"receivedBytes"`
	SentBytes           float64 `json:"sentBytes"`
	InternalBytes       float64 `json:"internalBytes"`
	TotalBytes          float64 `json:"totalBytes"`
	Flows               float64 `json:"flows,omitempty"`
	// EstimatedBytes is the part of TotalBytes scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes,omitempty"`
	// Mac is a Device's MAC address (TopDevices), Vendor its maker from the IEEE
	// registry, and PrivateMac set when it is randomized (locally administered). Host is
	// then the address it used last.
	Mac        string `json:"mac,omitempty"`
	Vendor     string `json:"vendor,omitempty"`
	PrivateMac bool   `json:"privateMac,omitempty"`
	// LastSeen is the start of the last minute or hour with traffic (TopDevices).
	LastSeen *time.Time `json:"lastSeen,omitempty"`
}

// TopResult is a ranked list plus the total over every value, so the UI can show shares.
type TopResult struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Source Source    `json:"source"`
	// Items are ranked by TotalBytes, largest first. Items with equal bytes come in the
	// order of the value ranked, smallest first (the host, the protocol and then the
	// Service Port, the country or the ASN; TopDevices uses the host), so that which of
	// them a Limit keeps is the same on every engine and every run.
	Items      []TopItem `json:"items"`
	TotalBytes float64   `json:"totalBytes"`
	// EstimatedBytes is the part of TotalBytes scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes"`
	// Approximate is set when the list came from Top Remote IPs lists (see Coverage).
	Approximate bool `json:"approximate,omitempty"`
	// Count is how many values had traffic, listed or not. Approximate lists count only the
	// values they hold, so it is then a lower bound.
	Count int `json:"count"`
}

// ErrUnknownDimension is returned for an unsupported TopDimension.
var ErrUnknownDimension = errors.New("flowdata: unknown top dimension")

// Normalize fails for a range Top doesn't accept and applies the default and the largest
// Limit.
func (q *TopQuery) Normalize() error {
	if !q.To.After(q.From) || q.To.Sub(q.From) > MaxRange {
		return ErrInvalidRange
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	q.Limit = min(q.Limit, MaxTopLimit)
	return nil
}

// Rollups is where a normalized query reads: ranges of a day or more come from hour
// Rollups, shorter ones from minute Rollups while those still hold the range, and the first
// bucket is the one that holds From. The result starts empty. An engine passes itself as h.
func (q TopQuery) Rollups(ctx context.Context, h Holder) (Granularity, TopResult, error) {
	g, to, err := finestRollups(ctx, h, listGranularity(q.From, q.To), TableRollupMinute, TableRollupHour, q.From, q.To)
	return g, TopResult{From: q.From.UTC().Truncate(g.Bucket()), To: to, Source: Source(g), Items: []TopItem{}}, err
}

// AsTop is the Top Remote IPs list as a TopResult.
func (r RemoteResult) AsTop() TopResult {
	res := TopResult{From: r.From, To: r.To, Source: r.Source, Items: []TopItem{}, TotalBytes: r.TotalBytes,
		EstimatedBytes: r.EstimatedBytes, Approximate: r.Approximate, Count: r.Count}
	for _, it := range r.Items {
		res.Items = append(res.Items, TopItem{RemoteIP: it.RemoteIP, Country: it.Country, ASN: it.ASN, ASNOrg: it.ASNOrg,
			ReceivedBytes: it.ReceivedBytes, SentBytes: it.SentBytes, TotalBytes: it.TotalBytes, Flows: it.Flows,
			EstimatedBytes: it.EstimatedBytes})
	}
	return res
}

// SetDevice fills what a Device row says of its MAC: the maker, whether the MAC is
// private, and how many addresses it used when more than one.
func (it *TopItem) SetDevice(addrs int) {
	if it.Mac == "" {
		return
	}
	if addrs > 1 {
		it.Addresses = addrs
	}
	if hw, err := net.ParseMAC(it.Mac); err == nil {
		it.Vendor, it.PrivateMac = oui.Vendor(hw), oui.Private(hw)
	}
}
