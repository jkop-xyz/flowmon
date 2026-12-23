package syslogrecv

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logreceive"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

type sink struct {
	mu    sync.Mutex
	lines []logstore.LogLine
	// full, when set, makes Append refuse like a full queue.
	full bool
}

func (s *sink) Append(_ string, lines []logstore.LogLine) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.full {
		return &logstore.FullError{RetryAfter: 10 * time.Millisecond}
	}
	s.lines = append(s.lines, lines...)
	return nil
}

func (s *sink) setFull(v bool) { s.mu.Lock(); s.full = v; s.mu.Unlock() }
func (s *sink) count() int     { s.mu.Lock(); defer s.mu.Unlock(); return len(s.lines) }
func (s *sink) messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, l := range s.lines {
		out = append(out, l.Message)
	}
	return out
}

type reporter struct {
	mu       sync.Mutex
	failed   []string
	warnings []string
	ok       int
}

func (r *reporter) Succeeded(string) { r.mu.Lock(); r.ok++; r.mu.Unlock() }
func (r *reporter) Failed(err error) {
	r.mu.Lock()
	r.failed = append(r.failed, err.Error())
	r.mu.Unlock()
}
func (r *reporter) Received(int)    { r.Succeeded("") }
func (r *reporter) Warn(w []string) { r.mu.Lock(); r.warnings = w; r.mu.Unlock() }
func (r *reporter) warned() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.warnings, "\n")
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// start runs a Source with settings on free high ports and waits until it listens.
func start(t *testing.T, s *sink, settings datasource.Settings) (*reporter, func()) {
	t.Helper()
	return startWith(t, Options{Sink: s, DataDir: t.TempDir()}, settings)
}

