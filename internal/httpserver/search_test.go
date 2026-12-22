package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/collector"
	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/geoip"
	"github.com/jkop-xyz/flowmon/internal/hosts"
)

// fakeSearchStore holds what the search box reads from the Flow Store: it is both the
// state (SearchStore) and the Flow Data (SearchData).
type fakeSearchStore struct {
	devices []flowstore.SearchableDevice
	used    map[string][]string // MACs by an address fragment
	seen    map[netip.Addr]flowdata.RemoteSighting
	domains []flowdata.DomainHit
	names   []flowdata.DNSNameHit
	asns    []flowdata.ASNHit
	hosts   []string // Local Hosts with traffic
	// onDNS, when set, sees each search of the names looked up in DNS.
	onDNS func(ctx context.Context, needle string)
}

func (f fakeSearchStore) SearchableDevices(context.Context) ([]flowstore.SearchableDevice, error) {
	return f.devices, nil
}
func (f fakeSearchStore) DevicesUsingAddressText(_ context.Context, text string) ([]string, error) {
	return f.used[text], nil
}
func (f fakeSearchStore) SeenRemote(_ context.Context, ip netip.Addr) (flowdata.RemoteSighting, bool, error) {
	s, ok := f.seen[ip]
	return s, ok, nil
}
func (f fakeSearchStore) SearchDomains(_ context.Context, needle string, limit int) ([]flowdata.DomainHit, error) {
	var out []flowdata.DomainHit
	for _, d := range f.domains {
		if strings.Contains(d.Domain, needle) && len(out) < limit {
			out = append(out, d)
		}
	}
	return out, nil
}
func (f fakeSearchStore) SearchDNSNames(ctx context.Context, needle string, _ time.Time, limit int) ([]flowdata.DNSNameHit, error) {
	if f.onDNS != nil {
		f.onDNS(ctx, needle)
	}
	var out []flowdata.DNSNameHit
	for _, n := range f.names {
		if strings.Contains(n.Name, needle) && len(out) < limit {
			out = append(out, n)
		}
	}
	return out, nil
}
func (f fakeSearchStore) SearchASNs(needle string, limit int) []flowdata.ASNHit {
	var out []flowdata.ASNHit
	for _, a := range f.asns {
		if strings.Contains(strings.ToLower(a.Name), needle) && len(out) < limit {
			out = append(out, a)
		}
	}
	return out
}

func (f fakeSearchStore) HostAddresses(_ context.Context, q flowdata.HostQuery) ([]string, error) {
	var out []string
	for _, h := range f.hosts {
		if q.Host.Contains(netip.MustParseAddr(h)) {
			out = append(out, h)
		}
	}
	return out, nil
}

func mustMAC(s string) flow.MAC {
	m, err := flow.ParseMAC(s)
	if err != nil {
		panic(err)
	}
	return m
}

