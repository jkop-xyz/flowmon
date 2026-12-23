// Package syslogrecv receives syslog as a Data Source kind (ADR 0008): routers, NAS boxes
// and anything else that only speaks syslog sends to Flowmon's own UDP, TCP or TLS port.
// Syslog has no key, so the boundary is an allowlist of sender addresses, and a per-sender
// rate limit keeps one noisy device from filling the Log Store. The receiver parses RFC 5424
// and RFC 3164 and the vendor variants of it (see Parse), and hands Log Lines to the Log
// Store's queue.
package syslogrecv

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logreceive"
)

// Setting keys.
const (
	FieldAllow    = "allow"
	FieldUDP      = "udp"
	FieldUDPPort  = "udp_port"
	FieldTCP      = "tcp"
	FieldTCPPort  = "tcp_port"
	FieldTLS      = "tls"
	FieldTLSPort  = "tls_port"
	FieldTLSCert  = "tls_cert"
	FieldTLSKey   = "tls_key"
	FieldRate     = "rate"
	FieldTimezone = "timezone"
)

// Defaults of the settings.
const (
	DefaultUDPPort = 5514
	DefaultTCPPort = 5514
	DefaultTLSPort = 6514
	DefaultRate    = 10000
)

// Options configure the kind.
type Options struct {
	// Sink takes the Log Lines, normally the Log Store's queue behind logreceive.RedactingSink.
	Sink logreceive.Sink
	// DataDir is where a Source's self-signed certificate is kept, under syslog/<id>.
	DataDir string
	Logger  *slog.Logger
	Now     func() time.Time
	// IdleTimeout closes a TCP or TLS connection that sent nothing for this long; 0 means
	// 30 minutes. FirstLineTimeout is how long a new connection has to send a valid line; 0
	// means 15 seconds. MaxConnsPerSender caps one sender address's connections; 0 means 16.
	IdleTimeout       time.Duration
	FirstLineTimeout  time.Duration
	MaxConnsPerSender int

	listen func(network, addr string) (net.Listener, error) // for tests
}

// Kind is the Syslog Data Source kind.
type Kind struct{ opts Options }

// New returns the kind.
func New(opts Options) *Kind {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Kind{opts: opts}
}

// Info describes the kind.
func (k *Kind) Info() datasource.KindInfo {
	return datasource.KindInfo{
		Name:         "syslog",
		Title:        "Syslog",
		Category:     datasource.CategoryLogs,
		Push:         true,
		SuccessLabel: "Last line received",
		Description: "Receives syslog (RFC 5424 and RFC 3164, with the variants of MikroTik, UniFi, OpenWrt, pfSense and OPNsense, Synology and Docker) over UDP, TCP and TLS, " +
			"for routers, NAS boxes and anything else that only speaks syslog. Prefer TCP or TLS where the sender offers them: UDP can lose lines. " +
			"Syslog has no key. Only the sender addresses listed under \"Allowed senders\" are accepted; anything else is counted and dropped, and each line records its sender address. " +
			"A UDP sender's address can be forged by anyone who can reach the port, so list only networks you trust, and use TLS across networks you don't. " +
			"Log lines are kept for the log retention under Settings › Retention (30 days unless changed), apart from Flows. " +
			"Logs can hold personal data, so only Admins and Operators read them.",
		Fields: []datasource.Field{
			{Key: FieldAllow, Label: "Allowed senders", Type: datasource.FieldText, Required: true,
				Help: "Addresses and networks, separated by commas: 192.168.88.1, 192.0.2.0/24. Lines from anyone else are dropped."},
			{Key: FieldUDP, Label: "Listen on UDP", Type: datasource.FieldBool, Default: "true"},
			{Key: FieldUDPPort, Label: "UDP port", Type: datasource.FieldText, Default: strconv.Itoa(DefaultUDPPort), EnabledBy: FieldUDP,
				Help: "Syslog's own port, 514, usually needs privileges Flowmon doesn't have. For a device that can't use another port, have Docker publish this one as 514.", Docs: "logs.md#ports-and-docker"},
			{Key: FieldTCP, Label: "Listen on TCP", Type: datasource.FieldBool, Default: "true",
				Help: "Octet counting and newline framing (RFC 6587)."},
			{Key: FieldTCPPort, Label: "TCP port", Type: datasource.FieldText, Default: strconv.Itoa(DefaultTCPPort), EnabledBy: FieldTCP},
			{Key: FieldTLS, Label: "Listen on TLS", Type: datasource.FieldBool, Default: "false",
				Help: "RFC 5425. Without a certificate below, Flowmon makes a self-signed one in its data directory."},
			{Key: FieldTLSPort, Label: "TLS port", Type: datasource.FieldText, Default: strconv.Itoa(DefaultTLSPort), EnabledBy: FieldTLS},
			{Key: FieldTLSCert, Label: "TLS certificate file", Type: datasource.FieldText, EnabledBy: FieldTLS,
				Help: "Path to a PEM certificate chain inside Flowmon's container. Empty: self-signed."},
			{Key: FieldTLSKey, Label: "TLS key file", Type: datasource.FieldText, EnabledBy: FieldTLS,
				Help: "Path to its PEM private key."},
			{Key: FieldRate, Label: "Lines per second per sender", Type: datasource.FieldText, Default: strconv.Itoa(DefaultRate),
				Help: "UDP lines over it are dropped and counted; TCP and TLS are read more slowly instead."},
			{Key: FieldTimezone, Label: "Time zone of senders", Type: datasource.FieldText,
				Help: "RFC 3164 times have no zone. Name the zone the devices are set to, such as Europe/Berlin. Empty: Flowmon's own zone."},
		},
	}
}

