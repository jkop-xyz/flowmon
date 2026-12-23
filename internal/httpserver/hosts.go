package httpserver

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/flowdata"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/hosts"
)

// HostOptions wires Host Labels, Host Names and the Local Host screens.
type HostOptions struct {
	Store interface {
		HostDetail(ctx context.Context, q flowdata.HostQuery) (flowdata.HostSummary, error)
		HostTraffic(ctx context.Context, q flowdata.HostQuery) (flowdata.HostTrafficResult, error)
		HostAddresses(ctx context.Context, q flowdata.HostQuery) ([]string, error)
		HostPeers(ctx context.Context, q flowdata.PeersQuery) (flowdata.PeersResult, error)
		RemoteCoverage(ctx context.Context, q flowdata.RemoteQuery) (flowdata.Coverage, error)
		TopRemoteIPs(ctx context.Context, q flowdata.RemoteQuery) (flowdata.RemoteResult, error)
	}
	Directory *hosts.Directory
}

type labelJSON struct {
	ID        string    `json:"id"`
	Prefix    string    `json:"prefix"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func toLabelJSON(l appstore.HostLabel) labelJSON {
	return labelJSON{ID: l.ID, Prefix: hosts.KeyString(l.Prefix), Name: l.Name, CreatedAt: l.CreatedAt, UpdatedAt: l.UpdatedAt}
}

// hostNameJSON is a Host Name with, for an address, the Device that used it last: the UI
// names an address by its Device first (#312).
type hostNameJSON struct {
	hosts.Name
	Device *deviceRefJSON `json:"device,omitempty"`
}

// hostGroups returns the prefixes whose addresses count as one Local Host.
func hostGroups(ctx context.Context, opts Options) []netip.Prefix {
	if opts.Hosts == nil || opts.Hosts.Directory == nil {
		return nil
	}
	return opts.Hosts.Directory.Groups(ctx)
}

func registerHosts(rt *router, opts Options) {
	ho := opts.Hosts
	directory := func(w http.ResponseWriter) bool {
		if ho == nil || ho.Directory == nil {
			errorJSON(w, http.StatusServiceUnavailable, "Host Labels are not available")
			return false
		}
		return true
	}
	labelError := func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, hosts.ErrInvalid):
			errorJSON(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, appstore.ErrExists):
			errorJSON(w, http.StatusConflict, "that address or prefix already has a label")
		case errors.Is(err, appstore.ErrNotFound):
			errorJSON(w, http.StatusNotFound, "no such label")
		case errors.Is(err, hosts.ErrUnavailable):
			errorJSON(w, http.StatusServiceUnavailable, "the App Store is unavailable, so labels can't be changed")
		default:
			opts.Logger.Error("host label", "err", err)
			errorJSON(w, http.StatusInternalServerError, "saving the label failed")
		}
	}

	rt.handle(auth.Read, "GET /api/host-labels", func(w http.ResponseWriter, r *http.Request) {
		if !directory(w) {
			return
		}
		out := []labelJSON{}
		for _, l := range ho.Directory.Labels(r.Context()) {
			out = append(out, toLabelJSON(l))
		}
		writeJSON(w, http.StatusOK, map[string]any{"labels": out})
	})
	type labelRequest struct {
		Prefix string `json:"prefix"`
		Name   string `json:"name"`
	}
	rt.handle(auth.LabelsWrite, "POST /api/host-labels", func(w http.ResponseWriter, r *http.Request) {
		var req labelRequest
		if !directory(w) || !readJSON(w, r, &req) {
			return
		}
		l, err := ho.Directory.Create(r.Context(), hosts.LabelInput(req))
		if err != nil {
			labelError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, toLabelJSON(l))
	})
	rt.handle(auth.LabelsWrite, "PUT /api/host-labels/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req labelRequest
		if !directory(w) || !readJSON(w, r, &req) {
			return
		}
		l, err := ho.Directory.Update(r.Context(), r.PathValue("id"), hosts.LabelInput(req))
		if err != nil {
			labelError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, toLabelJSON(l))
	})
	rt.handle(auth.LabelsWrite, "DELETE /api/host-labels/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !directory(w) {
			return
		}
		if err := ho.Directory.Delete(r.Context(), r.PathValue("id")); err != nil {
			labelError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	rt.handle(auth.Read, "GET /api/host-names", func(w http.ResponseWriter, r *http.Request) {
		if !directory(w) {
			return
		}
		raw := r.URL.Query()["host"]
		if len(raw) > maxNames {
			errorJSON(w, http.StatusBadRequest, "at most 200 Local Hosts at a time")
			return
		}
		// A value that is no Local Host is left out of the answer, so one bad value
		// never blanks the names of the rest of a batch.
		keys := make(map[string]netip.Prefix, len(raw))
		prefixes := make([]netip.Prefix, 0, len(raw))
		for _, s := range raw {
			if k, err := hosts.ParseKey(s); err == nil {
				keys[s] = k
				prefixes = append(prefixes, k)
			}
		}
		names := ho.Directory.Names(r.Context(), prefixes)
		snap := opts.links.snapshot(r.Context())
		now := opts.Now()
		// Keyed by the Local Host as the client sent it, so it can match its own strings.
		out := make(map[string]hostNameJSON, len(keys))
		for s, k := range keys {
			n := hostNameJSON{Name: names[k]}
			if snap != nil && k.IsSingleIP() {
				if m, ok := snap.lastDeviceAt(k.Addr(), now); ok {
					n.Device = snap.deviceRef(m)
				}
			}
			out[s] = n
		}
		writeJSON(w, http.StatusOK, map[string]any{"names": out})
	})

	// subjectQuery reads the host parameter and the range. A Device (mac is set) is not in the
	// query yet: ofDevice adds its traffic, over the range the answer covers.
	subjectQuery := func(w http.ResponseWriter, r *http.Request) (q flowdata.HostQuery, mac flow.MAC, ok bool) {
		if ho == nil || ho.Store == nil {
			errorJSON(w, http.StatusServiceUnavailable, "flow store not available")
			return q, mac, false
		}
		key, mac, err := parseSubject(r.URL.Query().Get("host"))
		if err != nil {
			errorJSON(w, http.StatusBadRequest, err.Error())
			return q, mac, false
		}
		bq, err := bandwidthQuery(r, opts.Now())
		if err != nil {
			errorJSON(w, http.StatusBadRequest, err.Error())
			return q, mac, false
		}
		return flowdata.HostQuery{Host: key, From: bq.From, To: bq.To, Exporter: bq.Exporter,
			HostGroups: hostGroups(r.Context(), opts)}, mac, true
	}
	hostQuery := func(w http.ResponseWriter, r *http.Request) (flowdata.HostQuery, flow.MAC, bool) {
		q, mac, ok := subjectQuery(w, r)
		if !ok {
			return q, mac, false
		}
		q, err := ofDevice(r.Context(), opts, q, mac)
		return q, mac, !queryError(w, r, opts.Logger, "device traffic", err)
	}
	rt.handle(auth.Read, "GET /api/local-hosts/summary", func(w http.ResponseWriter, r *http.Request) {
		q, _, ok := hostQuery(w, r)
		if !ok {
			return
		}
		res, err := ho.Store.HostDetail(r.Context(), q)
		if queryError(w, r, opts.Logger, "local host", err) {
			return
		}
		writeJSON(w, http.StatusOK, withIncomplete{Result: res, IncompleteFrom: incompleteFrom(opts)})
	})
	rt.handle(auth.Read, "GET /api/local-hosts/traffic", func(w http.ResponseWriter, r *http.Request) {
		q, _, ok := hostQuery(w, r)
		if !ok {
			return
		}
		res, err := ho.Store.HostTraffic(r.Context(), q)
		if queryError(w, r, opts.Logger, "local host traffic", err) {
			return
		}
		writeJSON(w, http.StatusOK, withIncomplete{Result: res, IncompleteFrom: incompleteFrom(opts)})
	})
	// The Talked to table (#311): a Local Host's or Device's Peers per service. Up to a day
	// of raw Flows it is exact, with services. Longer, or older than the raw Flows kept, it
	// is the Remote IP lists and Local Peers, which have no service per Peer, and says it
	// is not exact and why.
	rt.handle(auth.Read, "GET /api/local-hosts/peers", func(w http.ResponseWriter, r *http.Request) {
		q, mac, ok := hostQuery(w, r)
		if !ok {
			return
		}
		pq := flowdata.PeersQuery{From: q.From, To: q.To, Exporter: q.Exporter, Device: q.Device}
		if q.Device == nil {
			addrs, err := ho.Store.HostAddresses(r.Context(), q)
			if queryError(w, r, opts.Logger, "local host addresses", err) {
				return
			}
			pq.LocalHosts = addrs
		}
		res, err := ho.Store.HostPeers(r.Context(), pq)
		if queryError(w, r, opts.Logger, "local host peers", err) {
			return
		}
		var shared []flowdata.SharedAddress
		if !res.Exact {
			reason := res.Reason
			if res, shared, ok = peersFromLists(w, r, opts, q, mac); !ok {
				return
			}
			res.Reason = reason
		}
		writeJSON(w, http.StatusOK, withIncomplete{Result: res, IncompleteFrom: incompleteFrom(opts), SharedAddresses: shared})
	})
	rt.handle(auth.Read, "GET /api/local-hosts/remote-ips", func(w http.ResponseWriter, r *http.Request) {
		q, mac, ok := subjectQuery(w, r)
		if !ok {
			return
		}
		limit := 20
		if s := r.URL.Query().Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > flowdata.MaxTopLimit {
				errorJSON(w, http.StatusBadRequest, "limit must be between 1 and 300")
				return
			}
			limit = n
		}
		rq := flowdata.RemoteQuery{From: q.From, To: q.To, Exporter: q.Exporter, Limit: limit, Now: opts.Now()}
		if !remoteSort(w, r, &rq) {
			return
		}
		cov, err := ho.Store.RemoteCoverage(r.Context(), rq)
		if queryError(w, r, opts.Logger, "local host remote IPs", err) {
			return
		}
		q, err = ofDevice(r.Context(), opts, during(q, cov), mac)
		if queryError(w, r, opts.Logger, "device traffic", err) {
			return
		}
		rq.LocalHosts, err = ho.Store.HostAddresses(r.Context(), q)
		if queryError(w, r, opts.Logger, "local host addresses", err) {
			return
		}
		res, err := ho.Store.TopRemoteIPs(r.Context(), rq)
		if queryError(w, r, opts.Logger, "local host remote IPs", err) {
			return
		}
		writeJSON(w, http.StatusOK, withIncomplete{Result: res, IncompleteFrom: incompleteFrom(opts), SharedAddresses: sharedAddresses(q.Device)})
	})
}

// ofDevice is q about the Device mac: the traffic that counts as the Device's in q's range. A
// zero mac leaves q about its Local Host.
func ofDevice(ctx context.Context, opts Options, q flowdata.HostQuery, mac flow.MAC) (flowdata.HostQuery, error) {
	var err error
	q.Device, err = deviceTraffic(ctx, opts, mac, q.From, q.To, q.Exporter)
	return q, err
}

// peersFromLists answers a Talked to table from Top Remote IPs and the Local Peers of the
// Rollups, for a range raw Flows can't answer. Their rows have no service. The Remote IP
// lists count whole hours or days, and the Local Peers are read over the same time. The
// lists know no MAC, so for a Device they count everything on its addresses, and shared says
// which of those another Device had as well.
func peersFromLists(w http.ResponseWriter, r *http.Request, opts Options, q flowdata.HostQuery, mac flow.MAC) (res flowdata.PeersResult, shared []flowdata.SharedAddress, ok bool) {
	ho := opts.Hosts
	res.Items = []flowdata.PeerRow{}
	rq := flowdata.RemoteQuery{From: q.From, To: q.To, Exporter: q.Exporter, Limit: peerListRows, Now: opts.Now()}
	cov, err := ho.Store.RemoteCoverage(r.Context(), rq)
	if queryError(w, r, opts.Logger, "local host remote IPs", err) {
		return res, nil, false
	}
	res.From, res.To, res.Source = cov.From, cov.To, cov.Source
	q, err = ofDevice(r.Context(), opts, during(q, cov), mac)
	if queryError(w, r, opts.Logger, "device traffic", err) {
		return res, nil, false
	}
	rq.LocalHosts, err = ho.Store.HostAddresses(r.Context(), q)
	if queryError(w, r, opts.Logger, "local host addresses", err) {
		return res, nil, false
	}
	remote, err := ho.Store.TopRemoteIPs(r.Context(), rq)
	if queryError(w, r, opts.Logger, "local host remote IPs", err) {
		return res, nil, false
	}
	q.Limit = peerListRows
	detail, err := ho.Store.HostDetail(r.Context(), q)
	if queryError(w, r, opts.Logger, "local host", err) {
		return res, nil, false
	}
	for _, it := range remote.Items {
		res.Items = append(res.Items, flowdata.PeerRow{Peer: it.RemoteIP, Kind: flowdata.PeerKindRemote, Country: it.Country,
			ReceivedBytes: it.ReceivedBytes, SentBytes: it.SentBytes, TotalBytes: it.TotalBytes, Flows: it.Flows, EstimatedBytes: it.EstimatedBytes})
	}
	for _, it := range detail.LocalPeers {
		res.Items = append(res.Items, flowdata.PeerRow{Peer: it.Host, Kind: flowdata.PeerKindLocal, Addresses: it.Addresses,
			ReceivedBytes: it.ReceivedBytes, SentBytes: it.SentBytes, TotalBytes: it.TotalBytes, Flows: it.Flows, EstimatedBytes: it.EstimatedBytes})
	}
	slices.SortStableFunc(res.Items, func(a, b flowdata.PeerRow) int { return cmp.Compare(b.TotalBytes, a.TotalBytes) })
	res.Truncated = remote.Count > len(remote.Items) || len(detail.LocalPeers) == peerListRows
	return res, sharedAddresses(q.Device), true
}

// during is q over the time cov counts, cut to the longest range a query accepts.
func during(q flowdata.HostQuery, cov flowdata.Coverage) flowdata.HostQuery {
	q.From, q.To = cov.From, cov.To
	if longest := q.To.Add(-flowdata.MaxRange); q.From.Before(longest) {
		q.From = longest
	}
	return q
}

// peerListRows is how many Remote IPs and how many Local Peers the fallback lists.
const peerListRows = 200

// devicePrefix marks a host parameter that names a Device: "device:aa:bb:cc:dd:ee:ff".
const devicePrefix = "device:"

// parseSubject reads a host parameter: a Local Host (an address or prefix), or a Device.
func parseSubject(s string) (netip.Prefix, flow.MAC, error) {
	if rest, ok := strings.CutPrefix(s, devicePrefix); ok {
		m, err := flow.ParseMAC(strings.ToLower(rest))
		if err != nil || m.IsZero() {
			return netip.Prefix{}, flow.MAC{}, errors.New("host must be an IP address, a prefix or device:<MAC>")
		}
		return netip.Prefix{}, m, nil
	}
	key, err := hosts.ParseKey(s)
	if err != nil {
		return netip.Prefix{}, flow.MAC{}, errors.New("host must be an IP address, a prefix or device:<MAC>")
	}
	return key, flow.MAC{}, nil
}
