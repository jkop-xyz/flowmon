package flowdata

import (
	"cmp"
	"slices"
	"time"
)

// SeenDimension is what a first-seen row is about.
type SeenDimension string

// The dimensions. The values are stored.
const (
	SeenASN         SeenDimension = "asn"
	SeenCountry     SeenDimension = "country"
	SeenDomain      SeenDimension = "domain"
	SeenInboundPort SeenDimension = "inbound_port"
)

// SeenSource is the set of Rollup tables first-seen is read from.
type SeenSource string

// The sources. Domain Rollups are kept apart from the others (ADR 0005).
const (
	SeenFromRollups SeenSource = "rollups"
	SeenFromDomains SeenSource = "domains"
	// SeenFromFlows reads raw Flows, for what Rollups can't say: which end's port is the
	// service. Only inbound_port comes from it, and only as far back as raw retention.
	SeenFromFlows SeenSource = "flows"
)

// Seen is one thing a Device did, in a range or in storage.
type Seen struct {
	// MAC is the MAC that did it. Rows are stored under it whatever Device it is merged
	// into, so a merge or a split needs no change to them; what UnseenOf and SeenOf return
	// has the Device's MAC. Router MACs and traffic without a MAC are left out.
	MAC       string
	Dimension SeenDimension
	// Value is the ASN number, the ISO country code, the Registrable Domain, or the
	// Service Port as "22/tcp".
	Value     string
	FirstSeen time.Time
	LastSeen  time.Time
}

// SeenKey identifies a first-seen row.
type SeenKey struct {
	MAC       string
	Dimension SeenDimension
	Value     string
}

// SeenValue is what a first-seen row says a Device did.
type SeenValue struct {
	Dimension SeenDimension
	Value     string
}

// Unseen is one UnseenOf question. An engine looks up which of MACs have a row for which of
// Values and which have one first seen by a given time, and Answer turns that into what the
// Devices did for the first time. The two are apart because a Device can have hundreds of
// MACs, each of which can have done any of Values.
type Unseen struct {
	MACs   []string
	Values []SeenValue

	obs      []Seen
	deviceOf func(mac string) string
}

// NewUnseen lists the rows that decide which of obs are news. A Device is all its MACs: what
// any of them did, the Device did.
func NewUnseen(obs []Seen, devs Devices) Unseen {
	into := make(map[string]string, len(devs.Merged))
	macsOf := map[string][]string{}
	for m, target := range devs.Merged {
		into[m.String()] = target.String()
		macsOf[target.String()] = append(macsOf[target.String()], m.String())
	}
	u := Unseen{obs: obs, deviceOf: func(mac string) string {
		if target, ok := into[mac]; ok {
			return target
		}
		return mac
	}}
	values, devices := map[SeenValue]bool{}, map[string]bool{}
	for _, o := range obs {
		if dev := u.deviceOf(o.MAC); !devices[dev] {
			devices[dev] = true
			u.MACs = append(append(u.MACs, dev), macsOf[dev]...)
		}
		if v := (SeenValue{o.Dimension, o.Value}); !values[v] {
			values[v] = true
			u.Values = append(u.Values, v)
		}
	}
	return u
}

// Answer returns the observations none of whose Device's MACs has a row for, each once and
// under the Device's MAC, and the Devices with a MAC in knownMACs. have and knownMACs are
// what the engine found of MACs and Values.
func (u Unseen) Answer(have map[SeenKey]bool, knownMACs map[string]bool) (unseen []Seen, known map[string]bool) {
	seen := map[SeenKey]bool{}
	for k := range have {
		seen[SeenKey{u.deviceOf(k.MAC), k.Dimension, k.Value}] = true
	}
	at := map[SeenKey]int{}
	for _, o := range u.obs {
		o.MAC = u.deviceOf(o.MAC)
		k := SeenKey{o.MAC, o.Dimension, o.Value}
		if seen[k] {
			continue
		}
		i, ok := at[k]
		if !ok {
			at[k] = len(unseen)
			unseen = append(unseen, o)
			continue
		}
		if o.FirstSeen.Before(unseen[i].FirstSeen) {
			unseen[i].FirstSeen = o.FirstSeen
		}
		if o.LastSeen.After(unseen[i].LastSeen) {
			unseen[i].LastSeen = o.LastSeen
		}
	}
	slices.SortStableFunc(unseen, func(a, b Seen) int {
		return cmp.Or(cmp.Compare(a.MAC, b.MAC), cmp.Compare(a.Dimension, b.Dimension), cmp.Compare(a.Value, b.Value))
	})
	known = map[string]bool{}
	for m := range knownMACs {
		known[u.deviceOf(m)] = true
	}
	return unseen, known
}
