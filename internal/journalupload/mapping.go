package journalupload

import (
	"encoding/base64"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// CursorField is the field that keeps an entry's journal cursor on its Log Line. The
// Journal Source reads it back after a restart to know what it has already stored.
const CursorField = "__CURSOR"

// CutField names, on a Log Line, the fields whose values the limits cut short.
const CutField = "flowmon_cut"

// notKept are journal internals that say nothing a reader needs: the timestamps (the
// entry's time is its real-time one), the boot and machine IDs, and the process
// capability and security labels.
var notKept = map[string]bool{
	"__REALTIME_TIMESTAMP":        true,
	"__MONOTONIC_TIMESTAMP":       true,
	"_SOURCE_REALTIME_TIMESTAMP":  true,
	"_SOURCE_MONOTONIC_TIMESTAMP": true,
	"_BOOT_ID":                    true,
	"_MACHINE_ID":                 true,
	"_CAP_EFFECTIVE":              true,
	"_SELINUX_CONTEXT":            true,
	"_SYSTEMD_INVOCATION_ID":      true,
	"_STREAM_ID":                  true,
	"_RUNTIME_SCOPE":              true,
}

// mapEntry makes the Log Line an entry stands for.
//
//	_HOSTNAME → Host, SYSLOG_IDENTIFIER → App, CONTAINER_NAME → Container,
//	PRIORITY → Severity, MESSAGE → Message, __REALTIME_TIMESTAMP → Time.
//
// The Unit is _SYSTEMD_USER_UNIT when there is one, else _SYSTEMD_UNIT: a rootless
// quadlet's lines have both, and the system one is only the user manager
// ("user@1000.service"). The one not used stays a field. Every other field is kept
// under its journal name; repeats are joined by newlines, and a value that isn't text
// is base64 after "base64:".
func mapEntry(e *Entry, sender string) logstore.LogLine {
	l := logstore.LogLine{Sender: sender, Severity: logstore.Info}
	values := map[string][]string{}
	var order []string
	var message []byte
	haveMessage := false
	for _, f := range e.Fields {
		if _, seen := values[f.Name]; !seen {
			order = append(order, f.Name)
		}
		values[f.Name] = append(values[f.Name], textOf(f.Value))
		if f.Name == "MESSAGE" && !haveMessage {
			message, haveMessage = f.Value, true
		}
	}
	first := func(name string) string {
		if v := values[name]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	used := map[string]bool{"MESSAGE": true, "_HOSTNAME": true, "SYSLOG_IDENTIFIER": true,
		"CONTAINER_NAME": true, "PRIORITY": true}
	l.Host, l.App, l.Container = first("_HOSTNAME"), first("SYSLOG_IDENTIFIER"), first("CONTAINER_NAME")
	switch {
	case first("_SYSTEMD_USER_UNIT") != "":
		l.Unit = first("_SYSTEMD_USER_UNIT")
		used["_SYSTEMD_USER_UNIT"] = true
	case first("_SYSTEMD_UNIT") != "":
		l.Unit = first("_SYSTEMD_UNIT")
		used["_SYSTEMD_UNIT"] = true
	}
	if p, err := strconv.Atoi(strings.TrimSpace(first("PRIORITY"))); err == nil {
		l.Severity = logstore.SeverityFromJournalPriority(p)
	}
	if us, err := strconv.ParseInt(strings.TrimSpace(first("__REALTIME_TIMESTAMP")), 10, 64); err == nil && us > 0 {
		l.Time = time.UnixMicro(us).UTC()
	}
	fields := map[string]string{}
	l.Message = string(message)
	if haveMessage && !isText(message) {
		// The message is shown repaired; the bytes stay in the fields.
		l.Message = strings.ToValidUTF8(strings.ReplaceAll(l.Message, "\x00", "\uFFFD"), "\uFFFD")
		fields["MESSAGE"] = base64Of(message)
	}
	for _, name := range order {
		if used[name] || notKept[name] {
			continue
		}
		fields[name] = strings.Join(values[name], "\n")
	}
	if len(e.Cut) > 0 {
		fields[CutField] = strings.Join(e.Cut, ",")
	}
	if len(fields) > 0 {
		l.Fields = fields
	}
	return l
}

// isText says whether b can be stored as a string as it is.
func isText(b []byte) bool {
	return utf8.Valid(b) && !strings.ContainsRune(string(b), 0)
}

func base64Of(b []byte) string { return "base64:" + base64.StdEncoding.EncodeToString(b) }

// textOf is a value as a string: as it is when it is text, else base64.
func textOf(b []byte) string {
	if isText(b) {
		return string(b)
	}
	return base64Of(b)
}
