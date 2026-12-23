package notify

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// Section is one part of a Report.
type Section string

// The sections, each built from a query a page of Flowmon already uses.
const (
	SectionWAN           Section = "wan"
	SectionDevices       Section = "devices"
	SectionDestinations  Section = "destinations"
	SectionDomains       Section = "domains"
	SectionNew           Section = "new"
	SectionNotifications Section = "notifications"
	SectionHealth        Section = "health"
)

// SectionInfo describes a section for the editor.
type SectionInfo struct {
	ID    Section `json:"id"`
	Name  string  `json:"name"`
	Help  string  `json:"help"`
	Image bool    `json:"image,omitempty"`
}

var sections = []SectionInfo{
	{SectionWAN, "WAN usage", "Total downloaded and uploaded, the busiest minute, and a chart in email.", true},
	{SectionDevices, "Busiest Devices", "The top 10 Devices by bytes with the internet.", false},
	{SectionDestinations, "Busiest Remote countries and ASN Owners", "The top 10 of each, by bytes.", false},
	{SectionDomains, "Top Registrable Domains", "The top 10. Left out when no DNS Data Source exists.", false},
	{SectionNew, "New this period", "New Devices, and what Devices did for the first time.", false},
	{SectionNotifications, "Notifications sent", "How many Events each Rule recorded.", false},
	{SectionHealth, "Health", "How long Flows stopped and Data Sources were failing.", false},
}

// Sections lists the sections a Report can hold.
func Sections() []SectionInfo { return slices.Clone(sections) }

// UsageBar is the WAN's traffic in one span of a Report's period.
type UsageBar = Bar

// WANUsage is what crossed the WAN in a period, as the Overview's WAN load chart totals it.
type WANUsage struct {
	// FromFlows says the numbers come from Flows, because no SNMP WAN Interface is set.
	FromFlows         bool
	InBytes, OutBytes float64
	// Points are the traffic per step, at most an hour long.
	Points []UsagePoint
	// Peak is the busiest minute, zero when unknown.
	PeakAt                time.Time
	PeakInBps, PeakOutBps float64
}

// UsagePoint is the traffic in one step.
type UsagePoint struct {
	T                 time.Time
	InBytes, OutBytes float64
}

// ReportSources are the queries a Report is built from. A nil one leaves its section empty.
type ReportSources struct {
	// WAN reads the WAN's traffic for [from, to); nil, nil when none is known.
	WAN func(ctx context.Context, from, to time.Time) (*WANUsage, error)
	// Network reads traffic with the internet per minute from Flows, for when WAN has none.
	Network func(ctx context.Context, from, to time.Time) ([]flowdata.TrafficRow, error)
	Top     func(ctx context.Context, q flowdata.TopQuery) (flowdata.TopResult, error)
	Domains func(ctx context.Context, q flowdata.DomainQuery) (flowdata.DomainResult, error)
	// HasDNS says whether a DNS Data Source exists.
	HasDNS func() bool
}

// ReportHeader is what a Report's title and intro are written from.
type ReportHeader struct {
	// Name is the Report's name.
	Name string
	// Period is the period in words, "Mon 7 Dec 2026" or "30 Nov – 6 Dec 2026".
	Period   string
	From, To time.Time
	// Frequency is "daily", "weekly" or "monthly".
	Frequency string
}

const (
	defaultReportTitle = "{{.Name}}: {{.Period}}"
	// chartCID names the chart in the body.
	chartCID = "wan-usage"
	topN     = 10
)

// builtReport is a Report written for one period.
type builtReport struct {
	Title string
	// Full is the email version, Short the chat one; both are Markdown.
	Full, Short string
	Chart       []byte
	// Link opens the period in Flowmon, "" without a Public URL.
	Link string
}

type partOut struct{ full, short string }

