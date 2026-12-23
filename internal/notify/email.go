package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
)

var emailSpec = KindSpec{
	Name: "Email",
	Fields: []Field{
		{Key: "host", Label: "SMTP server", Type: FieldText, Required: true, Endpoint: true, Placeholder: "smtp.example.com"},
		{Key: "port", Label: "Port", Type: FieldNumber, Required: true, Endpoint: true, Default: "587", Help: "Usually 587 with STARTTLS, 465 with TLS, or 25 with None."},
		{Key: "security", Label: "Security", Type: FieldSelect, Endpoint: true, Default: "starttls", Options: []Option{
			{"starttls", "STARTTLS"}, {"tls", "TLS"}, {"none", "None (private network only)"}},
			Help: "None sends the login and the message in the clear, so it only works for a server on a private or loopback address."},
		{Key: "username", Label: "Username", Type: FieldText},
		{Key: "password", Label: "Password", Type: FieldSecret, Help: "For Gmail and similar, an app password."},
		{Key: "fromAddress", Label: "From address", Type: FieldText, Required: true, Placeholder: "flowmon@example.com"},
		{Key: "fromName", Label: "From name", Type: FieldText, Default: "Flowmon"},
		{Key: "to", Label: "To", Type: FieldList, Required: true, Placeholder: "you@example.com", Help: "One or more addresses, one per line or separated by commas."},
		{Key: "certificate", Label: "Server certificate", Type: FieldSelect, Endpoint: true, Default: "check", Options: []Option{
			{"check", "Check it"}, {"skip", "Skip the certificate check"}},
			Help: "Only skip the check for a server with a self-signed certificate on your own network. Anyone on the path could read the login and the messages."},
	},
	Validate: func(settings, secrets map[string]string) error {
		if p, _ := strconv.Atoi(settings["port"]); p < 1 || p > 65535 {
			return invalid("port", "a port is a number from 1 to 65535")
		}
		if strings.ContainsAny(settings["host"], " /\t") {
			return invalid("host", "the server is a host name or address, without http:// or a path")
		}
		if (settings["username"] == "") != (secrets["password"] == "") {
			return invalid("password", "give both a username and a password, or neither")
		}
		if _, err := mail.ParseAddress(settings["fromAddress"]); err != nil {
			return invalid("fromAddress", "that is not an email address")
		}
		if to, err := parseAddresses(settings["to"]); err != nil {
			return invalid("to", "%v", err)
		} else if len(to) == 0 {
			return invalid("to", "give at least one address")
		}
		if settings["security"] == "none" {
			if err := requirePrivate(context.Background(), settings["host"]); err != nil {
				return invalid("security", "%v", err)
			}
		}
		return nil
	},
	New: func(settings, secrets map[string]string, env Env) (Channel, error) {
		to, err := parseAddresses(settings["to"])
		if err != nil {
			return nil, err
		}
		return email{settings: settings, password: secrets["password"], to: to, env: env}, nil
	},
}

// parseAddresses reads addresses separated by commas, semicolons or lines.
func parseAddresses(s string) ([]string, error) {
	var out []string
	for _, a := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' }) {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		p, err := mail.ParseAddress(a)
		if err != nil {
			return nil, fmt.Errorf("%q is not an email address", a)
		}
		out = append(out, p.Address)
	}
	return out, nil
}

// resolvePrivate returns the addresses of host, and fails unless every one is private,
// loopback or link-local.
func resolvePrivate(ctx context.Context, host string) ([]net.IP, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("can't find %s", host)
	}
	var ips []net.IP
	for _, a := range addrs {
		if !(a.IP.IsPrivate() || a.IP.IsLoopback() || a.IP.IsLinkLocalUnicast()) {
			return nil, fmt.Errorf("None is only for a server on a private network, and %s is not one; use STARTTLS or TLS", host)
		}
		ips = append(ips, a.IP)
	}
	return ips, nil
}

