package adguard

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
)

// nameServer is a DNS server that Servers looks hostnames up at.
type nameServer struct {
	mu    sync.Mutex
	addrs map[string][]netip.Addr
	errs  map[string]error
}

func (n *nameServer) set(host string, err error, addrs ...string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.errs[host], n.addrs[host] = err, nil
	for _, a := range addrs {
		n.addrs[host] = append(n.addrs[host], netip.MustParseAddr(a))
	}
}

func (n *nameServer) lookup(_ context.Context, host string) ([]netip.Addr, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.addrs[host], n.errs[host]
}

type serversRig struct {
	*Servers
	dns     *nameServer
	log     *bytes.Buffer
	sources []datasource.Status
	now     time.Time
}

func newServersRig(sources ...datasource.Status) *serversRig {
	r := &serversRig{dns: &nameServer{addrs: map[string][]netip.Addr{}, errs: map[string]error{}}, log: &bytes.Buffer{}, sources: sources, now: t0}
	r.Servers = NewServers(slog.New(slog.NewTextHandler(r.log, nil)))
	r.Servers.now = func() time.Time { return r.now }
	r.Servers.lookup = r.dns.lookup
	return r
}

func source(id, url string) datasource.Status {
	return datasource.Status{Source: datasource.Source{ID: id, Kind: "adguard", Name: id, Enabled: true, Settings: datasource.Settings{"url": url}}}
}

// after moves the clock on by d and looks up what is due.
func (r *serversRig) after(d time.Duration) {
	r.now = r.now.Add(d)
	r.refresh(context.Background(), r.sources)
}

func (r *serversRig) want(t *testing.T, settled bool, addrs ...string) {
	t.Helper()
	got, ok := r.Addrs(r.sources)
	var have []string
	for _, a := range slices.SortedFunc(maps.Keys(got), netip.Addr.Compare) {
		have = append(have, a.String())
	}
	if ok != settled || !slices.Equal(have, addrs) {
		t.Errorf("addresses %v, settled %v; want %v, %v", have, ok, addrs, settled)
	}
}

var errTimeout = &net.DNSError{Err: "i/o timeout", IsTimeout: true}

func TestASourceKeepsItsAddressesWhileItsLookupFails(t *testing.T) {
	r := newServersRig(source("one", "http://one.example:3000"), source("two", "https://two.example"))
	r.dns.set("one.example", nil, "192.0.2.53")
	r.dns.set("two.example", nil, "192.0.2.54", "2001:db8::54")
	r.Listening("one", "http://one.example:3000", nil)
	r.Listening("two", "https://two.example", nil)
	r.want(t, false)
	r.after(0)
	r.want(t, true, "192.0.2.53", "192.0.2.54", "2001:db8::54")
	r.dns.set("one.example", errTimeout)
	for range 10 {
		r.after(12 * time.Hour)
	}
	r.want(t, true, "192.0.2.53", "192.0.2.54", "2001:db8::54")
	if n := strings.Count(r.log.String(), "level=WARN"); n != 1 {
		t.Errorf("%d warnings, want one for the whole time it failed: %s", n, r.log)
	}
}

func TestASourceNeverResolvedIsNotSettled(t *testing.T) {
	r := newServersRig(source("one", "http://192.0.2.53:3000"), source("two", "http://two.example"))
	r.Listening("one", "http://192.0.2.53:3000", nil)
	r.dns.set("two.example", errTimeout)
	for range 10 {
		r.after(time.Hour)
	}
	r.want(t, false, "192.0.2.53")
	if n := strings.Count(r.log.String(), "level=WARN"); n != 1 || !strings.Contains(r.log.String(), "two.example") {
		t.Errorf("%d warnings, want one that names the host: %s", n, r.log)
	}
	r.dns.set("two.example", nil, "192.0.2.54")
	r.after(lookupRetry)
	r.want(t, true, "192.0.2.53", "192.0.2.54")
}

