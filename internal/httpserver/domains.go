package httpserver

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/flowdata"

	"github.com/jkop-xyz/flowmon/internal/domains"
)

// DomainOptions wires the domain views (ADR 0005).
type DomainOptions struct {
	Store interface {
		TopDomains(ctx context.Context, q flowdata.DomainQuery) (flowdata.DomainResult, error)
		HostAddresses(ctx context.Context, q flowdata.HostQuery) ([]string, error)
		RemoteNames(ctx context.Context, ip netip.Addr, from, to time.Time, limit int) ([]flowdata.RemoteName, error)
		DNSSummary(ctx context.Context, f flowdata.DNSFilter) (flowdata.DNSSummary, error)
		DNSServers(ctx context.Context, q flowdata.DNSServersQuery) ([]flowdata.DNSServer, error)
	}
	// DNSServerAddrs are the addresses of the DNS Data Sources (AdGuard Home), which a
	// Local Host's DNS is expected to go to. settled is false while some may be missing.
	DNSServerAddrs func() (addrs map[netip.Addr]bool, settled bool)
	// IsExporter says whether an address is an Exporter's, which may relay DNS.
	IsExporter func(netip.Addr) bool
	// DNSSources counts the configured DNS Data Sources, enabled or not.
	DNSSources func() int
}

// remoteNamesWindow is how far back a Remote IP's names are looked for: they explain
// the address, whatever range the page shows.
const remoteNamesWindow = 7 * 24 * time.Hour

// dnsJSON answers /api/dns.
type dnsJSON struct {
	Result     flowdata.DNSSummary `json:"result"`
	DNSSources int                 `json:"dnsSources"`
	// SharedAddresses are a Device's addresses that other Devices had in the range too: the
	// lookups made from them may be the others'.
	SharedAddresses []flowdata.SharedAddress `json:"sharedAddresses,omitempty"`
}