func startWith(t *testing.T, o Options, settings datasource.Settings) (*reporter, func()) {
	t.Helper()
	rep := &reporter{}
	k := New(o)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { k.Run(ctx, datasource.Source{ID: "src", Kind: "syslog", Settings: settings}, rep); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return rep, cancel
}

func settings(extra datasource.Settings) datasource.Settings {
	s := datasource.Settings{FieldAllow: "127.0.0.1", FieldUDP: "false", FieldTCP: "false", FieldTLS: "false"}
	for k, v := range extra {
		s[k] = v
	}
	return s
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 400 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func dialTCP(t *testing.T, port int) net.Conn {
	t.Helper()
	var c net.Conn
	var err error
	for range 200 {
		if c, err = net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
			return c
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(err)
	return nil
}

func TestTCPFramingAndParsing(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	start(t, s, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	c := dialTCP(t, port)
	defer c.Close()
	fmt.Fprint(c, "<14>Dec  9 10:15:01 host app[1]: newline framed\n")
	m := "<14>Dec  9 10:15:02 host app[1]: octet counted"
	fmt.Fprintf(c, "%d %s", len(m), m)
	eventually(t, "two lines", func() bool { return s.count() == 2 })
	got := s.messages()
	if got[0] != "newline framed" || got[1] != "octet counted" {
		t.Errorf("messages = %q", got)
	}
	if l := s.lines[0]; l.Sender != "127.0.0.1" || l.Host != "host" || l.App != "app" {
		t.Errorf("line = %+v", l)
	}
}

func TestOutsideAllowlistIsCountedAndNotStored(t *testing.T) {
	udp, tcp := freePort(t), freePort(t)
	s := &sink{}
	rep, _ := start(t, s, settings(datasource.Settings{FieldAllow: "192.0.2.0/24", FieldUDP: "true", FieldUDPPort: strconv.Itoa(udp),
		FieldTCP: "true", FieldTCPPort: strconv.Itoa(tcp)}))
	uc, err := net.Dial("udp", "127.0.0.1:"+strconv.Itoa(udp))
	if err != nil {
		t.Fatal(err)
	}
	defer uc.Close()
	// A datagram sent before the port is bound is lost, so send until one is counted.
	counted := func() int {
		var n int
		fmt.Sscanf(rep.warned(), "%d datagrams", &n)
		return n
	}
	eventually(t, "a datagram counted", func() bool { fmt.Fprint(uc, "<14>app: udp"); return counted() > 0 })
	before := counted()
	c := dialTCP(t, tcp)
	defer c.Close()
	fmt.Fprint(c, "<14>app: tcp\n")
	eventually(t, "the connection counted", func() bool { return counted() > before })
	if !strings.Contains(rep.warned(), "from 127.0.0.1") {
		t.Errorf("warnings = %q", rep.warned())
	}
	if s.count() != 0 {
		t.Errorf("%d lines stored from a sender off the list", s.count())
	}
}

func TestUDPOverTheRateLimitIsCountedAsDropped(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	rep, _ := start(t, s, settings(datasource.Settings{FieldUDP: "true", FieldUDPPort: strconv.Itoa(port), FieldRate: "5"}))
	uc, err := net.Dial("udp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer uc.Close()
	begin := time.Now()
	// Datagrams sent before the port is bound are lost, so send until some are dropped.
	eventually(t, "the drops to show", func() bool {
		for range 10 {
			fmt.Fprint(uc, "<14>app: line")
		}
		return strings.Contains(rep.warned(), "over the limit of 5 lines")
	})
	// A burst of 5, then 5 more each second.
	if n, most := s.count(), 6+int(5*time.Since(begin).Seconds()); n < 5 || n > most {
		t.Errorf("%d lines stored with a limit of 5 a second, want 5 to %d", n, most)
	}
}

func TestTCPIsSlowedNotDropped(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	start(t, s, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port), FieldRate: "100"}))
	c := dialTCP(t, port)
	defer c.Close()
	begin := time.Now()
	var b strings.Builder
	for i := range 250 {
		fmt.Fprintf(&b, "<14>app: line %d\n", i)
	}
	io.WriteString(c, b.String())
	eventually(t, "all lines", func() bool { return s.count() == 250 })
	// 100 lines of burst, then 150 more at 100 a second.
	if d := time.Since(begin); d < time.Second {
		t.Errorf("250 lines at a limit of 100 a second took %v", d)
	}
}

func TestTCPWaitsWhileTheQueueIsFull(t *testing.T) {
	port := freePort(t)
	s := &sink{full: true}
	rep, _ := start(t, s, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	c := dialTCP(t, port)
	defer c.Close()
	io.WriteString(c, "<14>app: one\n<14>app: two\n")
	eventually(t, "the slow-down note", func() bool { return strings.Contains(rep.warned(), "being slowed down") })
	if s.count() != 0 {
		t.Fatal("stored into a full queue")
	}
	s.setFull(false)
	eventually(t, "the lines after the queue drained", func() bool { return s.count() == 2 })
}

func TestUDPCountsRefusedLinesWhenTheQueueIsFull(t *testing.T) {
	port := freePort(t)
	s := &sink{full: true}
	rep, _ := start(t, s, settings(datasource.Settings{FieldUDP: "true", FieldUDPPort: strconv.Itoa(port)}))
	uc, err := net.Dial("udp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer uc.Close()
	for range 5 {
		fmt.Fprint(uc, "<14>app: x")
		time.Sleep(10 * time.Millisecond)
	}
	eventually(t, "the refusals", func() bool { return strings.Contains(rep.warned(), "were refused because") })
}

func TestTLSWithTheGeneratedCertificate(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	k := New(Options{Sink: s, DataDir: t.TempDir()})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	rep := &reporter{}
	go func() {
		k.Run(ctx, datasource.Source{ID: "src", Settings: settings(datasource.Settings{FieldTLS: "true", FieldTLSPort: strconv.Itoa(port)})}, rep)
		close(done)
	}()
	defer func() { cancel(); <-done }()
	certPath := filepath.Join(SelfSignedDir(k.opts.DataDir, "src"), certFile)
	eventually(t, "the certificate", func() bool { _, err := os.Stat(certPath); return err == nil })
	pem, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("no certificate in the file")
	}
	var c *tls.Conn
	eventually(t, "a TLS connection", func() bool {
		c, err = tls.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port), &tls.Config{RootCAs: pool, ServerName: "localhost"})
		return err == nil
	})
	defer c.Close()
	fmt.Fprint(c, "<14>app: over TLS\n")
	eventually(t, "the line", func() bool { return s.count() == 1 })
	if s.messages()[0] != "over TLS" {
		t.Errorf("messages = %q", s.messages())
	}
	// A client that doesn't trust the certificate is refused.
	if _, err := tls.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port), &tls.Config{ServerName: "localhost"}); err == nil {
		t.Error("an untrusted certificate was accepted")
	}
	info, err := os.Stat(filepath.Join(filepath.Dir(certPath), keyFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", info, err)
	}
}

