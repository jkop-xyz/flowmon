package adguard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
)

// kindName is the kind's name in storage.
const kindName = "adguard"

const (
	// lookupEvery is how often a Source's hostname is looked up, lookupRetry how soon
	// after a lookup that failed.
	lookupEvery   = time.Minute
	lookupRetry   = 10 * time.Second
	lookupTimeout = 10 * time.Second
	// serversTick is how often Servers.Run looks for hostnames that are due.
	serversTick = 5 * time.Second
	// addressGrace is how long an address still counts after a Source left it: Devices
	// keep using it until their DHCP lease is renewed.
	addressGrace = 24 * time.Hour
	// listeningWait is how long an enabled Source may take to say which addresses it
	// listens on before the ones already known have to do, and how long one that is
	// switched off may take to be found before it counts as having no address.
	listeningWait = 15 * time.Minute
)

// Servers knows the addresses each AdGuard Home Source answers DNS on: those its URL's
// hostname leads to, those AdGuard Home says it listens on, and those the user added.
// Run looks hostnames up in the background, so asking for the addresses never waits.
type Servers struct {
	logger *slog.Logger
	now    func() time.Time
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)

	mu   sync.Mutex
	byID map[string]*server
}

// server is what is known of one Source's addresses.
type server struct {
	// host is the URL's host, and literal says it is an address, not a name.
	host    string
	literal bool
	enabled bool
	// since is when the Source got this host or was last switched on.
	since time.Time
	// resolved is what host last led to; nil until a lookup succeeded.
	resolved []netip.Addr
	// listening is what AdGuard Home last said it listens on, and heard whether it has.
	listening []netip.Addr
	heard     bool
	// left holds the addresses the Source no longer has, and until when they count.
	left map[netip.Addr]time.Time

	next    time.Time // when host is looked up again
	failing bool      // the last lookup failed
}

// NewServers returns a Servers that knows no address yet.
func NewServers(logger *slog.Logger) *Servers {
	return &Servers{logger: logger, now: time.Now, byID: map[string]*server{},
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}}
}

