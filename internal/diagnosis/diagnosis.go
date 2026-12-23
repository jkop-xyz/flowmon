// Package diagnosis turns an error into a Diagnosis: a code for what went wrong, with the
// facts the UI needs to say it in Flowmon's own words and offer the likely fix. The raw
// error text is kept beside it, so nothing is hidden.
//
// Classify reads the typed errors of the standard library. A library whose errors carry
// no type the standard library knows is tagged where its error is born, with Mark.
package diagnosis

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
)

// Code names what went wrong. The web maps each to a headline, a cause and a fix.
type Code string

// Codes, with the Params each carries.
const (
	// PortInUse: "port" and "proto" ("udp" or "tcp"). The Data Source manager adds
	// "owner_source_id", "owner_source_name", "owner_source_kind" and
	// "owner_source_kind_title" when another Source holds the port.
	PortInUse Code = "port_in_use"
	// PortDenied: "port" and "proto". This program may not listen on the port, usually because it
	// is below 1024.
	PortDenied Code = "port_denied"
	// ConnectionRefused: "host" and "port".
	ConnectionRefused Code = "connection_refused"
	// Timeout: "host", when known.
	Timeout Code = "timeout"
	// CredentialsRejected: the far end refused the user name, password, token or key.
	CredentialsRejected Code = "credentials_rejected"
	// DNSFailed: "host".
	DNSFailed Code = "dns_failed"
	// TLS: "host" and "reason", one of the TLS reasons below.
	TLS Code = "tls"
	// Unreachable: no route to the host, or no network.
	Unreachable Code = "unreachable"
	// NoLines: a Source that senders push to heard nothing for "minutes".
	NoLines Code = "no_lines"
	// SecretsUnreadable: stored passwords can't be decrypted, because secret.key changed.
	// "generated" is "true" when it is a key Flowmon made, which is rotated, not entered.
	SecretsUnreadable Code = "secrets_unreadable"
	// UnknownKind: "kind", a kind of Data Source this version of Flowmon doesn't have.
	UnknownKind Code = "unknown_kind"
	// Unknown is anything else. The UI shows the raw text.
	Unknown Code = "unknown"
)

// TLS reasons.
const (
	ReasonUnknownAuthority = "unknown_authority"
	ReasonExpired          = "expired"
	ReasonHostnameMismatch = "hostname_mismatch"
	ReasonOther            = "other"
)

// Diagnosis is what went wrong, in a form the UI can word and act on.
type Diagnosis struct {
	Code   Code              `json:"code"`
	Params map[string]string `json:"params,omitempty"`
	// Raw is the error's own text, for "Technical details".
	Raw string `json:"raw"`
}

// Of is Classify of err, or nil for no error.
func Of(err error) *Diagnosis {
	if err == nil {
		return nil
	}
	d := Classify(err)
	return &d
}

// stored is the part of a Diagnosis a store keeps beside the error's text.
type stored struct {
	Code   Code              `json:"code"`
	Params map[string]string `json:"params,omitempty"`
}

// Stored is d as a store keeps it beside the error's text: its code and params as JSON.
func (d Diagnosis) Stored() string {
	b, _ := json.Marshal(stored{d.Code, d.Params})
	return string(b)
}

// Load is the Diagnosis of raw that Stored kept, or nil for no error. A row stored before
// diagnoses were, or one that can't be read, has only its text, and is classified from it.
func Load(kept, raw string) *Diagnosis {
	if raw == "" && kept == "" {
		return nil
	}
	var st stored
	if kept == "" || json.Unmarshal([]byte(kept), &st) != nil || st.Code == "" {
		return Of(errors.New(raw))
	}
	return &Diagnosis{Code: st.Code, Params: st.Params, Raw: raw}
}

