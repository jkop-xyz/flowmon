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

// logDevices is a Flow Store with Devices and the spans they held addresses over. now is
// the test server's clock.
type logDevices struct {
	fakeDeviceStore
	rows []flowstore.DeviceAddress
}

var (
	macMail, _   = flow.ParseMAC("02:00:5e:00:00:20")
	macPod, _    = flow.ParseMAC("02:00:5e:00:00:30")
	macPodOld, _ = flow.ParseMAC("02:00:5e:00:00:31")
	macRouter, _ = flow.ParseMAC("02:00:5e:00:00:01")
	macLaptop, _ = flow.ParseMAC("02:00:5e:00:00:50")
	macPhone, _  = flow.ParseMAC("02:00:5e:00:00:51")
	macBusy, _   = flow.ParseMAC("02:00:5e:00:00:60")
	macTwinA, _  = flow.ParseMAC("02:00:5e:00:00:70")
	macTwinB, _  = flow.ParseMAC("02:00:5e:00:00:71")
)

func (d logDevices) DeviceAddresses(context.Context) ([]flowstore.DeviceAddress, error) {
	return d.rows, nil
}

func (d logDevices) DeviceAddressesOf(_ context.Context, m flow.MAC) ([]flowstore.DeviceAddress, error) {
	var out []flowstore.DeviceAddress
	for _, r := range d.rows {
		if r.MAC == m || (m == macPod && r.MAC == macPodOld) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (logDevices) IsRouterMAC(_ context.Context, m flow.MAC) (bool, error) {
	return m == macRouter, nil
}

func (logDevices) RouterMACs(context.Context) ([]flowstore.RouterMAC, error) {
	return []flowstore.RouterMAC{{MAC: macRouter}}, nil
}

func (logDevices) DeviceMerges(context.Context) ([]flowstore.DeviceMerge, error) {
	return []flowstore.DeviceMerge{{MAC: macPodOld, Into: macPod, Reason: "manual"}}, nil
}

func devicesAt(now time.Time) logDevices {
	span := func(m flow.MAC, a string, from, to time.Duration) flowstore.DeviceAddress {
		return flowstore.DeviceAddress{MAC: m, Address: netip.MustParseAddr(a), FirstSeen: now.Add(from), LastSeen: now.Add(to)}
	}
	d := logDevices{rows: []flowstore.DeviceAddress{
		span(macMail, "192.168.88.20", -48*time.Hour, 0),
		span(macPod, "192.168.88.30", -48*time.Hour, 0),
		span(macPodOld, "192.168.88.31", -48*time.Hour, 0),
		span(macRouter, "192.168.88.1", -48*time.Hour, 0),
		// DHCP gave 192.168.88.50 to the laptop, then to the phone.
		span(macLaptop, "192.168.88.50", -48*time.Hour, -10*time.Hour),
		span(macPhone, "192.168.88.50", -9*time.Hour, 0),
		span(macTwinA, "192.168.88.70", -48*time.Hour, 0),
		span(macTwinB, "192.168.88.71", -48*time.Hour, 0),
	}}
	// A Device that used 600 addresses, one an hour.
	for i := range 600 {
		a := netip.AddrFrom4([4]byte{10, 20, byte(i / 250), byte(i%250 + 1)})
		d.rows = append(d.rows, flowstore.DeviceAddress{MAC: macBusy, Address: a, FirstSeen: now.Add(-time.Duration(i+1) * time.Hour), LastSeen: now.Add(-time.Duration(i) * time.Hour)})
	}
	return d
}

func newLinkServer(t *testing.T) *logServer {
	t.Helper()
	var s *logServer
	s = newLogServer(t, LogSearchLimits{}, func(o *Options) { o.Devices = devicesAt(o.Now()) })
	for m, name := range map[flow.MAC]string{macMail: "Mail server", macTwinA: "Twin", macTwinB: "twin"} {
		if err := s.holder.Get().SetDeviceLabel(context.Background(), m.String(), name, s.now); err != nil {
			t.Fatal(err)
		}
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

func (s *logServer) lineAt(sender, host, msg string, at time.Duration) logstore.LogLine {
	return logstore.LogLine{Time: s.now.Add(at), Source: "ds-journal", Sender: sender, Host: host, App: "app", Message: msg}
}

func TestDeviceFollowsDHCPReassignment(t *testing.T) {
	s := newLinkServer(t)
	s.append(
		s.lineAt("192.168.88.50", "x", "while laptop", -20*time.Hour),
		s.lineAt("192.168.88.50", "x", "while phone", -5*time.Hour),
	)
	devOf := map[string]string{}
	_, all := s.search(s.operator, "q=while")
	for _, l := range all.Lines {
		devOf[l.Message] = l.Device.MAC
	}
	if devOf["while laptop"] != macLaptop.String() || devOf["while phone"] != macPhone.String() {
		t.Errorf("lines' Devices = %v", devOf)
	}
	from := func(d time.Duration) string { return url.QueryEscape(s.now.Add(d).Format(time.RFC3339)) }
	for name, tc := range map[string]struct {
		q    string
		want []string
	}{
		"the laptop in its days":     {"device=" + macLaptop.String() + "&q=while&from=" + from(-30*time.Hour) + "&to=" + from(-15*time.Hour), []string{"while laptop"}},
		"the laptop, not the phone":  {"device=" + macLaptop.String() + "&q=while&from=" + from(-6*time.Hour), nil},
		"the phone in its days":      {"device=" + macPhone.String() + "&q=while&from=" + from(-6*time.Hour), []string{"while phone"}},
		"the phone, not the laptop":  {"device=" + macPhone.String() + "&q=while&from=" + from(-30*time.Hour) + "&to=" + from(-15*time.Hour), nil},
		"an address then":            {"address=192.168.88.50&q=while&from=" + from(-30*time.Hour) + "&to=" + from(-15*time.Hour), []string{"while laptop"}},
		"device and address":         {"device=" + macPhone.String() + "&address=192.168.88.50&q=while&from=" + from(-6*time.Hour), []string{"while phone"}},
		"device and another address": {"device=" + macPhone.String() + "&address=192.168.88.20&q=while", nil},
	} {
		code, got := s.search(s.operator, tc.q)
		if code != http.StatusOK || (len(got.Lines)+len(tc.want) > 0 && !slices.Equal(messages(got.Lines), tc.want)) {
			t.Errorf("%s: %d %v, want %v", name, code, messages(got.Lines), tc.want)
		}
	}
}

func TestDeviceWithManyAddressesIsCutNotRefused(t *testing.T) {
	s := newLinkServer(t)
	var out logSearchJSON
	if code := s.get(s.operator, "/api/logs?device="+macBusy.String(), &out); code != http.StatusOK || !slices.Contains(out.CutShort, "deviceAddresses") {
		t.Errorf("600 addresses: %d cutShort %v", code, out.CutShort)
	}
	var n logCountJSON
	if code := s.get(s.operator, "/api/logs/count?device="+macBusy.String(), &n); code != http.StatusOK || !slices.Contains(n.CutShort, "deviceAddresses") {
		t.Errorf("count: %d %v", code, n.CutShort)
	}
	// Narrowed to a few hours, it fits.
	from := url.QueryEscape(s.now.Add(-3 * time.Hour).Format(time.RFC3339))
	if code := s.get(s.operator, "/api/logs?device="+macBusy.String()+"&from="+from, &out); code != http.StatusOK || slices.Contains(out.CutShort, "deviceAddresses") {
		t.Errorf("narrow: %d %v", code, out.CutShort)
	}
}

func TestHostNamesDoNotClaimOtherDevicesLines(t *testing.T) {
	s := newLinkServer(t)
	s.append(
		// A container on the Podman host, named after the mail server.
		s.lineAt("192.168.88.30", "Mail server", "container named like mail", -time.Minute),
		// Another Device's address spoofing the mail server's host name.
		s.lineAt("192.168.88.50", "mail server", "spoof from the phone", -2*time.Minute),
		// Twin and twin are two Devices with one name: it names neither.
		s.lineAt("192.0.2.60", "TWIN", "host with a shared name", -3*time.Minute),
		// A sender no Device held, named like the mail server.
		s.lineAt("192.0.2.61", "Mail Server", "unknown sender", -4*time.Minute),
	)
	_, all := s.search(s.operator, "")
	dev := map[string]*deviceRefJSON{}
	for _, l := range all.Lines {
		dev[l.Message] = l.Device
	}
	if d := dev["container named like mail"]; d == nil || d.MAC != macPod.String() {
		t.Errorf("a container on the Podman host: %+v", d)
	}
	if d := dev["spoof from the phone"]; d == nil || d.MAC != macPhone.String() {
		t.Errorf("another Device's address wins over a host name: %+v", d)
	}
	if d := dev["host with a shared name"]; d != nil {
		t.Errorf("a name two Devices share matched %+v", d)
	}
	if d := dev["unknown sender"]; d == nil || d.MAC != macMail.String() {
		t.Errorf("an unknown sender named like a Device: %+v", d)
	}
	// The filter agrees with the lines.
	for _, c := range []struct {
		mac  flow.MAC
		want []string
	}{
		{macMail, []string{"unknown sender"}},
		{macTwinA, nil},
		{macTwinB, nil},
	} {
		_, got := s.search(s.operator, "device="+c.mac.String()+"&q=+")
		var msgs []string
		for _, m := range messages(got.Lines) {
			if slices.Contains([]string{"container named like mail", "spoof from the phone", "host with a shared name", "unknown sender"}, m) {
				msgs = append(msgs, m)
			}
		}
		if len(msgs) != len(c.want) || (len(msgs) > 0 && msgs[0] != c.want[0]) {
			t.Errorf("device %s: %v, want %v", c.mac, msgs, c.want)
		}
	}
}

func TestDeviceAndAddressFiltersNeedRead(t *testing.T) {
	s := newLinkServer(t)
	secret, _ := issue(t, s.admin, "logs only", "30d", "logs:read")
	for _, p := range []string{"device=" + macMail.String(), "address=192.168.88.20"} {
		if code := s.withToken(secret, "GET", "/api/logs?"+p, ""); code != http.StatusForbidden {
			t.Errorf("%s with only logs:read: %d, want 403", p, code)
		}
	}
	w := s.withTokenBody(secret, "/api/logs?mention=198.51.100.7")
	var out logSearchJSON
	if err := json.Unmarshal(w, &out); err != nil || len(out.Lines) == 0 {
		t.Fatalf("mention with only logs:read: %v %s", err, w)
	}
	for _, l := range out.Lines {
		if l.Device != nil {
			t.Errorf("a token without read sees a Device: %+v", l.Device)
		}
	}
}

func TestMentionFindsPorts(t *testing.T) {
	s := newLinkServer(t)
	s.append(s.lineAt("192.0.2.5", "h", "connect from 198.51.100.7:51234 refused", -time.Second), s.lineAt("192.0.2.5", "h", "peer addr:198.51.100.7", -time.Second))
	_, got := s.search(s.operator, "mention=198.51.100.7&q=+")
	var n int
	for _, m := range messages(got.Lines) {
		if m == "connect from 198.51.100.7:51234 refused" || m == "peer addr:198.51.100.7" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("lines with ports: %d of 2 in %v", n, messages(got.Lines))
	}
}

func TestOldCountRoutesOfSystemLogsAreGone(t *testing.T) {
	s := newSystemLogsServer(t)
	if code := s.admin.do("GET", "/api/system-logs/count", "").Code; code == http.StatusOK {
		t.Errorf("system-logs/count: %d", code)
	}
}

func (s *logServer) withTokenBody(secret, path string) []byte {
	c := &client{t: s.t, h: s.h}
	return c.do("GET", path, "", "Authorization", "Bearer "+secret).Body.Bytes()
}
