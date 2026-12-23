package syslogrecv

import (
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// Names of the fields a parsed line keeps.
const (
	FieldFacility = "facility"
	FieldPID      = "pid"
	FieldMsgID    = "msgid"
	// FieldTopics holds a MikroTik line's comma-separated topics ("system,info,account").
	FieldTopics = "topics"
	// FieldCut names the value that was cut short; journalupload uses the same field.
	FieldCut = "flowmon_cut"
)

var facilities = [...]string{"kern", "user", "mail", "daemon", "auth", "syslog", "lpr", "news", "uucp",
	"cron", "authpriv", "ftp", "ntp", "audit", "alert", "clock", "local0", "local1", "local2", "local3",
	"local4", "local5", "local6", "local7"}

// Limits on what one message may put in fields. A datagram can hold thousands of
// structured data parameters, and every field costs the Log Store a row.
const (
	MaxFields     = 64
	MaxFieldName  = 128
	MaxFieldValue = 2048
)

// defaultPRI is user.notice, what RFC 3164 says to assume when a line has no PRI.
const defaultPRI = 1<<3 | 5

// ParseContext is what a line is read against.
type ParseContext struct {
	// Sender is the address the line came from. It is the host of a line that names none.
	Sender netip.Addr
	// Now is when the line arrived. A time without a year gets the year that puts it at or
	// before Now, and a line without a time is left for the Log Store to file at Now.
	Now time.Time
	// Zone is how a time with no zone is read (RFC 3164's never has one); nil means UTC.
	Zone *time.Location
}

// Parse makes the Log Line of one syslog message. It never drops text: a message that
// isn't RFC 5424 or RFC 3164, or that a vendor wrote its own way, is kept whole as the
// message. ok is false only for a message with nothing in it.
//
// Formats, in the order they are tried:
//   - RFC 5424: "<PRI>1 TIMESTAMP HOST APP PROCID MSGID STRUCTURED-DATA MSG". Structured
//     data becomes fields named "<sd-id>.<param>".
//   - RFC 3164: "<PRI>Mmm dd hh:mm:ss HOST TAG[PID]: MSG", also with an RFC 3339 time or a
//     year (Cisco style), and with no host (pfSense, OpenWrt) or no time.
//   - MikroTik RouterOS: topics instead of a tag ("system,info,account user admin ..."),
//     also with neither a PRI nor a time, which is how RouterOS sends unless told otherwise.
//   - UniFi: a host written "model,mac,firmware".
//   - Docker's syslog driver: the container ID (or "docker/<name>") as the tag.
func Parse(raw []byte, c ParseContext) (line logstore.LogLine, ok bool) {
	text := strings.ReplaceAll(strings.ToValidUTF8(string(raw), "\uFFFD"), "\x00", "")
	text = strings.TrimRight(text, "\r\n \t")
	if strings.TrimSpace(text) == "" {
		return logstore.LogLine{}, false
	}
	if c.Zone == nil {
		c.Zone = time.UTC
	}
	l := logstore.LogLine{Sender: c.Sender.String(), Host: c.Sender.String(), Severity: logstore.Notice, Message: text}
	rest, pri, hasPRI := cutPRI(text)
	if hasPRI {
		l.Severity = logstore.Severity(pri & 7)
		if f := int(pri >> 3); f < len(facilities) {
			l.Fields = map[string]string{FieldFacility: facilities[f]}
		}
	}
	if hasPRI && parse5424(&l, rest) {
		finish(&l)
		return l, true
	}
	if !parse3164(&l, rest, hasPRI, c) && !parseBareTopics(&l, rest) {
		return l, true // kept whole
	}
	if l.Message == "" {
		l.Message = text
	}
	finish(&l)
	return l, true
}

// cutPRI splits "<165>rest".
func cutPRI(s string) (rest string, pri int, ok bool) {
	if len(s) < 3 || s[0] != '<' {
		return s, defaultPRI, false
	}
	end := strings.IndexByte(s, '>')
	if end < 2 || end > 4 {
		return s, defaultPRI, false
	}
	n, err := strconv.Atoi(s[1:end])
	if err != nil || n > 191 {
		return s, defaultPRI, false
	}
	return s[end+1:], n, true
}

func setField(l *logstore.LogLine, k, v string) {
	if v == "" {
		return
	}
	if l.Fields == nil {
		l.Fields = map[string]string{}
	}
	l.Fields[k] = v
}

// dockerID is the 12 or 64 hex characters of a container ID, the tag Docker's syslog
// driver uses unless told otherwise.
var dockerID = regexp.MustCompile(`^[0-9a-f]{12}([0-9a-f]{52})?$`)

// finish applies the rules that hold whichever format the line had.
func finish(l *logstore.LogLine) {
	switch {
	case dockerID.MatchString(l.App):
		l.Container, l.App = l.App, "docker"
	case strings.HasPrefix(l.App, "docker/") && len(l.App) > len("docker/"):
		l.Container, l.App = l.App[len("docker/"):], "docker"
	}
}

// ---- RFC 5424 ----

// parse5424 reads "1 TIMESTAMP HOST APP PROCID MSGID SD [MSG]". It leaves l alone and
// returns false when rest isn't that.
func parse5424(l *logstore.LogLine, rest string) bool {
	head, tail, ok := cutFields(rest, 6)
	if !ok || head[0] != "1" {
		return false
	}
	var ts time.Time
	if head[1] != "-" {
		t, err := time.Parse(time.RFC3339Nano, head[1])
		if err != nil {
			return false
		}
		ts = t.UTC()
	}
	sd, msg, ok := parseSD(tail)
	if !ok {
		return false
	}
	l.Time = ts
	if head[2] != "-" {
		l.Host = head[2]
	}
	if head[3] != "-" {
		l.App = head[3]
	}
	setField(l, FieldPID, nilToEmpty(head[4]))
	setField(l, FieldMsgID, nilToEmpty(head[5]))
	for k, v := range sd.fields {
		setField(l, k, v)
	}
	if cut := sd.cutNote(); cut != "" {
		setField(l, FieldCut, cut)
	}
	l.Message = strings.TrimPrefix(msg, "\uFEFF")
	return true
}

func nilToEmpty(s string) string {
	if s == "-" {
		return ""
	}
	return s
}

// cutFields takes n space-separated fields from the start of s and returns the rest.
func cutFields(s string, n int) (fields []string, rest string, ok bool) {
	for range n {
		i := strings.IndexByte(s, ' ')
		if i <= 0 {
			return nil, "", false
		}
		fields = append(fields, s[:i])
		s = s[i+1:]
	}
	return fields, s, true
}

// sdResult is parsed structured data: at most MaxFields parameters, with names and values
// cut to their limits, and the counts of what was left out.
type sdResult struct {
	fields  map[string]string
	dropped int // parameters past MaxFields
	cut     int // names or values cut short
}

func (r sdResult) cutNote() string {
	var parts []string
	if r.dropped > 0 {
		parts = append(parts, strconv.Itoa(r.dropped)+" structured data parameters over the limit of "+strconv.Itoa(MaxFields))
	}
	if r.cut > 0 {
		parts = append(parts, strconv.Itoa(r.cut)+" structured data names or values cut short")
	}
	return strings.Join(parts, ", ")
}

func (r *sdResult) add(id, name, value string) {
	key := id + "." + name
	if len(key) > MaxFieldName {
		key, r.cut = truncate(key, MaxFieldName), r.cut+1
	}
	if len(value) > MaxFieldValue {
		value, r.cut = truncate(value, MaxFieldValue), r.cut+1
	}
	if _, repeat := r.fields[key]; !repeat && len(r.fields) >= MaxFields {
		r.dropped++
		return
	}
	r.fields[key] = value
}

// truncate cuts s to at most n bytes without splitting a character.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// parseSD reads the structured data at the start of s and returns it as "<id>.<param>"
// values, and what follows it. It reads all of it, whatever the limits keep.
func parseSD(s string) (sdResult, string, bool) {
	out := sdResult{fields: map[string]string{}}
	if s == "-" || strings.HasPrefix(s, "- ") {
		return out, strings.TrimPrefix(strings.TrimPrefix(s, "-"), " "), true
	}
	for strings.HasPrefix(s, "[") {
		i := 1
		id := i
		for i < len(s) && s[i] != ' ' && s[i] != ']' {
			i++
		}
		if i == id || i >= len(s) {
			return out, "", false
		}
		sdID := s[id:i]
		for i < len(s) && s[i] == ' ' {
			i++
			ns := i
			for i < len(s) && s[i] != '=' && s[i] != ' ' && s[i] != ']' {
				i++
			}
			name := s[ns:i]
			if name == "" || i+1 >= len(s) || s[i] != '=' || s[i+1] != '"' {
				return out, "", false
			}
			i += 2
			var v strings.Builder
			closed := false
			for i < len(s) {
				c := s[i]
				if c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\' || s[i+1] == ']') {
					v.WriteByte(s[i+1])
					i += 2
					continue
				}
				if c == '"' {
					closed = true
					i++
					break
				}
				v.WriteByte(c)
				i++
			}
			if !closed {
				return out, "", false
			}
			out.add(sdID, name, v.String())
		}
		if i >= len(s) || s[i] != ']' {
			return out, "", false
		}
		s = s[i+1:]
	}
	if s != "" && s[0] != ' ' {
		return out, "", false
	}
	return out, strings.TrimPrefix(s, " "), true
}

