package flowdata

import (
	"errors"
	"net/netip"
	"time"
)

// Top Remote IPs parameters.
const (
	TopRemoteKeep = 50
	// TopRemoteHourRetention is how long hourly lists are kept. Daily lists are kept as
	// long as hour Rollups.
	TopRemoteHourRetention = 90 * 24 * time.Hour
	// RawRemoteRange is the longest range answered from raw Flows alone (exact).
	RawRemoteRange = 24 * time.Hour
)

// SourceDay is the daily Top Remote IPs list.
const SourceDay Source = "day"

// RemoteSort is what a list of Remote IPs is ranked by.
type RemoteSort string

// Remote IP rankings.
const (
	RemoteSortTotal      RemoteSort = "total"
	RemoteSortReceived   RemoteSort = "received"
	RemoteSortSent       RemoteSort = "sent"
	RemoteSortFlows      RemoteSort = "flows"
	RemoteSortLocalHosts RemoteSort = "hosts"
)

// ErrUnknownRemoteSort is returned for a RemoteSort that doesn't exist.
var ErrUnknownRemoteSort = errors.New("flowdata: unknown Remote IP sort")

// RemoteQuery asks for Remote IPs over a time range.
type RemoteQuery struct {
	From, To time.Time
	Exporter netip.Addr
	// LocalHosts, when not nil, counts only traffic of these Local Hosts (addresses).
	LocalHosts []string
	// Sort is what Remote IPs are ranked by (default: total bytes), largest first unless
	// Asc: the list holds the top Limit by it.
	Sort  RemoteSort
	Asc   bool
	Limit int
	// Now decides which lists still exist; zero means time.Now().
	Now time.Time
}

// RemoteItem is one Remote IP's traffic over the range.
type RemoteItem struct {
	RemoteIP      string  `json:"remoteIp"`
	Country       string  `json:"country,omitempty"`
	ASN           uint32  `json:"asn,omitempty"`
	ASNOrg        string  `json:"asnOrg,omitempty"`
	ReceivedBytes float64 `json:"receivedBytes"`
	SentBytes     float64 `json:"sentBytes"`
	TotalBytes    float64 `json:"totalBytes"`
	Flows         float64 `json:"flows"`
	LocalHosts    int     `json:"localHosts"`
	// EstimatedBytes is the part of TotalBytes scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes,omitempty"`
}

// Coverage says where an answer about Remote IPs came from and what it can't include.
type Coverage struct {
	// From and To are the time really counted. It is wider than the range asked for where
	// lists are used: a list can't be cut, so its whole hour (or day) counts.
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// Source is raw (exact), hour or day (Top Remote IPs lists, plus raw Flows for the most
	// recent part that has no list yet).
	Source Source `json:"source"`
	// Approximate is set when lists were used: a Remote IP outside a period's top lists
	// counts towards "other" there, so its totals between From and To are a lower bound.
	Approximate bool `json:"approximate"`
	// RawFrom is the start of the oldest raw Flows still kept; nil when there are none.
	RawFrom *time.Time `json:"rawFrom,omitempty"`
	// ListsFrom is the start of the oldest list of the chosen granularity; nil when none.
	ListsFrom *time.Time `json:"listsFrom,omitempty"`
}

// CountLists widens the time counted to the whole periods of size that lists, of which the
// newest ends at end, answer it with. Raw Flows count what comes after end, exactly.
func (c *Coverage) CountLists(size time.Duration, end time.Time) {
	if !end.After(c.From) {
		return
	}
	if end.After(c.To) {
		c.To = c.To.Add(size - 1).Truncate(size)
	}
	c.From = c.From.Truncate(size)
}

// RemoteResult ranks Remote IPs.
type RemoteResult struct {
	Coverage
	Items []RemoteItem `json:"items"`
	// TotalBytes is all traffic with Remote IPs; OtherBytes the part not attributed to a
	// listed Remote IP (only with lists).
	TotalBytes float64 `json:"totalBytes"`
	OtherBytes float64 `json:"otherBytes"`
	// EstimatedBytes is the part of TotalBytes scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes"`
	// Count is how many Remote IPs had traffic, listed or not; a lower bound when
	// Approximate, as the lists hold only each hour's busiest.
	Count int `json:"count"`
}

// RemoteHost is one Local Host's traffic with a Remote IP.
type RemoteHost struct {
	Host                string  `json:"host"`
	LocalIsExporterHost bool    `json:"localIsExporterHost,omitempty"`
	ReceivedBytes       float64 `json:"receivedBytes"`
	SentBytes           float64 `json:"sentBytes"`
	TotalBytes          float64 `json:"totalBytes"`
	Flows               float64 `json:"flows"`
	// EstimatedBytes is the part of TotalBytes scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes,omitempty"`
}

// RemoteDetail is one Remote IP over a time range: its totals and the Local Hosts that
// talked to it.
type RemoteDetail struct {
	Coverage
	RemoteIP string `json:"remoteIp"`
	// Country and ASN are what its Flows were stored with (the most recent, if it changed).
	Country       string       `json:"country,omitempty"`
	ASN           uint32       `json:"asn,omitempty"`
	ASNOrg        string       `json:"asnOrg,omitempty"`
	ReceivedBytes float64      `json:"receivedBytes"`
	SentBytes     float64      `json:"sentBytes"`
	Flows         float64      `json:"flows"`
	LocalHosts    []RemoteHost `json:"localHosts"`
	// EstimatedBytes is the part of the bytes scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes"`
}
