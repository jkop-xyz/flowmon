package flowdata

import (
	"time"
)

// NowDevice is a Device's, or an address's, share of traffic with Remote IPs.
type NowDevice struct {
	// MAC is empty for traffic without a known MAC, counted by Host.
	MAC        string  `json:"mac,omitempty"`
	Vendor     string  `json:"vendor,omitempty"`
	PrivateMac bool    `json:"privateMac,omitempty"`
	Host       string  `json:"host"`
	InBps      float64 `json:"inBps"`
	OutBps     float64 `json:"outBps"`
}

// NowDomain is a Registrable Domain's share, with the Device or address using it most.
type NowDomain struct {
	Domain string  `json:"domain"`
	InBps  float64 `json:"inBps"`
	OutBps float64 `json:"outBps"`
	// TopMAC and TopHost name who used it most.
	TopMAC  string `json:"topMac,omitempty"`
	TopHost string `json:"topHost"`
}

// NowResult is UsageNow's answer.
type NowResult struct {
	From    time.Time   `json:"from"`
	To      time.Time   `json:"to"`
	Devices []NowDevice `json:"devices"`
	Domains []NowDomain `json:"domains"`
}
