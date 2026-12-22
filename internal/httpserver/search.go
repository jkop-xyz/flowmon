package httpserver

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/domains"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/hosts"
	"github.com/jkop-xyz/flowmon/internal/oui"
	"github.com/jkop-xyz/flowmon/internal/search"
)

// SearchStore answers the search box from the Flow Store's state: Devices and the
// addresses they used. *flowstore.Store implements it.
type SearchStore interface {
	SearchableDevices(ctx context.Context) ([]flowstore.SearchableDevice, error)
	DevicesUsingAddressText(ctx context.Context, text string) ([]string, error)
}

// SearchData answers the search box from Flow Data: Remote IPs, Registrable Domains, names
// looked up in DNS, and ASN Owners. A flowdata.Store implements it.
type SearchData interface {
	SeenRemote(ctx context.Context, ip netip.Addr) (flowdata.RemoteSighting, bool, error)
	SearchDomains(ctx context.Context, needle string, limit int) ([]flowdata.DomainHit, error)
	SearchDNSNames(ctx context.Context, needle string, since time.Time, limit int) ([]flowdata.DNSNameHit, error)
	SearchASNs(needle string, limit int) []flowdata.ASNHit
	HostAddresses(ctx context.Context, q flowdata.HostQuery) ([]string, error)
}

// Result kinds and the heading of each group. The UI picks an icon by kind.
const (
	resultDevice     = "device"
	resultLocalHost  = "local-host"
	resultRemoteIP   = "remote-ip"
	resultNetwork    = "network"
	resultExporter   = "exporter"
	resultDataSource = "data-source"
	resultDomain     = "domain"
	resultASN        = "asn"
)

var groupLabels = map[string]string{
	resultDevice:     "Devices",
	resultLocalHost:  "Local Hosts",
	resultRemoteIP:   "Remote IPs",
	resultNetwork:    "Networks",
	resultExporter:   "Exporters",
	resultDataSource: "Data Sources",
	resultDomain:     "Domains",
	resultASN:        "ASN Owners",
}

// searchGroupLimit caps each group; one more is fetched to know whether to offer "show all".
const searchGroupLimit = 5

// The domain group holds more, as domains are what most text searches are for. Names looked up
// in DNS count from the last week, and are searched from minDNSNeedle characters on: the search
// reads the raw DNS log, and a shorter needle matches most of it.
const (
	domainGroupLimit   = 8
	domainSearchWindow = 7 * 24 * time.Hour
	minDNSNeedle       = 3
	// localHostWindow is how recent a Local Host's traffic must be for an address search to
	// offer it.
	localHostWindow = 7 * 24 * time.Hour
)

// maxSearchLength bounds a query: no name or address is longer.
const maxSearchLength = 128

type searchResult struct {
	Title string `json:"title"`
	// Detail is the line under the title: what it is, and what Flowmon knows of it.
	Detail string `json:"detail,omitempty"`
	// Path is the page it opens.
	Path string `json:"path"`
}

type searchMore struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

type searchGroup struct {
	Kind    string         `json:"kind"`
	Label   string         `json:"label"`
	Results []searchResult `json:"results"`
	// More is set when the group was cut short and a list page shows the rest.
	More *searchMore `json:"more,omitempty"`
}

type searchResponse struct {
	Query string `json:"query"`
	// Kind is what the query was recognised as: ip, mac, cidr or text.
	Kind   string        `json:"kind"`
	Groups []searchGroup `json:"groups"`
}

// searcher answers one search.
type searcher struct {
	opts  Options
	store SearchStore
	data  SearchData
}

func registerSearch(rt *router, opts Options) {
	rt.handle(auth.Read, "GET /api/search", func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.Query().Get("q")
		if len(raw) > maxSearchLength {
			errorJSON(w, http.StatusBadRequest, fmt.Sprintf("the search is at most %d characters", maxSearchLength))
			return
		}
		q := search.Parse(raw)
		resp := searchResponse{Query: q.Text, Kind: string(q.Kind), Groups: []searchGroup{}}
		if q.Text != "" {
			s := searcher{opts: opts, store: opts.Search, data: opts.SearchData}
			var err error
			if resp.Groups, err = s.run(r.Context(), q); queryError(w, r, opts.Logger, "search", err) {
				return
			}
		}
		writeJSON(w, http.StatusOK, resp)
	})
}