// A retired server's Source, switched off or left on.
func TestASourceThatNeverResolves(t *testing.T) {
	for name, err := range map[string]error{"timeout": errTimeout, "server failure": &net.DNSError{Err: "server misbehaving", IsTemporary: true},
		"no such host": &net.DNSError{Err: "no such host", IsNotFound: true}} {
		t.Run(name, func(t *testing.T) {
			old := source("old", "http://old.example")
			old.Enabled = false
			r := newServersRig(source("one", "http://192.0.2.53:3000"), old)
			r.Listening("one", "http://192.0.2.53:3000", nil)
			r.dns.set("old.example", err)
			r.after(0)
			r.want(t, false, "192.0.2.53")
			r.after(listeningWait - time.Second)
			r.want(t, false, "192.0.2.53")
			r.after(time.Second)
			r.want(t, true, "192.0.2.53")

			// One that is on holds for as long as it takes.
			r.sources[1].Enabled = true
			r.want(t, false, "192.0.2.53")
			for range 60 {
				r.after(12 * time.Hour)
			}
			r.want(t, false, "192.0.2.53")
			if !r.Unresolved("old") || r.Unresolved("one") {
				t.Errorf("unresolved: old %v, one %v; want old only", r.Unresolved("old"), r.Unresolved("one"))
			}
			r.dns.set("old.example", nil, "192.0.2.54")
			r.Listening("old", "http://old.example", nil)
			r.after(time.Minute)
			r.want(t, true, "192.0.2.53", "192.0.2.54")
			r.dns.set("old.example", err)
			r.after(time.Hour)
			if r.Unresolved("old") {
				t.Error("unresolved while its last address is in use")
			}
		})
	}
}

func TestAnEditedSourceIsNotSettledBeforeTheNextRefresh(t *testing.T) {
	r := newServersRig(source("one", "http://192.0.2.53"))
	r.Listening("one", "http://192.0.2.53", nil)
	r.after(0)
	r.want(t, true, "192.0.2.53")
	r.sources[0] = source("one", "http://new.example")
	r.want(t, false, "192.0.2.53")
	r.sources[0] = source("one", "https://192.0.2.53:3000") // the same host
	r.want(t, true, "192.0.2.53")

	// Switched on again, it hasn't said yet where it listens.
	off := source("two", "http://192.0.2.54")
	off.Enabled = false
	r = newServersRig(off)
	r.after(0)
	r.after(time.Hour)
	r.want(t, true, "192.0.2.54")
	r.sources[0].Enabled = true
	r.want(t, false, "192.0.2.54")
	r.after(time.Second)
	r.want(t, false, "192.0.2.54")
	r.after(listeningWait)
	r.want(t, true, "192.0.2.54")
}

func TestAnAddressTheSourceLeftCountsForADay(t *testing.T) {
	r := newServersRig(source("one", "http://one.example"))
	r.dns.set("one.example", nil, "192.0.2.53")
	r.Listening("one", "http://one.example", []netip.Addr{netip.MustParseAddr("192.0.2.60")})
	r.after(0)
	r.dns.set("one.example", nil, "192.0.2.55")
	r.after(time.Minute)
	r.want(t, true, "192.0.2.53", "192.0.2.55", "192.0.2.60")

	// Another URL: everything known before counts for a day, whichever of the new run and
	// the next refresh sees the URL first.
	r.sources = []datasource.Status{source("one", "http://other.example")}
	r.dns.set("other.example", nil, "198.51.100.53")
	r.Listening("one", "http://other.example", nil)
	r.want(t, false, "192.0.2.53", "192.0.2.55", "192.0.2.60")
	r.after(time.Minute)
	r.want(t, true, "192.0.2.53", "192.0.2.55", "192.0.2.60", "198.51.100.53")
	r.after(addressGrace)
	r.want(t, true, "198.51.100.53")

	r.sources = nil
	r.after(time.Minute)
	r.want(t, true)
}

func TestASourceThatHasNotSaidWhereItListensHoldsForAWhile(t *testing.T) {
	r := newServersRig(source("one", "http://192.0.2.80"))
	r.after(0)
	r.want(t, false, "192.0.2.80")
	r.after(listeningWait)
	r.want(t, true, "192.0.2.80")
}

