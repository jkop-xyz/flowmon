package flowdata

import (
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// DNSServer is a server a Local Host sent DNS to (port 53, or 853 for DNS over TLS),
// from raw Flows.
type DNSServer struct {
	Server string    `json:"server"`
	Port   uint16    `json:"port"`
	Flows  int       `json:"flows"`
	Bytes  uint64    `json:"bytes"`
	Last   time.Time `json:"last"`
}

// DNSUse is one Local Host's DNS to one server, from raw Flows.
type DNSUse struct {
	// MAC is the Local Host's Device, with merged MACs counted as the Device they belong to.
	// It is zero when no Device is known: no MAC, or a router hop's.
	MAC flow.MAC
	// Host is the address it sent from.
	Host   netip.Addr
	Server netip.Addr
	Port   uint16
	Flows  int
	Last   time.Time
}
