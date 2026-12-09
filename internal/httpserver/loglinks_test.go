package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// logDevices is a Flow Store with two Devices: a mail server and a Podman host, each at
// one address, the Podman host with a second address on another MAC merged into it.
type logDevices struct{ fakeDeviceStore }

var (
	macMail, _   = flow.ParseMAC("02:00:5e:00:00:20")
	macPod, _    = flow.ParseMAC("02:00:5e:00:00:30")
	macPodOld, _ = flow.ParseMAC("02:00:5e:00:00:31")
	macRouter, _ = flow.ParseMAC("02:00:5e:00:00:01")
)

func (logDevices) addrs() map[flow.MAC][]string {
	return map[flow.MAC][]string{macMail: {"192.168.88.20"}, macPod: {"192.168.88.30"}, macPodOld: {"192.168.88.31"}, macRouter: {"192.168.88.1"}}
}

func (d logDevices) DevicesAt(_ context.Context, a netip.Addr) ([]flowstore.DeviceAddress, error) {
	var out []flowstore.DeviceAddress
	for m, as := range d.addrs() {
		if slices.Contains(as, a.String()) {
			out = append(out, flowstore.DeviceAddress{MAC: m, Address: a})
		}
	}
	return out, nil
}

func (d logDevices) DeviceAddressesOf(_ context.Context, m flow.MAC) ([]flowstore.DeviceAddress, error) {
	var out []flowstore.DeviceAddress
	for _, mm := range []flow.MAC{m, macPodOld} {
		if mm == macPodOld && m != macPod {
			continue
		}
		for _, a := range d.addrs()[mm] {
			out = append(out, flowstore.DeviceAddress{MAC: mm, Address: netip.MustParseAddr(a)})
		}
	}
	return out, nil
}

func (logDevices) IsRouterMAC(_ context.Context, m flow.MAC) (bool, error) {
	return m == macRouter, nil
}

func (logDevices) DeviceMerges(context.Context) ([]flowstore.DeviceMerge, error) {
	return []flowstore.DeviceMerge{{MAC: macPodOld, Into: macPod, Reason: "manual"}}, nil
}

func newLinkServer(t *testing.T) *logServer {
	t.Helper()
	s := newLogServer(t, LogSearchLimits{}, func(o *Options) { o.Devices = logDevices{} })
	if err := s.holder.Get().SetDeviceLabel(context.Background(), macMail.String(), "Mail server", s.now); err != nil {
		t.Fatal(err)
	}
	at := func(d time.Duration) time.Time { return s.now.Add(d) }
	s.append(
		logstore.LogLine{Time: at(-4 * time.Minute), Source: "ds-otlp", Sender: "192.168.88.20", Host: "stalwart1", App: "stalwart", Severity: logstore.Warning, Message: "auth.failed", Fields: map[string]string{"remoteIp": "198.51.100.7"}},
		logstore.LogLine{Time: at(-3 * time.Minute), Source: "ds-otlp", Sender: "192.168.88.20", Host: "stalwart1", App: "stalwart", Severity: logstore.Warning, Message: "auth.failed", Fields: map[string]string{"remoteIp": "198.51.100.7"}},
		logstore.LogLine{Time: at(-2 * time.Minute), Source: "ds-otlp", Sender: "192.168.88.20", Host: "stalwart1", App: "stalwart", Severity: logstore.Info, Message: "smtp ok", Fields: map[string]string{"remoteIp": "198.51.100.70"}},
		// A quadlet host, and a line from an address the Flow Store has not seen with a host named like a Device.
		logstore.LogLine{Time: at(-time.Minute), Source: "ds-journal", Sender: "192.168.88.31", Host: "pod1", App: "caddy", Unit: "caddy.service", Message: "upstream 198.51.100.7 timed out"},
		logstore.LogLine{Time: at(-50 * time.Second), Source: "ds-syslog", Sender: "192.0.2.50", Host: "MAIL SERVER", App: "relay", Message: "forwarded"},
		logstore.LogLine{Time: at(-40 * time.Second), Source: "ds-journal", Sender: "192.168.88.1", Host: "gw", App: "sshd", Message: "from a router hop"},
		// Flowmon's own line sits at a Device's address and names the same IP.
		logstore.LogLine{Time: at(-30 * time.Second), Source: logstore.FlowmonSource, Sender: "192.168.88.20", Host: "flowmon", App: "http", Message: "login failed from 198.51.100.7", Fields: map[string]string{"remoteIp": "198.51.100.7"}},
	)
	return s
}