// config is a Source's settings, checked.
type config struct {
	allow                     []netip.Prefix
	udp, tcp, tls             bool
	udpPort, tcpPort, tlsPort int
	tlsCert, tlsKey           string
	rate                      float64
	zone                      *time.Location
}

func parseConfig(s datasource.Settings) (config, error) {
	get := func(key string, def string) string {
		if v := strings.TrimSpace(s[key]); v != "" {
			return v
		}
		return def
	}
	flag := func(key, def string) bool { return get(key, def) == "true" }
	port := func(key string, def int) (int, error) {
		n, err := strconv.Atoi(get(key, strconv.Itoa(def)))
		if err != nil || n < 1 || n > 65535 {
			return 0, &datasource.InvalidError{Field: key, Msg: "the port must be a number from 1 to 65535."}
		}
		return n, nil
	}
	c := config{udp: flag(FieldUDP, "true"), tcp: flag(FieldTCP, "true"), tls: flag(FieldTLS, "false"),
		tlsCert: get(FieldTLSCert, ""), tlsKey: get(FieldTLSKey, "")}
	var err error
	if c.allow, err = ParseAllowlist(s[FieldAllow]); err != nil {
		return c, &datasource.InvalidError{Field: FieldAllow, Msg: err.Error()}
	}
	// A listener that is off keeps what was entered for it unchecked: its fields are disabled.
	if c.udp {
		if c.udpPort, err = port(FieldUDPPort, DefaultUDPPort); err != nil {
			return c, err
		}
	}
	if c.tcp {
		if c.tcpPort, err = port(FieldTCPPort, DefaultTCPPort); err != nil {
			return c, err
		}
	}
	if c.tls {
		if c.tlsPort, err = port(FieldTLSPort, DefaultTLSPort); err != nil {
			return c, err
		}
		if (c.tlsCert == "") != (c.tlsKey == "") {
			return c, &datasource.InvalidError{Field: FieldTLSKey, Msg: "set both the certificate file and the key file, or neither."}
		}
	}
	if !c.udp && !c.tcp && !c.tls {
		return c, &datasource.InvalidError{Msg: "switch on at least one of UDP, TCP and TLS."}
	}
	if c.tcp && c.tls && c.tcpPort == c.tlsPort {
		return c, &datasource.InvalidError{Field: FieldTLSPort, Msg: "TCP and TLS can't share a port."}
	}
	rate, err := strconv.Atoi(get(FieldRate, strconv.Itoa(DefaultRate)))
	if err != nil || rate < 1 {
		return c, &datasource.InvalidError{Field: FieldRate, Msg: "the limit must be a whole number of lines per second, 1 or more."}
	}
	c.rate = float64(rate)
	if tz := get(FieldTimezone, ""); tz != "" {
		if c.zone, err = time.LoadLocation(tz); err != nil {
			return c, &datasource.InvalidError{Field: FieldTimezone, Msg: fmt.Sprintf("%q is not a time zone name such as Europe/Berlin.", tz)}
		}
	} else {
		c.zone = time.Local
	}
	return c, nil
}

// listeners says what the config listens on, for people.
func (c config) listeners() []string {
	var out []string
	if c.udp {
		out = append(out, fmt.Sprintf("UDP :%d", c.udpPort))
	}
	if c.tcp {
		out = append(out, fmt.Sprintf("TCP :%d", c.tcpPort))
	}
	if c.tls {
		out = append(out, fmt.Sprintf("TLS :%d", c.tlsPort))
	}
	return out
}

// Listens says which ports a Source with settings s binds: TLS is a TCP port.
func (k *Kind) Listens(s datasource.Settings) []datasource.Port {
	c, err := parseConfig(s)
	if err != nil {
		return nil
	}
	var out []datasource.Port
	if c.udp {
		out = append(out, datasource.Port{Proto: "udp", Port: c.udpPort})
	}
	if c.tcp {
		out = append(out, datasource.Port{Proto: "tcp", Port: c.tcpPort})
	}
	if c.tls {
		out = append(out, datasource.Port{Proto: "tcp", Port: c.tlsPort})
	}
	return out
}

// Validate checks the settings as a whole.
func (k *Kind) Validate(s datasource.Settings) error {
	_, err := parseConfig(s)
	return err
}

// Test has nothing to connect to: senders connect to Flowmon.
func (k *Kind) Test(_ context.Context, s datasource.Settings) (string, error) {
	c, err := parseConfig(s)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Nothing to connect to: the sender connects to Flowmon. It listens on %s for %d allowed sender address or network(s). Send a line and \"Last line received\" shows it.",
		strings.Join(c.listeners(), ", "), len(c.allow)), nil
}

// Run listens until ctx ends.
func (k *Kind) Run(ctx context.Context, src datasource.Source, rep datasource.Reporter) {
	c, err := parseConfig(src.Settings)
	if err != nil {
		rep.Failed(err)
		<-ctx.Done()
		return
	}
	newServer(k.opts, c, src.ID, rep).run(ctx)
}
