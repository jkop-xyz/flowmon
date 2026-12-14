package clickhouse

import (
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// instantFlow is a Flow of Local Host local with peer at when, of 100 bytes.
func instantFlow(dir flow.Direction, local, peer string, port uint16, when time.Time, mac flow.MAC) flow.Flow {
	l, p := netip.MustParseAddr(local), netip.MustParseAddr(peer)
	f := flow.Flow{Exporter: exp, Received: when, ExportTime: when, Start: when, End: when, Src: l, Dst: p, SrcPort: 50000, DstPort: port, Protocol: 17,
		Bytes: 100, Packets: 1, Direction: dir, Local: l, Peer: p, LocalPort: 50000, PeerPort: port, LocalMAC: mac, Fields: []byte{0}}
	if dir == flow.DirectionInbound {
		f.Src, f.Dst, f.SrcPort, f.DstPort = p, l, port, 50000
	}
	return f
}