// Classify says what err is. It never fails: an error it doesn't know is Unknown.
func Classify(err error) Diagnosis {
	d := Diagnosis{Code: Unknown, Raw: err.Error()}
	set := func(k, v string) {
		if v == "" {
			return
		}
		if d.Params == nil {
			d.Params = map[string]string{}
		}
		d.Params[k] = v
	}
	var c Coder
	if errors.As(err, &c) {
		d.Code = c.DiagnosisCode()
		return d
	}
	// Several errors joined, such as a Syslog Source's down listeners: the first one Classify
	// can read speaks for all, with its own port and host, not another branch's.
	if branches := joined(err); branches != nil {
		for _, b := range branches {
			if bd := Classify(b); bd.Code != Unknown {
				bd.Raw = d.Raw
				return bd
			}
		}
		return d
	}
	host, port := addressOf(err)
	var m *marked
	var dns *net.DNSError
	var ne net.Error
	var status interface{ HTTPStatus() int }
	switch {
	case errors.As(err, &m):
		d.Code = m.code
		set("host", host)
	case errors.As(err, &status) && (status.HTTPStatus() == http.StatusUnauthorized || status.HTTPStatus() == http.StatusForbidden):
		d.Code = CredentialsRejected
	case errors.Is(err, syscall.EADDRINUSE):
		d.Code = PortInUse
		set("port", port)
		set("proto", protoOf(err))
	case errors.Is(err, syscall.EACCES) && isListen(err):
		d.Code = PortDenied
		set("port", port)
		set("proto", protoOf(err))
	case errors.As(err, &dns) && dns.IsTimeout: // the name may be fine; the resolver didn't answer
		d.Code = Timeout
		set("host", dns.Name)
	case errors.As(err, &dns): // before refused: a lookup the resolver refused is still a lookup
		d.Code = DNSFailed
		set("host", dns.Name)
	case errors.Is(err, syscall.ECONNREFUSED):
		d.Code = ConnectionRefused
		set("host", host)
		set("port", port)
	case isTLS(err):
		d.Code = TLS
		set("host", host)
		set("reason", tlsReason(err))
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		d.Code = Unreachable
		set("host", host)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		d.Code = Timeout
		set("host", host)
	}
	return d
}

func isListen(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "listen"
}

// Coder is an error that decides its own code. Classify reads nothing beneath it, so an
// error that hides what it wraps keeps it hidden: no host, no port.
type Coder interface {
	DiagnosisCode() Code
}

// Mark tags err as code, for an error whose type Classify can't read: an SNMP agent that
// rejects a user, or a database's own login error. Its text stays err's.
func Mark(code Code, err error) error {
	if err == nil {
		return nil
	}
	return &marked{code: code, err: err}
}

type marked struct {
	code Code
	err  error
}

func (m *marked) Error() string { return m.err.Error() }
func (m *marked) Unwrap() error { return m.err }

// addressOf finds the far end's host and port in err's chain.
// joined is the errors of the first join in err's chain, or nil when there is none.
func joined(err error) []error {
	for err != nil {
		if j, ok := err.(interface{ Unwrap() []error }); ok {
			return j.Unwrap()
		}
		err = errors.Unwrap(err)
	}
	return nil
}

func addressOf(err error) (host, port string) {
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Addr != nil {
		if h, p, e := net.SplitHostPort(oe.Addr.String()); e == nil {
			return h, p
		}
	}
	var hn x509.HostnameError
	if errors.As(err, &hn) {
		return hn.Host, ""
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, e := url.Parse(ue.URL); e == nil {
			return u.Hostname(), u.Port()
		}
	}
	return "", ""
}

// protoOf is "udp" or "tcp" from the failed listen's network, such as "udp4".
func protoOf(err error) string {
	var oe *net.OpError
	if !errors.As(err, &oe) {
		return ""
	}
	return strings.TrimRight(oe.Net, "46")
}

func isTLS(err error) bool {
	var ua x509.UnknownAuthorityError
	var ci x509.CertificateInvalidError
	var hn x509.HostnameError
	var cv *tls.CertificateVerificationError
	var rh tls.RecordHeaderError
	var al tls.AlertError
	return errors.As(err, &ua) || errors.As(err, &ci) || errors.As(err, &hn) || errors.As(err, &cv) ||
		errors.As(err, &rh) || errors.As(err, &al)
}

func tlsReason(err error) string {
	var ua x509.UnknownAuthorityError
	var ci x509.CertificateInvalidError
	var hn x509.HostnameError
	switch {
	case errors.As(err, &ua):
		return ReasonUnknownAuthority
	case errors.As(err, &ci) && ci.Reason == x509.Expired:
		return ReasonExpired
	case errors.As(err, &hn):
		return ReasonHostnameMismatch
	}
	return ReasonOther
}

// NoLinesFor is the Diagnosis of a Source that heard nothing for minutes, with text.
func NoLinesFor(minutes int, text string) *Diagnosis {
	return &Diagnosis{Code: NoLines, Params: map[string]string{"minutes": strconv.Itoa(minutes)}, Raw: text}
}