func requirePrivate(ctx context.Context, host string) error {
	_, err := resolvePrivate(ctx, host)
	return err
}

type email struct {
	settings map[string]string
	password string
	to       []string
	env      Env
}

func (e email) Send(ctx context.Context, m Message) error {
	if len(m.To) > 0 {
		e.to = m.To
	}
	msg, err := e.build(m)
	if err != nil {
		return err
	}
	return e.deliver(ctx, msg)
}

func (e email) from() mail.Address {
	a, _ := mail.ParseAddress(e.settings["fromAddress"])
	if a == nil {
		return mail.Address{Address: e.settings["fromAddress"]}
	}
	return mail.Address{Name: e.settings["fromName"], Address: a.Address}
}

// ThreadMessageID is the Message-ID that In-Reply-To and References name for thread. No
// message carries it; mail apps group by it all the same.
func ThreadMessageID(thread string) string {
	sum := sha256.Sum256([]byte(thread))
	return "<thread-" + hex.EncodeToString(sum[:8]) + "@flowmon>"
}

// build is the whole message as it goes over the wire.
func (e email) build(m Message) ([]byte, error) {
	from := e.from()
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	domain := "flowmon"
	if i := strings.LastIndex(from.Address, "@"); i >= 0 {
		domain = from.Address[i+1:]
	}
	var to []string
	for _, a := range e.to {
		to = append(to, (&mail.Address{Address: a}).String())
	}
	subject := strings.Join(strings.Fields(m.Title), " ")
	if subject == "" {
		subject = "Flowmon"
	}

	var buf bytes.Buffer
	hdr := func(k, v string) { buf.WriteString(k + ": " + v + "\r\n") }
	hdr("From", from.String())
	hdr("To", strings.Join(to, ", "))
	hdr("Subject", mime.QEncoding.Encode("utf-8", subject))
	hdr("Date", time.Now().Format(time.RFC1123Z))
	hdr("Message-ID", "<"+hex.EncodeToString(id[:])+"@"+domain+">")
	if m.Thread != "" {
		hdr("In-Reply-To", ThreadMessageID(m.Thread))
		hdr("References", ThreadMessageID(m.Thread))
	}
	if m.Priority >= High {
		hdr("X-Priority", "1")
		hdr("Importance", "high")
	}
	hdr("Auto-Submitted", "auto-generated")
	hdr("MIME-Version", "1.0")

	alt, altBoundary, err := e.alternative(m)
	if err != nil {
		return nil, err
	}
	if len(m.Images) == 0 {
		hdr("Content-Type", "multipart/alternative; boundary="+altBoundary)
		buf.WriteString("\r\n")
		buf.Write(alt)
		return buf.Bytes(), nil
	}
	// Pictures ride in a multipart/related envelope, so the HTML part reaches them by cid.
	rel := multipart.NewWriter(&buf)
	hdr("Content-Type", "multipart/related; type=\"multipart/alternative\"; boundary="+rel.Boundary())
	buf.WriteString("\r\n")
	w, err := rel.CreatePart(textproto.MIMEHeader{"Content-Type": {"multipart/alternative; boundary=" + altBoundary}})
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(alt); err != nil {
		return nil, err
	}
	for _, img := range m.Images {
		w, err := rel.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {"image/png"},
			"Content-Transfer-Encoding": {"base64"},
			"Content-ID":                {"<" + img.CID + ">"},
			"Content-Disposition":       {"inline"},
		})
		if err != nil {
			return nil, err
		}
		enc := base64.StdEncoding.EncodeToString(img.PNG)
		for len(enc) > 76 {
			_, _ = w.Write([]byte(enc[:76] + "\r\n"))
			enc = enc[76:]
		}
		_, _ = w.Write([]byte(enc + "\r\n"))
	}
	if err := rel.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// alternative is the text and HTML parts of m, as the body of a multipart/alternative with
