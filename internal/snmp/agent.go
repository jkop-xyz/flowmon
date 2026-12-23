package snmp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gosnmp/gosnmp"
	"golang.org/x/text/encoding/charmap"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
)

// Agent is a connection to a device's SNMP agent.
type Agent interface {
	TableReader
}

// Dialer opens an Agent. Tests replace it.
type Dialer func(c Config, exporter netip.Addr) (Agent, error)

const (
	oidIfName           = ".1.3.6.1.2.1.31.1.1.1.1"
	oidIfHCInOctets     = ".1.3.6.1.2.1.31.1.1.1.6"
	oidIfHCInUcastPkts  = ".1.3.6.1.2.1.31.1.1.1.7"
	oidIfHCInMcastPkts  = ".1.3.6.1.2.1.31.1.1.1.8"
	oidIfHCInBcastPkts  = ".1.3.6.1.2.1.31.1.1.1.9"
	oidIfHCOutOctets    = ".1.3.6.1.2.1.31.1.1.1.10"
	oidIfHCOutUcastPkts = ".1.3.6.1.2.1.31.1.1.1.11"
	oidIfHCOutMcastPkts = ".1.3.6.1.2.1.31.1.1.1.12"
	oidIfHCOutBcastPkts = ".1.3.6.1.2.1.31.1.1.1.13"
)

var authProtocols = map[string]gosnmp.SnmpV3AuthProtocol{
	"MD5": gosnmp.MD5, "SHA": gosnmp.SHA, "SHA224": gosnmp.SHA224, "SHA256": gosnmp.SHA256, "SHA384": gosnmp.SHA384, "SHA512": gosnmp.SHA512,
}

var privProtocols = map[string]gosnmp.SnmpV3PrivProtocol{
	"DES": gosnmp.DES, "AES": gosnmp.AES, "AES192": gosnmp.AES192, "AES256": gosnmp.AES256,
}

// Dial connects to an Exporter's agent with gosnmp.
func Dial(c Config, exporter netip.Addr) (Agent, error) {
	host, port := exporter.String(), uint16(161)
	if c.Target != "" {
		var err error
		if host, port, err = splitTarget(c.Target); err != nil {
			return nil, err
		}
	}
	g := &gosnmp.GoSNMP{Target: host, Port: port, Timeout: 5 * time.Second, Retries: 1, MaxRepetitions: 25, MaxOids: 60}
	switch c.Version {
	case "v3":
		g.Version = gosnmp.Version3
		g.SecurityModel = gosnmp.UserSecurityModel
		usm := &gosnmp.UsmSecurityParameters{UserName: c.User}
		g.MsgFlags = gosnmp.NoAuthNoPriv
		if c.AuthProtocol != "" {
			usm.AuthenticationProtocol, usm.AuthenticationPassphrase = authProtocols[c.AuthProtocol], c.AuthPassword
			g.MsgFlags = gosnmp.AuthNoPriv
		}
		if c.PrivProtocol != "" {
			usm.PrivacyProtocol, usm.PrivacyPassphrase = privProtocols[c.PrivProtocol], c.PrivPassword
			g.MsgFlags = gosnmp.AuthPriv
		}
		g.SecurityParameters = usm
	default:
		g.Version = gosnmp.Version2c
		g.Community = c.Community
	}
	if err := g.Connect(); err != nil {
		return nil, fmt.Errorf("snmp: connecting to %s:%d: %w", host, port, err)
	}
	return &gosnmpAgent{g: g}, nil
}

type gosnmpAgent struct{ g *gosnmp.GoSNMP }

func (a *gosnmpAgent) Close() error { return a.g.Conn.Close() }

func indexOf(oid, base string) (uint32, bool) {
	rest, ok := strings.CutPrefix(oid, base+".")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(rest, 10, 32)
	return uint32(n), err == nil
}

// IF-MIB and SNMPv2-MIB columns read for Interface Counters.
const (
	oidSysUpTime     = ".1.3.6.1.2.1.1.3.0"
	oidIfInDiscards  = ".1.3.6.1.2.1.2.2.1.13"
	oidIfInErrors    = ".1.3.6.1.2.1.2.2.1.14"
	oidIfOutDiscards = ".1.3.6.1.2.1.2.2.1.19"
	oidIfOutErrors   = ".1.3.6.1.2.1.2.2.1.20"
	oidIfOperStatus  = ".1.3.6.1.2.1.2.2.1.8"
	oidIfHighSpeed   = ".1.3.6.1.2.1.31.1.1.1.15"
	oidIfAlias       = ".1.3.6.1.2.1.31.1.1.1.18"
)

// IfRow is one interface's row of IF-MIB, as read.
type IfRow struct {
	Name, Alias string
	// SpeedMbps is ifHighSpeed.
	SpeedMbps uint64
	Up        bool
	// 64-bit counters.
	InOctets, OutOctets, InPackets, OutPackets uint64
	// 32-bit counters, which wrap at 2^32.
	InErrors, OutErrors, InDiscards, OutDiscards uint32
}

// Table is an agent's interfaces at one moment.
type Table struct {
	// Uptime is sysUpTime: it goes back when the device restarted.
	Uptime time.Duration
	Rows   map[uint32]IfRow
}

// TableReader reads a device's whole interface table.
type TableReader interface {
	Table(ctx context.Context) (Table, error)
	Close() error
}

// Table reads the interface table over the agent's session.
func (a *gosnmpAgent) Table(ctx context.Context) (Table, error) {
	a.g.Context = ctx
	return ReadTable(a.g)
}