func (s searcher) run(ctx context.Context, q search.Query) ([]searchGroup, error) {
	var groups []searchGroup
	var err error
	switch q.Kind {
	case search.KindIP:
		groups, err = s.address(ctx, q.Addr)
	case search.KindMAC:
		groups, err = s.mac(ctx, q.MAC)
	case search.KindCIDR:
		groups = s.network(q.Prefix)
	default:
		groups, err = s.text(ctx, q.Text)
	}
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(groups, func(g searchGroup) bool { return len(g.Results) == 0 }), nil
}

func group(kind string, results []searchResult) searchGroup {
	return searchGroup{Kind: kind, Label: groupLabels[kind], Results: results}
}

// cap cuts a group to searchGroupLimit; more says what offers the rest.
func (g searchGroup) cap(more *searchMore) searchGroup {
	if len(g.Results) > searchGroupLimit {
		g.Results, g.More = g.Results[:searchGroupLimit], more
	}
	return g
}

// isLocal says whether an address is in a Local Network.
func (s searcher) isLocal(a netip.Addr) bool {
	if s.opts.Settings != nil {
		return slices.ContainsFunc(s.opts.Settings.Current().LocalNetworks, func(p netip.Prefix) bool { return p.Contains(a) })
	}
	return a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLoopback()
}

func devicePath(mac string) string { return "/devices/" + mac }

// address answers an IP: in a Local Network the Devices and Local Hosts at it, and at the
// addresses that start with it as text (192.168.88.5 offers .50 to .59 too), then the Remote
// IP page if it was ever seen as a Peer; anywhere else the Remote IP page.
func (s searcher) address(ctx context.Context, a netip.Addr) ([]searchGroup, error) {
	var groups []searchGroup
	seen, hasSeen, err := s.sighting(ctx, a)
	if err != nil {
		return nil, err
	}
	remote := group(resultRemoteIP, []searchResult{{Title: a.String(), Detail: s.remoteDetail(a, seen, hasSeen), Path: "/remote/" + a.String()}})
	if !s.isLocal(a) {
		return []searchGroup{remote}, nil
	}
	devices, err := s.devicesAt(ctx, a)
	if err != nil {
		return nil, err
	}
	near, err := s.devicesStartingWith(ctx, a, len(devices) > 0)
	if err != nil {
		return nil, err
	}
	devices = append(devices, near.results...)
	hosts, err := s.hostsStartingWith(ctx, a, near.addresses, len(devices) > 0)
	if err != nil {
		return nil, err
	}
	if len(devices) == 0 && len(hosts) == 0 {
		// Nothing is known there; the page still opens, and says so.
		hosts = []searchResult{{Title: a.String(), Detail: "Local Host, no traffic in the last week", Path: "/hosts/" + a.String()}}
	}
	groups = append(groups, group(resultDevice, devices).cap(nil), group(resultLocalHost, hosts).cap(nil))
	if hasSeen {
		groups = append(groups, remote)
	}
	return groups, nil
}

// startsWith says whether b is another address whose text starts with a's.
func startsWith(b, a netip.Addr) bool { return b != a && strings.HasPrefix(b.String(), a.String()) }

// nearDevices are the Devices whose address starts with a searched one, and those addresses.
type nearDevices struct {
	results   []searchResult
	addresses map[netip.Addr]bool
}

// devicesStartingWith finds the Devices whose newest address starts with a as text, nearest
// first. exact says a has Devices of its own, which come before these.
func (s searcher) devicesStartingWith(ctx context.Context, a netip.Addr, exact bool) (nearDevices, error) {
	out := nearDevices{addresses: map[netip.Addr]bool{}}
	if s.store == nil {
		return out, nil
	}
	all, err := s.store.SearchableDevices(ctx)
	if err != nil {
		return out, err
	}
	all = slices.DeleteFunc(slices.Clone(all), func(d flowstore.SearchableDevice) bool { return !startsWith(d.Address, a) })
	slices.SortStableFunc(all, func(x, y flowstore.SearchableDevice) int { return x.Address.Compare(y.Address) })
	labels := s.deviceLabels(ctx)
	for _, d := range all {
		mac := d.MAC.String()
		out.results = append(out.results, deviceResult(mac, labels[mac], d.Address, ""))
		out.addresses[d.Address] = true
	}
	return out, nil
}

