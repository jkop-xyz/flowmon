package flowdata

import "github.com/jkop-xyz/flowmon/internal/flow"

// Devices is the Device state a query that counts by Device needs. It lives in the
// Flow Store's state (internal/flowstore), not with the Flow Data, so the caller reads it
// first and passes it in. A Flow Data engine on another server can't join it.
type Devices struct {
	// Routers are the MACs that are router hops. Traffic with one counts as no MAC.
	Routers []flow.MAC
	// Merged maps a MAC to the MAC it counts as: a Device merged into another.
	Merged map[flow.MAC]flow.MAC
}