func (s *logServer) get(c *client, path string, into any) int {
	s.t.Helper()
	w := c.do("GET", path, "")
	if w.Code == http.StatusOK && into != nil {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			s.t.Fatalf("%s: %v", w.Body.String(), err)
		}
	}
	return w.Code
}

func TestLogLinesCarryTheirDeviceAndAddresses(t *testing.T) {
	s := newLinkServer(t)
	_, got := s.search(s.operator, "")
	byMsg := map[string]logLineJSON{}
	for _, l := range got.Lines {
		byMsg[l.Message+"|"+l.Host] = l
	}
	for name, want := range map[string]string{
		"auth.failed|stalwart1":                macMail.String(),
		"upstream 198.51.100.7 timed out|pod1": macPod.String(),  // a merged MAC counts as its Device
		"forwarded|MAIL SERVER":                macMail.String(), // no address match: its host is the Device's name
		"from a router hop|gw":                 "",               // a router hop is never a Device
	} {
		l, ok := byMsg[name]
		switch {
		case !ok:
			t.Errorf("%s: no line", name)
		case want == "" && l.Device != nil:
			t.Errorf("%s: Device %+v, want none", name, l.Device)
		case want != "" && (l.Device == nil || l.Device.MAC != want):
			t.Errorf("%s: Device %+v, want %s", name, l.Device, want)
		}
	}
	if d := byMsg["auth.failed|stalwart1"].Device; d == nil || d.Label != "Mail server" {
		t.Errorf("the Device's name is missing: %+v", d)
	}
	ips := byMsg["auth.failed|stalwart1"].IPs
	want := []logIPJSON{{Field: "sender", Address: "192.168.88.20", Local: true}, {Field: "remoteIp", Address: "198.51.100.7"}}
	if !slices.Equal(ips, want) {
		t.Errorf("addresses = %+v, want %+v", ips, want)
	}
}

func TestLogFiltersByDeviceAddressAndMention(t *testing.T) {
	s := newLinkServer(t)
	for name, tc := range map[string]struct {
		query string
		want  []string
	}{
		"device":                  {"device=" + macMail.String(), []string{"forwarded", "smtp ok", "auth.failed", "auth.failed"}},
		"device by upper-case":    {"device=02:00:5E:00:00:20", []string{"forwarded", "smtp ok", "auth.failed", "auth.failed"}},
		"device with merged MAC":  {"device=" + macPod.String(), []string{"upstream 198.51.100.7 timed out"}},
		"address widens":          {"address=192.168.88.31", []string{"upstream 198.51.100.7 timed out"}},
		"address, no Device":      {"address=192.0.2.50", []string{"forwarded"}},
		"mention a field":         {"mention=198.51.100.7", []string{"upstream 198.51.100.7 timed out", "auth.failed", "auth.failed"}},
		"mention is whole":        {"mention=198.51.100.70", []string{"smtp ok"}},
		"mention the sender":      {"mention=192.168.88.31", []string{"upstream 198.51.100.7 timed out"}},
		"mention with a device":   {"mention=198.51.100.7&device=" + macMail.String(), []string{"auth.failed", "auth.failed"}},
		"mention at a time":       {"mention=198.51.100.7&from=" + url.QueryEscape(s.now.Add(-210*time.Second).Format(time.RFC3339)) + "&to=" + url.QueryEscape(s.now.Add(-150*time.Second).Format(time.RFC3339)), []string{"auth.failed"}},
		"an address with no line": {"mention=198.51.100.99", nil},
	} {
		code, got := s.search(s.operator, tc.query)
		if code != http.StatusOK || (len(got.Lines)+len(tc.want) > 0 && !slices.Equal(messages(got.Lines), tc.want)) {
			t.Errorf("%s: %d %v, want %v", name, code, messages(got.Lines), tc.want)
		}
	}
	for name, query := range map[string]string{
		"device not a MAC":      "device=nope",
		"device zero":           "device=00:00:00:00:00:00",
		"address not an IP":     "address=mail",
		"mention not an IP":     "mention=mail.example",
		"mention with a prefix": "mention=198.51.100.0/24",
	} {
		for _, path := range []string{"/api/logs?", "/api/logs/facets?", "/api/logs/count?"} {
			if code := s.operator.do("GET", path+query, "").Code; code != http.StatusBadRequest {
				t.Errorf("%s %s: %d, want 400", name, path, code)
			}
		}
	}
}