// hostsStartingWith finds the Local Hosts with traffic in the last week at a, when no Device
// is (exact), and at the addresses that start with a as text that no Device holds.
func (s searcher) hostsStartingWith(ctx context.Context, a netip.Addr, devices map[netip.Addr]bool, exact bool) ([]searchResult, error) {
	if s.data == nil {
		return nil, nil
	}
	bits := 24
	if a.Is6() {
		bits = 64
	}
	block, _ := a.Prefix(bits)
	now := s.opts.Now()
	addrs, err := s.data.HostAddresses(ctx, flowdata.HostQuery{Host: block, From: now.Add(-localHostWindow), To: now})
	if err != nil {
		return nil, err
	}
	var found []netip.Addr
	for _, t := range addrs {
		b, err := netip.ParseAddr(t)
		if err == nil && !devices[b] && (startsWith(b, a) || b == a && !exact) {
			found = append(found, b)
		}
	}
	slices.SortFunc(found, func(x, y netip.Addr) int { return x.Compare(y) })
	var out []searchResult
	for _, b := range found {
		out = append(out, searchResult{Title: b.String(), Detail: "Local Host", Path: "/hosts/" + b.String()})
	}
	return out, nil
}

func (s searcher) sighting(ctx context.Context, a netip.Addr) (flowdata.RemoteSighting, bool, error) {
	if s.data == nil {
		return flowdata.RemoteSighting{}, false, nil
	}
	return s.data.SeenRemote(ctx, a)
}

// remoteDetail is a Remote IP's result line: its ASN Owner and country, from today's GeoIP
// databases or else from what its Flows were stored with.
func (s searcher) remoteDetail(a netip.Addr, seen flowdata.RemoteSighting, hasSeen bool) string {
	var owner, country string
	if ro := s.opts.Remote; ro != nil && ro.Lookup != nil {
		info := ro.Lookup.Lookup(a)
		owner, country = info.ASNOrg, info.Country
	}
	if hasSeen {
		if owner == "" {
			owner = seen.ASNOrg
		}
		if country == "" {
			country = seen.Country
		}
	}
	var parts []string
	for _, p := range []string{owner, country} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		if !hasSeen {
			return "Remote IP, not seen in the Top Remote IPs"
		}
		return "Remote IP"
	}
	return strings.Join(parts, " · ")
}

// devicesAt are the Devices that used the address, the one that used it last first. A
// router hop is no Device, and a MAC counted as another Device opens that one, once.
func (s searcher) devicesAt(ctx context.Context, a netip.Addr) ([]searchResult, error) {
	if s.opts.Devices == nil {
		return nil, nil
	}
	used, err := s.opts.Devices.DevicesAt(ctx, a)
	if err != nil {
		return nil, err
	}
	merged, err := s.mergeTargets(ctx)
	if err != nil {
		return nil, err
	}
	labels := s.deviceLabels(ctx)
	var out []searchResult
	seen := map[flow.MAC]bool{}
	for _, u := range used {
		router, err := s.opts.Devices.IsRouterMAC(ctx, u.MAC)
		if err != nil {
			return nil, err
		}
		mac := target(merged, u.MAC)
		if router || seen[mac] {
			continue
		}
		seen[mac] = true
		out = append(out, deviceResult(mac.String(), labels[mac.String()], a, "used "+a.String()))
	}
	return out, nil
}

// mergeTargets maps each MAC that counts as another Device to that Device.
func (s searcher) mergeTargets(ctx context.Context) (map[flow.MAC]flow.MAC, error) {
	merges, err := s.opts.Devices.DeviceMerges(ctx)
	if err != nil {
		return nil, err
	}
	into := make(map[flow.MAC]flow.MAC, len(merges))
	for _, m := range merges {
		into[m.MAC] = m.Into
	}
	return into, nil
}

// target is the Device a MAC counts as: itself, or where it was merged.
func target(into map[flow.MAC]flow.MAC, m flow.MAC) flow.MAC {
	for range len(into) + 1 {
		next, ok := into[m]
		if !ok {
			return m
		}
		m = next
	}
	return m
}

