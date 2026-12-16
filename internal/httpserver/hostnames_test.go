package httpserver

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/hosts"
)

func TestHostNamesNameTheDeviceThatUsedAnAddressLast(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{}, func(o *Options) {
		o.Devices = devicesAt(o.Now())
		o.Hosts = &HostOptions{Directory: hosts.NewDirectory(func() hosts.LabelStore { return nil }, fakeNames{})}
	})
	if err := s.holder.Get().SetDeviceLabel(context.Background(), macMail.String(), "Mail server", s.now); err != nil {
		t.Fatal(err)
	}
	var got struct{ Names map[string]hostNameJSON }
	q := url.Values{"host": {"192.168.88.20", "192.168.88.50", "192.168.88.31", "192.168.88.1", "192.0.2.9", "10.0.0.0/24"}}
	if code := s.get(s.viewer, "/api/host-names?"+q.Encode(), &got); code != http.StatusOK {
		t.Fatalf("host names: %d", code)
	}
	for host, want := range map[string]string{
		"192.168.88.20": macMail.String(),
		"192.168.88.50": macPhone.String(), // DHCP gave it to the phone after the laptop
		"192.168.88.31": macPod.String(),   // a merged MAC counts as its Device
		"192.168.88.1":  "",                // a router hop is never a Device
		"192.0.2.9":     "",
		"10.0.0.0/24":   "", // a prefix is no one Device
	} {
		n, ok := got.Names[host]
		switch {
		case !ok:
			t.Errorf("%s: no name", host)
		case want == "" && n.Device != nil:
			t.Errorf("%s: Device %+v, want none", host, n.Device)
		case want != "" && (n.Device == nil || n.Device.MAC != want):
			t.Errorf("%s: Device %+v, want %s", host, n.Device, want)
		}
	}
	if d := got.Names["192.168.88.20"].Device; d == nil || d.Label != "Mail server" {
		t.Errorf("the Device's name: %+v", d)
	}
	if n := got.Names["192.0.2.9"]; n.Name.Name != "host.192.0.2.9" || n.Source != "dns" {
		t.Errorf("reverse DNS stays: %+v", n)
	}
}
