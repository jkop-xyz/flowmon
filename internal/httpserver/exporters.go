package httpserver

import (
	"context"
	"errors"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/jkop-xyz/flowmon/internal/collector"
	"github.com/jkop-xyz/flowmon/internal/exporters"
)

// currentUser is the logged-in user's name, set by requireSession.
func currentUser(ctx context.Context) string {
	if p, ok := auth.PrincipalFrom(ctx); ok {
		if p.Token != nil {
			return p.Username + " (token " + p.Token.Name + ")"
		}
		return p.Username
	}
	return "unknown"
}

// CollectionStatus is the collector's status with the registry's decisions merged in, as
// the Sources page shows it. Nothing from the registry changes when reg is nil.
func CollectionStatus(c interface{ Status() collector.Status }, reg *exporters.Registry) collector.Status {
	st := collector.Status{Listeners: []collector.ListenerStatus{}, Exporters: []collector.ExporterStatus{}}
	if c != nil {
		st = c.Status()
	}
	mergeExporterStatus(&st, reg)
	return st
}

// summarizer is a collector that can report its status without formatting Templates.
type summarizer interface{ Summary() collector.Status }

var _ summarizer = (*collector.Collector)(nil)

// CollectionSummary is CollectionStatus without the Templates' contents, for callers
// that only need counters and approvals.
func CollectionSummary(c interface{ Status() collector.Status }, reg *exporters.Registry) collector.Status {
	s, ok := c.(summarizer)
	if !ok {
		return CollectionStatus(c, reg)
	}
	st := s.Summary()
	mergeExporterStatus(&st, reg)
	return st
}

// mergeExporterStatus adds names and roles from the registry, and approved or ignored
// Exporters the collector doesn't track: approved ones that haven't sent anything since
// Flowmon started, and ignored ones that haven't sent anything recently.
func mergeExporterStatus(st *collector.Status, reg *exporters.Registry) {
	if reg == nil {
		return
	}
	seen := map[string]bool{}
	for i := range st.Exporters {
		e := &st.Exporters[i]
		seen[e.Address] = true
		if a, err := netip.ParseAddr(e.Address); err == nil {
			// The approval is the saved decision: the collector only takes it up when the
			// Exporter's next datagram arrives (#59).
			e.Approval = string(exporters.StatusPending)
			if c, ok := reg.Config(a); ok {
				e.Approval = string(c.Status)
				e.Name, e.Role, e.ClassificationMode = c.Name, string(c.Role), string(c.ClassificationMode)
				e.SamplingRate = c.SamplingRate
				e.Subnets, e.MultiplePoints = prefixStrings(c.Subnets), c.MultiplePoints
			}
		}
	}
	for _, c := range reg.Configs() {
		if seen[c.Address.String()] {
			continue
		}
		st.Exporters = append(st.Exporters, collector.ExporterStatus{
			Address: c.Address.String(), Approval: string(c.Status), Seen: false,
			Name: c.Name, Role: string(c.Role), ClassificationMode: string(c.ClassificationMode), SamplingRate: c.SamplingRate,
			Subnets: prefixStrings(c.Subnets), MultiplePoints: c.MultiplePoints,
			ObservationDomains: []uint32{}, Deviations: []collector.DeviationStatus{},
			Templates: []collector.TemplateStatus{}, Findings: []collector.Finding{},
		})
	}
}

// ExporterOption is one entry of the global Exporter filter.
type ExporterOption struct {
	Address string `json:"address"`
	Name    string `json:"name"`
}

