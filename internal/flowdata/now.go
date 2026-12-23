package flowdata

import (
	"net"
	"net/netip"
	"sort"
	"time"

	"github.com/jkop-xyz/flowmon/internal/domains"
	"github.com/jkop-xyz/flowmon/internal/oui"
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

// MaxNowWindow is the longest window UsageNow accepts.
const MaxNowWindow = 24 * time.Hour

// NowSum is the bytes of Flows with Remote IPs that one Local Host, Device and domain
// had in one direction, as an engine reads them: Inbound Flows have Dir 1, Outbound 2.
type NowSum struct {
	Host, MAC, Domain string
	Dir               uint8
	Bytes             float64
}

// NewNow starts the answer of UsageNow, or fails for a window it doesn't accept.
func NewNow(from, to time.Time) (NowResult, error) {
	res := NowResult{From: from.UTC(), To: to.UTC(), Devices: []NowDevice{}, Domains: []NowDomain{}}
	if !to.After(from) || to.Sub(from) > MaxNowWindow {
		return res, ErrInvalidRange
	}
	return res, nil
}

// Rank turns sums into res: Devices and domains as average bits per second, limit of each,
// largest first and by name on a tie. It sorts sums and fills in their MACs: as in TopDevices, traffic without
// a MAC counts for the Device its address had in the window, when it had exactly one. Otherwise it counts by
// address, merged into groups (Host Labels' prefixes) as in Top.
func (res *NowResult) Rank(sums []NowSum, groups []netip.Prefix, limit int) {
	only := map[string]string{} // each address's one MAC, "" when it had several
	for _, sum := range sums {
		if sum.MAC == "" {
			continue
		}
		if mac, ok := only[sum.Host]; ok && mac != sum.MAC {
			only[sum.Host] = ""
		} else {
			only[sum.Host] = sum.MAC
		}
	}
	for i := range sums {
		if sums[i].MAC == "" {
			sums[i].MAC = only[sums[i].Host]
		}
	}
	// A Device's address is the first it is seen with, so the order must not depend on
	// the engine's.
	sort.Slice(sums, func(i, j int) bool {
		a, b := sums[i], sums[j]
		if a.Host != b.Host {
			return a.Host < b.Host
		}
		if a.MAC != b.MAC {
			return a.MAC < b.MAC
		}
		if a.Domain != b.Domain {
			return a.Domain < b.Domain
		}
		return a.Dir < b.Dir
	})
	secs := res.To.Sub(res.From).Seconds()
	type bytes struct{ in, out float64 }
	devs := map[string]*NowDevice{}
	doms := map[string]*bytes{}
	// domainBy holds each domain's bytes per Device key, for its top user.
	domainBy := map[string]map[string]float64{}
	for _, sum := range sums {
		host := sum.Host
		key := sum.MAC
		if key == "" {
			host, _ = HostKey(host, groups)
			key = "host:" + host
		}
		d := devs[key]
		if d == nil {
			d = &NowDevice{MAC: sum.MAC, Host: host}
			devs[key] = d
		}
		bps := sum.Bytes * 8 / secs
		if sum.Dir == 1 {
			d.InBps += bps
		} else {
			d.OutBps += bps
		}
		if reg := domains.Registrable(sum.Domain); reg != "" {
			b := doms[reg]
			if b == nil {
				b = &bytes{}
				doms[reg] = b
				domainBy[reg] = map[string]float64{}
			}
			if sum.Dir == 1 {
				b.in += bps
			} else {
				b.out += bps
			}
			domainBy[reg][key] += bps
		}
	}
	for _, d := range devs {
		if hw, err := net.ParseMAC(d.MAC); err == nil {
			d.Vendor, d.PrivateMac = oui.Vendor(hw), oui.Private(hw)
		}
		res.Devices = append(res.Devices, *d)
	}
	sort.Slice(res.Devices, func(i, j int) bool {
		a, b := res.Devices[i], res.Devices[j]
		if at, bt := a.InBps+a.OutBps, b.InBps+b.OutBps; at != bt {
			return at > bt
		}
		if a.Host != b.Host {
			return a.Host < b.Host
		}
		return a.MAC < b.MAC
	})
	for name, b := range doms {
		top, best := "", -1.0
		for key, v := range domainBy[name] {
			if v > best || v == best && key < top {
				top, best = key, v
			}
		}
		res.Domains = append(res.Domains, NowDomain{Domain: name, InBps: b.in, OutBps: b.out, TopMAC: devs[top].MAC, TopHost: devs[top].Host})
	}
	sort.Slice(res.Domains, func(i, j int) bool {
		a, b := res.Domains[i], res.Domains[j]
		return a.InBps+a.OutBps > b.InBps+b.OutBps || a.InBps+a.OutBps == b.InBps+b.OutBps && a.Domain < b.Domain
	})
	if len(res.Devices) > limit {
		res.Devices = res.Devices[:limit]
	}
	if len(res.Domains) > limit {
		res.Domains = res.Domains[:limit]
	}
}