// build writes a Report for one period. Without logs, Events of log Rules are left out of
// it, for a Recipient who may not read logs.
func (r *Reports) build(ctx context.Context, rep reportDef, p Period, logs bool) (builtReport, error) {
	hdr := ReportHeader{Name: rep.Name, Period: p.describe(r.loc), From: p.From, To: p.To, Frequency: string(rep.Schedule.Frequency)}
	title, intro := r.words(rep, hdr)
	out := builtReport{Title: title, Link: r.periodLink(p)}
	var full, short []string
	if intro != "" {
		full, short = append(full, intro), append(short, intro)
	}
	for _, s := range rep.Sections {
		var part partOut
		var err error
		switch s {
		case SectionWAN:
			part, out.Chart, err = r.wanSection(ctx, p)
		case SectionDevices:
			part, err = r.devicesSection(ctx, p)
		case SectionDestinations:
			part, err = r.destinationsSection(ctx, p)
		case SectionDomains:
			part, err = r.domainsSection(ctx, p)
		case SectionNew:
			part, err = r.newSection(ctx, p)
		case SectionNotifications:
			part, err = r.notificationsSection(ctx, p, logs)
		case SectionHealth:
			part, err = r.healthSection(ctx, p)
		}
		if err != nil {
			return builtReport{}, fmt.Errorf("the %s section: %w", s, err)
		}
		if part.full != "" {
			full = append(full, part.full)
		}
		if part.short != "" {
			short = append(short, part.short)
		}
	}
	if len(full) == 0 {
		full, short = []string{"Nothing to report."}, []string{"Nothing to report."}
	}
	out.Full, out.Short = strings.Join(full, "\n\n"), strings.Join(short, "\n\n")
	return out, nil
}

// words writes the title and intro from the Report's own Message Template, or the
// built-in wording when it has none or it fails: a Report is never lost to a template.
func (r *Reports) words(rep reportDef, hdr ReportHeader) (title, intro string) {
	def := MessageTemplate{Title: defaultReportTitle}
	t, i, err := def.with(MessageOverride{Title: rep.Title, Body: rep.Intro}).renderWith(messageFuncs(r.link), hdr)
	if err == nil && t != "" {
		return t, i
	}
	if err != nil {
		r.logger.Warn("a report's message template failed; the built-in one is used", "report", rep.ID, "err", err)
	}
	t, _, _ = def.render(hdr)
	return t, ""
}

func (r *Reports) link(path string) string {
	base := strings.TrimRight(r.publicURL(), "/")
	if base == "" {
		return ""
	}
	return base + path
}

// periodLink opens the Overview on exactly the period, as the WAN load selection does.
func (r *Reports) periodLink(p Period) string {
	const layout = "2006-01-02T15:04:05Z"
	return r.link("/?from=" + p.From.UTC().Format(layout) + "&to=" + p.To.UTC().Format(layout))
}

func md(s string) string {
	return strings.NewReplacer("\\", "\\\\", "*", "\\*", "`", "\\`", "[", "\\[", "]", "\\]", "_", "\\_").Replace(s)
}

func numbered(lines []string) string {
	var b strings.Builder
	for i, l := range lines {
		b.WriteString(strconv.Itoa(i+1) + ". " + l + "\n")
	}
	return strings.TrimSpace(b.String())
}

func bullets(lines []string) string {
	return "- " + strings.Join(lines, "\n- ")
}

func bitrate(bps float64) string { return formatRate(bps * 60 / 8) }

func (r *Reports) wanSection(ctx context.Context, p Period) (partOut, []byte, error) {
	const heading = "## WAN usage\n\n"
	var u *WANUsage
	var err error
	if r.src.WAN != nil {
		if u, err = r.src.WAN(ctx, p.From, p.To); err != nil {
			return partOut{}, nil, err
		}
	}
	if u == nil && r.src.Network != nil {
		rows, err := r.src.Network(ctx, p.From, p.To)
		if err != nil {
			return partOut{}, nil, err
		}
		u = usageFromFlows(rows)
	}
	if u == nil {
		msg := heading + "No WAN Interface is set on an SNMP Data Source, and Flows hold nothing for this period."
		return partOut{msg, msg}, nil, nil
	}
	totals := fmt.Sprintf("Downloaded **%s**, uploaded **%s**.", formatBytes(u.InBytes), formatBytes(u.OutBytes))
	if u.FromFlows {
		totals += " Counted from Flows, as no SNMP WAN Interface is set."
	}
	peak := ""
	if !u.PeakAt.IsZero() {
		peak = fmt.Sprintf("\n\nBusiest minute: **%s** down and **%s** up, at %s.", bitrate(u.PeakInBps), bitrate(u.PeakOutBps),
			u.PeakAt.In(r.loc).Format("Mon 2 Jan 15:04"))
	}
	bars := barsOf(u.Points, p, r.loc)
	chart, err := chartPNG(bars)
	if err != nil {
		return partOut{}, nil, err
	}
	picture := "\n\n![Download in blue and upload in orange, per " + barUnit(p) + "](cid:" + chartCID + ")\n\nBlue is download, orange is upload, one bar per " + barUnit(p) + "."
	return partOut{heading + totals + peak + picture, heading + totals + peak}, chart, nil
}

