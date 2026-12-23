package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

type fakeDomains struct {
	got   flowdata.DomainQuery
	hosts []string            // what HostAddresses answers
	sent  map[string][]string // the DNS servers each address sent to
}

func (f *fakeDomains) TopDomains(_ context.Context, q flowdata.DomainQuery) (flowdata.DomainResult, error) {
	f.got = q
	return flowdata.DomainResult{Items: []flowdata.DomainItem{{Registrable: "bbc.co.uk", TotalBytes: 10}}}, nil
}

func (f *fakeDomains) HostAddresses(context.Context, flowdata.HostQuery) ([]string, error) {
	return f.hosts, nil
}

func (f *fakeDomains) DNSSummary(_ context.Context, q flowdata.DNSFilter) (flowdata.DNSSummary, error) {
	return flowdata.DNSSummary{Queries: 7, TopNames: []flowdata.DNSName{{Name: q.Domain}}}, nil
}

func (f *fakeDomains) DNSServers(_ context.Context, addrs []string, _, _ time.Time) ([]flowdata.DNSServer, error) {
	var out []flowdata.DNSServer
	for _, a := range addrs {
		for _, s := range f.sent[a] {
			if !slices.ContainsFunc(out, func(o flowdata.DNSServer) bool { return o.Server == s }) {
				out = append(out, flowdata.DNSServer{Server: s, Port: 53})
			}
		}
	}
	return out, nil
}

func (f *fakeDomains) RemoteNames(_ context.Context, ip netip.Addr, _, _ time.Time, _ int) ([]flowdata.RemoteName, error) {
	return []flowdata.RemoteName{{Name: "www.bbc.co.uk", Lookups: 3}}, nil
}

func TestDomainEndpoints(t *testing.T) {
	fd := &fakeDomains{hosts: []string{"192.168.88.44", "192.168.88.77"}, sent: map[string][]string{"192.168.88.44": {"192.168.88.2", "192.168.88.1", "8.8.8.8"}}}
	settled := true
	h := New(Options{UI: builtUI, Domains: &DomainOptions{Store: fd, DNSSources: func() int { return 2 },
		DNSServerAddrs: func() (map[netip.Addr]bool, bool) {
			return map[netip.Addr]bool{netip.MustParseAddr("192.168.88.2"): true}, settled
		},
		IsExporter: func(a netip.Addr) bool { return a == netip.MustParseAddr("192.168.88.1") }}})
	rec := get(t, h, "/api/domains?preset=1h&host=192.168.88.44&limit=5")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"registrable":"bbc.co.uk"`) || !strings.Contains(rec.Body.String(), `"dnsSources":2`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if fd.got.Limit != 5 || len(fd.got.LocalHosts) != 2 {
		t.Errorf("query %+v; want the host's addresses and the limit", fd.got)
	}
	if rec := get(t, h, "/api/domains?preset=1h"); rec.Code != http.StatusOK || fd.got.LocalHosts != nil {
		t.Errorf("without a host: %d, hosts %v", rec.Code, fd.got.LocalHosts)
	}
	for _, bad := range []string{"/api/domains?preset=1h&limit=0", "/api/domains?preset=1h&host=nope", "/api/remote-ips/nope/names"} {
		if rec := get(t, h, bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	if rec := get(t, h, "/api/dns?preset=1h&domain=WWW.BBC.co.uk."); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"www.bbc.co.uk"`) {
		t.Errorf("dns for a domain: %d %s", rec.Code, rec.Body)
	}
	rec = get(t, h, "/api/dns-servers?preset=1h&host=device:3c:5a:b4:00:00:44")
	for _, want := range []string{`"server":"192.168.88.2"`, `"kind":"source"`, `"kind":"exporter"`, `"server":"8.8.8.8"`, `"kind":"other"`, `"dnsSources":1`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("dns servers lack %s: %s", want, rec.Body)
		}
	}
	// While a source's address is unknown, the page can't say that a server isn't one.
	settled = false
	if body := get(t, h, "/api/dns-servers?preset=1h&host=device:3c:5a:b4:00:00:44").Body.String(); !strings.Contains(body, `"dnsSources":0`) || !strings.Contains(body, `"kind":"source"`) {
		t.Errorf("dns servers while a source is unresolved: %s", body)
	}
	if rec := get(t, h, "/api/remote-ips/151.101.0.81/names"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"www.bbc.co.uk"`) {
		t.Errorf("names: %d %s", rec.Code, rec.Body)
	}
}

// The Device page warns of the DNS that the bypass Rule reports, and of no other.
func TestDNSServersMarksWhatTheBypassRuleReports(t *testing.T) {
	const source, exporter, phone, other = "192.168.88.2", "192.168.88.1", "192.168.88.44", "198.51.100.53"
	fd := &fakeDomains{sent: map[string][]string{source: {other, exporter}, exporter: {other, source}, phone: {other, source, exporter}}}
	settled := true
	h := New(Options{UI: builtUI, Domains: &DomainOptions{Store: fd,
		DNSServerAddrs: func() (map[netip.Addr]bool, bool) {
			return map[netip.Addr]bool{netip.MustParseAddr(source): true}, settled
		},
		IsExporter: func(a netip.Addr) bool { return a == netip.MustParseAddr(exporter) }}})
	bypassed := func(hosts ...string) []string {
		t.Helper()
		fd.hosts = hosts
		var body struct {
			Servers []struct {
				Server string
				Bypass bool
			}
		}
		if err := json.Unmarshal(get(t, h, "/api/dns-servers?preset=1h&host=device:3c:5a:b4:00:00:44").Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range body.Servers {
			if s.Bypass {
				out = append(out, s.Server)
			}
		}
		if len(hosts) > 0 && len(body.Servers) < 2 {
			t.Errorf("%v: servers %+v, want all of them listed", hosts, body.Servers)
		}
		return out
	}
	for name, tc := range map[string]struct{ hosts, want []string }{
		"a host":                       {[]string{phone}, []string{other}},
		"AdGuard Home's own box":       {[]string{source}, nil},
		"an Exporter":                  {[]string{exporter}, nil},
		"AdGuard Home's box and more":  {[]string{source, phone}, []string{other}},
		"a Device without any address": {nil, nil},
	} {
		if got := bypassed(tc.hosts...); !slices.Equal(got, tc.want) {
			t.Errorf("%s: bypasses to %v, want %v", name, got, tc.want)
		}
	}
	settled = false
	if got := bypassed(phone); got != nil {
		t.Errorf("bypasses to %v while an address may be missing, want none", got)
	}
}