func searchFor(t *testing.T, h http.Handler, q string) searchResponse {
	t.Helper()
	rec := get(t, h, "/api/search?q="+url.QueryEscape(q))
	if rec.Code != http.StatusOK {
		t.Fatalf("search %q: %d %s", q, rec.Code, rec.Body)
	}
	var resp searchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

// paths lists every result's path, in the order the UI shows them.
func (r searchResponse) paths() []string {
	var out []string
	for _, g := range r.Groups {
		for _, res := range g.Results {
			out = append(out, res.Path)
		}
	}
	return out
}

func (r searchResponse) group(kind string) *searchGroup {
	for i := range r.Groups {
		if r.Groups[i].Kind == kind {
			return &r.Groups[i]
		}
	}
	return nil
}

func equal(a, b []string) bool { return strings.Join(a, "\n") == strings.Join(b, "\n") }

func TestSearchRecognisesAddresses(t *testing.T) {
	store := fakeSearchStore{seen: map[netip.Addr]flowdata.RemoteSighting{
		netip.MustParseAddr("198.51.100.9"): {Country: "NL", ASN: 64500, ASNOrg: "Example Networks"},
		netip.MustParseAddr("192.168.88.7"): {Country: "ZZ"}, // a Local Network address once seen as a Remote IP
	}}
	h := New(Options{UI: builtUI, Search: store, SearchData: store, Devices: fakeDeviceStore{}, Remote: &RemoteOptions{Lookup: noGeoIP{}}})
	const phone = "3c:5a:b4:00:00:44"

	// A local IP opens its Device.
	got := searchFor(t, h, "192.168.88.20")
	if got.Kind != "ip" || !equal(got.paths(), []string{"/devices/" + phone}) {
		t.Errorf("local IP: %+v", got)
	}
	// ...and a local IP that was once a Peer also offers the Remote IP page, second.
	if got := searchFor(t, h, "192.168.88.7"); !equal(got.paths(), []string{"/devices/" + phone, "/remote/192.168.88.7"}) {
		t.Errorf("local IP seen as a Peer: %v", got.paths())
	}
	// Any other IP opens its Remote IP page, with its ASN Owner and country in the line.
	got = searchFor(t, h, "198.51.100.9")
	if !equal(got.paths(), []string{"/remote/198.51.100.9"}) || got.Groups[0].Results[0].Detail != "Example Networks · NL" {
		t.Errorf("remote IP: %+v", got)
	}
	if got := searchFor(t, h, "[2001:db8::5]:443"); !equal(got.paths(), []string{"/remote/2001:db8::5"}) {
		t.Errorf("IPv6 with a port: %v", got.paths())
	}
	if got := searchFor(t, h, "fd00::5"); !equal(got.paths(), []string{"/devices/" + phone}) {
		t.Errorf("ULA: %v", got.paths())
	}

	// Without a Device, a local IP opens its Local Host.
	h = New(Options{UI: builtUI, Search: store, SearchData: store})
	if got := searchFor(t, h, "192.168.88.20"); !equal(got.paths(), []string{"/hosts/192.168.88.20"}) {
		t.Errorf("local IP without a Device: %v", got.paths())
	}
}

type noGeoIP struct{}

func (noGeoIP) Lookup(netip.Addr) (info geoip.Info) { return }

func TestSearchRecognisesMACs(t *testing.T) {
	h := New(Options{UI: builtUI, Devices: fakeDeviceStore{}})
	for _, in := range []string{"3C:5A:B4:00:00:44", "3c-5a-b4-00-00-44", "3c5a.b400.0044", "3c5ab4000044", "3c:5a:b4:0:0:44"} {
		got := searchFor(t, h, in)
		if got.Kind != "mac" || !equal(got.paths(), []string{"/devices/3c:5a:b4:00:00:44"}) {
			t.Errorf("%s: %+v", in, got)
		}
	}
	// A MAC no Flow has used still opens its page, and says so.
	got := searchFor(t, h, "02:00:5e:00:00:01")
	if !equal(got.paths(), []string{"/devices/02:00:5e:00:00:01"}) || !strings.Contains(got.Groups[0].Results[0].Detail, "not seen") {
		t.Errorf("unknown MAC: %+v", got)
	}
}

func TestSearchNetworks(t *testing.T) {
	h := New(Options{UI: builtUI})
	for in, want := range map[string]string{
		"192.168.88.0/24":  "/flows?host=192.168.88.0%2F24",
		"192.168.88.77/24": "/flows?host=192.168.88.0%2F24",
		"198.51.100.0/24":  "/flows?remote=198.51.100.0%2F24",
		"fd00:1::/64":      "/flows?host=fd00%3A1%3A%3A%2F64",
		"2001:db8::/32":    "",
		"192.0.2.0/24":     "/flows?remote=192.0.2.0%2F24",
		"10.0.0.0/8":       "/flows?host=10.0.0.0%2F8",
	} {
		got := searchFor(t, h, in)
		if got.Kind != "cidr" {
			t.Errorf("%s: kind %q", in, got.Kind)
		}
		if p := got.paths(); (want == "" && len(p) != 0) || (want != "" && !equal(p, []string{want})) {
			t.Errorf("%s: %v, want %q", in, p, want)
		}
	}
}

func TestSearchText(t *testing.T) {
	ctx := context.Background()
	var holder appstore.Holder
	s, err := appstore.Open(ctx, appstore.Config{Driver: appstore.SQLite, Path: filepath.Join(t.TempDir(), "flowmon.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	holder.Set(s)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if err := s.SetDeviceLabel(ctx, "02:00:5e:00:00:0a", "Kitchen tablet", now); err != nil {
		t.Fatal(err)
	}
	dir := hosts.NewDirectory(func() hosts.LabelStore { return s }, nil)
	if _, err := dir.Create(ctx, hosts.LabelInput{Prefix: "192.168.88.40", Name: "Kitchen printer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := dir.Create(ctx, hosts.LabelInput{Prefix: "fd00:88::/64", Name: "Garage sensors"}); err != nil {
		t.Fatal(err)
	}

	var devices []flowstore.SearchableDevice
	for i, mac := range []string{"02:00:5e:00:00:0a", "02:00:5e:00:00:0b", "3c:5a:b4:00:00:44", "02:00:5e:00:00:0c"} {
		devices = append(devices, flowstore.SearchableDevice{MAC: mustMAC(mac), Address: netip.MustParseAddr("192.168.88.1" + string(rune('0'+i))), LastSeen: now.Add(-time.Duration(i) * time.Hour)})
	}
	store := fakeSearchStore{
		devices: devices,
		used:    map[string][]string{"88.99": {"02:00:5e:00:00:0c"}},
		domains: []flowdata.DomainHit{{Domain: "example.net"}, {Domain: "example.org"}},
		asns:    []flowdata.ASNHit{{ASN: 64500, Name: "Example Networks"}},
	}
	h := New(Options{
		UI: builtUI, Search: store, SearchData: store, AppStore: &holder, Hosts: &HostOptions{Directory: dir},
		Collector: fakeCollector{collector.Status{Exporters: []collector.ExporterStatus{{Address: "192.0.2.1", Name: "Example router"}}}},
		Sources: fakeSourceList{
			{Source: datasource.Source{ID: "d1", Kind: "adguard", Name: "Example DNS"}},
			{Source: datasource.Source{ID: "d2", Kind: "snmp", Name: "Core switch"}},
		},
	})

	got := searchFor(t, h, "kitchen")
	if got.Kind != "text" || !equal(got.paths(), []string{"/devices/02:00:5e:00:00:0a", "/hosts/192.168.88.40"}) {
		t.Errorf("names: %+v", got)
	}
	if d := got.group("device").Results[0]; d.Title != "Kitchen tablet" || !strings.HasPrefix(d.Detail, "02:00:5e:00:00:0a") {
		t.Errorf("a named Device: %+v", d)
	}
	if got := searchFor(t, h, "GARAGE"); !equal(got.paths(), []string{"/hosts/fd00:88::/64"}) {
		t.Errorf("a prefix label, any case: %v", got.paths())
	}

	// Exporters, Data Sources, Registrable Domains and ASN Owners. Devices come first.
	got = searchFor(t, h, "example")
	want := []string{"/dns/example.net", "/dns/example.org", "/flows?asn=64500", "/sources/exporters/192.0.2.1", "/sources?adguard=d1#kind-adguard"}
	if !equal(got.paths(), want) {
		t.Errorf("example: %v, want %v", got.paths(), want)
	}
	if got := searchFor(t, h, "core"); !equal(got.paths(), []string{"/sources?snmp=d2#kind-snmp"}) {
		t.Errorf("Data Source: %v", got.paths())
	}

	// A MAC piece in any notation, a vendor, and an address a Device used before.
	if got := searchFor(t, h, "5e-00-00-0c"); !equal(got.paths(), []string{"/devices/02:00:5e:00:00:0c"}) {
		t.Errorf("MAC piece: %v", got.paths())
	}
	if got := searchFor(t, h, "google"); !equal(got.paths(), []string{"/devices/3c:5a:b4:00:00:44"}) {
		t.Errorf("vendor: %v", got.paths())
	}
	if got := searchFor(t, h, "88.11"); !equal(got.paths(), []string{"/devices/02:00:5e:00:00:0b"}) {
		t.Errorf("address now: %v", got.paths())
	}
	if got := searchFor(t, h, "88.99"); !equal(got.paths(), []string{"/devices/02:00:5e:00:00:0c"}) {
		t.Errorf("address it used before: %v", got.paths())
	}

	// Nothing matches; the query is empty; the query is too long.
	if got := searchFor(t, h, "zzz-no-such-name"); len(got.Groups) != 0 {
		t.Errorf("no match: %+v", got)
	}
	if got := searchFor(t, h, "   "); len(got.Groups) != 0 {
		t.Errorf("empty: %+v", got)
	}
	if rec := get(t, h, "/api/search?q="+strings.Repeat("a", 129)); rec.Code != http.StatusBadRequest {
		t.Errorf("too long: %d", rec.Code)
	}
}

func TestSearchCapsEachGroupAndOffersTheList(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var store fakeSearchStore
	for i := 0; i < 8; i++ {
		store.devices = append(store.devices, flowstore.SearchableDevice{MAC: mustMAC("02:00:5e:00:01:0" + string(rune('0'+i))), LastSeen: now})
	}
	h := New(Options{UI: builtUI, Search: store, SearchData: store})
	g := searchFor(t, h, "02:00:5e").group("device")
	if g == nil || len(g.Results) != searchGroupLimit || g.More == nil || g.More.Path != "/hosts?q=02%3A00%3A5e" {
		t.Fatalf("a long group: %+v", g)
	}
	if g := searchFor(t, h, "02:00:5e:00:01:03").group("device"); g != nil && g.More != nil {
		t.Errorf("a short group offers the list: %+v", g)
	}
}

func TestSearchFindsDomainsInFlowsAndDNS(t *testing.T) {
	store := fakeSearchStore{
		domains: []flowdata.DomainHit{{Domain: "tv-smarttv.example"}, {Domain: "smarttv.example"}},
		names: []flowdata.DNSNameHit{
			{Name: "smarttv.example", Lookups: 3, Blocked: 2},
			{Name: "api.smarttv.example", Lookups: 1},
		},
	}
	h := New(Options{UI: builtUI, Search: store, SearchData: store})
	g := searchFor(t, h, "smarttv").group("domain")
	if g == nil {
		t.Fatal("no domain group")
	}
	// A name in both is one result; one that starts with the text comes first.
	var got []string
	for _, r := range g.Results {
		got = append(got, r.Path+" "+r.Detail)
	}
	want := []string{
		"/dns/smarttv.example Registrable Domain · 3 lookups this week, 2 blocked",
		"/dns/tv-smarttv.example Registrable Domain",
		"/dns/api.smarttv.example Name · 1 lookup this week",
	}
	if !equal(got, want) {
		t.Errorf("domains:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The group holds up to domainGroupLimit.
	for i := range 12 {
		store.names = append(store.names, flowdata.DNSNameHit{Name: fmt.Sprintf("n%d.smarttv.example", i), Lookups: 1})
	}
	h = New(Options{UI: builtUI, Search: store, SearchData: store})
	if g := searchFor(t, h, "smarttv").group("domain"); g == nil || len(g.Results) != domainGroupLimit {
		t.Errorf("a long group: %+v", g)
	}
}

func TestSearchSkipsDNSNamesForShortText(t *testing.T) {
	var searched []string
	store := fakeSearchStore{
		domains: []flowdata.DomainHit{{Domain: "tv.example"}},
		names:   []flowdata.DNSNameHit{{Name: "tv.example", Lookups: 3}},
		onDNS:   func(_ context.Context, needle string) { searched = append(searched, needle) },
	}
	h := New(Options{UI: builtUI, Search: store, SearchData: store})
	// Two characters: the DNS log isn't read, and the domains with traffic still answer.
	if g := searchFor(t, h, "tv").group("domain"); g == nil || len(g.Results) != 1 || g.Results[0].Detail != "Registrable Domain" {
		t.Errorf("domain group %+v", g)
	}
	if len(searched) != 0 {
		t.Errorf("searched the DNS log for %q", searched)
	}
	searchFor(t, h, "tv.")
	if !equal(searched, []string{"tv."}) {
		t.Errorf("three characters searched %q", searched)
	}
}

func TestSearchQueryStopsWithTheRequest(t *testing.T) {
	var queryErr error
	store := fakeSearchStore{onDNS: func(ctx context.Context, _ string) { queryErr = ctx.Err() }}
	h := New(Options{UI: builtUI, Search: store, SearchData: store})
	// The web aborts the search of the previous keystroke.
	rctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/search?q=smarttv", nil).WithContext(rctx))
	if queryErr != context.Canceled {
		t.Errorf("the DNS query's context: %v", queryErr)
	}
}

func TestSearchNeedsRead(t *testing.T) {
	_, rt := build(Options{UI: builtUI})
	for _, r := range rt.routes {
		if r.Pattern == "GET /api/search" && r.Permission != "read" {
			t.Errorf("search needs %q", r.Permission)
		}
	}
}

// hopsStore is a DeviceStore whose address was used by a router hop, an old MAC that was
// merged into a phone, and the phone itself.
type hopsStore struct {
	fakeDeviceStore
	used []flow.MAC
}

var (
	hopRouter = mustMAC("02:00:5e:00:00:01")
	hopOld    = mustMAC("02:00:5e:00:00:02")
)

func (h hopsStore) DevicesAt(_ context.Context, a netip.Addr) ([]flowstore.DeviceAddress, error) {
	var out []flowstore.DeviceAddress
	for _, m := range h.used {
		out = append(out, flowstore.DeviceAddress{MAC: m, Address: a})
	}
	return out, nil
}

func (hopsStore) IsRouterMAC(_ context.Context, m flow.MAC) (bool, error) { return m == hopRouter, nil }

func (hopsStore) RouterMACs(context.Context) ([]flowstore.RouterMAC, error) {
	return []flowstore.RouterMAC{{MAC: hopRouter}}, nil
}

func (hopsStore) DeviceMerges(context.Context) ([]flowstore.DeviceMerge, error) {
	return []flowstore.DeviceMerge{{MAC: hopOld, Into: testPhone, Reason: "auto"}}, nil
}

func TestSearchLocalIPSkipsRouterHopsAndOpensMergeTargets(t *testing.T) {
	const phone = "/devices/3c:5a:b4:00:00:44"
	for name, used := range map[string][]flow.MAC{
		"router, old MAC and phone": {hopRouter, hopOld, testPhone},
		"router and old MAC":        {hopRouter, hopOld},
		"only the router":           {hopRouter},
	} {
		h := New(Options{UI: builtUI, Devices: hopsStore{used: used}})
		got := searchFor(t, h, "192.168.88.20").paths()
		want := []string{phone}
		if name == "only the router" {
			// No Device: the Local Host is offered instead of the router hop.
			want = []string{"/hosts/192.168.88.20"}
		}
		if !equal(got, want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	// Typing the old MAC opens the Device it counts as.
	h := New(Options{UI: builtUI, Devices: hopsStore{}})
	if got := searchFor(t, h, hopOld.String()).paths(); !equal(got, []string{phone}) {
		t.Errorf("a merged MAC: %v", got)
	}
}

func TestSearchCapsDevicesOfOneAddress(t *testing.T) {
	var used []flow.MAC
	for i := 0; i < 9; i++ {
		used = append(used, mustMAC("02:00:5e:00:02:0"+string(rune('0'+i))))
	}
	h := New(Options{UI: builtUI, Devices: hopsStore{used: used}})
	if got := searchFor(t, h, "192.168.88.20").paths(); len(got) != searchGroupLimit {
		t.Errorf("%d results, want %d", len(got), searchGroupLimit)
	}
}

// An address offers what the pages show at it and at the addresses that start with it, and
// no Local Host that has had no traffic when others match.
func TestSearchAddressOffersTheAddressesThatStartWithIt(t *testing.T) {
	store := fakeSearchStore{
		devices: []flowstore.SearchableDevice{{MAC: mustMAC("3c:5a:b4:00:00:50"), Address: netip.MustParseAddr("192.168.88.50")}},
		hosts:   []string{"192.168.88.6", "192.168.88.52", "192.168.88.51", "192.168.88.50"},
	}
	h := New(Options{UI: builtUI, Search: store, SearchData: store})
	got := searchFor(t, h, "192.168.88.5")
	if want := []string{"/devices/3c:5a:b4:00:00:50", "/hosts/192.168.88.51", "/hosts/192.168.88.52"}; !equal(got.paths(), want) {
		t.Errorf("192.168.88.5 offers %v, want %v", got.paths(), want)
	}
	if got := searchFor(t, h, "192.168.88.6"); !equal(got.paths(), []string{"/hosts/192.168.88.6"}) || got.Groups[0].Results[0].Detail != "Local Host" {
		t.Errorf("a Local Host with traffic: %+v", got)
	}
	got = searchFor(t, h, "192.168.88.9")
	if !equal(got.paths(), []string{"/hosts/192.168.88.9"}) || !strings.Contains(got.Groups[0].Results[0].Detail, "no traffic") {
		t.Errorf("an address with nothing at it: %+v", got)
	}
}

// A Device at an address that only starts with the searched one doesn't hide the Local Host
// at the searched address itself.
func TestSearchAddressKeepsItsOwnLocalHostBesideNearDevices(t *testing.T) {
	store := fakeSearchStore{
		devices: []flowstore.SearchableDevice{{MAC: mustMAC("3c:5a:b4:00:00:50"), Address: netip.MustParseAddr("192.168.88.50")}},
		hosts:   []string{"192.168.88.5", "192.168.88.50"},
	}
	h := New(Options{UI: builtUI, Search: store, SearchData: store})
	if got := searchFor(t, h, "192.168.88.5").paths(); !slices.Contains(got, "/hosts/192.168.88.5") {
		t.Errorf("192.168.88.5 offers %v, want its own Local Host among them", got)
	}
}

// A Device the pages call by its vendor's guess, "Google device", is found by that name.
func TestSearchFindsTheNameGuessedFromTheVendor(t *testing.T) {
	store := fakeSearchStore{devices: []flowstore.SearchableDevice{{MAC: mustMAC("3c:5a:b4:00:00:44"), Address: netip.MustParseAddr("192.168.88.20")}}}
	h := New(Options{UI: builtUI, Search: store, SearchData: store})
	if got := searchFor(t, h, "Google device"); !equal(got.paths(), []string{"/devices/3c:5a:b4:00:00:44"}) {
		t.Errorf("Google device: %v", got.paths())
	}
}
