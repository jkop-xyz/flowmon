package httpserver

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

type fakeDomains struct{ got flowdata.DomainQuery }

func (f *fakeDomains) TopDomains(_ context.Context, q flowdata.DomainQuery) (flowdata.DomainResult, error) {
	f.got = q
	return flowdata.DomainResult{Items: []flowdata.DomainItem{{Registrable: "bbc.co.uk", TotalBytes: 10}}}, nil
}

func (f *fakeDomains) HostAddresses(context.Context, flowdata.HostQuery) ([]string, error) {
	return []string{"192.168.88.44", "192.168.88.77"}, nil
}

func (f *fakeDomains) DNSSummary(_ context.Context, q flowdata.DNSFilter) (flowdata.DNSSummary, error) {
	return flowdata.DNSSummary{Queries: 7, TopNames: []flowdata.DNSName{{Name: q.Domain}}}, nil
}

func (f *fakeDomains) DNSServers(context.Context, []string, time.Time, time.Time) ([]flowdata.DNSServer, error) {
	return []flowdata.DNSServer{{Server: "192.168.88.2", Port: 53}, {Server: "192.168.88.1", Port: 53}, {Server: "8.8.8.8", Port: 853}}, nil
}

func (f *fakeDomains) RemoteNames(_ context.Context, ip netip.Addr, _, _ time.Time, _ int) ([]flowdata.RemoteName, error) {
	return []flowdata.RemoteName{{Name: "www.bbc.co.uk", Lookups: 3}}, nil
}

func TestDomainEndpoints(t *testing.T) {
	fd := &fakeDomains{}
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
