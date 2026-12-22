package httpserver

import (
	"context"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"net/http"
	"sort"
	"time"

	"github.com/jkop-xyz/flowmon/internal/routeros"
)

// RouterOSInfo is what MikroTik says about RouterOS. *routeros.Client is one.
type RouterOSInfo interface {
	// Latest is the newest release on a channel.
	Latest(ctx context.Context, installed, channel string) (routeros.Release, error)
	// Released is when a version came out.
	Released(ctx context.Context, version string) (routeros.Release, error)
	// Notices are MikroTik's security notices, newest first.
	Notices(ctx context.Context) ([]routeros.Notice, error)
}

type softwareJSON struct {
	Source          string    `json:"source"`
	Name            string    `json:"name"`
	Version         string    `json:"version"`
	Board           string    `json:"board,omitempty"`
	Firmware        string    `json:"firmware,omitempty"`
	FirmwareUpgrade string    `json:"firmwareUpgrade,omitempty"`
	Seen            time.Time `json:"seen"`
	// Released is when Version came out; absent when unknown.
	Released *time.Time `json:"released,omitempty"`
	Channel  string     `json:"channel"`
	// Latest is the newest release on Channel; absent when it couldn't be learned, and
	// LatestError says why.
	Latest      *routeros.Release `json:"latest,omitempty"`
	LatestError string            `json:"latestError,omitempty"`
	// UpdateAvailable is whether Latest is newer than Version.
	UpdateAvailable bool `json:"updateAvailable"`
}

// mikrotikWait bounds how long the Overview waits for MikroTik.
const mikrotikWait = 8 * time.Second

func registerRouterOS(rt *router, opts Options) {
	// What each SNMP device runs, the newest RouterOS on its update channel, and
	// MikroTik's security notices when any device runs RouterOS.
	rt.handle(auth.Read, "GET /api/overview/routeros", func(w http.ResponseWriter, r *http.Request) {
		out := []softwareJSON{}
		res := map[string]any{"devices": out, "notices": []routeros.Notice{}}
		if opts.InterfaceCounters == nil || opts.Sources == nil {
			writeJSON(w, http.StatusOK, res)
			return
		}
		running, err := opts.InterfaceCounters.Software(r.Context())
		if queryError(w, r, opts.Logger, "device software", err) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), mikrotikWait)
		defer cancel()
		for _, src := range opts.Sources.List() {
			sw, ok := running[src.ID]
			if src.Kind != "snmp" || !src.Enabled || !ok {
				continue
			}
			d := softwareJSON{Source: src.ID, Name: src.Name, Version: sw.Version, Board: sw.Board, Firmware: sw.Firmware,
				FirmwareUpgrade: sw.FirmwareUpgrade, Seen: sw.Seen, Channel: src.Settings["update_channel"]}
			if d.Channel == "" {
				d.Channel = routeros.DefaultChannel
			}
			if opts.RouterOS != nil {
				if rel, err := opts.RouterOS.Released(ctx, sw.Version); err == nil {
					d.Released = &rel.Released
				}
				rel, err := opts.RouterOS.Latest(ctx, sw.Version, d.Channel)
				if err != nil {
					d.LatestError = err.Error()
				} else {
					d.Latest = &rel
					c, ok := routeros.Compare(sw.Version, rel.Version)
					d.UpdateAvailable = ok && c < 0
				}
			}
			out = append(out, d)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		res["devices"] = out
		if len(out) > 0 && opts.RouterOS != nil {
			if ns, err := opts.RouterOS.Notices(ctx); err != nil {
				res["noticesError"] = err.Error()
			} else {
				res["notices"] = ns
			}
		}
		writeJSON(w, http.StatusOK, res)
	})
}