func TestTheAddressesTheUserAddedCount(t *testing.T) {
	src := source("one", "http://192.0.2.80")
	src.Settings["dns_addresses"] = "192.0.2.53, 2001:db8::53 192.0.2.54"
	r := newServersRig(src)
	r.after(0)
	r.want(t, false, "192.0.2.53", "192.0.2.54", "192.0.2.80", "2001:db8::53")

	k := New(Options{})
	if err := k.Validate(src.Settings); err != nil {
		t.Error(err)
	}
	var inv *datasource.InvalidError
	if err := k.Validate(datasource.Settings{"dns_addresses": "192.0.2.53, dns.example"}); !errors.As(err, &inv) || inv.Field != "dns_addresses" || !strings.Contains(inv.Msg, "dns.example") {
		t.Errorf("error %v, want one that names the address", err)
	}
}

// The hostname leads to a reverse proxy, and AdGuard Home itself knows where it listens.
func TestARunPassesOnTheAddressesAdGuardHomeListensOn(t *testing.T) {
	r := newRig(t, 0)
	r.fake.DNSAddresses = []string{"127.0.0.1", "::1", "0.0.0.0", "192.0.2.53", "192.0.2.54:5353", "[2001:db8::1]:5353", "fe80::1%eth0",
		"https://dns.example/dns-query", "tls://dns.example", "quic://dns.example:853"}
	s := NewServers(slog.New(slog.DiscardHandler))
	s.now = func() time.Time { return r.now }
	r.kind.opts.Listening = s.Listening
	p, rep := r.poller("one")
	src := []datasource.Status{source("one", r.url)}
	want := func(addrs ...string) {
		t.Helper()
		if err := p.poll(ctx); err != nil {
			t.Fatal(err)
		}
		s.refresh(ctx, src)
		(&serversRig{Servers: s, sources: src}).want(t, true, addrs...)
	}
	want("127.0.0.1", "192.0.2.53", "192.0.2.54", "2001:db8::1", "fe80::1")

	// It is asked again after a while, and an address it left stays for a day.
	r.fake.DNSAddresses = []string{"192.0.2.99"}
	r.now = r.now.Add(listeningEvery)
	want("127.0.0.1", "192.0.2.53", "192.0.2.54", "192.0.2.99", "2001:db8::1", "fe80::1")
	if len(rep.failures) != 0 {
		t.Errorf("failures %v", rep.failures)
	}
}

// A Source whose hostname was never found says so itself, although no poll succeeds.
func TestASourceWarnsWhileItHoldsBypassReportsBack(t *testing.T) {
	r := newRig(t, 0)
	unresolved := true
	r.kind.opts.Unresolved = func(id string) bool { return id == "one" && unresolved }
	p, rep := r.poller("one")
	r.fake.Password = "changed"
	if err := p.poll(ctx); err == nil {
		t.Fatal("the poll succeeded")
	}
	if len(rep.warnings) != 1 || !strings.Contains(rep.warnings[0], "127.0.0.1") || !strings.Contains(rep.warnings[0], "bypasses AdGuard Home isn't reported") {
		t.Errorf("warnings %q, want one that names the host and says what is held back", rep.warnings)
	}
	unresolved, r.fake.Password = false, "pw"
	if err := p.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if len(rep.warnings) != 0 {
		t.Errorf("warnings %q after the address was found", rep.warnings)
	}
}

func TestLookupsRunInTheBackground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewServers(slog.New(slog.DiscardHandler))
		s.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			if host == "slow.example" {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return []netip.Addr{netip.MustParseAddr("192.0.2.53")}, nil
		}
		sources := []datasource.Status{source("slow", "http://slow.example"), source("one", "http://one.example")}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); s.Run(ctx, func() []datasource.Status { return sources }) }()
		synctest.Wait() // slow.example's lookup still waits
		(&serversRig{Servers: s, sources: sources}).want(t, false, "192.0.2.53")
		cancel()
		<-done
	})
}
