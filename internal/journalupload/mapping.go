package journalupload

import (
	"encoding/base64"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/logreceive"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// CursorField is the field that keeps an entry's journal cursor on its Log Line. The
// Journal Source reads it back after a restart to know what it has already stored.
const CursorField = logstore.CursorField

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

// unitFields are the fields that name a unit, most specific first. systemd's own lines
// about a unit ("Main process exited") come from the manager, so the unit they are about
// is in UNIT (or USER_UNIT for a user manager) and the one that wrote them only in
// _SYSTEMD_UNIT. A rootless quadlet's own lines have _SYSTEMD_USER_UNIT and, as the
// system one, only "user@1000.service".
var unitFields = []string{"USER_UNIT", "UNIT", "COREDUMP_USER_UNIT", "COREDUMP_UNIT", "_SYSTEMD_USER_UNIT", "_SYSTEMD_UNIT"}

// mapEntry makes the Log Line an entry stands for.
//
//	_HOSTNAME → Host, SYSLOG_IDENTIFIER → App, CONTAINER_NAME → Container,
//	PRIORITY → Severity, MESSAGE → Message, __REALTIME_TIMESTAMP → Time.
//
// The Unit is the first of unitFields the entry has; the others stay fields. The time is
// _SOURCE_REALTIME_TIMESTAMP, when the entry has it, because that is when the sender
// wrote it, not when journald got it. Every other field is kept under its journal name;
// repeats are joined by newlines (a repeated MESSAGE is one message, and the host is the
// first _HOSTNAME with all of them in the field), and a value that isn't text is base64
// after "base64:".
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
		if f.Name == "MESSAGE" {
			if haveMessage {
				message = append(append(message[:len(message):len(message)], '\n'), f.Value...)
			} else {
				message, haveMessage = f.Value, true
			}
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
	for _, name := range unitFields {
		if v := first(name); v != "" {
			l.Unit = v
			used[name] = true
			break
		}
	}
	if p, err := strconv.Atoi(strings.TrimSpace(first("PRIORITY"))); err == nil {
		l.Severity = logstore.SeverityFromJournalPriority(p)
	}
	for _, name := range []string{"_SOURCE_REALTIME_TIMESTAMP", "__REALTIME_TIMESTAMP"} {
		if us, err := strconv.ParseInt(strings.TrimSpace(first(name)), 10, 64); err == nil && us > 0 {
			l.Time = time.UnixMicro(us).UTC()
			break
		}
	}
	fields := map[string]string{}
	l.Message = string(message)
	if haveMessage && !isText(message) {
		// The message is shown repaired; the bytes stay in the fields.
		l.Message = strings.ToValidUTF8(strings.ReplaceAll(l.Message, "\x00", "\uFFFD"), "\uFFFD")
		fields["MESSAGE"] = base64Of(message)
	}
	for _, name := range order {
		if name == "_HOSTNAME" && len(values[name]) > 1 {
			fields[name] = strings.Join(values[name], "\n")
			continue
		}
		if used[name] || notKept[name] {
			continue
		}
		fields[name] = strings.Join(values[name], "\n")
	}
	if len(e.Cut) > 0 {
		cut := strings.Join(e.Cut, ",")
		if e.CutMore > 0 {
			cut += " and " + strconv.Itoa(e.CutMore) + " more"
		}
		fields[CutField] = cut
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

// base64Of encodes b after redacting keys from it: once encoded, the text no longer shows them.
func base64Of(b []byte) string {
	return "base64:" + base64.StdEncoding.EncodeToString(logreceive.RedactBytes(b))
}

// textOf is a value as a string: as it is when it is text, else base64.
func textOf(b []byte) string {
	if isText(b) {
		return string(b)
	}
	return base64Of(b)
}