func TestGeneratedCertificateIsReusedUntilItExpires(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	c1, _, err := loadCertificate("", "", dir, now)
	if err != nil {
		t.Fatal(err)
	}
	c2, _, err := loadCertificate("", "", dir, now.Add(24*time.Hour))
	if err != nil || string(c1.Certificate[0]) != string(c2.Certificate[0]) {
		t.Errorf("the certificate changed: %v", err)
	}
	c3, _, err := loadCertificate("", "", dir, now.Add(certValidity-time.Hour))
	if err != nil || string(c1.Certificate[0]) == string(c3.Certificate[0]) {
		t.Errorf("a certificate about to expire was kept: %v", err)
	}
}

func TestBindFailureIsReportedAndRetried(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	s := &sink{}
	rep, _ := start(t, s, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	eventually(t, "the failure", func() bool {
		rep.mu.Lock()
		defer rep.mu.Unlock()
		return len(rep.failed) > 0 && strings.Contains(rep.failed[0], fmt.Sprintf("TCP :%d", port))
	})
	if strings.Contains(rep.warned(), "not listening") {
		t.Errorf("the failure is repeated as a warning: %s", rep.warned())
	}
	ln.Close()
}

func TestValidate(t *testing.T) {
	k := New(Options{})
	ok := datasource.Settings{FieldAllow: "192.0.2.0/24"}
	if err := k.Validate(ok); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	bad := map[string]datasource.Settings{
		FieldAllow:    {FieldAllow: "not an address"},
		FieldUDPPort:  {FieldAllow: "192.0.2.1", FieldUDPPort: "70000"},
		FieldRate:     {FieldAllow: "192.0.2.1", FieldRate: "0"},
		FieldTimezone: {FieldAllow: "192.0.2.1", FieldTimezone: "Mars/Olympus"},
		FieldTLSKey:   {FieldAllow: "192.0.2.1", FieldTLS: "true", FieldTLSCert: "/x/cert.pem"},
		FieldTLSPort:  {FieldAllow: "192.0.2.1", FieldTLS: "true", FieldTLSPort: strconv.Itoa(DefaultTCPPort)},
		"":            {FieldAllow: "192.0.2.1", FieldUDP: "false", FieldTCP: "false"},
	}
	for field, s := range bad {
		err := k.Validate(s)
		inv, isInv := err.(*datasource.InvalidError)
		if !isInv || inv.Field != field {
			t.Errorf("setting %q: err = %v", field, err)
		}
	}
}

func TestValidateSkipsListenersThatAreOff(t *testing.T) {
	k := New(Options{})
	// TLS switched off with half a certificate and a bad port entered, and UDP off with a bad port.
	s := datasource.Settings{FieldAllow: "192.0.2.1", FieldTLSCert: "/x/cert.pem", FieldTLSPort: "0",
		FieldUDP: "false", FieldUDPPort: "70000"}
	if err := k.Validate(s); err != nil {
		t.Errorf("TCP on, the rest off: %v", err)
	}
	if err := k.Validate(datasource.Settings{FieldAllow: "192.0.2.1", FieldTCP: "false", FieldTCPPort: "x"}); err != nil {
		t.Errorf("UDP on, the rest off: %v", err)
	}
}

// flaky fails Accept the way a test says: with temp errors first, then with fatal after
// the first real connection.
type flaky struct {
	net.Listener
	mu    sync.Mutex
	first []error
	fatal error
	conns int
}

func (f *flaky) Accept() (net.Conn, error) {
	f.mu.Lock()
	if len(f.first) > 0 {
		err := f.first[0]
		f.first = f.first[1:]
		f.mu.Unlock()
		return nil, err
	}
	if f.fatal != nil && f.conns > 0 {
		err := f.fatal
		f.mu.Unlock()
		return nil, err
	}
	f.mu.Unlock()
	c, err := f.Listener.Accept()
	if err == nil {
		f.mu.Lock()
		f.conns++
		f.mu.Unlock()
	}
	return c, err
}

func flakyListen(f *flaky) func(string, string) (net.Listener, error) {
	return func(n, a string) (net.Listener, error) {
		l, err := net.Listen(n, a)
		f.Listener = l
		return f, err
	}
}

func TestTemporaryAcceptErrorsAreRetried(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	f := &flaky{first: []error{syscall.EMFILE, syscall.EMFILE, syscall.ECONNABORTED}}
	startWith(t, Options{Sink: s, DataDir: t.TempDir(), listen: flakyListen(f)}, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	c := dialTCP(t, port)
	defer c.Close()
	fmt.Fprint(c, "<14>app: after the errors\n")
	eventually(t, "the line", func() bool { return s.count() == 1 })
}

func TestFatalAcceptErrorIsReportedAtOnceAndRebinds(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	f := &flaky{fatal: errors.New("accept exploded")}
	rep, _ := startWith(t, Options{Sink: s, DataDir: t.TempDir(), listen: flakyListen(f)}, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	c := dialTCP(t, port) // stays open: the failure must not wait for it
	defer c.Close()
	eventually(t, "the failure", func() bool {
		rep.mu.Lock()
		defer rep.mu.Unlock()
		return len(rep.failed) > 0 && strings.Contains(rep.failed[0], "accept exploded")
	})
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("the open connection was not closed")
	}
}

// At the per-sender limit, the connection idle longest is closed and the new one stays.
func TestAtTheSenderLimitTheLongestIdleConnectionMakesRoom(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	rep, _ := startWith(t, Options{Sink: s, DataDir: t.TempDir(), MaxConnsPerSender: 2}, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	c1 := dialTCP(t, port)
	defer c1.Close()
	fmt.Fprint(c1, "\n")
	time.Sleep(100 * time.Millisecond)
	c2 := dialTCP(t, port)
	defer c2.Close()
	fmt.Fprint(c2, "\n")
	time.Sleep(100 * time.Millisecond)
	c3 := dialTCP(t, port)
	defer c3.Close()
	c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c1.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the longest-idle connection stayed open: %v", err)
	}
	fmt.Fprint(c3, "<14>app: in\n")
	eventually(t, "the new connection's line", func() bool { return s.count() == 1 })
	eventually(t, "the warning", func() bool { return strings.Contains(rep.warned(), "from one sender") })
}

// Many senders in one /24 can't use every slot: a sender in another network still gets in.
func TestOneNetworkCannotLockOutAnotherSender(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	startWith(t, Options{Sink: s, DataDir: t.TempDir()}, settings(datasource.Settings{FieldAllow: "127.0.0.0/8", FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	dialFrom := func(ip string) net.Conn {
		t.Helper()
		d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(ip)}}
		var c net.Conn
		var err error
		for range 200 {
			if c, err = d.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
				return c
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal(err)
		return nil
	}
	// 16 hosts of 127.0.0.0/24 hold 16 connections each: all 256 slots, if they were let.
	for host := 2; host < 18; host++ {
		for range maxConnsPerSender {
			c := dialFrom("127.0.0." + strconv.Itoa(host))
			defer c.Close()
			fmt.Fprint(c, "\n")
		}
	}
	time.Sleep(200 * time.Millisecond)
	router := dialFrom("127.0.1.1")
	defer router.Close()
	fmt.Fprint(router, "<14>router: link up\n")
	eventually(t, "the router's line", func() bool { return s.count() == 1 })
}

// A connection that sends nothing valid is closed at the first-line deadline, even when
// it keeps sending bytes.
func TestConnectionWithoutAValidLineIsClosedEarly(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	startWith(t, Options{Sink: s, DataDir: t.TempDir(), FirstLineTimeout: 300 * time.Millisecond}, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	silent, dripping, valid := dialTCP(t, port), dialTCP(t, port), dialTCP(t, port)
	defer silent.Close()
	defer dripping.Close()
	defer valid.Close()
	fmt.Fprint(valid, "<14>app: hello\n")
	closed := func(c net.Conn) bool {
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, err := c.Read(make([]byte, 1))
		return err != nil && !errors.Is(err, os.ErrDeadlineExceeded)
	}
	go func() {
		for range 40 {
			if _, err := fmt.Fprint(dripping, "\n"); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	if !closed(silent) {
		t.Error("a connection that sent nothing stayed open")
	}
	if !closed(dripping) {
		t.Error("a connection that sent no valid line stayed open")
	}
	// A sender that did send a line is on the idle timeout, not the first-line one.
	valid.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := valid.Read(make([]byte, 1)); err == nil || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the connection with a valid line was closed: %v", err)
	}
}

func TestIdleConnectionIsClosed(t *testing.T) {
	port := freePort(t)
	s := &sink{}
	startWith(t, Options{Sink: s, DataDir: t.TempDir(), IdleTimeout: 300 * time.Millisecond}, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	c := dialTCP(t, port)
	defer c.Close()
	// A sender that keeps sending is not idle.
	for range 5 {
		fmt.Fprint(c, "<14>app: alive\n")
		time.Sleep(150 * time.Millisecond)
	}
	if s.count() != 5 {
		t.Fatalf("%d lines", s.count())
	}
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the idle connection stayed open: %v", err)
	}
}

func TestSourceStaysFailingWhileAListenerIsDown(t *testing.T) {
	taken, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	udp := freePort(t)
	s := &sink{}
	rep, _ := start(t, s, settings(datasource.Settings{FieldUDP: "true", FieldUDPPort: strconv.Itoa(udp),
		FieldTCP: "true", FieldTCPPort: strconv.Itoa(taken.Addr().(*net.TCPAddr).Port)}))
	uc, err := net.Dial("udp", "127.0.0.1:"+strconv.Itoa(udp))
	if err != nil {
		t.Fatal(err)
	}
	defer uc.Close()
	eventually(t, "a UDP line", func() bool { fmt.Fprint(uc, "<14>app: x"); return s.count() > 0 })
	time.Sleep(2500 * time.Millisecond) // two health ticks with lines arrived
	rep.mu.Lock()
	defer rep.mu.Unlock()
	if rep.ok != 0 || len(rep.failed) == 0 {
		t.Errorf("Succeeded %d times, Failed %d times while a listener is down", rep.ok, len(rep.failed))
	}
}

// A TCP sender that waits while the queue is full loses nothing, and its lines are not counted
// as refused.
func TestTCPSenderThatWaitsIsNotRefused(t *testing.T) {
	port := freePort(t)
	e := &heldEngine{held: true}
	q := logstore.NewQueue(e, logstore.QueueOptions{Capacity: 1000, Logger: slog.New(slog.DiscardHandler)})
	defer q.Close(context.Background())
	startWith(t, Options{Sink: logreceive.RedactingSink(q), DataDir: t.TempDir()}, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port)}))
	if err := q.Append("other", make([]logstore.LogLine, 900)); err != nil {
		t.Fatal(err)
	}
	c := dialTCP(t, port)
	defer c.Close()
	for i := range 300 {
		fmt.Fprintf(c, "<14>Dec  9 10:15:01 host app[1]: line %d\n", i)
	}
	time.Sleep(time.Second)
	e.mu.Lock()
	e.held = false
	e.mu.Unlock()
	eventually(t, "all stored", func() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.stored == 1200 })
	if got := q.Counts()["src"]; got != (logstore.SourceCounts{Accepted: 300}) {
		t.Errorf("counts = %+v, want 300 accepted", got)
	}
}

// heldEngine takes no lines while held.
type heldEngine struct {
	logstore.Engine
	mu     sync.Mutex
	held   bool
	stored int
}

func (e *heldEngine) Append(_ context.Context, b []logstore.LogLine) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.held {
		return logstore.ErrNoAnswer
	}
	e.stored += len(b)
	return nil
}