// ---- RFC 3164 and what vendors made of it ----

var (
	// tagLike is "app:", "app[pid]" or "app[pid]:": what a program name looks like where a
	// host would be. A host has no colon or bracket, and a bare word could be either.
	tagLike = regexp.MustCompile(`^([^\s\[\]:]+)(?:\[([^\]\s]*)\]:?|:)$`)
	// gluedTag is "app[pid]:text", where nothing separates the colon from the message.
	gluedTag = regexp.MustCompile(`^([^\s\[\]:]+)\[([^\]\s]*)\]:(.+)$`)
	// topics is a MikroTik line's "system,info,account".
	topics = regexp.MustCompile(`^[a-z][a-z0-9-]*(?:,[a-z][a-z0-9-]*)+:?$`)
	// unifiHost is how UniFi devices write their host: "model,mac-without-colons,firmware".
	unifiHost = regexp.MustCompile(`^([^\s,]+),([0-9A-Fa-f]{12}),(v?[0-9][^\s,]*)$`)
)

// parse3164 fills l from a line that isn't RFC 5424. It returns false, leaving the line
// whole, when there is neither a PRI nor a time: nothing then says it is syslog.
func parse3164(l *logstore.LogLine, rest string, hasPRI bool, c ParseContext) bool {
	rest = strings.TrimLeft(rest, " ")
	ts, after, hasTime := cutTimestamp(rest, c)
	if !hasPRI && !hasTime {
		return false
	}
	if hasTime {
		l.Time = ts.UTC()
		rest = strings.TrimLeft(after, " ")
	}
	rest = strings.TrimPrefix(rest, "\uFEFF")
	first, tail := cutWord(rest)
	if first != "" && hasTime && !isTag(first) && !topics.MatchString(first) {
		// A word that is no program name sits where the host goes.
		if m := unifiHost.FindStringSubmatch(first); m != nil {
			l.Host = m[1]
			setField(l, "unifi_mac", m[2])
			setField(l, "unifi_firmware", m[3])
		} else {
			l.Host = first
		}
		rest = strings.TrimLeft(tail, " ")
		first, tail = cutWord(rest)
	}
	switch {
	case first == "":
		l.Message = rest
	case topics.MatchString(first), isDNSQuery(first, tail):
		t := strings.TrimSuffix(first, ":")
		setField(l, FieldTopics, t)
		l.App, _, _ = strings.Cut(t, ",")
		l.Message = strings.TrimLeft(tail, " ")
	default:
		app, pid, msg, ok := cutTag(first, tail)
		if !ok {
			l.Message = rest
			break
		}
		l.App = app
		setField(l, FieldPID, pid)
		l.Message = msg
	}
	return true
}

