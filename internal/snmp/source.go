package snmp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/routeros"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// SourceInterval is how often an SNMP Data Source polls every interface.
const SourceInterval = time.Minute

// SourceOptions configure the SNMP Data Source kind.
type SourceOptions struct {
	// Writer stores Interface Counters, Interfaces the interfaces as they are now.
	Writer     series.Writer
	Interfaces series.InterfaceWriter
	// Health stores Device Health readings and HealthState what the poll says about the
	// device; nil skips reading Device Health.
	Health      series.HealthWriter
	HealthState series.HealthStateWriter
	// Dial opens a device's agent; Dial with gosnmp when nil. Tests replace it.
	Dial     func(c Config) (TableReader, error)
	Interval time.Duration
	Now      func() time.Time
	Logger   *slog.Logger
	// Names, if set, is called after each poll with the interfaces' names, so an
	// Exporter's Interfaces get them (see ExporterOf).
	Names func(src datasource.Source, names map[uint32]string, at time.Time)
	// Neighbors, if set, is given each poll's neighbor tables, for Devices.
	Neighbors func(ctx context.Context, src datasource.Source, at time.Time, ns []Neighbor) error
}

// SourceKind is the SNMP Data Source kind (ADR 0005): any device, polled every minute
// into Interface Counters.
type SourceKind struct{ opts SourceOptions }