func (s searcher) deviceLabels(ctx context.Context) map[string]string {
	if s.opts.AppStore == nil {
		return nil
	}
	st := s.opts.AppStore.Get()
	if st == nil || !s.opts.AppStore.Health().Available {
		return nil
	}
	labels, err := st.DeviceLabels(ctx)
	if err != nil {
		s.opts.Logger.Warn("device labels", "err", err)
		return nil
	}
	return labels
}

// deviceResult is a Device's result: its name, or its MAC, with what else identifies it.
func deviceResult(mac, label string, last netip.Addr, note string) searchResult {
	hw, _ := net.ParseMAC(mac)
	vendor := oui.Vendor(hw)
	if vendor == "" && oui.Private(hw) {
		vendor = "Private Address"
	}
	r := searchResult{Title: mac, Path: devicePath(mac)}
	var parts []string
	if label != "" {
		r.Title = label
		parts = append(parts, mac)
	}
	if vendor != "" {
		parts = append(parts, vendor)
	}
	switch {
	case note != "":
		parts = append(parts, note)
	case last.IsValid():
		parts = append(parts, last.String())
	}
	r.Detail = strings.Join(parts, " · ")
	return r
}

// mac answers a MAC address: its Device.
func (s searcher) mac(ctx context.Context, m flow.MAC) ([]searchGroup, error) {
	if s.opts.Devices != nil {
		merged, err := s.mergeTargets(ctx)
		if err != nil {
			return nil, err
		}
		m = target(merged, m)
	}
	mac := m.String()
	note := "not seen in any Flow yet"
	var last netip.Addr
	if s.opts.Devices != nil {
		addrs, err := s.opts.Devices.DeviceAddressesOf(ctx, m)
		if err != nil {
			return nil, err
		}
		if len(addrs) > 0 {
			note, last = "", addrs[0].Address
		}
	}
	return []searchGroup{group(resultDevice, []searchResult{deviceResult(mac, s.deviceLabels(ctx)[mac], last, note)})}, nil
}

// network answers a CIDR: the Flow Explorer on that network. A network inside a Local
// Network is the Explorer's Local Host filter; any other IPv4 one its Remote IP filter.
func (s searcher) network(p netip.Prefix) []searchGroup {
	filter := "host"
	detail := "Flows of the Local Hosts in it"
	// A network that only overlaps a Local Network, or holds one, has Remote IPs in it too.
	if !slices.ContainsFunc(s.localNetworks(), func(n netip.Prefix) bool { return n.Bits() <= p.Bits() && n.Contains(p.Addr()) }) {
		if !p.Addr().Is4() {
			return nil
		}
		filter, detail = "remote", "Flows with Remote IPs in it"
	}
	return []searchGroup{group(resultNetwork, []searchResult{{
		Title: p.String(), Detail: detail, Path: "/flows?" + url.Values{filter: {p.String()}}.Encode(),
	}})}
}

func (s searcher) localNetworks() []netip.Prefix {
	if s.opts.Settings != nil {
		return s.opts.Settings.Current().LocalNetworks
	}
	return []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10")}
}

// text answers other text: names of Devices, Local Hosts, Exporters, Data Sources,
// Registrable Domains and ASN Owners. Each group is cut at searchGroupLimit.
func (s searcher) text(ctx context.Context, text string) ([]searchGroup, error) {
	needle := strings.ToLower(text)
	var groups []searchGroup
	add := func(g searchGroup) { groups = append(groups, g) }

	devices, err := s.deviceMatches(ctx, needle)
	if err != nil {
		return nil, err
	}
	add(group(resultDevice, devices).cap(&searchMore{"Filter the Devices page by “" + text + "”", "/hosts?" + url.Values{"q": {text}}.Encode()}))

	add(s.hostMatches(ctx, needle))
	add(s.exporterMatches(needle))
	add(s.sourceMatches(needle))

	if s.data != nil {
		ds, err := s.domainMatches(ctx, needle)
		if err != nil {
			return nil, err
		}
		add(group(resultDomain, ds))
		var as []searchResult
		for _, a := range s.data.SearchASNs(needle, searchGroupLimit+1) {
			as = append(as, searchResult{Title: fmt.Sprintf("AS%d %s", a.ASN, a.Name), Detail: "ASN Owner, in the Flow Explorer",
				Path: fmt.Sprintf("/flows?asn=%d", a.ASN)})
		}
		add(group(resultASN, as).cap(nil))
	}
	// Devices and Local Hosts come first, then what they talk to, then Flowmon's own parts.
	order := []string{resultDevice, resultLocalHost, resultDomain, resultASN, resultExporter, resultDataSource}
	sort.SliceStable(groups, func(i, j int) bool {
		return slices.Index(order, groups[i].Kind) < slices.Index(order, groups[j].Kind)
	})
	return groups, nil
}