func TestLogLinksNeverShowFlowmonLinesToAnyoneWithoutSystemLogs(t *testing.T) {
	s := newLinkServer(t)
	// The Flowmon line is at the mail server's address and names the address in a field.
	for _, q := range []string{"device=" + macMail.String(), "address=192.168.88.20", "mention=198.51.100.7", "source=flowmon&mention=198.51.100.7"} {
		var op, admin logSearchJSON
		s.get(s.operator, "/api/logs?"+q, &op)
		s.get(s.admin, "/api/logs?"+q, &admin)
		for _, l := range op.Lines {
			if l.Source == logstore.FlowmonSource {
				t.Errorf("%s: the Operator sees a Flowmon line: %+v", q, l)
			}
		}
		if !slices.ContainsFunc(admin.Lines, func(l logLineJSON) bool { return l.Source == logstore.FlowmonSource }) && q != "source=flowmon&mention=198.51.100.7" && q != "device="+macMail.String() {
			t.Errorf("%s: the Admin should see the Flowmon line", q)
		}
		var cOp, cAdmin logCountJSON
		s.get(s.operator, "/api/logs/count?"+q, &cOp)
		s.get(s.admin, "/api/logs/count?"+q, &cAdmin)
		if cOp.Count != int64(len(op.Lines)) {
			t.Errorf("%s: the Operator's count is %d for %d lines", q, cOp.Count, len(op.Lines))
		}
		if cAdmin.Count != int64(len(admin.Lines)) {
			t.Errorf("%s: the Admin's count is %d for %d lines", q, cAdmin.Count, len(admin.Lines))
		}
	}
	// Flowmon's own lines carry no Device and no addresses even for the Admin.
	var admin logSearchJSON
	s.get(s.admin, "/api/logs?source=flowmon", &admin)
	if len(admin.Lines) != 1 || admin.Lines[0].Device != nil || admin.Lines[0].IPs != nil {
		t.Errorf("Flowmon line = %+v", admin.Lines)
	}
	// The tail and the Session of a line the Operator can't see stay closed too.
	var f logFacetsJSON
	s.get(s.operator, "/api/logs/facets?mention=198.51.100.7", &f)
	for _, src := range f.Sources {
		if src.Value == logstore.FlowmonSource {
			t.Errorf("facets list the Flowmon source for the Operator: %+v", f.Sources)
		}
	}
}

func TestLogLinksNeedLogsRead(t *testing.T) {
	s := newLinkServer(t)
	for _, path := range []string{
		"/api/logs/count?mention=198.51.100.7",
		"/api/logs?device=" + macMail.String(),
		"/api/logs?address=192.168.88.20",
		"/api/logs/facets?mention=198.51.100.7",
		"/api/logs/tail?mention=198.51.100.7",
	} {
		if code := s.viewer.do("GET", path, "").Code; code != http.StatusForbidden {
			t.Errorf("viewer %s: %d, want 403", path, code)
		}
		if code := (&client{t: t, h: s.h}).do("GET", path, "").Code; code != http.StatusUnauthorized {
			t.Errorf("signed out %s: %d, want 401", path, code)
		}
	}
	var n logCountJSON
	if code := s.get(s.operator, "/api/logs/count?mention=198.51.100.7", &n); code != http.StatusOK || n.Count != 3 {
		t.Errorf("count = %d (HTTP %d), want 3", n.Count, code)
	}
}

func TestSystemLogsKeepNoDevicesButHonourMention(t *testing.T) {
	s := newSystemLogsServer(t)
	s.ring.Add(logstore.LogLine{Time: s.now.Add(-time.Minute), Source: logstore.FlowmonSource, Host: "box", App: "http", Message: "login failed from 198.51.100.7"})
	if code, got := s.search(s.admin, "mention=198.51.100.7"); code != http.StatusOK || !slices.Equal(messages(got.Lines), []string{"login failed from 198.51.100.7"}) {
		t.Errorf("mention: %d %v", code, messages(got.Lines))
	}
	for _, q := range []string{"device=" + macMail.String(), "address=192.168.88.20"} {
		if code, _ := s.search(s.admin, q); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", q, code)
		}
	}
	var out logSearchJSON
	s.get(s.admin, "/api/system-logs", &out)
	for _, l := range out.Lines {
		if l.Device != nil || l.IPs != nil {
			t.Errorf("a system line has a Device or addresses: %+v", l)
		}
	}
}