func registerDomains(rt *router, opts Options) {
	do := opts.Domains
	available := func(w http.ResponseWriter) bool {
		if do == nil || do.Store == nil {
			errorJSON(w, http.StatusServiceUnavailable, "flow store not available")
			return false
		}
		return true
	}
	rt.handle(auth.Read, "GET /api/domains", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		bq, err := bandwidthQuery(r, opts.Now())
		if err != nil {
			errorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		q := flowdata.DomainQuery{From: bq.From, To: bq.To, Exporter: bq.Exporter, Limit: 10}
		if s := r.URL.Query().Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > flowdata.MaxTopLimit {
				errorJSON(w, http.StatusBadRequest, "limit must be between 1 and 300")
				return
			}
			q.Limit = n
		}
		if s := r.URL.Query().Get("host"); s != "" {
			key, mac, err := parseSubject(s)
			if err != nil {
				errorJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			q.Device, err = deviceTraffic(r.Context(), opts, mac, bq.From, bq.To, bq.Exporter)
			if queryError(w, r, opts.Logger, "domains", err) {
				return
			}
			if q.Device == nil {
				addrs, err := do.Store.HostAddresses(r.Context(), flowdata.HostQuery{Host: key, From: bq.From, To: bq.To,
					Exporter: bq.Exporter, HostGroups: hostGroups(r.Context(), opts)})
				if queryError(w, r, opts.Logger, "domains", err) {
					return
				}
				q.LocalHosts = append([]string{}, addrs...)
			}
		}
		res, err := do.Store.TopDomains(r.Context(), q)
		if queryError(w, r, opts.Logger, "domains", err) {
			return
		}
		sources := 0
		if do.DNSSources != nil {
			sources = do.DNSSources()
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": res, "dnsSources": sources})
	})
	// The DNS views: the whole network, one Local Host (host=) or one domain (domain=).
	rt.handle(auth.Read, "GET /api/dns", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		bq, err := bandwidthQuery(r, opts.Now())
		if err != nil {
			errorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		var shared []flowdata.SharedAddress
		f := flowdata.DNSFilter{From: bq.From, To: bq.To, Domain: domains.Normalize(r.URL.Query().Get("domain"))}
		if s := r.URL.Query().Get("host"); s != "" {
			key, mac, err := parseSubject(s)
			if err != nil {
				errorJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			if key.IsSingleIP() {
				f.Clients = []string{key.Addr().String()}
			} else {
				// DNS Queries are no Exporter's, and know no MAC: a Device's are those of every
				// address it had.
				device, err := deviceTraffic(r.Context(), opts, mac, bq.From, bq.To, netip.Addr{})
				if queryError(w, r, opts.Logger, "dns", err) {
					return
				}
				addrs, err := do.Store.HostAddresses(r.Context(), flowdata.HostQuery{Host: key, Device: device, From: bq.From, To: bq.To,
					HostGroups: hostGroups(r.Context(), opts)})
				if queryError(w, r, opts.Logger, "dns", err) {
					return
				}
				f.Clients, shared = append([]string{}, addrs...), sharedAddresses(device)
			}
		}
		res, err := do.Store.DNSSummary(r.Context(), f)
		if queryError(w, r, opts.Logger, "dns", err) {
			return
		}
		sources := 0
		if do.DNSSources != nil {
			sources = do.DNSSources()
		}
		writeJSON(w, http.StatusOK, dnsJSON{Result: res, DNSSources: sources, SharedAddresses: shared})
	})
	// The DNS servers a Local Host or Device (host=) sent to, each marked as one of the DNS
	// Data Sources, an Exporter, or other: lookups to "other" ones bypass AdGuard Home.
	rt.handle(auth.Read, "GET /api/dns-servers", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		bq, err := bandwidthQuery(r, opts.Now())
		if err != nil {
			errorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		key, mac, err := parseSubject(r.URL.Query().Get("host"))
		if err != nil {
			errorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		// The servers are listed from the Flows of every Exporter.
		sq := flowdata.DNSServersQuery{From: bq.From, To: bq.To}
		sq.Device, err = deviceTraffic(r.Context(), opts, mac, bq.From, bq.To, netip.Addr{})
		if queryError(w, r, opts.Logger, "dns servers", err) {
			return
		}
		if sq.Device == nil {
			sq.LocalHosts, err = do.Store.HostAddresses(r.Context(), flowdata.HostQuery{Host: key, From: bq.From, To: bq.To,
				HostGroups: hostGroups(r.Context(), opts)})
			if queryError(w, r, opts.Logger, "dns servers", err) {
				return
			}
		}
		servers, err := do.Store.DNSServers(r.Context(), sq)
		if queryError(w, r, opts.Logger, "dns servers", err) {
			return
		}
		known, dnsSources := map[netip.Addr]bool{}, 0
		if do.DNSServerAddrs != nil {
			var settled bool
			// While an address may be missing, a server that isn't known may be one of the
			// DNS Data Sources too, so the page isn't told that there is one to bypass.
			if known, settled = do.DNSServerAddrs(); settled {
				dnsSources = len(known)
			}
		}
		kindOf := func(addr string) string {
			a, _ := netip.ParseAddr(addr)
			switch {
			case known[a.Unmap()]:
				return "source"
			case do.IsExporter != nil && do.IsExporter(a.Unmap()):
				return "exporter"
			}
			return "other"
		}
		// AdGuard Home's or an Exporter's own lookups bypass nothing, as the DNS bypass Rule
		// has it, so what only such an address of the Device used is no bypass.
		addrs := sq.LocalHosts
		if sq.Device != nil {
			addrs = sq.Device.Addresses
		}
		sq.Except = slices.DeleteFunc(slices.Clone(addrs), func(a string) bool { return kindOf(a) == "other" })
		byClients := servers
		if len(sq.Except) > 0 {
			byClients, err = do.Store.DNSServers(r.Context(), sq)
			if queryError(w, r, opts.Logger, "dns servers", err) {
				return
			}
		}
		type server struct {
			flowdata.DNSServer
			// Kind is "source" (a DNS Data Source), "exporter" or "other".
			Kind string `json:"kind"`
			// Bypass says that DNS to it bypasses the DNS Data Sources.
			Bypass bool `json:"bypass"`
		}
		out := []server{}
		for _, s := range servers {
			kind := kindOf(s.Server)
			bypass := kind == "other" && dnsSources > 0 &&
				slices.ContainsFunc(byClients, func(c flowdata.DNSServer) bool { return c.Server == s.Server && c.Port == s.Port })
			out = append(out, server{s, kind, bypass})
		}
		writeJSON(w, http.StatusOK, map[string]any{"servers": out, "dnsSources": dnsSources})
	})
	rt.handle(auth.Read, "GET /api/remote-ips/{ip}/names", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		ip, err := netip.ParseAddr(r.PathValue("ip"))
		if err != nil || ip.Zone() != "" {
			errorJSON(w, http.StatusBadRequest, "not an IP address")
			return
		}
		now := opts.Now()
		names, err := do.Store.RemoteNames(r.Context(), ip, now.Add(-remoteNamesWindow), now.Add(time.Minute), 20)
		if queryError(w, r, opts.Logger, "remote IP names", err) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"names": names, "days": int(remoteNamesWindow.Hours() / 24)})
	})
}