// isDNSQuery says that a line whose first word and rest are these is a RouterOS DNS query.
// RouterOS writes it under the topic dns alone, which only the words that follow tell from
// any other text.
func isDNSQuery(first, tail string) bool {
	msg := strings.TrimLeft(tail, " ")
	return first == "dns" && (strings.HasPrefix(msg, "query from ") || strings.HasPrefix(msg, "done query:"))
}

// topicSeverities are the RouterOS topics that say how bad a line is, worst first. A
// packet or raw dump is what RouterOS writes only when asked to debug.
var topicSeverities = []struct {
	topic    string
	severity logstore.Severity
}{
	{"critical", logstore.Critical}, {"error", logstore.Error}, {"warning", logstore.Warning},
	{"info", logstore.Info}, {"debug", logstore.Debug}, {"packet", logstore.Debug}, {"raw", logstore.Debug},
}

// parseBareTopics fills l from a RouterOS line sent without a PRI and a time. Only its
// topics say what it is, so one of them has to be a severity: any other text may start
// with words joined by commas, except a DNS query (see isDNSQuery).
func parseBareTopics(l *logstore.LogLine, text string) bool {
	first, tail := cutWord(strings.TrimLeft(text, " "))
	msg := strings.TrimLeft(tail, " ")
	if isDNSQuery(first, tail) {
		l.App, l.Message = first, msg
		setField(l, FieldTopics, first)
		return true
	}
	if !topics.MatchString(first) || msg == "" {
		return false
	}
	all := strings.Split(strings.TrimSuffix(first, ":"), ",")
	for _, s := range topicSeverities {
		if slices.Contains(all, s.topic) {
			l.App, l.Message, l.Severity = all[0], msg, s.severity
			setField(l, FieldTopics, strings.Join(all, ","))
			return true
		}
	}
	return false
}

