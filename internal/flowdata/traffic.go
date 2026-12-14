package flowdata

import (
	"time"
)

// TrafficKind says what MinuteTraffic groups by.
type TrafficKind string

// The subjects traffic is counted for.
const (
	// TrafficDevice groups by Device: its MAC, with merged Devices counted as one. Traffic
	// with no MAC, or from a router hop, counts for no Device.
	TrafficDevice TrafficKind = "device"
	// TrafficHost groups by Local Host address.
	TrafficHost TrafficKind = "host"
	// TrafficNetwork counts everything in one subject, "network".
	TrafficNetwork TrafficKind = "network"
)

// TrafficRow is one subject's traffic with the Internet in one minute, optionally split
// by the Remote IPs' country and ASN.
type TrafficRow struct {
	Subject string
	Bucket  time.Time
	Country string
	ASN     uint32
	// Rx is what the subject downloaded, Tx what it uploaded, in bytes.
	Rx, Tx float64
}