func usageFromFlows(rows []flowdata.TrafficRow) *WANUsage {
	if len(rows) == 0 {
		return nil
	}
	u := &WANUsage{FromFlows: true}
	for _, r := range rows {
		u.InBytes += r.Rx
		u.OutBytes += r.Tx
		u.Points = append(u.Points, UsagePoint{T: r.Bucket, InBytes: r.Rx, OutBytes: r.Tx})
		if bps := (r.Rx + r.Tx) * 8 / 60; bps > u.PeakInBps+u.PeakOutBps {
			u.PeakAt, u.PeakInBps, u.PeakOutBps = r.Bucket, r.Rx*8/60, r.Tx*8/60
		}
	}
	return u
}

// barUnit is what a bar of the chart stands for.
func barUnit(p Period) string {
	if p.To.Sub(p.From) <= 26*time.Hour {
		return "hour"
	}
	if p.To.Sub(p.From) <= 8*24*time.Hour {
		return "6 hours"
	}
	return "day"
}

// barsOf sums points into the chart's bars, in local time, empty ones included.
func barsOf(points []UsagePoint, p Period, loc *time.Location) []Bar {
	var bars []Bar
	next := func(t time.Time) time.Time {
		switch barUnit(p) {
		case "hour":
			return t.Add(time.Hour)
		case "6 hours":
			return t.Add(6 * time.Hour)
		}
		y, m, d := t.In(loc).Date()
		return time.Date(y, m, d+1, 0, 0, 0, 0, loc)
	}
	for t := p.From; t.Before(p.To); t = next(t) {
		bars = append(bars, Bar{Start: t})
	}
	for _, pt := range points {
		i, _ := slices.BinarySearchFunc(bars, pt.T, func(b Bar, t time.Time) int {
			switch {
			case b.Start.After(t):
				return 1
			case !next(b.Start).After(t):
				return -1
			}
			return 0
		})
		if i < len(bars) && !bars[i].Start.After(pt.T) {
			bars[i].In += pt.InBytes
			bars[i].Out += pt.OutBytes
		}
	}
	return bars
}

func (r *Reports) deviceName(ctx context.Context, mac string) string {
	m, err := flow.ParseMAC(mac)
	if err != nil || r.name == nil {
		return mac
	}
	return r.name(ctx, m).Label()
}

func (r *Reports) devicesSection(ctx context.Context, p Period) (partOut, error) {
	if r.src.Top == nil {
		return partOut{}, nil
	}
	res, err := r.src.Top(ctx, flowdata.TopQuery{Dimension: flowdata.TopDevices, From: p.From, To: p.To, Limit: topN, Internet: true})
	if err != nil {
		return partOut{}, err
	}
	var lines []string
	for _, it := range res.Items {
		name := it.Host
		if it.Mac != "" {
			name = r.deviceName(ctx, it.Mac)
		}
		lines = append(lines, fmt.Sprintf("**%s**: %s (down %s, up %s)", md(name), formatBytes(it.TotalBytes), formatBytes(it.ReceivedBytes), formatBytes(it.SentBytes)))
	}
	if len(lines) == 0 {
		return partOut{"## Busiest Devices\n\nNo Device traffic with the internet.", ""}, nil
	}
	return partOut{"## Busiest Devices\n\n" + numbered(lines), "**Busiest Devices**\n\n" + numbered(lines[:min(3, len(lines))])}, nil
}

func (r *Reports) destinationsSection(ctx context.Context, p Period) (partOut, error) {
	if r.src.Top == nil {
		return partOut{}, nil
	}
	list := func(d flowdata.TopDimension) ([]string, error) {
		res, err := r.src.Top(ctx, flowdata.TopQuery{Dimension: d, From: p.From, To: p.To, Limit: topN, Internet: true})
		if err != nil {
			return nil, err
		}
		var lines []string
		for _, it := range res.Items {
			name := it.Country
			if d == flowdata.TopASNs {
				name = "AS" + strconv.FormatUint(uint64(it.ASN), 10)
				if it.ASNOrg != "" {
					name = it.ASNOrg + " (" + name + ")"
				}
				if it.ASN == 0 {
					name = ""
				}
			}
			if name == "" {
				name = "Unknown"
			}
			lines = append(lines, fmt.Sprintf("**%s**: %s", md(name), formatBytes(it.TotalBytes)))
		}
		return lines, nil
	}
	countries, err := list(flowdata.TopCountries)
	if err != nil {
		return partOut{}, err
	}
	asns, err := list(flowdata.TopASNs)
	if err != nil {
		return partOut{}, err
	}
	if len(countries) == 0 && len(asns) == 0 {
		return partOut{"## Busiest Remote countries and ASN Owners\n\nNo traffic with the internet.", ""}, nil
	}
	full := "## Busiest Remote countries and ASN Owners\n\n**Countries**\n\n" + numbered(countries) + "\n\n**ASN Owners**\n\n" + numbered(asns)
	short := "**Busiest Remote countries and ASN Owners**\n\n" + numbered(asns[:min(3, len(asns))])
	return partOut{full, short}, nil
}

