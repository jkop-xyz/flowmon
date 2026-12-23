package diagnosis_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
)

// closedPort is a localhost TCP port that nothing listens on.
func closedPort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

type statusErr int

func (s statusErr) Error() string   { return "far end: " + strconv.Itoa(int(s)) }
func (s statusErr) HTTPStatus() int { return int(s) }

func TestClassify(t *testing.T) {
	refused := closedPort(t)
	_, refusedPort, _ := net.SplitHostPort(refused)

	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	_, udpPort, _ := net.SplitHostPort(udp.LocalAddr().String())

	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer tlsServer.Close()
	_, tlsErr := http.Get(tlsServer.URL) // the default client doesn't trust httptest's certificate

	cases := []struct {
		name   string
		err    func() error
		code   diagnosis.Code
		params map[string]string
	}{
		{"connection refused", func() error {
			_, err := net.Dial("tcp", refused)
			return fmt.Errorf("gotify: %w", err)
		}, diagnosis.ConnectionRefused, map[string]string{"host": "127.0.0.1", "port": refusedPort}},
		{"port in use", func() error {
			_, err := net.ListenPacket("udp", ":"+udpPort)
			return fmt.Errorf("UDP :%s: %w", udpPort, err)
		}, diagnosis.PortInUse, map[string]string{"port": udpPort, "proto": "udp"}},
		{"port denied", func() error {
			return fmt.Errorf("TCP :514: %w", &net.OpError{Op: "listen", Net: "tcp", Addr: &net.TCPAddr{Port: 514}, Err: os.NewSyscallError("bind", syscall.EACCES)})
		}, diagnosis.PortDenied, map[string]string{"port": "514", "proto": "tcp"}},
		{"a file that can't be read", func() error { return &os.PathError{Op: "open", Path: "/x", Err: syscall.EACCES} }, diagnosis.Unknown, nil},
		{"dns failed", func() error {
			_, err := net.DefaultResolver.LookupHost(context.Background(), "flowmon.invalid")
			return err
		}, diagnosis.DNSFailed, map[string]string{"host": "flowmon.invalid"}},
		{"tls untrusted", func() error { return tlsErr }, diagnosis.TLS,
			map[string]string{"host": "127.0.0.1", "reason": diagnosis.ReasonUnknownAuthority}},
		{"context timeout", func() error {
			ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
			defer cancel()
			<-ctx.Done()
			return fmt.Errorf("polling: %w", ctx.Err())
		}, diagnosis.Timeout, nil},
		{"dial timeout", func() error {
			// A deadline already past times the dial out before it starts, with no network.
			d := net.Dialer{Deadline: time.Now().Add(-time.Second)}
			_, err := d.Dial("tcp", refused)
			return err
		}, diagnosis.Timeout, map[string]string{"host": "127.0.0.1"}},
		{"http 401", func() error { return fmt.Errorf("ntfy: %w", statusErr(401)) }, diagnosis.CredentialsRejected, nil},
		{"http 500", func() error { return statusErr(500) }, diagnosis.Unknown, nil},
		{"marked", func() error {
			return diagnosis.Mark(diagnosis.CredentialsRejected, errors.New("wrong digest"))
		}, diagnosis.CredentialsRejected, nil},
		{"unknown", func() error { return errors.New("something else") }, diagnosis.Unknown, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.err()
			if err == nil {
				t.Fatal("no error to classify")
			}
			d := diagnosis.Classify(err)
			if d.Code != c.code {
				t.Fatalf("code = %q, want %q (%v)", d.Code, c.code, err)
			}
			if d.Raw != err.Error() {
				t.Errorf("raw = %q, want the error's text", d.Raw)
			}
			for k, want := range c.params {
				if d.Params[k] != want {
					t.Errorf("params[%s] = %q, want %q (all: %v)", k, d.Params[k], want, d.Params)
				}
			}
		})
	}
}

// Joined errors, as a Syslog Source reports its down listeners: the readable branch speaks,
// with its own port, not the first branch's.
func TestClassifyJoinedTakesTheReadableBranch(t *testing.T) {
	other := &net.OpError{Op: "listen", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 514}, Err: fmt.Errorf("bind: %w", syscall.EAFNOSUPPORT)}
	inUse := &net.OpError{Op: "listen", Net: "udp", Addr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5514}, Err: fmt.Errorf("bind: %w", syscall.EADDRINUSE)}
	err := fmt.Errorf("syslog: %w", errors.Join(other, inUse))
	d := diagnosis.Classify(err)
	if d.Code != diagnosis.PortInUse || d.Params["port"] != "5514" || d.Params["proto"] != "udp" || d.Raw != err.Error() {
		t.Errorf("got %+v, want port_in_use 5514/udp with the whole text", d)
	}
}

// A lookup that timed out says nothing about the name, so it is a timeout, not a DNS failure.
func TestClassifyDNSTimeoutIsATimeout(t *testing.T) {
	d := diagnosis.Classify(&net.DNSError{Name: "nas.lab.example", Err: "i/o timeout", IsTimeout: true})
	if d.Code != diagnosis.Timeout || d.Params["host"] != "nas.lab.example" {
		t.Errorf("got %+v, want timeout for nas.lab.example", d)
	}
}