func isTag(word string) bool { return tagLike.MatchString(word) || gluedTag.MatchString(word) }

func cutWord(s string) (word, rest string) {
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i+1:]
}

// cutTag reads "tag[pid]: message", "tag: message" or "tag[pid]:message" from the first
// word and what follows it.
func cutTag(word, tail string) (app, pid, msg string, ok bool) {
	if m := gluedTag.FindStringSubmatch(word); m != nil {
		msg = m[3]
		if tail != "" {
			msg += " " + tail
		}
		return m[1], m[2], msg, true
	}
	if m := tagLike.FindStringSubmatch(word); m != nil {
		return m[1], m[2], strings.TrimLeft(tail, " "), true
	}
	return "", "", "", false
}

var months = map[string]time.Month{"Jan": 1, "Feb": 2, "Mar": 3, "Apr": 4, "May": 5, "Jun": 6,
	"Jul": 7, "Aug": 8, "Sep": 9, "Oct": 10, "Nov": 11, "Dec": 12}

// rfc3339Layouts are the other times devices write after the PRI of an RFC 3164 line.
var rfc3339Layouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999"}

// cutTimestamp reads the time a line starts with, and returns what follows it.
func cutTimestamp(s string, c ParseContext) (time.Time, string, bool) {
	if len(s) >= 19 && s[4] == '-' {
		word, tail := cutWord(s)
		for _, layout := range rfc3339Layouts {
			if t, err := time.ParseInLocation(layout, word, c.Zone); err == nil {
				return t, tail, true
			}
		}
		// "2025-12-09 10:15:01 host": the date and the time are two words.
		w2, tail2 := cutWord(tail)
		if t, err := time.ParseInLocation("2006-01-02 15:04:05.999999999", word+" "+w2, c.Zone); err == nil {
			return t, tail2, true
		}
		return time.Time{}, s, false
	}
	// "Dec  9 10:15:01", "Dec 09 10:15:01.123" and Cisco's "Dec  9 2025 10:15:01".
	if len(s) < 15 {
		return time.Time{}, s, false
	}
	mon, ok := months[s[:3]]
	if !ok || s[3] != ' ' {
		return time.Time{}, s, false
	}
	f := strings.Fields(s[4:])
	if len(f) < 2 {
		return time.Time{}, s, false
	}
	day, err := strconv.Atoi(f[0])
	if err != nil || day < 1 || day > 31 {
		return time.Time{}, s, false
	}
	year, clock, used := 0, f[1], 2
	if y, err := strconv.Atoi(f[1]); err == nil && len(f[1]) == 4 && len(f) >= 3 {
		year, clock, used = y, f[2], 3
	}
	hh, mm, ss, nsec, ok := parseClock(clock)
	if !ok {
		return time.Time{}, s, false
	}
	// What follows is s with the fields used so far cut off.
	rest := s[4:]
	for range used {
		rest = strings.TrimLeft(rest, " ")
		_, rest = cutWord(rest)
	}
	now := c.Now.In(c.Zone)
	if year == 0 {
		year = now.Year()
	}
	t := time.Date(year, mon, day, hh, mm, ss, nsec, c.Zone)
	if t.Month() != mon {
		return time.Time{}, s, false // Feb 30
	}
	if used == 2 && t.After(now.Add(24*time.Hour)) {
		t = time.Date(year-1, mon, day, hh, mm, ss, nsec, c.Zone)
	}
	return t, rest, true
}

func parseClock(s string) (hh, mm, ss, nsec int, ok bool) {
	s = strings.TrimSuffix(s, ":")
	main, frac, _ := strings.Cut(s, ".")
	parts := strings.Split(main, ":")
	if len(parts) != 3 {
		return 0, 0, 0, 0, false
	}
	var n [3]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || len(p) == 0 || len(p) > 2 || v < 0 {
			return 0, 0, 0, 0, false
		}
		n[i] = v
	}
	if n[0] > 23 || n[1] > 59 || n[2] > 60 {
		return 0, 0, 0, 0, false
	}
	if frac != "" {
		if len(frac) > 9 {
			frac = frac[:9]
		}
		v, err := strconv.Atoi(frac)
		if err != nil {
			return 0, 0, 0, 0, false
		}
		for range 9 - len(frac) {
			v *= 10
		}
		nsec = v
	}
	return n[0], n[1], n[2], nsec, true
}
