package syslogrecv

import (
	"crypto/tls"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPathCertificateIsReloadedWhenItsFileChanges(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	now := time.Now()
	for _, d := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(src, d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := generateSelfSigned(filepath.Join(src, d), now); err != nil {
			t.Fatal(err)
		}
	}
	install := func(d string) {
		for _, f := range []string{certFile, keyFile} {
			b, _ := os.ReadFile(filepath.Join(src, d, f))
			if err := os.WriteFile(filepath.Join(dst, f), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	install("a")
	clock := now
	p, err := newCertProvider(filepath.Join(dst, certFile), filepath.Join(dst, keyFile), "", func() time.Time { return clock }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	first, _ := p.get(&tls.ClientHelloInfo{})
	install("b")
	later := now.Add(time.Hour)
	_ = os.Chtimes(filepath.Join(dst, certFile), later, later)
	clock = now.Add(30 * time.Second) // too soon to look
	if c, _ := p.get(nil); string(c.Certificate[0]) != string(first.Certificate[0]) {
		t.Error("looked again before the interval")
	}
	clock = now.Add(2 * time.Minute)
	if c, _ := p.get(nil); string(c.Certificate[0]) == string(first.Certificate[0]) {
		t.Error("the renewed certificate was not picked up")
	}
	// A broken file keeps the one in use.
	cur, _ := p.get(nil)
	_ = os.WriteFile(filepath.Join(dst, certFile), []byte("garbage"), 0o600)
	_ = os.Chtimes(filepath.Join(dst, certFile), later.Add(time.Hour), later.Add(time.Hour))
	clock = now.Add(4 * time.Minute)
	if c, err := p.get(nil); err != nil || string(c.Certificate[0]) != string(cur.Certificate[0]) {
		t.Errorf("a broken file replaced the certificate: %v", err)
	}
}

func TestSelfSignedCertificateIsRenewedWhileRunning(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	clock := now
	p, err := newCertProvider("", "", dir, func() time.Time { return clock }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	first, _ := p.get(nil)
	clock = now.Add(certValidity - 10*24*time.Hour) // 10 days left
	next, _ := p.get(nil)
	if string(next.Certificate[0]) == string(first.Certificate[0]) {
		t.Error("a certificate with 10 days left was kept")
	}
}