// ReadTable walks IF-MIB's interface columns.
func ReadTable(r PDUReader) (Table, error) {
	t := Table{Rows: map[uint32]IfRow{}}
	res, err := r.Get([]string{oidSysUpTime})
	if err != nil {
		return t, mark(fmt.Errorf("snmp: getting sysUpTime: %w", err))
	}
	for _, v := range res.Variables {
		if v.Type == gosnmp.TimeTicks {
			t.Uptime = time.Duration(gosnmp.ToBigInt(v.Value).Uint64()) * 10 * time.Millisecond
		}
	}
	row := func(idx uint32) IfRow { return t.Rows[idx] }
	walk := func(base string, set func(r *IfRow, v gosnmp.SnmpPDU)) error {
		pdus, err := r.BulkWalkAll(base)
		if err != nil {
			return mark(fmt.Errorf("snmp: walking %s: %w", base, err))
		}
		for _, p := range pdus {
			idx, ok := indexOf(p.Name, base)
			if !ok {
				continue
			}
			r := row(idx)
			set(&r, p)
			t.Rows[idx] = r
		}
		return nil
	}
	num := func(p gosnmp.SnmpPDU) uint64 { return gosnmp.ToBigInt(p.Value).Uint64() }
	for _, c := range []struct {
		oid string
		set func(r *IfRow, p gosnmp.SnmpPDU)
	}{
		{oidIfName, func(r *IfRow, p gosnmp.SnmpPDU) { r.Name = text(p) }},
		{oidIfAlias, func(r *IfRow, p gosnmp.SnmpPDU) { r.Alias = text(p) }},
		{oidIfHighSpeed, func(r *IfRow, p gosnmp.SnmpPDU) { r.SpeedMbps = num(p) }},
		{oidIfOperStatus, func(r *IfRow, p gosnmp.SnmpPDU) { r.Up = num(p) == 1 }},
		{oidIfHCInOctets, func(r *IfRow, p gosnmp.SnmpPDU) { r.InOctets = num(p) }},
		{oidIfHCOutOctets, func(r *IfRow, p gosnmp.SnmpPDU) { r.OutOctets = num(p) }},
		{oidIfHCInUcastPkts, func(r *IfRow, p gosnmp.SnmpPDU) { r.InPackets += num(p) }},
		{oidIfHCInMcastPkts, func(r *IfRow, p gosnmp.SnmpPDU) { r.InPackets += num(p) }},
		{oidIfHCInBcastPkts, func(r *IfRow, p gosnmp.SnmpPDU) { r.InPackets += num(p) }},
		{oidIfHCOutUcastPkts, func(r *IfRow, p gosnmp.SnmpPDU) { r.OutPackets += num(p) }},
		{oidIfHCOutMcastPkts, func(r *IfRow, p gosnmp.SnmpPDU) { r.OutPackets += num(p) }},
		{oidIfHCOutBcastPkts, func(r *IfRow, p gosnmp.SnmpPDU) { r.OutPackets += num(p) }},
		{oidIfInErrors, func(r *IfRow, p gosnmp.SnmpPDU) { r.InErrors = uint32(num(p)) }},
		{oidIfOutErrors, func(r *IfRow, p gosnmp.SnmpPDU) { r.OutErrors = uint32(num(p)) }},
		{oidIfInDiscards, func(r *IfRow, p gosnmp.SnmpPDU) { r.InDiscards = uint32(num(p)) }},
		{oidIfOutDiscards, func(r *IfRow, p gosnmp.SnmpPDU) { r.OutDiscards = uint32(num(p)) }},
	} {
		if err := walk(c.oid, c.set); err != nil {
			return t, err
		}
	}
	return t, nil
}

// text is an object's value as UTF-8, or "" when it isn't text. SNMP doesn't say how a
// device encodes its names, so bytes that aren't UTF-8 are read as Windows-1252: Windows
// programs write that, and every letter of Latin-1 is the same in it. A UTF-8 name that a
// device cut to its length limit in the middle of a letter loses that letter.
func text(p gosnmp.SnmpPDU) string {
	b, ok := p.Value.([]byte)
	if !ok || p.Type != gosnmp.OctetString {
		return ""
	}
	b = bytes.TrimRight(b, "\x00")
	if utf8.Valid(b) {
		return string(b)
	}
	if cut := withoutCutLetter(b); utf8.Valid(cut) && utf8.RuneCount(cut) < len(cut) {
		return string(cut) // its other letters show that it is UTF-8
	}
	// The decoder can't fail: the few bytes Windows-1252 doesn't define become U+FFFD.
	b, _ = charmap.Windows1252.NewDecoder().Bytes(b)
	return string(b)
}

// withoutCutLetter is b without the first bytes of a UTF-8 letter it ends in the middle of.
func withoutCutLetter(b []byte) []byte {
	for i := len(b) - 1; i >= max(0, len(b)-utf8.UTFMax+1); i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			break
		}
	}
	return b
}

// mark tags the gosnmp errors whose type Classify can't read: an SNMPv3 user, key or
// password the agent rejects, and no answer after every retry, which is also what a wrong
// SNMPv2 community gets.
func mark(err error) error {
	switch {
	case errors.Is(err, gosnmp.ErrUnknownUsername), errors.Is(err, gosnmp.ErrWrongDigest), errors.Is(err, gosnmp.ErrDecryption),
		errors.Is(err, gosnmp.ErrUnknownSecurityLevel):
		return diagnosis.Mark(diagnosis.CredentialsRejected, err)
	case errors.Is(err, gosnmp.ErrMaxRetriesExceeded):
		return diagnosis.Mark(diagnosis.Timeout, err)
	}
	return err
}