// NewSourceKind returns the kind.
func NewSourceKind(opts SourceOptions) *SourceKind {
	if opts.Dial == nil {
		opts.Dial = dialTable
	}
	if opts.Interval == 0 {
		opts.Interval = SourceInterval
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &SourceKind{opts: opts}
}

func dialTable(c Config) (TableReader, error) { return Dial(c, netip.Addr{}) }

var (
	authOptions = []string{"", "MD5", "SHA", "SHA224", "SHA256", "SHA384", "SHA512"}
	privOptions = []string{"", "DES", "AES", "AES192", "AES256"}
)

// Info describes the kind.
func (k *SourceKind) Info() datasource.KindInfo {
	return datasource.KindInfo{
		Name:     "snmp",
		Title:    "SNMP device",
		Category: datasource.CategoryEnrichment,
		Description: "Polls every interface of a router, switch, access point or NAS over SNMP each minute: traffic, " +
			"errors, discards, speed and whether it is up, and its health: uptime, CPU, memory, and on MikroTik its " +
			"temperatures, voltage, Wi-Fi clients and RouterOS version, which the Overview compares with MikroTik's newest. Kept per minute and hour for the Rollup retentions under " +
			"Settings › Retention. Allow SNMP only from Flowmon's address on the device.",
		Fields: []datasource.Field{
			{Key: "address", Label: "Address", Type: datasource.FieldText, Required: true, Endpoint: true,
				Help: "The device's address or name, with :port if it isn't 161."},
			{Key: "version", Label: "Version", Type: datasource.FieldSelect, Options: []string{"v3", "v2c"}, Default: "v3"},
			{Key: "community", Label: "Community (SNMPv2c)", Type: datasource.FieldSecret,
				Used: func(s datasource.Settings) bool { return s["version"] == "v2c" }},
			{Key: "user", Label: "User (SNMPv3)", Type: datasource.FieldText, Help: "On RouterOS, the community's name."},
			{Key: "auth_protocol", Label: "Authentication", Type: datasource.FieldSelect, Options: authOptions},
			{Key: "auth_password", Label: "Authentication password", Type: datasource.FieldSecret,
				Used: func(s datasource.Settings) bool { return s["version"] != "v2c" && s["auth_protocol"] != "" }},
			{Key: "priv_protocol", Label: "Privacy (encryption)", Type: datasource.FieldSelect, Options: privOptions},
			{Key: "priv_password", Label: "Privacy password", Type: datasource.FieldSecret,
				Used: func(s datasource.Settings) bool { return s["version"] != "v2c" && s["priv_protocol"] != "" }},
			{Key: "exporter", Label: "Exporter", Type: datasource.FieldText,
				Help: "The Exporter this device is, for its interface names and Reconciliation, when it isn't the address above."},
			{Key: "overhead", Label: "Layer-2 overhead per packet", Type: datasource.FieldSelect, Options: overheadOptions(), Default: "ethernet",
				Help: "What its interface counters count beyond the IP packet, for Reconciliation: Ethernet 14 B, with VLAN 18 B, PPPoE 22 B."},
			{Key: "overhead_bytes", Label: "Custom overhead (bytes)", Type: datasource.FieldText, Help: "With a custom overhead: 0 to 64."},
			{Key: "update_channel", Label: "RouterOS update channel", Type: datasource.FieldSelect, Options: routeros.Channels, Default: routeros.DefaultChannel,
				Help: "On MikroTik, the channel under System › Packages › Check For Updates: the Overview shows its newest version."},
		},
	}
}

// ConfigOf turns a source's settings into an agent Config.
func ConfigOf(s datasource.Settings) Config {
	bytes, _ := strconv.Atoi(s["overhead_bytes"])
	return Config{Enabled: true, Version: s["version"], Target: s["address"], Community: s["community"], User: s["user"],
		AuthProtocol: s["auth_protocol"], AuthPassword: s["auth_password"], PrivProtocol: s["priv_protocol"], PrivPassword: s["priv_password"],
		Overhead: s["overhead"], OverheadBytes: bytes}
}

// SettingsOf turns an Exporter's SNMP Config into a source's settings, for moving them.
func SettingsOf(c Config, exporter netip.Addr) datasource.Settings {
	s := datasource.Settings{"address": c.Target, "version": c.Version, "community": c.Community, "user": c.User,
		"auth_protocol": c.AuthProtocol, "auth_password": c.AuthPassword, "priv_protocol": c.PrivProtocol, "priv_password": c.PrivPassword,
		"exporter": exporter.String(), "overhead": c.Overhead}
	if s["address"] == "" {
		s["address"] = exporter.String()
	}
	if c.Overhead == "custom" {
		s["overhead_bytes"] = strconv.Itoa(c.OverheadBytes)
	}
	return s
}

// ExporterOf returns the Exporter an SNMP source is: its exporter setting, else its
// address when that is an IP address.
func ExporterOf(s datasource.Settings) (netip.Addr, bool) {
	if e := s["exporter"]; e != "" {
		a, err := netip.ParseAddr(e)
		return a.Unmap(), err == nil
	}
	host, _, err := splitTarget(s["address"])
	if err != nil {
		return netip.Addr{}, false
	}
	a, err := netip.ParseAddr(host)
	return a.Unmap(), err == nil
}

func overheadOptions() []string {
	out := make([]string, 0, len(OverheadPresets)+1)
	for k := range OverheadPresets {
		out = append(out, k)
	}
	sort.Strings(out)
	return append(out, "custom")
}

// Validate checks the SNMP settings.
func (k *SourceKind) Validate(s datasource.Settings) error {
	c := ConfigOf(s)
	if e := s["exporter"]; e != "" {
		if _, err := netip.ParseAddr(e); err != nil {
			return &datasource.InvalidError{Field: "exporter", Msg: "The Exporter is its IP address, as the Sources page lists it."}
		}
	}
	if c.Version == "v2c" && c.Community == "" {
		return &datasource.InvalidError{Field: "community", Msg: "SNMPv2c needs a community."}
	}
	switch err := c.Validate(); {
	case errors.Is(err, ErrV3User):
		return &datasource.InvalidError{Field: "user", Msg: "SNMPv3 needs a user."}
	case errors.Is(err, ErrPriv):
		return &datasource.InvalidError{Field: "priv_protocol", Msg: "Privacy needs authentication."}
	case errors.Is(err, ErrTarget):
		return &datasource.InvalidError{Field: "address", Msg: "The address must be host or host:port."}
	case errors.Is(err, ErrOverhead):
		return &datasource.InvalidError{Field: "overhead_bytes", Msg: "A custom overhead is 0 to 64 bytes."}
	case err != nil:
		return err
	}
	return nil
}

// Test reads the interface table once.
func (k *SourceKind) Test(ctx context.Context, s datasource.Settings) (string, error) {
	a, err := k.opts.Dial(ConfigOf(s))
	if err != nil {
		return "", err
	}
	defer a.Close()
	t, err := a.Table(ctx)
	if err != nil {
		return "", err
	}
	up := 0
	for _, r := range t.Rows {
		if r.Up {
			up++
		}
	}
	msg := fmt.Sprintf("Connected: %d interfaces, %d up.", len(t.Rows), up)
	uptime := t.Uptime
	if hr, ok := a.(HealthReader); ok {
		if h, err := hr.Health(ctx); err != nil {
			msg += " Device Health couldn't be read: " + err.Error() + "."
		} else {
			msg += " " + describeHealth(h)
			if h.Uptime > 0 {
				uptime = h.Uptime
			}
		}
	}
	if nr, ok := a.(NeighborReader); ok {
		if ns, err := nr.Neighbors(ctx); err != nil {
			msg += " Its neighbor tables couldn't be read: " + err.Error() + "."
		} else {
			msg += fmt.Sprintf(" Its neighbor tables list %d addresses.", len(ns))
		}
	}
	return msg + fmt.Sprintf(" The device has been running for %s.", roundUptime(uptime)), nil
}

// describeHealth says which readings a device offers.
func describeHealth(h Health) string {
	var have []string
	if _, ok := h.Metrics["cpu"]; ok {
		have = append(have, "CPU")
	}
	if _, ok := h.Metrics["memory_total"]; ok {
		have = append(have, "memory")
	}
	sensors := 0
	for k := range h.Metrics {
		if strings.Contains(k, ":") {
			sensors++
		}
	}
	if sensors == 1 {
		have = append(have, "1 sensor")
	} else if sensors > 1 {
		have = append(have, fmt.Sprintf("%d sensors", sensors))
	}
	if h.Wifi != nil {
		have = append(have, fmt.Sprintf("%d Wi-Fi clients", len(h.Wifi)))
	}
	var runs string
	if h.Software != nil {
		runs = " It runs RouterOS " + h.Software.Version + "."
	}
	if len(have) == 0 {
		return "It reports no health readings (no HOST-RESOURCES-MIB)." + runs
	}
	return "Health: " + strings.Join(have, ", ") + "." + runs
}

func roundUptime(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	default:
		return d.Round(time.Minute).String()
	}
}