// the boundary it returns.
func (e email) alternative(m Message) ([]byte, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range []struct{ typ, body string }{
		{"text/plain", emailText(m)},
		{"text/html", EmailHTML(m)},
	} {
		w, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {p.typ + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, "", err
		}
		qp := quotedprintable.NewWriter(w)
		_, _ = qp.Write([]byte(strings.ReplaceAll(p.body, "\r\n", "\n")))
		if err := qp.Close(); err != nil {
			return nil, "", err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mw.Boundary(), nil
}

// emailText is the plain part: the Markdown as written, without escapes, reads fine as text.
func emailText(m Message) string {
	var kept []string
	for _, line := range strings.Split(m.Body, "\n") {
		if !mdImage.MatchString(strings.TrimSpace(line)) {
			kept = append(kept, line)
		}
	}
	s := unescaped(strings.TrimSpace(strings.Join(kept, "\n")))
	if m.Link != "" {
		s += "\n\n" + m.Link
	}
	return s + "\n"
}

// EmailHTML is the HTML part of a message: a small card with inline styles and no remote
// images, which Gmail, Outlook and phone mail apps all draw alike. Reports use it too.
func EmailHTML(m Message) string {
	link := func(text, href string) string {
		return `<a href="` + html.EscapeString(href) + `" style="color:#2563eb">` + text + `</a>`
	}
	var b strings.Builder
	b.WriteString(`<!doctype html><html><body style="margin:0;padding:0;background:#f3f4f6">`)
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#f3f4f6"><tr><td align="center" style="padding:24px 12px">`)
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:560px;background:#ffffff;border-radius:8px;border-top:4px solid ` + emailAccent(m.Priority) + `">`)
	b.WriteString(`<tr><td style="padding:24px;font-family:-apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;font-size:15px;line-height:1.5;color:#111827">`)
	if m.Title != "" {
		b.WriteString(`<h1 style="margin:0 0 16px;font-size:20px;line-height:1.3">` + html.EscapeString(m.Title) + `</h1>`)
	}
	for _, bl := range parseMarkdown(m.Body) {
		switch {
		case bl.image:
			if slices.ContainsFunc(m.Images, func(i Image) bool { return i.CID == bl.items[1] }) {
				b.WriteString(`<p style="margin:0 0 16px"><img src="cid:` + html.EscapeString(bl.items[1]) + `" alt="` + html.EscapeString(bl.items[0]) +
					`" width="512" style="display:block;width:100%;max-width:512px;height:auto;border:1px solid #e5e7eb;border-radius:6px"></p>`)
			}
		case bl.list:
			tag := "ul"
			if bl.ordered {
				tag = "ol"
			}
			b.WriteString(`<` + tag + ` style="margin:0 0 16px;padding-left:24px">`)
			for _, it := range bl.items {
				b.WriteString(`<li style="margin:0 0 4px">` + inlineHTML(it, link) + `</li>`)
			}
			b.WriteString(`</` + tag + `>`)
		default:
			b.WriteString(`<p style="margin:0 0 16px">` + strings.ReplaceAll(inlineHTML(bl.items[0], link), "\n", "<br>") + `</p>`)
		}
	}
	if m.Link != "" {
		b.WriteString(`<p style="margin:8px 0 0"><a href="` + html.EscapeString(m.Link) + `" style="display:inline-block;padding:10px 16px;background:#2563eb;color:#ffffff;text-decoration:none;border-radius:6px">Open in Flowmon</a></p>`)
	}
	b.WriteString(`</td></tr><tr><td style="padding:12px 24px;border-top:1px solid #e5e7eb;font-family:-apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;font-size:12px;color:#6b7280">Sent by Flowmon</td></tr>`)
	b.WriteString(`</table></td></tr></table></body></html>`)
	return b.String()
}

func emailAccent(p Priority) string {
	switch p {
	case Low:
		return "#9ca3af"
	case High:
		return "#f59e0b"
	case Urgent:
		return "#dc2626"
	default:
		return "#2563eb"
	}
}

// deliver talks SMTP.
func (e email) deliver(ctx context.Context, msg []byte) (err error) {
	s := e.settings
	host, port := s["host"], s["port"]
	dialAddr := net.JoinHostPort(host, port)
	if s["security"] == "none" {
		// Check again at send time, and dial the address that was checked.
		ips, err := resolvePrivate(ctx, host)
		if err != nil {
			return smtpError(err)
		}
		dialAddr = net.JoinHostPort(ips[0].String(), port)
	}
	tlsConf := &tls.Config{ServerName: host, InsecureSkipVerify: s["certificate"] == "skip", MinVersion: tls.VersionTLS12} //nolint:gosec // the user chose to skip the check
	ctx, cancel := context.WithTimeout(ctx, ClientTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", dialAddr)
	if err != nil {
		return fmt.Errorf("email: %w", dialError(err))
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	if s["security"] == "tls" {
		tc := tls.Client(conn, tlsConf)
		if err := tc.HandshakeContext(ctx); err != nil {
			return smtpError(err)
		}
		conn = tc
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return smtpError(err)
	}
	defer c.Close()
	if err := c.Hello(localName()); err != nil {
		return smtpError(err)
	}
	if s["security"] == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("email: the server doesn't offer STARTTLS; choose TLS or None, or another port")
		}
		if err := c.StartTLS(tlsConf); err != nil {
			return smtpError(err)
		}
	}
	if s["username"] != "" {
		if err := c.Auth(e.auth(c)); err != nil {
			return redact(smtpError(err), e.password)
		}
	}
	if err := c.Mail(e.from().Address); err != nil {
		return smtpError(err)
	}
	for _, a := range e.to {
		if err := c.Rcpt(a); err != nil {
			return smtpError(err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return smtpError(err)
	}
	if _, err := w.Write(msg); err != nil {
		return smtpError(err)
	}
	if err := w.Close(); err != nil {
		return smtpError(err)
	}
	_ = c.Quit()
	return nil
}

// dialError drops the address from a connection error: "dial tcp 192.168.88.5:25:" is noise.
func dialError(err error) error {
	var oe *net.OpError
	if errors.As(err, &oe) {
		return oe.Err
	}
	return err
}

func localName() string {
	return "flowmon.localhost"
}

// auth picks PLAIN, or LOGIN for a server that only offers that. net/smtp's own PLAIN
// refuses a connection that isn't encrypted, which is what None is for.
func (e email) auth(c *smtp.Client) smtp.Auth {
	_, mechs := c.Extension("AUTH")
	user := e.settings["username"]
	if !strings.Contains(" "+strings.ToUpper(mechs)+" ", " PLAIN ") && strings.Contains(strings.ToUpper(mechs), "LOGIN") {
		return &loginAuth{user, e.password}
	}
	return plainAuth{user, e.password}
}

type plainAuth struct{ user, password string }

func (a plainAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.password), nil
}

func (plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected server challenge")
	}
	return nil, nil
}

type loginAuth struct{ user, password string }

func (a *loginAuth) Start(*smtp.ServerInfo) (string, []byte, error) { return "LOGIN", nil, nil }

func (a *loginAuth) Next(challenge []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(challenge))) {
	case "username:":
		return []byte(a.user), nil
	case "password:":
		return []byte(a.password), nil
	}
	return nil, errors.New("unexpected server challenge")
}

// smtpError is err as the server said it, such as `email: 535 5.7.8 Authentication failed`.
func smtpError(err error) error {
	var te *textproto.Error
	if errors.As(err, &te) {
		err := fmt.Errorf("email: %d %s", te.Code, te.Msg)
		if te.Code == 535 { // authentication credentials invalid (RFC 4954)
			return diagnosis.Mark(diagnosis.CredentialsRejected, err)
		}
		return err
	}
	return fmt.Errorf("email: %w", err)
}