func (r *Reports) domainsSection(ctx context.Context, p Period) (partOut, error) {
	if r.src.Domains == nil || r.src.HasDNS == nil || !r.src.HasDNS() {
		return partOut{}, nil
	}
	res, err := r.src.Domains(ctx, flowdata.DomainQuery{From: p.From, To: p.To, Limit: topN})
	if err != nil {
		return partOut{}, err
	}
	var lines []string
	for _, it := range res.Items {
		if it.Registrable == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("**%s**: %s", md(it.Registrable), formatBytes(it.TotalBytes)))
	}
	if len(lines) == 0 {
		return partOut{"## Top Registrable Domains\n\nNo DNS-attributed traffic.", ""}, nil
	}
	return partOut{"## Top Registrable Domains\n\n" + numbered(lines), "**Top Registrable Domains**\n\n" + numbered(lines[:min(3, len(lines))])}, nil
}

// loggedEvents returns every Event of the given kinds recorded in [from, to), oldest first. A
// zero to is no end.
func (r *Reports) loggedEvents(ctx context.Context, from, to time.Time, kinds ...string) ([]flowstore.NotificationEvent, error) {
	var out []flowstore.NotificationEvent
	for _, k := range kinds {
		for offset := 0; ; offset += 500 {
			page, _, err := r.store.NotificationEvents(ctx, flowstore.NotificationEventQuery{Kind: k, From: from, To: to, Limit: 500, Offset: offset})
			if err != nil {
				return nil, err
			}
			for _, l := range page {
				out = append(out, l.NotificationEvent)
			}
			if len(page) < 500 {
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b flowstore.NotificationEvent) int { return a.At.Compare(b.At) })
	return out, nil
}

func (r *Reports) newSection(ctx context.Context, p Period) (partOut, error) {
	evs, err := r.loggedEvents(ctx, p.From, p.To, KindNewDevice, KindNewDestination, KindNewDomain, KindNewInboundPort)
	if err != nil {
		return partOut{}, err
	}
	var devices, firsts []string
	for _, ev := range evs {
		switch ev.Kind {
		case KindNewDevice:
			var d NewDeviceData
			if json.Unmarshal([]byte(ev.Payload), &d) == nil {
				devices = append(devices, md(d.Device.Label()))
			}
		case KindNewDestination:
			var d NewDestinationsData
			if json.Unmarshal([]byte(ev.Payload), &d) == nil {
				firsts = append(firsts, md(d.Device.Label())+": "+d.Summary())
			}
		case KindNewDomain:
			var d NewDomainsData
			if json.Unmarshal([]byte(ev.Payload), &d) == nil {
				firsts = append(firsts, md(d.Device.Label())+": "+d.Summary())
			}
		case KindNewInboundPort:
			var d NewInboundPortsData
			if json.Unmarshal([]byte(ev.Payload), &d) == nil {
				firsts = append(firsts, md(d.Device.Label())+": "+d.Summary())
			}
		}
	}
	if len(devices) == 0 && len(firsts) == 0 {
		return partOut{"## New this period\n\nNothing new.", "**New this period**: nothing new."}, nil
	}
	var full []string
	if len(devices) > 0 {
		full = append(full, fmt.Sprintf("**New Devices (%d)**\n\n%s", len(devices), bullets(capList(devices, 20))))
	}
	if len(firsts) > 0 {
		full = append(full, fmt.Sprintf("**First time for a Device (%d)**\n\n%s", len(firsts), bullets(capList(firsts, 20))))
	}
	short := "**New this period**: " + strings.Join([]string{
		countOf(len(devices), "new Device", "new Devices"), countOf(len(firsts), "first-time Event", "first-time Events")}, ", ") + "."
	return partOut{"## New this period\n\n" + strings.Join(full, "\n\n"), short}, nil
}

func capList(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return append(slices.Clone(items[:n]), fmt.Sprintf("and %d more", len(items)-n))
}

func (r *Reports) notificationsSection(ctx context.Context, p Period, logs bool) (partOut, error) {
	rules, err := r.store.NotificationRules(ctx)
	if err != nil {
		return partOut{}, err
	}
	names := map[string]string{}
	for _, ru := range rules {
		if t, ok := templateByID(TemplateID(ru.Template)); ok {
			names[ru.ID] = t.Name
		}
	}
	counts := map[string]int{}
	total := 0
	goingOn := map[string]bool{} // the bypasses reported before the period
	q := flowstore.NotificationEventQuery{From: p.From, To: p.To, Limit: 500}
	if !logs {
		q.ExcludeKinds = LogKinds
	}
	for offset := 0; ; offset += 500 {
		q.Offset = offset
		page, _, err := r.store.NotificationEvents(ctx, q)
		if err != nil {
			return partOut{}, err
		}
		for _, l := range page {
			if l.Kind == KindDNSBypass {
				if b := bypassOf(l); b.Ongoing {
					if since, err := time.Parse(time.RFC3339, b.Since); err != nil || since.Before(p.From) {
						goingOn[l.Subject] = true
					}
					continue // nothing new
				}
			}
			name := names[l.Rule]
			if name == "" {
				name = "Deleted rule"
			}
			counts[name]++
			total++
		}
		if len(page) < 500 {
			break
		}
	}
	still, stillShort := "", ""
	if n := len(goingOn); n > 0 {
		text := fmt.Sprintf("%d Devices or Local Hosts that bypassed AdGuard Home before still do", n)
		if n == 1 {
			text = "1 Device or Local Host that bypassed AdGuard Home before still does"
		}
		still, stillShort = "\n\n"+text+".", " "+text+"."
	}
	if total == 0 {
		return partOut{"## Notifications sent\n\nNo Events were recorded." + still, "**Notifications**: no Events." + stillShort}, nil
	}
	keys := slices.SortedFunc(func(yield func(string) bool) {
		for k := range counts {
			if !yield(k) {
				return
			}
		}
	}, func(a, b string) int {
		if c := counts[b] - counts[a]; c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	var lines []string
	for _, k := range keys {
		lines = append(lines, fmt.Sprintf("**%s**: %d", md(k), counts[k]))
	}
	return partOut{"## Notifications sent\n\n" + countOf(total, "Event was", "Events were") + " recorded.\n\n" + bullets(lines) + still,
		"**Notifications**: " + countOf(total, "Event", "Events") + "." + stillShort}, nil
}

const (
	flowsProblem  = "No Flows arrived from any Exporter"
	unnamedSource = "A Data Source"
)

// episode is a stretch of trouble.
type episode struct {
	Name  string
	Start time.Time
	// End is zero when no Event says when it ended.
	End time.Time
	// Open is trouble that hadn't ended when the period did.
	Open bool
}

// healthSection tells the problems of the period from their Events. A problem from before the
// period is in it when it ended later, or when its detector still holds it as going on. The
// log alone can't tell: a problem ends without an Event when its Source or the last Exporter
// is switched off or removed, or while its Rule is off.
func (r *Reports) healthSection(ctx context.Context, p Period) (partOut, error) {
	problems, err := r.loggedEvents(ctx, p.From, p.To, KindFlowsStopped, KindSourceUnhealthy)
	if err != nil {
		return partOut{}, err
	}
	ends, err := r.loggedEvents(ctx, p.From, time.Time{}, KindFlowsResumed, KindSourceRecovered)
	if err != nil {
		return partOut{}, err
	}
	ongoing, err := r.ongoingProblems(ctx)
	if err != nil {
		return partOut{}, err
	}

	logged := map[string]bool{}
	for _, ev := range problems {
		logged[ev.ID] = true
	}
	endOf := map[string]flowstore.NotificationEvent{}
	var missing []string
	for _, ev := range ends {
		id := problemEndedBy(ev)
		endOf[id] = ev
		if !logged[id] {
			missing = append(missing, id)
		}
	}
	for id := range ongoing {
		if _, ended := endOf[id]; !ended && !logged[id] {
			missing = append(missing, id)
		}
	}
	earlier, err := r.eventsByID(ctx, missing)
	if err != nil {
		return partOut{}, err
	}
	for _, ev := range earlier {
		if ev.At.Before(p.From) {
			problems = append(problems, ev)
		}
		logged[ev.ID] = true
	}

	var eps []episode
	for _, ev := range problems {
		ep := episode{Name: problemName(ev), Start: ev.At}
		end, ended := endOf[ev.ID]
		_, goingOn := ongoing[ev.ID]
		switch {
		case ended && end.At.Before(p.To):
			ep.End = end.At
		case ended, goingOn:
			ep.End, ep.Open = p.To, true
		}
		eps = append(eps, ep)
	}
	// The log no longer has the Event these began with.
	for id, end := range endOf {
		if !logged[id] && end.At.Before(p.To) {
			eps = append(eps, episode{Name: problemName(end), Start: p.From, End: end.At})
		}
	}
	for id, ep := range ongoing {
		if !logged[id] && ep.Start.Before(p.To) {
			ep.End = p.To
			eps = append(eps, ep)
		}
	}
	if len(eps) == 0 {
		return partOut{"## Health\n\nNo Exporter or Data Source was silent or failing.", "**Health**: all well."}, nil
	}
	slices.SortStableFunc(eps, func(a, b episode) int { return cmp.Or(a.Start.Compare(b.Start), strings.Compare(a.Name, b.Name)) })
	var lines []string
	for _, e := range eps {
		from := e.Start.In(r.loc).Format("Mon 2 Jan 15:04")
		line := fmt.Sprintf("**%s** for %s, from %s.", md(e.Name), formatDuration(e.End.Sub(e.Start)), from)
		switch {
		case e.End.IsZero():
			line = fmt.Sprintf("**%s** from %s. When it ended wasn't recorded.", md(e.Name), from)
		case e.Open:
			line = strings.TrimSuffix(line, ".") + ", still the case at the end of the period."
		}
		lines = append(lines, line)
	}
	return partOut{"## Health\n\n" + bullets(lines), "**Health**: " + countOf(len(eps), "problem", "problems") + "."}, nil
}

// ongoingProblems returns the problems the detectors hold as reported and not ended, by the
// id of their Event.
func (r *Reports) ongoingProblems(ctx context.Context) (map[string]episode, error) {
	out := map[string]episode{}
	flows, err := r.store.NotificationState(ctx, flowsStateKey)
	if err != nil {
		return nil, err
	}
	if kind, since := stateValue(flows[flowsStateKey]); kind == KindFlowsStopped {
		out[flowsEventID(kind, unixString(since))] = episode{Name: flowsProblem, Start: since, Open: true}
	}
	sources, err := r.store.NotificationState(ctx, sourceStatePrefix)
	if err != nil {
		return nil, err
	}
	for key, value := range sources {
		if kind, since := stateValue(value); kind == KindSourceUnhealthy {
			out[sourceEventID(strings.TrimPrefix(key, sourceStatePrefix), kind, unixString(since))] = episode{Name: unnamedSource, Start: since, Open: true}
		}
	}
	return out, nil
}

// problemEndedBy is the id of the Event of the problem that ev, a recovery, ended.
func problemEndedBy(ev flowstore.NotificationEvent) string {
	since := ev.ID[strings.LastIndex(ev.ID, ":")+1:]
	if ev.Kind == KindFlowsResumed {
		return flowsEventID(KindFlowsStopped, since)
	}
	return sourceEventID(ev.Subject, KindSourceUnhealthy, since)
}

func problemName(ev flowstore.NotificationEvent) string {
	if ev.Kind == KindFlowsStopped || ev.Kind == KindFlowsResumed {
		return flowsProblem
	}
	var d SourceData
	if json.Unmarshal([]byte(ev.Payload), &d) == nil && d.Name != "" {
		return "Data Source " + d.Name
	}
	return unnamedSource
}

func (r *Reports) eventsByID(ctx context.Context, ids []string) ([]flowstore.NotificationEvent, error) {
	var out []flowstore.NotificationEvent
	for chunk := range slices.Chunk(ids, 500) {
		page, _, err := r.store.NotificationEvents(ctx, flowstore.NotificationEventQuery{IDs: chunk, Limit: len(chunk)})
		if err != nil {
			return nil, err
		}
		for _, l := range page {
			out = append(out, l.NotificationEvent)
		}
	}
	return out, nil
}
