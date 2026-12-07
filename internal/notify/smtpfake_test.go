package notify

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"math/big"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

// sentMail is a message the fake server took.
type sentMail struct {
	From string
	To   []string
	Data string
}

// fakeSMTP is a tiny SMTP server: EHLO, STARTTLS (self-signed), AUTH PLAIN and LOGIN, MAIL,
// RCPT, DATA, QUIT. It accepts one login and answers any other with 535.
type fakeSMTP struct {
	addr        string
	port        string
	user, pass  string
	offerAuth   string // the mechanisms in the AUTH line
	implicitTLS bool
	startTLS    bool
	cert        tls.Certificate

	mu   sync.Mutex
	mail []sentMail
	// authed records the mechanism and whether the connection was encrypted.
	authed []string
}

func selfSigned(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake.example.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"fake.example.com"}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func startFakeSMTP(t *testing.T, f *fakeSMTP) *fakeSMTP {
	t.Helper()
	f.cert = selfSigned(t)
	if f.offerAuth == "" {
		f.offerAuth = "PLAIN LOGIN"
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if f.implicitTLS {
		l = tls.NewListener(l, &tls.Config{Certificates: []tls.Certificate{f.cert}})
	}
	_, f.port, _ = net.SplitHostPort(l.Addr().String())
	f.addr = l.Addr().String()
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	_, encrypted := c.(*tls.Conn)
	tp := textproto.NewConn(c)
	say := func(format string, args ...any) { _ = tp.PrintfLine(format, args...) }
	say("220 fake ESMTP")
	var cur sentMail
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		cmd, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(cmd) {
		case "EHLO":
			say("250-fake")
			if f.startTLS && !encrypted {
				say("250-STARTTLS")
			}
			if f.user != "" {
				say("250-AUTH %s", f.offerAuth)
			}
			say("250 8BITMIME")
		case "STARTTLS":
			say("220 go ahead")
			tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{f.cert}})
			if err := tc.Handshake(); err != nil {
				return
			}
			c, encrypted = tc, true
			tp = textproto.NewConn(c)
		case "AUTH":
			mech, initial, _ := strings.Cut(arg, " ")
			var user, pass string
			switch strings.ToUpper(mech) {
			case "PLAIN":
				raw, _ := base64.StdEncoding.DecodeString(initial)
				parts := strings.Split(string(raw), "\x00")
				if len(parts) == 3 {
					user, pass = parts[1], parts[2]
				}
			case "LOGIN":
				say("334 %s", base64.StdEncoding.EncodeToString([]byte("Username:")))
				u, _ := tp.ReadLine()
				say("334 %s", base64.StdEncoding.EncodeToString([]byte("Password:")))
				p, _ := tp.ReadLine()
				ub, _ := base64.StdEncoding.DecodeString(u)
				pb, _ := base64.StdEncoding.DecodeString(p)
				user, pass = string(ub), string(pb)
			}
			if user != f.user || pass != f.pass {
				say("535 5.7.8 Authentication failed")
				continue
			}
			f.mu.Lock()
			f.authed = append(f.authed, fmt.Sprintf("%s encrypted=%v", strings.ToUpper(mech), encrypted))
			f.mu.Unlock()
			say("235 2.7.0 Authentication successful")
		case "MAIL":
			cur = sentMail{From: strings.Trim(strings.TrimPrefix(strings.ToUpper(arg), "FROM:"), "<>")}
			_, a, _ := strings.Cut(arg, ":")
			cur.From = strings.Trim(strings.TrimSpace(strings.Split(a, " ")[0]), "<>")
			say("250 ok")
		case "RCPT":
			_, a, _ := strings.Cut(arg, ":")
			cur.To = append(cur.To, strings.Trim(strings.TrimSpace(a), "<>"))
			say("250 ok")
		case "DATA":
			say("354 go")
			var sb strings.Builder
			r := bufio.NewReader(tp.DotReader())
			_, _ = r.WriteTo(&sb)
			cur.Data = sb.String()
			f.mu.Lock()
			f.mail = append(f.mail, cur)
			f.mu.Unlock()
			say("250 2.0.0 queued")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 unknown")
		}
	}
}

func (f *fakeSMTP) sent() []sentMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMail(nil), f.mail...)
}
