package flowdata

import (
	"net/netip"
	"slices"
	"strings"
)

// Local Hosts are stored by address. A Host Label on a prefix makes its addresses one
// Local Host, identified by the prefix; queries take every Host Label's prefix as "host
// groups" and leave naming to the caller. An address counts towards the longest group
// that contains it, so an address with a label of its own stays a Local Host of its own.

// HostKey is the Local Host an address counts towards: the longest group that contains
// it, unless that is the address alone; then, or without a group, the address itself.
func HostKey(addr string, groups []netip.Prefix) (string, bool) {
	if len(groups) == 0 {
		return addr, false
	}
	a, err := netip.ParseAddr(addr)
	if err != nil {
		return addr, false
	}
	best, ok := LongestGroup(a, groups)
	if !ok || best.IsSingleIP() {
		return addr, false
	}
	return best.String(), true
}

// LongestGroup is the group with the most bits that contains a, and false when none does.
func LongestGroup(a netip.Addr, groups []netip.Prefix) (netip.Prefix, bool) {
	best := -1
	for i, g := range groups {
		if g.Contains(a) && (best < 0 || g.Bits() > groups[best].Bits()) {
			best = i
		}
	}
	if best < 0 {
		return netip.Prefix{}, false
	}
	return groups[best], true
}

// GroupTopHosts merges Local Hosts in the same group, sums them, ranks them by total
// and keeps limit. A Device (an item with a MAC) is already one Local Host and is kept
// as it is.
func GroupTopHosts(items []TopItem, groups []netip.Prefix, limit int) []TopItem {
	byKey := map[string]int{}
	out := []TopItem{}
	for _, it := range items {
		if it.Mac != "" {
			out = append(out, it)
			continue
		}
		key, grouped := HostKey(it.Host, groups)
		i, ok := byKey[key]
		if !ok {
			i = len(out)
			byKey[key] = i
			out = append(out, TopItem{Host: key})
		}
		g := &out[i]
		if grouped {
			g.Addresses++
		}
		g.LocalIsExporterHost = g.LocalIsExporterHost || it.LocalIsExporterHost
		g.ReceivedBytes += it.ReceivedBytes
		g.SentBytes += it.SentBytes
		g.InternalBytes += it.InternalBytes
		g.TotalBytes += it.TotalBytes
		g.Flows += it.Flows
		g.EstimatedBytes += it.EstimatedBytes
		if it.LastSeen != nil && (g.LastSeen == nil || it.LastSeen.After(*g.LastSeen)) {
			g.LastSeen = it.LastSeen
		}
	}
	slices.SortStableFunc(out, func(a, b TopItem) int {
		switch {
		case a.TotalBytes > b.TotalBytes:
			return -1
		case a.TotalBytes < b.TotalBytes:
			return 1
		}
		return strings.Compare(a.Host, b.Host)
	})
	return out[:min(limit, len(out))]
}