// domainMatches finds Registrable Domains that Local Hosts exchanged traffic with, and names
// DNS Data Sources logged lookups of in the last week, for a needle of minDNSNeedle characters
// or more. A name found in both is one result.
// An exact match comes first, then those that start with the needle, then the rest; within
// each, Registrable Domains with traffic come before names only looked up.
func (s searcher) domainMatches(ctx context.Context, needle string) ([]searchResult, error) {
	traffic, err := s.data.SearchDomains(ctx, needle, domainGroupLimit)
	if err != nil {
		return nil, err
	}
	var looked []flowdata.DNSNameHit
	if len([]rune(needle)) >= minDNSNeedle {
		if looked, err = s.data.SearchDNSNames(ctx, needle, s.opts.Now().Add(-domainSearchWindow), domainGroupLimit); err != nil {
			return nil, err
		}
	}
	type hit struct {
		name             string
		lookups, blocked int
	}
	hits := make([]hit, 0, len(traffic)+len(looked))
	at := map[string]int{}
	for _, d := range traffic {
		at[d.Domain] = len(hits)
		hits = append(hits, hit{name: d.Domain})
	}
	for _, n := range looked {
		if i, ok := at[n.Name]; ok {
			hits[i].lookups, hits[i].blocked = n.Lookups, n.Blocked
			continue
		}
		hits = append(hits, hit{n.Name, n.Lookups, n.Blocked})
	}
	sort.SliceStable(hits, func(i, j int) bool { return rank(hits[i].name, needle) < rank(hits[j].name, needle) })
	rs := make([]searchResult, 0, min(len(hits), domainGroupLimit))
	for _, h := range hits[:min(len(hits), domainGroupLimit)] {
		detail := "Name"
		if domains.Registrable(h.name) == h.name {
			detail = "Registrable Domain"
		}
		switch {
		case h.blocked > 0:
			detail += fmt.Sprintf(" · %s this week, %d blocked", plural(h.lookups, "lookup"), h.blocked)
		case h.lookups > 0:
			detail += " · " + plural(h.lookups, "lookup") + " this week"
		}
		rs = append(rs, searchResult{Title: h.name, Detail: detail, Path: "/dns/" + url.PathEscape(h.name)})
	}
	return rs, nil
}

// rank orders matches: an exact one, one that starts with the needle, then the rest.
func rank(candidate, needle string) int {
	c := strings.ToLower(candidate)
	switch {
	case c == needle:
		return 0
	case strings.HasPrefix(c, needle):
		return 1
	}
	return 2
}

// bestRank is the lowest rank among candidates that contain the needle, or -1 for none.
func bestRank(needle string, candidates ...string) int {
	best := -1
	for _, c := range candidates {
		if c == "" || !strings.Contains(strings.ToLower(c), needle) {
			continue
		}
		if r := rank(c, needle); best < 0 || r < best {
			best = r
		}
	}
	return best
}

// hexText reports whether s could be part of an address or a MAC address.
func hexText(s string) bool {
	return s != "" && strings.Trim(strings.ToLower(s), "0123456789abcdef:.-") == ""
}

