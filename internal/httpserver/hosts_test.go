package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/hosts"
)

type fakeHosts struct {
	fakeRemote
	hq    flowdata.HostQuery
	pq    flowdata.PeersQuery
	peers flowdata.PeersResult
	local []flowdata.HostItem
}

func (f *fakeHosts) HostPeers(_ context.Context, q flowdata.PeersQuery) (flowdata.PeersResult, error) {
	f.pq = q
	return f.peers, nil
}

func (f *fakeHosts) HostDetail(_ context.Context, q flowdata.HostQuery) (flowdata.HostSummary, error) {
	f.hq = q
	return flowdata.HostSummary{ReceivedBytes: 7, LocalPeers: f.local}, nil
}

func (f *fakeHosts) HostTraffic(_ context.Context, q flowdata.HostQuery) (flowdata.HostTrafficResult, error) {
	f.hq = q
	return flowdata.HostTrafficResult{Points: []flowdata.HostPoint{}}, nil
}

func (f *fakeHosts) HostAddresses(_ context.Context, q flowdata.HostQuery) ([]string, error) {
	f.hq = q
	if q.Device != nil {
		return q.Device.Addresses, nil
	}
	return []string{"2001:db8::a", "2001:db8::b"}, nil
}

func TestHostEndpoints(t *testing.T) {
	ctx := context.Background()
	store, err := appstore.Open(ctx, appstore.Config{Driver: appstore.SQLite, Path: filepath.Join(t.TempDir(), "app.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var current hosts.LabelStore
	dir := hosts.NewDirectory(func() hosts.LabelStore { return current }, fakeNames{})
	f := &fakeHosts{}
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	h := New(Options{UI: builtUI, Hosts: &HostOptions{Store: f, Directory: dir}, Now: func() time.Time { return now }})
	c := &client{t: t, h: h}

	if rec := c.do("POST", "/api/host-labels", `{"prefix":"10.0.0.1","name":"Desk"}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without an App Store: %d %s", rec.Code, rec.Body.String())
	}
	current = store
	rec := c.do("POST", "/api/host-labels", `{"prefix":"2001:db8::17/64","name":"Phone"}`)
	var phone struct{ ID, Prefix, Name string }
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &phone) != nil || phone.Prefix != "2001:db8::/64" {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	if rec := c.do("POST", "/api/host-labels", `{"prefix":"10.0.0.1","name":"Desk"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create desk: %d %s", rec.Code, rec.Body.String())
	}
	for body, code := range map[string]int{
		`{"prefix":"2001:db8::/64","name":"Again"}`: http.StatusConflict,
		`{"prefix":"10.0.0.2","name":""}`:           http.StatusBadRequest,
		`{"prefix":"nope","name":"x"}`:              http.StatusBadRequest,
		`{"prefix":"10.0.0.2"}x`:                    http.StatusBadRequest,
	} {
		if rec := c.do("POST", "/api/host-labels", body); rec.Code != code {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	if rec := c.do("PUT", "/api/host-labels/"+phone.ID, `{"prefix":"2001:db8::/64","name":"Pixel"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"Pixel"`) {
		t.Errorf("update: %d %s", rec.Code, rec.Body.String())
	}
	if rec := c.do("PUT", "/api/host-labels/missing", `{"prefix":"10.0.0.9","name":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("update missing: %d", rec.Code)
	}
	rec = get(t, h, "/api/host-labels")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"prefix":"10.0.0.1","name":"Desk"`) {
		t.Errorf("list: %d %s", rec.Code, rec.Body.String())
	}

	rec = get(t, h, "/api/host-names?host=10.0.0.1&host=2001:db8::99&host=2001:db8::/64&host=10.0.0.7")
	var names struct{ Names map[string]hosts.Name }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &names) != nil {
		t.Fatalf("names: %d %s", rec.Code, rec.Body.String())
	}
	if n := names.Names["10.0.0.1"]; n.Name != "Desk" || n.Source != "label" {
		t.Errorf("desk: %+v", n)
	}
	if n := names.Names["2001:db8::99"]; n.Name != "Pixel" || n.Label == nil || n.Label.Prefix != "2001:db8::/64" {
		t.Errorf("address in a labelled prefix: %+v", n)
	}
	if n := names.Names["10.0.0.7"]; n.Name != "host.10.0.0.7" || n.Source != "dns" {
		t.Errorf("reverse DNS: %+v", n)
	}
	rec = get(t, h, "/api/host-names?host=example.com&host=10.0.0.1")
	names.Names = nil
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &names) != nil {
		t.Fatalf("a bad host blanked the batch: %d %s", rec.Code, rec.Body.String())
	}
	if _, bad := names.Names["example.com"]; bad || names.Names["10.0.0.1"].Name != "Desk" {
		t.Errorf("bad host is left out, the rest stays: %+v", names.Names)
	}

	rec = get(t, h, "/api/local-hosts/summary?host=2001:db8::/64&from=2026-11-18T10:00:00Z")
	if rec.Code != http.StatusOK || f.hq.Host != netip.MustParsePrefix("2001:db8::/64") || f.hq.From.Hour() != 10 ||
		len(f.hq.HostGroups) != 2 || !strings.Contains(rec.Body.String(), `"receivedBytes":7`) {
		t.Errorf("summary: %d %s %+v", rec.Code, rec.Body.String(), f.hq)
	}
	if rec := get(t, h, "/api/local-hosts/traffic?host=10.0.0.1"); rec.Code != http.StatusOK || f.hq.Host != netip.MustParsePrefix("10.0.0.1/32") {
		t.Errorf("traffic: %d %s", rec.Code, rec.Body.String())
	}
	rec = get(t, h, "/api/local-hosts/remote-ips?host=2001:db8::/64&limit=5&sort=flows")
	if rec.Code != http.StatusOK || len(f.q.LocalHosts) != 2 || f.q.Limit != 5 || f.q.Sort != flowdata.RemoteSortFlows {
		t.Errorf("remote IPs: %d %s %+v", rec.Code, rec.Body.String(), f.q)
	}
	for _, path := range []string{"/api/local-hosts/summary", "/api/local-hosts/summary?host=x", "/api/local-hosts/remote-ips?host=10.0.0.1&limit=0"} {
		if rec := get(t, h, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}

	if rec := c.do("DELETE", "/api/host-labels/"+phone.ID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d", rec.Code)
	}
	if rec := c.do("DELETE", "/api/host-labels/"+phone.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete twice: %d", rec.Code)
	}
	if rec := get(t, New(Options{UI: builtUI}), "/api/host-labels"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without hosts: %d", rec.Code)
	}
}

func TestHostPeersEndpoint(t *testing.T) {
	f := &fakeHosts{peers: flowdata.PeersResult{Exact: true, Items: []flowdata.PeerRow{
		{Peer: "8.8.8.8", Kind: flowdata.PeerKindRemote, Protocol: 6, ServicePort: 443, Country: "US", TotalBytes: 5},
	}}}
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	h := New(Options{UI: builtUI, Hosts: &HostOptions{Store: f}, DeviceData: fakeDeviceStore{}, Now: func() time.Time { return now }})
	type answer struct {
		Result struct {
			Exact     bool
			Reason    string
			Truncated bool
			Items     []flowdata.PeerRow
			Source    flowdata.Source
			From, To  time.Time
		}
		SharedAddresses []flowdata.SharedAddress
	}
	read := func(path string) answer {
		t.Helper()
		rec := get(t, h, path)
		var a answer
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &a) != nil {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
		return a
	}

	// Within a day, the engine answers from raw Flows: exact, with the service.
	a := read("/api/local-hosts/peers?host=2001:db8::a&from=2026-11-18T10:00:00Z")
	if !a.Result.Exact || len(a.Result.Items) != 1 || a.Result.Items[0].ServicePort != 443 || len(f.pq.LocalHosts) != 2 || f.pq.Device != nil {
		t.Errorf("host: %+v %+v", a, f.pq)
	}
	// A Device is asked for by the traffic that counts as the Device's, with no addresses.
	a = read("/api/local-hosts/peers?host=device:AA:BB:CC:DD:EE:FF")
	if f.pq.Device == nil || !slices.Equal(f.pq.Device.MACs, []string{"aa:bb:cc:dd:ee:ff"}) || !slices.Equal(f.pq.Device.Sole, []string{"192.168.88.45"}) || f.pq.LocalHosts != nil {
		t.Errorf("device: %+v", f.pq)
	}
	if a.SharedAddresses != nil {
		t.Errorf("an exact answer says it counts another Device's traffic: %+v", a.SharedAddresses)
	}

	// Longer than a day the engine can't, and the lists answer: no service, not exact,
	// the Remote IPs and Local Peers together by bytes.
	f.peers = flowdata.PeersResult{Reason: flowdata.ReasonRange}
	f.local = []flowdata.HostItem{{Host: "192.168.1.20", TotalBytes: 50}, {Host: "192.168.1.0/30", Addresses: 2, TotalBytes: 1}}
	a = read("/api/local-hosts/peers?host=2001:db8::a&from=2026-11-01T10:00:00Z")
	if a.Result.Exact || a.Result.Reason != "range" || len(a.Result.Items) != 3 {
		t.Fatalf("fallback: %+v", a)
	}
	var got []string
	for _, it := range a.Result.Items {
		if it.ServicePort != 0 {
			t.Errorf("a list row has a service: %+v", it)
		}
		got = append(got, string(it.Kind)+" "+it.Peer)
	}
	if strings.Join(got, ",") != "local 192.168.1.20,remote 8.8.8.8,local 192.168.1.0/30" {
		t.Errorf("fallback order: %v", got)
	}
	// The lists count whole hours, so the Local Peers beside them are read over the same time.
	a = read("/api/local-hosts/peers?host=2001:db8::a&from=2026-11-01T10:55:00Z&to=2026-11-01T11:05:00Z")
	from, to := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	if a.Result.Source != flowdata.SourceHour || !a.Result.From.Equal(from) || !a.Result.To.Equal(to) {
		t.Errorf("fallback over ten minutes says %s from %s to %s", a.Result.Source, a.Result.From, a.Result.To)
	}
	if !f.hq.From.Equal(from) || !f.hq.To.Equal(to) {
		t.Errorf("Local Peers read from %s to %s", f.hq.From, f.hq.To)
	}
	// The lists know no MAC: a Device's are those of its addresses, and the answer says which
	// of them another Device had too.
	shared := []flowdata.SharedAddress{{Address: "192.168.88.44", Devices: []string{"3c:5a:b4:00:00:99"}}}
	for _, path := range []string{"peers", "remote-ips"} {
		a = read("/api/local-hosts/" + path + "?host=device:aa:bb:cc:dd:ee:ff&from=2026-11-01T10:00:00Z")
		if !reflect.DeepEqual(a.SharedAddresses, shared) {
			t.Errorf("%s of a Device: shared addresses %+v", path, a.SharedAddresses)
		}
	}
	for _, path := range []string{"/api/local-hosts/peers", "/api/local-hosts/peers?host=x"} {
		if rec := get(t, h, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	if rec := get(t, New(Options{UI: builtUI}), "/api/local-hosts/peers?host=10.0.0.1"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without a Flow Store: %d", rec.Code)
	}
}
