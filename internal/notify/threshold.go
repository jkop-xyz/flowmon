package notify

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// The Rule Templates for a user's own thresholds. A Rule made from one watches traffic
// with the Internet in the minute Rollups: of one Device, of every Device on its own, of
// one Local Host or of the whole network.
const (
	TemplateTrafficOver = TemplateID("traffic_over")
	TemplateTrafficWith = TemplateID("traffic_with")
	TemplateSustained   = TemplateID("sustained_rate")
	// TemplateLineBusy is built in and off by default: the WAN load against line speed.
	TemplateLineBusy = TemplateID("line_busy")
)

// kindWAN is the subject of Rules read from SNMP Interface Counters, not from Flows.
const kindWAN = flowstore.TrafficKind("wan")

// KindThreshold is the one kind of Event the threshold templates report.
const KindThreshold = "over"

// MaxWindow is the longest window a threshold Rule can look back over.
const MaxWindow = 24 * time.Hour

// MaxUserRules is how many Rules a user can make.
const MaxUserRules = 200

// ThresholdData is the data of an over Event.
type ThresholdData struct {
	// Subject names what crossed the limit: a Device's label, an address or "The whole network".
	Subject string
	// Device is set when the subject is a Device.
	Device DeviceRef
	// Host is set when the subject is a Local Host.
	Host string
	// Headline says what happened in one line.
	Headline string
	// Rule is the Rule's sentence.
	Rule string
	// Measured is what the Rule measured, such as "2.4 GB", and Limit its limit.
	Measured string
	Limit    string
}

func thresholdLink(d any) string {
	t := d.(ThresholdData)
	switch {
	case t.Device.MAC != "":
		return devicePath(t.Device.MAC)
	case t.Host != "":
		return "/hosts/" + t.Host
	}
	return "/"
}

var thresholdKind = EventKind{
	Kind: KindThreshold, Label: "Limit crossed", Priority: Normal, Tags: []string{"chart_with_upwards_trend"},
	Message: MessageTemplate{
		Title: `{{.Headline}}`,
		Body:  "{{.Headline}}. The limit is {{.Limit}}.\n\nThe Rule: {{.Rule}}",
	},
	Sample: ThresholdData{Subject: "Laptop", Device: DeviceRef{MAC: "02:00:00:00:00:01", Name: "Laptop"}, Headline: "Laptop downloaded 2.4 GB in 1 hour",
		Rule: "When Laptop downloads more than 2 GB in 1 hour.", Measured: "2.4 GB", Limit: "2 GB"},
	Link: thresholdLink,
}

func subjectFields(extra ...Option) []Field {
	return []Field{
		{Key: "subject", Label: "Who", Type: FieldSelect, Required: true, Default: "any_device", Options: append([]Option{
			{"any_device", "Any Device"}, {"device", "A Device"}, {"host", "A Local Host"}, {"network", "The whole network"}}, extra...)},
		{Key: "device", Label: "Device", Type: FieldDevice, Required: true, When: "subject=device"},
		{Key: "host", Label: "Local Host", Type: FieldText, Required: true, Placeholder: "192.0.2.10", When: "subject=host",
			Help: "The address of one Local Host."},
		{Key: "direction", Label: "What", Type: FieldSelect, Required: true, Default: "download", Options: []Option{
			{"download", "downloads"}, {"upload", "uploads"}, {"transfer", "transfers"}}},
	}
}

func windowFields() []Field {
	return []Field{
		{Key: "window", Label: "In", Type: FieldNumber, Required: true, Default: "1"},
		{Key: "window_unit", Label: "Window unit", Type: FieldSelect, Required: true, Default: "hours", Options: []Option{
			{"minutes", "minutes"}, {"hours", "hours"}}},
	}
}

func amountFields() []Field {
	return []Field{
		{Key: "amount", Label: "More than", Type: FieldDecimal, Required: true, Placeholder: "2"},
		{Key: "unit", Label: "Amount unit", Type: FieldSelect, Required: true, Default: "GB", Options: []Option{
			{"MB", "MB"}, {"GB", "GB"}, {"TB", "TB"}}},
	}
}