// deviceMatches finds Devices by name, the name the pages guess from the vendor ("Google
// device"), vendor, MAC, or an address they used.
func (s searcher) deviceMatches(ctx context.Context, needle string) ([]searchResult, error) {
	if s.store == nil {
		return nil, nil
	}
	all, err := s.store.SearchableDevices(ctx)
	if err != nil {
		return nil, err
	}
	labels := s.deviceLabels(ctx)
	// An address fragment needs the Devices' older addresses too.
	usedAddress := map[string]bool{}
	if hexText(needle) && len(needle) >= 3 {
		macs, err := s.store.DevicesUsingAddressText(ctx, needle)
		if err != nil {
			return nil, err
		}
		for _, m := range macs {
			usedAddress[m] = true
		}
	}
	bare := strings.NewReplacer(":", "", "-", "", ".", "").Replace(needle)
	type hit struct {
		d    flowstore.SearchableDevice
		rank int
	}
	var hits []hit
	for _, d := range all {
		mac := d.MAC.String()
		hw := net.HardwareAddr(d.MAC[:])
		vendor, guess := oui.Vendor(hw), ""
		if labels[mac] == "" && vendor != "" {
			guess = vendor + " device" // the name the pages show for it
		}
		r := bestRank(needle, labels[mac], guess, vendor, mac, d.Address.String())
		// A piece of the MAC in any notation, or of an address it used before.
		piece := hexText(bare) && len(bare) >= 3 && strings.Contains(strings.ReplaceAll(mac, ":", ""), bare)
		if r < 0 && (piece || usedAddress[mac]) {
			r = 2
		}
		if r >= 0 {
			hits = append(hits, hit{d, r})
		}
	}
	// all is newest first, and the sort is stable.
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].rank < hits[j].rank })
	var out []searchResult
	for _, h := range hits {
		mac := h.d.MAC.String()
		out = append(out, deviceResult(mac, labels[mac], h.d.Address, ""))
		if len(out) > searchGroupLimit {
			break
		}
	}
	return out, nil
}

// hostMatches finds Local Hosts by Host Label or the reverse DNS names already known.
func (s searcher) hostMatches(ctx context.Context, needle string) searchGroup {
	ho := s.opts.Hosts
	if ho == nil || ho.Directory == nil {
		return searchGroup{}
	}
	var rs []searchResult
	for _, f := range ho.Directory.Find(ctx, needle) {
		detail := "Local Host"
		switch {
		case f.Name.Source == hosts.SourceLabel && f.Key.IsSingleIP():
			detail = f.Key.Addr().String() + " · Host Label"
		case f.Name.Source == hosts.SourceLabel:
			detail = "Host Label on " + f.Key.String()
		default:
			detail = f.Key.Addr().String() + " · Host Name from reverse DNS"
		}
		path := "/hosts/" + hosts.KeyString(f.Key)
		rs = append(rs, searchResult{Title: f.Name.Name, Detail: detail, Path: path})
		if len(rs) > searchGroupLimit {
			break
		}
	}
	return group(resultLocalHost, rs).cap(&searchMore{"Filter the Local Hosts page by “" + needle + "”", "/hosts?" + url.Values{"by": {"address"}, "q": {needle}}.Encode()})
}

func (s searcher) exporterMatches(needle string) searchGroup {
	var rs []searchResult
	for _, e := range CollectionStatus(s.opts.Collector, s.opts.Exporters).Exporters {
		if bestRank(needle, e.Name, e.Address) < 0 {
			continue
		}
		title, detail := e.Address, "Exporter"
		if e.Name != "" {
			title, detail = e.Name, e.Address+" · Exporter"
		}
		rs = append(rs, searchResult{Title: title, Detail: detail, Path: "/sources/exporters/" + url.PathEscape(e.Address)})
	}
	return group(resultExporter, rs).cap(&searchMore{"Show all Exporters", "/sources#exporters"})
}

func (s searcher) sourceMatches(needle string) searchGroup {
	if s.opts.Sources == nil {
		return searchGroup{}
	}
	titles := map[string]string{}
	for _, k := range s.opts.Sources.Kinds() {
		titles[k.Name] = k.Title
	}
	var rs []searchResult
	for _, src := range s.opts.Sources.List() {
		if bestRank(needle, src.Name, titles[src.Kind]) < 0 {
			continue
		}
		title := titles[src.Kind]
		if title == "" {
			title = src.Kind
		}
		rs = append(rs, searchResult{Title: src.Name, Detail: title + " · Data Source",
			Path: "/sources?" + url.Values{src.Kind: {src.ID}}.Encode() + "#kind-" + src.Kind})
	}
	return group(resultDataSource, rs).cap(&searchMore{"Show all Data Sources", "/sources"})
}