// Run keeps the addresses of the Sources that sources lists up to date until ctx ends.
func (s *Servers) Run(ctx context.Context, sources func() []datasource.Status) {
	t := time.NewTicker(serversTick)
	defer t.Stop()
	for {
		s.refresh(ctx, sources())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// refresh drops the Sources that are gone and looks up the hostnames that are due, side
// by side.
func (s *Servers) refresh(ctx context.Context, sources []datasource.Status) {
	type due struct{ id, name, host string }
	var dues []due
	s.mu.Lock()
	now := s.now()
	listed := map[string]bool{}
	for _, src := range sources {
		if src.Kind != kindName {
			continue
		}
		listed[src.ID] = true
		e := s.serverLocked(src.ID, src.Settings["url"])
		if src.Enabled && !e.enabled {
			e.since = now
		}
		e.enabled = src.Enabled
		if e.host != "" && !e.literal && !now.Before(e.next) {
			dues = append(dues, due{src.ID, src.Name, e.host})
		}
	}
	for id := range s.byID {
		if !listed[id] {
			delete(s.byID, id)
		}
	}
	s.mu.Unlock()

	var wg sync.WaitGroup
	for _, d := range dues {
		wg.Go(func() {
			lctx, cancel := context.WithTimeout(ctx, lookupTimeout)
			defer cancel()
			addrs, err := s.lookup(lctx, d.host)
			if ctx.Err() != nil {
				return
			}
			s.lookedUp(d.id, d.name, d.host, addrs, err)
		})
	}
	wg.Wait()
}

func (s *Servers) lookedUp(id, name, host string, addrs []netip.Addr, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.byID[id]
	if e == nil || e.host != host {
		return // deleted, or given another URL, during the lookup
	}
	if err == nil && len(addrs) == 0 {
		err = errors.New("the lookup gave no address")
	}
	if err != nil {
		e.next = s.now().Add(lookupRetry)
		if !e.failing {
			effect := "using the addresses it last had"
			if e.resolved == nil {
				effect = "DNS that bypasses AdGuard Home isn't reported until the lookup succeeds"
				if !e.enabled {
					effect = "the source is off, so it counts as having no address from " + listeningWait.String() + " after Flowmon started"
				}
			}
			s.logger.Warn("looking up an AdGuard Home source's address failed", "source", id, "name", name, "host", host, "err", err, "effect", effect)
		}
		e.failing = true
		return
	}
	if e.failing {
		s.logger.Info("an AdGuard Home source's address was found", "source", id, "name", name, "host", host)
	}
	e.failing = false
	e.next = s.now().Add(lookupEvery)
	next := make([]netip.Addr, len(addrs))
	for i, a := range addrs {
		next[i] = a.Unmap().WithZone("")
	}
	e.leave(e.resolved, s.now())
	e.resolved = next
}

// Listening records the addresses the Source's AdGuard Home, at rawURL, says it listens on.
func (s *Servers) Listening(id, rawURL string, addrs []netip.Addr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.serverLocked(id, rawURL)
	e.leave(e.listening, s.now())
	e.listening, e.heard = addrs, true
}

// serverLocked returns what is known of the Source, which starts again when its URL has
// another host. Both a run and refresh can be the first to see a new URL.
func (s *Servers) serverLocked(id, rawURL string) *server {
	host := hostOf(rawURL)
	old := s.byID[id]
	if old != nil && old.host == host {
		return old
	}
	e := &server{host: host, since: s.now(), left: map[netip.Addr]time.Time{}}
	if a, err := netip.ParseAddr(host); err == nil {
		e.literal, e.resolved = true, []netip.Addr{a.Unmap().WithZone("")}
	}
	if old != nil {
		e.enabled, e.left = old.enabled, old.left
		e.leave(old.resolved, s.now())
		e.leave(old.listening, s.now())
	}
	s.byID[id] = e
	return e
}

func hostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// leave lets addrs count for addressGrace more. Those the Source still has count anyway.
func (e *server) leave(addrs []netip.Addr, now time.Time) {
	for a, until := range e.left {
		if !now.Before(until) {
			delete(e.left, a)
		}
	}
	for _, a := range addrs {
		e.left[a] = now.Add(addressGrace)
	}
}

// Addrs returns the addresses the AdGuard Home Sources among sources answer DNS on.
// settled is false while the addresses of one of them may be missing, so that DNS to an
// address not returned may still be DNS to AdGuard Home.
func (s *Servers) Addrs(sources []datasource.Status) (addrs map[netip.Addr]bool, settled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	addrs, settled = map[netip.Addr]bool{}, true
	for _, src := range sources {
		if src.Kind != kindName {
			continue
		}
		extra, _ := parseAddresses(src.Settings[fieldDNSAddresses]) // checked when it was saved
		for _, a := range extra {
			addrs[a] = true
		}
		e := s.byID[src.ID]
		if e == nil {
			settled = false
			continue
		}
		for _, a := range slices.Concat(e.resolved, e.listening) {
			addrs[a] = true
		}
		for a, until := range e.left {
			if now.Before(until) {
				addrs[a] = true
			}
		}
		waited := now.Sub(e.since) >= listeningWait
		switch {
		case e.host != hostOf(src.Settings["url"]), src.Enabled && !e.enabled:
			settled = false // changed since the last refresh
		case e.host != "" && e.resolved == nil && (src.Enabled || !waited):
			settled = false
		case src.Enabled && !e.heard && !waited:
			settled = false
		}
	}
	return addrs, settled
}

// Unresolved says whether Source id is on and its hostname has been looked up but never
// found, which keeps Addrs from being settled until it is.
func (s *Servers) Unresolved(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.byID[id]
	return e != nil && e.enabled && e.failing && e.resolved == nil
}

// fieldDNSAddresses is the setting with the addresses the user added.
const fieldDNSAddresses = "dns_addresses"

// parseAddresses reads IP addresses separated by commas or spaces.
func parseAddresses(s string) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		a, err := netip.ParseAddr(f)
		if err != nil {
			return nil, fmt.Errorf("%q isn't an IP address", f)
		}
		out = append(out, a.Unmap().WithZone(""))
	}
	return out, nil
}

// listeningAddrs reads the dns_addresses of /control/status: "192.0.2.53" for port 53,
// "192.0.2.53:5353" or "[2001:db8::1]:5353" for another one, and the URLs of encrypted
// DNS, which hold a name. Loopback is no address another host sends DNS to.
func listeningAddrs(in []string) []netip.Addr {
	var out []netip.Addr
	for _, v := range in {
		a, err := netip.ParseAddr(v)
		if err != nil {
			ap, err := netip.ParseAddrPort(v)
			if err != nil {
				continue
			}
			a = ap.Addr()
		}
		a = a.Unmap().WithZone("")
		if !a.IsLoopback() && !a.IsUnspecified() {
			out = append(out, a)
		}
	}
	return out
}
