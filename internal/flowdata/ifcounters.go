package flowdata

import (
	"time"
)

// InterfacePoint is one bucket of an interface's counters, as rates.
type InterfacePoint struct {
	T time.Time `json:"t"`
	// InBps and OutBps are bits per second over the seconds polling covered.
	InBps  float64 `json:"inBps"`
	OutBps float64 `json:"outBps"`
	// InOctets and OutOctets are the octets counted in the bucket.
	InOctets  float64 `json:"inOctets"`
	OutOctets float64 `json:"outOctets"`
	// Errors and Discards are counts in the bucket, both directions.
	Errors   uint64 `json:"errors"`
	Discards uint64 `json:"discards"`
	// Coverage is the share of the bucket polling covered, 0 to 1.
	Coverage float64 `json:"coverage"`
}

// InterfaceNow is an interface's latest minute and its last hour.
type InterfaceNow struct {
	IfIndex uint32 `json:"ifIndex"`
	// At is the latest minute with counters; InBps and OutBps its rates.
	At     time.Time `json:"at"`
	InBps  float64   `json:"inBps"`
	OutBps float64   `json:"outBps"`
	// HourErrors and HourDiscards count both directions over the last hour.
	HourErrors   uint64 `json:"hourErrors"`
	HourDiscards uint64 `json:"hourDiscards"`
}

// InterfaceRef names an interface of an SNMP source.
type InterfaceRef struct {
	Source  string
	IfIndex uint32
}

// InterfacePeak is the busiest single minute inside one step bucket.
type InterfacePeak struct {
	T time.Time
	// InBps and OutBps are the highest one-minute rate of the interfaces' sum.
	InBps  float64
	OutBps float64
}
