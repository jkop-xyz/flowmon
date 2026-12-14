package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

// counter is a local receiver that counts what reaches it.
func counter(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	n := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if h != nil {
			h(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, n
}

// A personal Channel is set up by any user, so it reaches only public addresses, and its
// errors say nothing about what is on Flowmon's own network.
func TestPersonalChannelsReachOnlyPublicAddresses(t *testing.T) {
	ctx := context.Background()
	local, hits := counter(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	e := newEnv(t, "")
	m := New(Options{Store: e.store, Box: e.box, Version: "test"})
	in := Input{Kind: "webhook", Name: "Hook", Enabled: true, Settings: map[string]string{"url": local.URL + "/admin?q=1"},
		Secrets: map[string]string{"headers": "Authorization: Bearer x"}}
	mine, err := m.CreateFor(ctx, "user-1", in)
	if err != nil {
		t.Fatal(err)
	}
	gotify := Input{Kind: "gotify", Name: "Gotify", Enabled: true, Settings: map[string]string{"server": local.URL}, Secrets: map[string]string{"token": "gotify-app-token"}}
	ntfy := Input{Kind: "ntfy", Name: "ntfy", Enabled: true, Settings: map[string]string{"server": local.URL}, Secrets: map[string]string{"topic": "alerts"}}
	closed := Input{Kind: "webhook", Name: "Closed", Enabled: true, Settings: map[string]string{"url": "http://127.0.0.1:1/"}}
	for name, err := range map[string]error{
		"test":        m.TestFor(ctx, "user-1", mine.ID),
		"test input":  m.TestInputFor(ctx, "user-1", "", in),
		"send":        m.SendMessage(ctx, mine.ID, Message{Title: "t", Body: "b"}),
		"gotify":      m.TestInputFor(ctx, "user-1", "", gotify),
		"ntfy":        m.TestInputFor(ctx, "user-1", "", ntfy),
		"closed port": m.TestInputFor(ctx, "user-1", "", closed),
	} {
		if err == nil {
			t.Errorf("%s: a personal Channel reached a loopback address", name)
			continue
		}
		for _, leak := range []string{"401", "Unauthorized", "refused", "127.0.0.1", "dial"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("%s: the error tells %q: %v", name, leak, err)
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the loopback receiver got %d requests from personal Channels", n)
	}
	// A shared Channel is the admin's, and reaches the local network.
	shared, err := m.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Test(ctx, shared.ID); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("shared Channel test: %v, want the receiver's 401", err)
	}
}

func TestInternalAddresses(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "127.8.9.10", "10.1.2.3", "172.16.0.1", "192.168.88.1", "169.254.169.254", "100.64.0.1",
		"0.0.0.0", "0.1.2.3", "224.0.0.1", "239.1.1.1", "255.255.255.255", "240.0.0.1", "::", "::1", "fe80::1", "fd00::1", "fc00::1",
		"ff02::1", "::ffff:127.0.0.1", "::ffff:192.168.88.1", "64:ff9b::7f00:1", "64:ff9b::a00:1",
		// IPv4 inside IPv6: IPv4-compatible and 6to4.
		"::7f00:1", "::c0a8:5801", "2002:7f00:1::1", "2002:c0a8:5801::1",
		// Local-use NAT64, whatever its prefix length, and IPv4-translated (SIIT).
		"64:ff9b:1::7f00:1", "64:ff9b:1::a00:1", "64:ff9b:1::c000:20a", "64:ff9b:1:c0a8:1:100:808:808", "64:ff9b:1:ffff::1",
		"::ffff:0:7f00:1", "::ffff:0:c000:20a", "::ffff:0:808:808",
		// Site-local, Teredo, benchmarking and IETF protocol assignments.
		"fec0::1", "2001::1", "2001:0:c000:20a::1", "198.18.0.1", "198.19.255.254", "192.0.0.8", "192.0.0.170"} {
		if !internal(netip.MustParseAddr(a)) {
			t.Errorf("%s counts as public", a)
		}
	}
	for _, a := range []string{"192.0.2.10", "198.51.100.7", "203.0.113.9", "2001:db8::1", "64:ff9b::c000:20a", "100.128.0.1",
		"::c000:20a", "2002:c000:20a::1", "198.20.0.1", "192.0.1.1", "2001:4860:4860::8888", "::ffff:203.0.113.9"} {
		if internal(netip.MustParseAddr(a)) {
			t.Errorf("%s counts as internal", a)
		}
	}
}

// The client personal Channels use doesn't follow a redirect, which would turn the send
// into a request somewhere else.
func TestPersonalChannelsDontFollowRedirects(t *testing.T) {
	ctx := context.Background()
	second, secondHits := counter(t, nil)
	first, firstHits := counter(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+"/elsewhere", http.StatusFound)
	})
	e := newEnv(t, "")
	c := newPersonalClient()
	// Only so the test's loopback receivers can be reached; the policy on redirects is the client's own.
	c.Transport.(*http.Transport).DialContext = nil
	m := New(Options{Store: e.store, Box: e.box, Version: "test", PersonalClient: c})
	in := Input{Kind: "webhook", Name: "Hook", Enabled: true, Settings: map[string]string{"url": first.URL}}
	err := m.TestInputFor(ctx, "user-1", "", in)
	if err == nil {
		t.Errorf("redirected test: %v", err)
	}
	if firstHits.Load() != 1 || secondHits.Load() != 0 {
		t.Errorf("first got %d and the redirect target %d requests; want 1 and 0", firstHits.Load(), secondHits.Load())
	}
}
