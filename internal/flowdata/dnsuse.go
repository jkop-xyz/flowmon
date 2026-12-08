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

// DNSUse is one Device's DNS to one server, from raw Flows.
type DNSUse struct {
	// MAC is the Device, with merged MACs counted as the Device they belong to.
	MAC    flow.MAC
	Server netip.Addr
	Port   uint16
	Flows  int
	Last   time.Time
}
