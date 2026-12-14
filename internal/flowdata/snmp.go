package flowdata

import (
	"time"
)

// SNMPHour is one hour of SNMP counter deltas for an interface.
type SNMPHour struct {
	Hour                  time.Time
	InOctets, OutOctets   uint64
	InPackets, OutPackets uint64
	// Complete is false when polling didn't cover the whole hour (start-up, counter
	// reset, missed polls); such hours aren't reconciled.
	Complete bool
}

// InterfaceHour is Flow bytes through one interface number in one hour.
type InterfaceHour struct {
	Hour     time.Time
	InBytes  float64 // Flows that entered through the interface
	OutBytes float64 // Flows that left through it
}