// Run polls every interface until ctx ends.
func (k *SourceKind) Run(ctx context.Context, src datasource.Source, r datasource.Reporter) {
	c := ConfigOf(src.Settings)
	var prev *Poll
	var pending []sampleBatch
	t := time.NewTicker(k.opts.Interval)
	defer t.Stop()
	for {
		cur, err := k.poll(ctx, c)
		switch {
		case err != nil && ctx.Err() != nil:
			return
		case err != nil:
			r.Failed(err)
		default:
			var samples []series.InterfaceSample
			if prev != nil {
				samples = Deltas(src.ID, *prev, cur)
			}
			if k.opts.Names != nil {
				names := make(map[uint32]string, len(cur.Table.Rows))
				for idx, row := range cur.Table.Rows {
					if row.Name != "" {
						names[idx] = row.Name
					}
				}
				k.opts.Names(src, names, cur.At)
			}
			err := k.opts.Interfaces.SaveInterfaces(ctx, cur.At, Interfaces(src.ID, cur.Table))
			if err == nil {
				var dropped int
				pending, dropped, err = k.writeSamples(ctx, pending, samples)
				if dropped > 0 {
					r.Warn([]string{fmt.Sprintf("Gave up storing %d poll(s) of Interface Counters after %d tries.", dropped, maxWriteTries)})
				}
			}
			restart, herr := k.writeHealth(ctx, src.ID, cur)
			if ctx.Err() != nil {
				return // stopping: a write cut short isn't the device's fault
			}
			if err != nil {
				r.Failed(fmt.Errorf("storing Interface Counters: %w", err))
			} else {
				var warn []string
				if cur.NeighborsErr != nil {
					warn = append(warn, "Its neighbor tables couldn't be read: "+cur.NeighborsErr.Error())
				} else if k.opts.Neighbors != nil && cur.Neighbors != nil {
					if err := k.opts.Neighbors(ctx, src, cur.At, cur.Neighbors); err != nil {
						warn = append(warn, "Storing its neighbor tables: "+err.Error())
					}
				}
				switch {
				case herr != nil:
					warn = append(warn, herr.Error())
				case !restart.IsZero():
					warn = append(warn, fmt.Sprintf("The device restarted at about %s.", restart.Format(time.RFC3339)))
				case prev != nil && cur.Table.Uptime < prev.Table.Uptime:
					warn = append(warn, fmt.Sprintf("The device restarted at about %s: that minute has no counters.", cur.At.Add(-cur.Table.Uptime).UTC().Format(time.RFC3339)))
				}
				r.Warn(warn)
				r.Succeeded(fmt.Sprintf("%d interfaces", len(cur.Table.Rows)))
			}
			prev = &cur
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// maxWriteTries is how many times a batch of samples is sent before it is dropped.
const maxWriteTries = 3

// sampleBatch is samples whose write failed, and how many times it was sent.
type sampleBatch struct {
	samples []series.InterfaceSample
	tries   int
}

// writeSamples stores the batches a failed write left, oldest first, and then samples. A
// batch is sent again exactly as it was, so an engine that kept half of it takes only the
// other half; it is dropped after maxWriteTries. It returns the batches still to send,
// how many it dropped, and the error of the write that failed.
func (k *SourceKind) writeSamples(ctx context.Context, pending []sampleBatch, samples []series.InterfaceSample) ([]sampleBatch, int, error) {
	if len(samples) > 0 {
		pending = append(pending, sampleBatch{samples: samples})
	}
	var dropped int
	for i, b := range pending {
		err := k.opts.Writer.WriteInterfaceSamples(ctx, b.samples)
		if err == nil {
			continue
		}
		rest := append([]sampleBatch(nil), pending[i:]...)
		rest[0].tries++
		if rest[0].tries >= maxWriteTries {
			rest, dropped = rest[1:], 1
		}
		return rest, dropped, err
	}
	return nil, 0, nil
}

// writeHealth stores a poll's Device Health, and returns a restart it noticed.
func (k *SourceKind) writeHealth(ctx context.Context, source string, p Poll) (time.Time, error) {
	if k.opts.Health == nil || k.opts.HealthState == nil || (p.Health == nil && p.HealthErr == nil) {
		return time.Time{}, nil
	}
	if p.HealthErr != nil {
		return time.Time{}, fmt.Errorf("Device Health couldn't be read: %w", p.HealthErr)
	}
	h := series.Health{Source: source, At: p.At, Metrics: p.Health.Metrics, Wifi: p.Health.Wifi, Software: p.Health.Software}
	if p.Health.Uptime > 0 {
		h.Boot = p.At.Add(-p.Health.Uptime)
	}
	if err := k.opts.Health.WriteHealth(ctx, h); err != nil {
		return time.Time{}, fmt.Errorf("storing Device Health: %w", err)
	}
	restart, err := k.opts.HealthState.NoteHealth(ctx, h)
	if err != nil {
		return time.Time{}, fmt.Errorf("storing Device Health: %w", err)
	}
	return restart, nil
}

func (k *SourceKind) poll(ctx context.Context, c Config) (Poll, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	a, err := k.opts.Dial(c)
	if err != nil {
		return Poll{}, err
	}
	defer a.Close()
	t, err := a.Table(ctx)
	if err != nil {
		return Poll{}, err
	}
	p := Poll{At: k.opts.Now(), Table: t}
	if nr, ok := a.(NeighborReader); ok && k.opts.Neighbors != nil {
		p.Neighbors, p.NeighborsErr = nr.Neighbors(ctx)
	}
	if hr, ok := a.(HealthReader); ok && k.opts.Health != nil && k.opts.HealthState != nil {
		h, err := hr.Health(ctx)
		if err != nil {
			p.HealthErr = err
		} else {
			p.Health = &h
		}
	}
	return p, nil
}

var _ datasource.Kind = (*SourceKind)(nil)