func join(groups ...[]Field) []Field {
	var out []Field
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

var peerFields = []Field{
	{Key: "peer_kind", Label: "With", Type: FieldSelect, Required: true, Default: "country", Options: []Option{
		{"country", "country"}, {"asn", "ASN"}}},
	{Key: "peer", Label: "Country or ASN", Type: FieldText, Required: true, Placeholder: "CN or 15169",
		Help: "A two-letter country code such as CN, or an ASN such as 15169."},
}

var trafficOverTemplate = RuleTemplate{
	ID:       TemplateTrafficOver,
	Name:     "Traffic over a limit",
	Sentence: "When a Device, a Local Host or the whole network downloads, uploads or transfers more than an amount in a time window.",
	Params:   join(subjectFields(), amountFields(), windowFields()),
	Kinds:    []EventKind{thresholdKind},
}

var trafficWithTemplate = RuleTemplate{
	ID:       TemplateTrafficWith,
	Name:     "Traffic with a country or ASN",
	Sentence: "When a Device, a Local Host or the whole network exchanges more than an amount with a country or an ASN in a time window.",
	Params:   join(subjectFields(), amountFields(), peerFields, windowFields()),
	Kinds:    []EventKind{thresholdKind},
}

var sustainedTemplate = RuleTemplate{
	ID:       TemplateSustained,
	Name:     "Sustained rate",
	Sentence: "When a Device, a Local Host or the whole network stays above a rate for some minutes.",
	Params: join(subjectFields(Option{"wan", "The WAN"}), []Field{
		{Key: "rate", Label: "Faster than", Type: FieldDecimal, Required: true, Placeholder: "5"},
		{Key: "rate_unit", Label: "Rate unit", Type: FieldSelect, Required: true, Default: "Mbit/s", Options: []Option{
			{"kbit/s", "kbit/s"}, {"Mbit/s", "Mbit/s"}, {"Gbit/s", "Gbit/s"}}},
		{Key: "minutes", Label: "For", Type: FieldNumber, Required: true, Default: "10", Help: "Every minute of these must be above the rate."},
	}),
	Kinds: []EventKind{thresholdKind},
}

var lineBusyTemplate = RuleTemplate{
	ID:       TemplateLineBusy,
	Name:     "Line busy",
	Sentence: "When the WAN load is above N % of line speed for M minutes.",
	Builtin:  true,
	Enabled:  false,
	Params: []Field{
		{Key: "percent", Label: "Above", Type: FieldNumber, Required: true, Default: "90", Help: "Percent of the line speed, in the busier direction."},
		{Key: "minutes", Label: "For", Type: FieldNumber, Required: true, Default: "10", Help: "Every minute of these must be above it."},
	},
	Kinds: []EventKind{thresholdKind},
}

// thresholdSpec is a threshold Rule's parameters, checked and converted.
type thresholdSpec struct {
	template TemplateID
	subject  string
	// only is the MAC or address the Rule is about; empty for every Device or the network.
	only      string
	direction string
	// limit is bytes in the window, or bytes in a minute for a sustained rate.
	limit     float64
	minutes   int
	sustained bool
	peerKind  string
	country   string
	asn       uint32
	// amount is the limit as the user wrote it, such as "2 GB".
	amount string
	// wanPercent: the values are the WAN's load in percent of line speed, and limit a percent.
	wanPercent bool
}

func isThresholdTemplate(id TemplateID) bool {
	return id == TemplateTrafficOver || id == TemplateTrafficWith || id == TemplateSustained || id == TemplateLineBusy
}

func (s thresholdSpec) kind() flowstore.TrafficKind {
	switch s.subject {
	case "wan":
		return kindWAN
	case "network":
		return flowstore.TrafficNetwork
	case "host":
		return flowstore.TrafficHost
	}
	return flowstore.TrafficDevice
}

func (s thresholdSpec) byPeer() bool { return s.peerKind != "" }

func (s thresholdSpec) window() time.Duration { return time.Duration(s.minutes) * time.Minute }

// whenMatches says whether a field with the condition When is shown for params.
func whenMatches(when string, fields []Field, params map[string]string) bool {
	if when == "" {
		return true
	}
	key, values, _ := strings.Cut(when, "=")
	have := strings.TrimSpace(params[key])
	if have == "" {
		for _, f := range fields {
			if f.Key == key {
				have = f.Default
			}
		}
	}
	for _, v := range strings.Split(values, ",") {
		if v == have {
			return true
		}
	}
	return false
}

// parseThreshold checks params against the template and returns the Rule's spec and the
// params to store: defaults filled in, fields that don't apply dropped.
func parseThreshold(id TemplateID, params map[string]string) (thresholdSpec, map[string]string, error) {
	tpl, ok := templateByID(id)
	if !ok || !isThresholdTemplate(id) {
		return thresholdSpec{}, nil, invalid("template", "there is no Rule Template %q you can make Rules from", id)
	}
	if id == TemplateLineBusy {
		return parseLineBusy(tpl, params)
	}
	var active []Field
	in := map[string]string{}
	for k := range params {
		if !hasField(tpl.Params, k) {
			return thresholdSpec{}, nil, invalid(k, "%s has no setting %q", tpl.Name, k)
		}
	}
	for _, f := range tpl.Params {
		if whenMatches(f.When, tpl.Params, params) {
			f.When = ""
			active = append(active, f)
			in[f.Key] = params[f.Key]
		}
	}
	prepared, _, err := KindSpec{Name: tpl.Name, Fields: active}.prepare(in, nil)
	if err != nil {
		return thresholdSpec{}, nil, err
	}
	s := thresholdSpec{template: id, subject: prepared["subject"], direction: prepared["direction"]}
	switch s.subject {
	case "device":
		s.only = prepared["device"]
	case "host":
		a, err := netip.ParseAddr(prepared["host"])
		if err != nil {
			return thresholdSpec{}, nil, invalid("host", "Local Host must be an IP address such as 192.0.2.10")
		}
		s.only = a.Unmap().String()
		prepared["host"] = s.only
	}
	if id == TemplateSustained {
		s.sustained = true
		s.minutes, _ = strconv.Atoi(prepared["minutes"])
		if s.minutes < 1 || time.Duration(s.minutes)*time.Minute > MaxWindow {
			return thresholdSpec{}, nil, invalid("minutes", "For is between 1 minute and 24 hours (1440 minutes)")
		}
		rate, _ := strconv.ParseFloat(prepared["rate"], 64)
		unit := map[string]float64{"kbit/s": 1e3, "Mbit/s": 1e6, "Gbit/s": 1e9}[prepared["rate_unit"]]
		s.limit = rate * unit / 8 * 60
		s.amount = trimNumber(prepared["rate"]) + " " + prepared["rate_unit"]
		return s, prepared, nil
	}
	n, _ := strconv.Atoi(prepared["window"])
	s.minutes = n
	if prepared["window_unit"] == "hours" {
		s.minutes = n * 60
	}
	if n < 1 || time.Duration(s.minutes)*time.Minute > MaxWindow {
		return thresholdSpec{}, nil, invalid("window", "In is between 1 minute and 24 hours")
	}
	amount, _ := strconv.ParseFloat(prepared["amount"], 64)
	s.limit = amount * map[string]float64{"MB": 1e6, "GB": 1e9, "TB": 1e12}[prepared["unit"]]
	s.amount = trimNumber(prepared["amount"]) + " " + prepared["unit"]
	if id == TemplateTrafficWith {
		s.peerKind = prepared["peer_kind"]
		peer := strings.ToUpper(strings.TrimSpace(prepared["peer"]))
		if s.peerKind == "asn" {
			n, err := strconv.ParseUint(strings.TrimPrefix(peer, "AS"), 10, 32)
			if err != nil || n == 0 {
				return thresholdSpec{}, nil, invalid("peer", "an ASN is a number such as 15169")
			}
			s.asn = uint32(n)
			prepared["peer"] = strconv.FormatUint(n, 10)
		} else {
			if len(peer) != 2 || peer[0] < 'A' || peer[0] > 'Z' || peer[1] < 'A' || peer[1] > 'Z' {
				return thresholdSpec{}, nil, invalid("peer", "a country is a two-letter code such as CN")
			}
			s.country = peer
			prepared["peer"] = peer
		}
	}
	return s, prepared, nil
}

func parseLineBusy(tpl RuleTemplate, params map[string]string) (thresholdSpec, map[string]string, error) {
	for k := range params {
		if !hasField(tpl.Params, k) {
			return thresholdSpec{}, nil, invalid(k, "%s has no setting %q", tpl.Name, k)
		}
	}
	prepared, _, err := KindSpec{Name: tpl.Name, Fields: tpl.Params}.prepare(params, nil)
	if err != nil {
		return thresholdSpec{}, nil, err
	}
	pct, _ := strconv.Atoi(prepared["percent"])
	if pct < 1 || pct > 100 {
		return thresholdSpec{}, nil, invalid("percent", "Above is between 1 and 100 percent")
	}
	mins, _ := strconv.Atoi(prepared["minutes"])
	if mins < 1 || time.Duration(mins)*time.Minute > MaxWindow {
		return thresholdSpec{}, nil, invalid("minutes", "For is between 1 minute and 24 hours (1440 minutes)")
	}
	return thresholdSpec{template: TemplateLineBusy, subject: "wan", direction: "transfer", limit: float64(pct), minutes: mins, sustained: true,
		wanPercent: true, amount: strconv.Itoa(pct) + " %"}, prepared, nil
}

func hasField(fields []Field, key string) bool {
	for _, f := range fields {
		if f.Key == key {
			return true
		}
	}
	return false
}

func trimNumber(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

func (s thresholdSpec) peerText() string {
	if s.peerKind == "asn" {
		return "AS" + strconv.FormatUint(uint64(s.asn), 10)
	}
	return "country " + s.country
}

// sentence says what the Rule does. subject is how to call the subject, such as a
// Device's label; "" uses the generic words.
func (s thresholdSpec) sentence(subject string) string {
	if subject == "" {
		switch s.subject {
		case "any_device":
			subject = "any Device"
		case "network":
			subject = "the whole network"
		case "wan":
			subject = "the WAN"
		default:
			subject = s.only
		}
	}
	verb := map[string]string{"download": "downloads", "upload": "uploads", "transfer": "transfers"}[s.direction]
	if s.wanPercent {
		return fmt.Sprintf("When the WAN load is above %s of line speed for %s.", s.amount, formatDuration(s.window()))
	}
	if s.sustained {
		return fmt.Sprintf("When %s %s faster than %s for %s.", subject, verb, s.amount, formatDuration(s.window()))
	}
	if s.peerKind == "" {
		return fmt.Sprintf("When %s %s more than %s in %s.", subject, verb, s.amount, formatDuration(s.window()))
	}
	prep := map[string]string{"download": "from", "upload": "to", "transfer": "with"}[s.direction]
	return fmt.Sprintf("When %s %s more than %s %s %s in %s.", subject, verb, s.amount, prep, s.peerText(), formatDuration(s.window()))
}

// headline is the Event's one line: who did what, measured as value (see series.value).
func (s thresholdSpec) headline(subject string, value float64) string {
	past := map[string]string{"download": "downloaded", "upload": "uploaded", "transfer": "transferred"}[s.direction]
	if s.wanPercent {
		return fmt.Sprintf("%s was above %s of line speed for %s, at least %s", subject, s.amount, formatDuration(s.window()), s.formatValue(value))
	}
	if s.sustained {
		return fmt.Sprintf("%s kept %s above %s for %s, at least %s", subject, map[string]string{"download": "downloading", "upload": "uploading", "transfer": "transferring"}[s.direction], s.amount, formatDuration(s.window()), formatRate(value))
	}
	if s.peerKind == "" {
		return fmt.Sprintf("%s %s %s in %s", subject, past, formatBytes(value), formatDuration(s.window()))
	}
	prep := map[string]string{"download": "from", "upload": "to", "transfer": "with"}[s.direction]
	return fmt.Sprintf("%s %s %s %s %s in %s", subject, past, formatBytes(value), prep, s.peerText(), formatDuration(s.window()))
}

func (s thresholdSpec) formatValue(v float64) string {
	if s.wanPercent {
		return strconv.FormatFloat(v, 'f', 0, 64) + " %"
	}
	if s.sustained {
		return formatRate(v)
	}
	return formatBytes(v)
}

// formatBytes writes decimal units, as the amounts are entered: "2.4 GB".
func formatBytes(b float64) string {
	units := []struct {
		name string
		size float64
	}{{"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"kB", 1e3}}
	for _, u := range units {
		if b >= u.size {
			return trimNumber(strconv.FormatFloat(b/u.size, 'f', 1, 64)) + " " + u.name
		}
	}
	return strconv.FormatFloat(b, 'f', 0, 64) + " B"
}

// formatRate takes bytes in a minute and writes bits per second.
func formatRate(bytesPerMinute float64) string {
	bps := bytesPerMinute * 8 / 60
	units := []struct {
		name string
		size float64
	}{{"Gbit/s", 1e9}, {"Mbit/s", 1e6}, {"kbit/s", 1e3}}
	for _, u := range units {
		if bps >= u.size {
			return trimNumber(strconv.FormatFloat(bps/u.size, 'f', 1, 64)) + " " + u.name
		}
	}
	return strconv.FormatFloat(bps, 'f', 0, 64) + " bit/s"
}

// minuteValues sums, for each of n minutes from from, what the Rule counts of a subject's
// rows: its direction, and only the peer it names.
func (s thresholdSpec) minuteValues(rows []flowstore.TrafficRow, from time.Time, n int) []float64 {
	vals := make([]float64, n)
	for _, r := range rows {
		i := int(r.Bucket.Sub(from) / time.Minute)
		if r.Bucket.Before(from) || i >= n {
			continue
		}
		switch {
		case s.peerKind == "country" && r.Country != s.country, s.peerKind == "asn" && r.ASN != s.asn:
			continue
		}
		switch s.direction {
		case "download":
			vals[i] += r.Rx
		case "upload":
			vals[i] += r.Tx
		default:
			vals[i] += r.Rx + r.Tx
		}
	}
	return vals
}

// series evaluates a spec over one subject's per-minute values.
type series struct {
	spec   thresholdSpec
	vals   []float64
	prefix []float64
	run    []int
}

func newSeries(s thresholdSpec, vals []float64) *series {
	r := &series{spec: s, vals: vals}
	if s.sustained {
		r.run = make([]int, len(vals))
		for i, v := range vals {
			if v > s.limit {
				r.run[i] = 1
				if i > 0 {
					r.run[i] += r.run[i-1]
				}
			}
		}
		return r
	}
	r.prefix = make([]float64, len(vals)+1)
	for i, v := range vals {
		r.prefix[i+1] = r.prefix[i] + v
	}
	return r
}

// over says whether minute i ends with the limit crossed: more than the limit in the
// window ending there, or every minute of the window above it.
func (r *series) over(i int) bool {
	if r.spec.sustained {
		return r.run[i] >= r.spec.minutes
	}
	return r.value(i) > r.spec.limit
}

// value is what the Rule measures at minute i: the bytes in the window, or for a rate the
// lowest of its minutes.
func (r *series) value(i int) float64 {
	lo := max(i-r.spec.minutes+1, 0)
	if !r.spec.sustained {
		return r.prefix[i+1] - r.prefix[lo]
	}
	low := r.vals[i]
	for _, v := range r.vals[lo : i+1] {
		low = min(low, v)
	}
	return low
}

// thresholdPhase is where a Rule stands with one subject.
type thresholdPhase uint8

const (
	// phaseIdle: nothing is held; a crossing fires.
	phaseIdle thresholdPhase = iota
	// phaseOver: it fired and the value hasn't dropped under the limit since.
	phaseOver
	// phaseUnder: it dropped under, but the cooldown hasn't ended.
	phaseUnder
)

// thresholdState is what is kept per Rule and subject. It stays quiet until the value is
// under the limit and the cooldown, counted from the last message, is over: whichever is later.
type thresholdState struct {
	phase thresholdPhase
	// fired is when the last message was sent.
	fired time.Time
	// noted says the "still above the limit" Event was recorded for this crossing.
	noted bool
}

func (t thresholdState) String() string {
	switch t.phase {
	case phaseOver:
		if t.noted {
			return "over:" + unixString(t.fired) + ":noted"
		}
		return "over:" + unixString(t.fired)
	case phaseUnder:
		return "under:" + unixString(t.fired)
	}
	return ""
}

func parseThresholdState(v string) thresholdState {
	word, rest, _ := strings.Cut(v, ":")
	stamp, flag, _ := strings.Cut(rest, ":")
	at, ok := parseUnix(stamp)
	if !ok {
		return thresholdState{}
	}
	switch word {
	case "over":
		return thresholdState{phaseOver, at, flag == "noted"}
	case "under":
		return thresholdState{phaseUnder, at, false}
	}
	return thresholdState{}
}

type thresholdAction uint8

const (
	actNone thresholdAction = iota
	// actFire: report a crossing that starts a message.
	actFire
	// actRepeat: report a crossing the cooldown holds back; the engine suppresses it.
	actRepeat
	// actStill: report once that the value is still above the limit after the cooldown
	// ended, so nothing more is sent until it drops.
	actStill
)

// stepThreshold moves a subject's state to now, given whether it is over the limit.
func stepThreshold(st thresholdState, now time.Time, over bool, cooldown time.Duration) (thresholdState, thresholdAction) {
	cooled := now.Sub(st.fired) >= cooldown
	switch st.phase {
	case phaseOver:
		switch {
		case over && cooled && !st.noted && cooldown > 0:
			st.noted = true
			return st, actStill
		case over:
			return st, actNone
		case cooled:
			return thresholdState{}, actNone
		}
		return thresholdState{phaseUnder, st.fired, false}, actNone
	case phaseUnder:
		switch {
		case cooled:
			st = thresholdState{}
		case over:
			return thresholdState{phaseOver, st.fired, false}, actRepeat
		default:
			return st, actNone
		}
	}
	if over {
		return thresholdState{phaseOver, now, false}, actFire
	}
	return st, actNone
}