func registerExporters(rt *router, opts Options) {
	reg := opts.Exporters
	if reg == nil {
		return
	}
	address := func(w http.ResponseWriter, r *http.Request) (netip.Addr, bool) {
		a, err := netip.ParseAddr(r.PathValue("address"))
		if err != nil {
			errorJSON(w, http.StatusBadRequest, "invalid Exporter address")
			return netip.Addr{}, false
		}
		return a.Unmap(), true
	}
	decided := func(w http.ResponseWriter, c exporters.Config, err error) {
		switch {
		case errors.Is(err, exporters.ErrUnsupportedRole), errors.Is(err, exporters.ErrUnsupportedMode), errors.Is(err, exporters.ErrNameTooLong),
			errors.Is(err, exporters.ErrNoSubnets), errors.Is(err, exporters.ErrBroadSubnet), errors.Is(err, exporters.ErrTooManySubnets),
			errors.Is(err, exporters.ErrNotApproved), errors.Is(err, exporters.ErrNotIgnored):
			errorJSON(w, http.StatusBadRequest, err.Error()[len("exporters: "):])
		case err != nil:
			opts.Logger.Error("saving exporter decision", "err", err)
			errorJSON(w, http.StatusInternalServerError, "couldn't save the decision")
		default:
			writeJSON(w, http.StatusOK, c)
		}
	}

	rt.handle(auth.Read, "GET /api/exporters/options", func(w http.ResponseWriter, _ *http.Request) {
		out := []ExporterOption{}
		for _, c := range reg.Configs() {
			if c.Status == exporters.StatusApproved {
				out = append(out, ExporterOption{Address: c.Address.String(), Name: c.Name})
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	rt.handle(auth.ExportersWrite, "POST /api/exporters/{address}/approve", func(w http.ResponseWriter, r *http.Request) {
		a, ok := address(w, r)
		if !ok {
			return
		}
		var req struct {
			Name               string                       `json:"name"`
			ClassificationMode exporters.ClassificationMode `json:"classificationMode"`
			countingRequest
		}
		if !readJSON(w, r, &req) {
			return
		}
		counting, ok := req.counting(w)
		if !ok {
			return
		}
		c, err := reg.Approve(r.Context(), a, counting, req.ClassificationMode, req.Name, currentUser(r.Context()))
		if err == nil {
			opts.Logger.Info("exporter approved", "exporter", a.String(), "by", c.DecidedBy)
		}
		decided(w, c, err)
	})
	rt.handle(auth.ExportersWrite, "POST /api/exporters/{address}/ignore", func(w http.ResponseWriter, r *http.Request) {
		a, ok := address(w, r)
		if !ok {
			return
		}
		c, err := reg.Ignore(r.Context(), a, currentUser(r.Context()))
		if err == nil {
			opts.Logger.Info("exporter ignored", "exporter", a.String(), "by", c.DecidedBy)
		}
		decided(w, c, err)
	})
	rt.handle(auth.ExportersWrite, "POST /api/exporters/{address}/receive", func(w http.ResponseWriter, r *http.Request) {
		a, ok := address(w, r)
		if !ok {
			return
		}
		c, err := reg.Receive(r.Context(), a, currentUser(r.Context()))
		if err == nil {
			opts.Logger.Info("exporter received again", "exporter", a.String(), "by", c.DecidedBy)
		}
		decided(w, c, err)
	})
	rt.handle(auth.ExportersWrite, "PUT /api/exporters/{address}/counting", func(w http.ResponseWriter, r *http.Request) {
		a, ok := address(w, r)
		if !ok {
			return
		}
		var req countingRequest
		if !readJSON(w, r, &req) {
			return
		}
		counting, ok := req.counting(w)
		if !ok {
			return
		}
		before, _ := reg.Config(a)
		c, err := reg.SetCounting(r.Context(), a, counting, currentUser(r.Context()))
		if err == nil && (before.Role != c.Role || !slices.Equal(before.Subnets, c.Subnets)) {
			// Which Flows count changes from now on, so charts mark when.
			what := "role set to " + string(c.Role)
			if c.Role == exporters.RoleInternal {
				what += ", LAN subnets " + prefixList(c.Subnets)
			}
			if opts.Interfaces != nil && opts.Interfaces.Changes != nil {
				if err := opts.Interfaces.Changes.AddClassificationChange(r.Context(), a, opts.Now(), what+" (by "+c.DecidedBy+")"); err != nil {
					opts.Logger.Warn("recording the counting change", "err", err)
				}
			}
			opts.Logger.Info("exporter counting changed", "exporter", a.String(), "role", c.Role, "subnets", c.Subnets,
				"multiple_points", c.MultiplePoints, "by", c.DecidedBy)
		}
		decided(w, c, err)
	})
	rt.handle(auth.ExportersWrite, "PUT /api/exporters/{address}/sampling", func(w http.ResponseWriter, r *http.Request) {
		a, ok := address(w, r)
		if !ok {
			return
		}
		var req struct {
			// Rate is N for 1 in N packets; 0 for none.
			Rate uint32 `json:"samplingRate"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		before := reg.SamplingRate(a)
		c, err := reg.SetSamplingRate(r.Context(), a, req.Rate, currentUser(r.Context()))
		switch {
		case errors.Is(err, exporters.ErrSamplingRate), errors.Is(err, exporters.ErrNotApproved):
			errorJSON(w, http.StatusBadRequest, err.Error()[len("exporters: "):])
			return
		case err != nil:
			opts.Logger.Error("saving sampling rate", "err", err)
			errorJSON(w, http.StatusInternalServerError, "couldn't save the sampling rate")
			return
		}
		if c.SamplingRate != before {
			what := "sampling rate set by hand to 1 in " + strconv.FormatUint(uint64(c.SamplingRate), 10)
			if c.SamplingRate == 0 {
				what = "sampling rate set by hand removed"
			}
			// Volumes from then on are scaled differently, so charts mark when.
			if opts.Interfaces != nil && opts.Interfaces.Changes != nil {
				if err := opts.Interfaces.Changes.AddClassificationChange(r.Context(), a, opts.Now(), what+" (by "+c.DecidedBy+")"); err != nil {
					opts.Logger.Warn("recording the sampling change", "err", err)
				}
			}
			opts.Logger.Info("sampling rate changed", "exporter", a.String(), "rate", c.SamplingRate, "by", c.DecidedBy)
		}
		writeJSON(w, http.StatusOK, c)
	})
	rt.handle(auth.ExportersWrite, "DELETE /api/exporters/{address}", func(w http.ResponseWriter, r *http.Request) {
		a, ok := address(w, r)
		if !ok {
			return
		}
		if err := reg.Forget(r.Context(), a); err != nil {
			opts.Logger.Error("forgetting exporter", "err", err)
			errorJSON(w, http.StatusInternalServerError, "couldn't forget the Exporter")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
}

// countingRequest is how an Exporter's Flows are counted, as the API takes it.
type countingRequest struct {
	Role           exporters.Role `json:"role"`
	Subnets        []string       `json:"subnets"`
	MultiplePoints bool           `json:"multiplePoints"`
}

func (q countingRequest) counting(w http.ResponseWriter) (exporters.Counting, bool) {
	c := exporters.Counting{Role: q.Role, MultiplePoints: q.MultiplePoints}
	for _, s := range q.Subnets {
		p, err := netip.ParsePrefix(strings.TrimSpace(s))
		if err != nil {
			errorJSON(w, http.StatusBadRequest, s+" is not a subnet such as 192.168.88.0/24")
			return c, false
		}
		c.Subnets = append(c.Subnets, p)
	}
	return c, true
}

func prefixList(ps []netip.Prefix) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = p.String()
	}
	return strings.Join(s, ", ")
}
