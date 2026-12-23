package notify

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func emailSettings(f *fakeSMTP, security string) map[string]string {
	return map[string]string{"host": "127.0.0.1", "port": f.port, "security": security, "fromAddress": "flowmon@example.com",
		"fromName": "Flowmon", "to": "a@example.com, b@example.com\nc@example.com"}
}

func parseSent(t *testing.T, raw string) (*mail.Message, map[string]string) {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(strings.ReplaceAll(raw, "\r\n", "\n")))
	if err != nil {
		t.Fatal(err)
	}
	typ, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || typ != "multipart/alternative" {
		t.Fatalf("content type = %q, %v", msg.Header.Get("Content-Type"), err)
	}
	parts := map[string]string{}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		b, _ := io.ReadAll(quotedprintable.NewReader(p))
		pt, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		parts[pt] = string(b)
	}
	return msg, parts
}

func TestEmailSTARTTLSWithSelfSignedCertificateAndAuth(t *testing.T) {
	f := startFakeSMTP(t, &fakeSMTP{user: "me", pass: "hunter2", startTLS: true})
	st := emailSettings(f, "starttls")
	st["username"] = "me"
	st["certificate"] = "skip"
	ch := channel(t, "email", st, map[string]string{"password": "hunter2"})
	err := ch.Send(context.Background(), Message{Title: "Phone is chatty — ünï", Body: "**4 GB** in 1 hour\n\n- one <b>\n- two", Priority: High,
		Link: "https://flowmon.example.net/devices/1", Thread: "rule-1:device-2"})
	if err != nil {
		t.Fatal(err)
	}
	got := f.sent()
	if len(got) != 1 {
		t.Fatalf("sent = %d", len(got))
	}
	if got[0].From != "flowmon@example.com" || strings.Join(got[0].To, ",") != "a@example.com,b@example.com,c@example.com" {
		t.Errorf("envelope = %+v", got[0])
	}
	if f.authed[0] != "PLAIN encrypted=true" {
		t.Errorf("auth = %v", f.authed)
	}
	msg, parts := parseSent(t, got[0].Data)
	dec := new(mime.WordDecoder)
	if s, _ := dec.DecodeHeader(msg.Header.Get("Subject")); s != "Phone is chatty — ünï" {
		t.Errorf("subject = %q", s)
	}
	if !strings.HasPrefix(msg.Header.Get("Message-ID"), "<") || !strings.HasSuffix(msg.Header.Get("Message-ID"), "@example.com>") {
		t.Errorf("Message-ID = %q", msg.Header.Get("Message-ID"))
	}
	if _, err := msg.Header.Date(); err != nil {
		t.Errorf("Date: %v", err)
	}
	want := ThreadMessageID("rule-1:device-2")
	if msg.Header.Get("In-Reply-To") != want || msg.Header.Get("References") != want {
		t.Errorf("threading = %q %q, want %q", msg.Header.Get("In-Reply-To"), msg.Header.Get("References"), want)
	}
	if from, _ := mail.ParseAddress(msg.Header.Get("From")); from.Name != "Flowmon" || from.Address != "flowmon@example.com" {
		t.Errorf("From = %q", msg.Header.Get("From"))
	}
	if !strings.Contains(parts["text/plain"], "**4 GB** in 1 hour") || !strings.Contains(parts["text/plain"], "https://flowmon.example.net/devices/1") {
		t.Errorf("plain = %q", parts["text/plain"])
	}
	h := parts["text/html"]
	for _, w := range []string{"<b>4 GB</b> in 1 hour", "<li", "one &lt;b&gt;", `href="https://flowmon.example.net/devices/1"`} {
		if !strings.Contains(h, w) {
			t.Errorf("html lacks %q:\n%s", w, h)
		}
	}
	if strings.Contains(h, "<b>\n") || strings.Contains(h, "<img") || strings.Contains(h, "src=") {
		t.Errorf("html has raw input or a remote image:\n%s", h)
	}
}

func TestEmailWithoutThreadHasNoThreadHeaders(t *testing.T) {
	f := startFakeSMTP(t, &fakeSMTP{})
	ch := channel(t, "email", emailSettings(f, "none"), nil)
	if err := ch.Send(context.Background(), Message{Title: "Test", Body: "hi"}); err != nil {
		t.Fatal(err)
	}
	msg, _ := parseSent(t, f.sent()[0].Data)
	if msg.Header.Get("In-Reply-To") != "" || msg.Header.Get("References") != "" {
		t.Errorf("thread headers on a test: %v", msg.Header)
	}
	if ThreadMessageID("a") == ThreadMessageID("b") || ThreadMessageID("a") != ThreadMessageID("a") {
		t.Error("thread id is not a stable function of the key")
	}
}

func TestEmailImplicitTLSRejectsSelfSignedUnlessSkipped(t *testing.T) {
	f := startFakeSMTP(t, &fakeSMTP{implicitTLS: true})
	st := emailSettings(f, "tls")
	err := channel(t, "email", st, nil).Send(context.Background(), Message{Title: "x", Body: "y"})
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("self-signed certificate was accepted: %v", err)
	}
	st["certificate"] = "skip"
	if err := channel(t, "email", st, nil).Send(context.Background(), Message{Title: "x", Body: "y"}); err != nil {
		t.Fatal(err)
	}
}

func TestEmailWrongPasswordReportsServerError(t *testing.T) {
	f := startFakeSMTP(t, &fakeSMTP{user: "me", pass: "right"})
	st := emailSettings(f, "none")
	st["username"] = "me"
	err := channel(t, "email", st, map[string]string{"password": "s3cret-wrong"}).Send(context.Background(), Message{Title: "x", Body: "y"})
	if err == nil || !strings.Contains(err.Error(), "535 5.7.8 Authentication failed") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "s3cret-wrong") {
		t.Errorf("error holds the password: %v", err)
	}
}

func TestEmailLoginMechanismAndStartTLSMissing(t *testing.T) {
	f := startFakeSMTP(t, &fakeSMTP{user: "me", pass: "pw", offerAuth: "LOGIN"})
	st := emailSettings(f, "none")
	st["username"] = "me"
	if err := channel(t, "email", st, map[string]string{"password": "pw"}).Send(context.Background(), Message{Title: "x", Body: "y"}); err != nil {
		t.Fatal(err)
	}
	if f.authed[0] != "LOGIN encrypted=false" {
		t.Errorf("auth = %v", f.authed)
	}
	err := channel(t, "email", emailSettings(f, "starttls"), nil).Send(context.Background(), Message{Title: "x", Body: "y"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("err = %v", err)
	}
}

func TestEmailNoneOnlyForPrivateAddresses(t *testing.T) {
	_, _, err := kinds["email"].prepare(map[string]string{"host": "8.8.8.8", "security": "none", "fromAddress": "a@example.com", "to": "b@example.com"}, nil)
	if err == nil || !strings.Contains(err.Error(), "private") {
		t.Errorf("public address accepted for None: %v", err)
	}
	for _, host := range []string{"127.0.0.1", "192.168.88.5", "10.0.0.2"} {
		if _, _, err := kinds["email"].prepare(map[string]string{"host": host, "security": "none", "fromAddress": "a@example.com", "to": "b@example.com"}, nil); err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}
}

func TestEmailSettingsAreChecked(t *testing.T) {
	base := func() map[string]string {
		return map[string]string{"host": "smtp.example.com", "fromAddress": "a@example.com", "to": "b@example.com"}
	}
	for name, mut := range map[string]func(map[string]string){
		"bad port":    func(m map[string]string) { m["port"] = "99999" },
		"text port":   func(m map[string]string) { m["port"] = "smtp" },
		"bad to":      func(m map[string]string) { m["to"] = "b@example.com, nope" },
		"bad from":    func(m map[string]string) { m["fromAddress"] = "nope" },
		"url as host": func(m map[string]string) { m["host"] = "https://smtp.example.com" },
	} {
		st := base()
		mut(st)
		if _, _, err := kinds["email"].prepare(st, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, _, err := kinds["email"].prepare(base(), nil); err != nil {
		t.Errorf("good settings: %v", err)
	}
	if _, _, err := kinds["email"].prepare(map[string]string{"host": "smtp.example.com", "fromAddress": "a@example.com", "to": "b@example.com", "username": "me"}, nil); err == nil {
		t.Error("a username without a password was accepted")
	}
}

func TestEmailHTMLEscapesEverything(t *testing.T) {
	h := EmailHTML(Message{Title: "<script>x</script>", Body: "[x](javascript:alert(1)) <img src=//evil> [ok](https://example.com/?a=1&b=\"2\")", Link: "https://example.com/\"x"})
	for _, bad := range []string{"<script>", "<img", `href="javascript`, `\"x`} {
		if strings.Contains(h, bad) {
			t.Errorf("html holds %q:\n%s", bad, h)
		}
	}
	if !strings.Contains(h, `href="https://example.com/?a=1&amp;b=&#34;2&#34;"`) {
		t.Errorf("link not escaped:\n%s", h)
	}
}

func TestDiscordRequest(t *testing.T) {
	srv, got := receiver(t, 204, "")
	url := srv.URL + "/api/webhooks/123/TOKEN-abc"
	ch := channel(t, "discord", nil, map[string]string{"webhook": url})
	long := strings.Repeat("é", 5000)
	err := ch.Send(context.Background(), Message{Title: long[:2*300], Body: "**bold** " + long, Priority: Urgent, Link: "https://flowmon.example.net/x"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != "POST" || got.Path != "/api/webhooks/123/TOKEN-abc" {
		t.Errorf("request = %s %s", got.Method, got.Path)
	}
	var body struct {
		Embeds []struct {
			Title, Description, URL string
			Color                   int
			Footer                  struct{ Text string }
		}
		AllowedMentions struct{ Parse []string } `json:"allowed_mentions"`
	}
	if err := json.Unmarshal(got.Body, &body); err != nil {
		t.Fatal(err)
	}
	e := body.Embeds[0]
	if r := []rune(e.Title); len(r) != 256 || r[255] != '…' {
		t.Errorf("title is %d runes", len(r))
	}
	if r := []rune(e.Description); len(r) != 4096 || r[4095] != '…' || !strings.HasPrefix(e.Description, "**bold** é") {
		t.Errorf("description is %d runes", len(r))
	}
	if e.URL != "https://flowmon.example.net/x" || e.Footer.Text != "Flowmon" || e.Color != 0xe74c3c {
		t.Errorf("embed = %+v", e)
	}
	if len(body.AllowedMentions.Parse) != 0 || !strings.Contains(string(got.Body), `"parse":[]`) {
		t.Errorf("mentions are allowed: %s", got.Body)
	}
}

func TestDiscordColorsDifferByPriority(t *testing.T) {
	seen := map[int]Priority{}
	for _, p := range []Priority{Low, Normal, High, Urgent} {
		c := discordColor(p)
		if q, dup := seen[c]; dup {
			t.Errorf("%v and %v share a colour", p, q)
		}
		seen[c] = p
	}
}

func TestDiscordErrorHasNoWebhook(t *testing.T) {
	srv, _ := receiver(t, 401, `{"message":"Invalid Webhook Token","code":50027}`)
	hook := srv.URL + "/api/webhooks/123/TOKEN-abc"
	err := channel(t, "discord", nil, map[string]string{"webhook": hook}).Send(context.Background(), Message{Title: "x"})
	if err == nil || !strings.Contains(err.Error(), "Invalid Webhook Token") || strings.Contains(err.Error(), "TOKEN-abc") {
		t.Errorf("err = %v", err)
	}
	srv.Close()
	err = channel(t, "discord", nil, map[string]string{"webhook": hook}).Send(context.Background(), Message{Title: "x"})
	if err == nil || strings.Contains(err.Error(), "TOKEN-abc") {
		t.Errorf("transport error = %v", err)
	}
}

// rateLimited answers the first request with 429 and the rest with 200, then counts.
func rateLimited(t *testing.T, always bool, answer string) (*httptest.Server, *atomic.Int32, *[][]byte) {
	t.Helper()
	var n atomic.Int32
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, b)
		if n.Add(1) == 1 || always {
			w.WriteHeader(429)
			_, _ = w.Write([]byte(answer))
			return
		}
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)
	return srv, &n, &bodies
}

func TestRateLimitRetriesOnce(t *testing.T) {
	cases := map[string]struct {
		answer string
		send   func(url string) error
	}{
		"discord": {`{"message":"You are being rate limited.","retry_after":0.02,"global":false}`, func(url string) error {
			return channel(t, "discord", nil, map[string]string{"webhook": url + "/h/T"}).Send(context.Background(), Message{Title: "x", Body: "y"})
		}},
		"telegram": {`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 1","parameters":{"retry_after":0.02}}`, func(url string) error {
			ch := channel(t, "telegram", map[string]string{"chatId": "42"}, map[string]string{"token": "1:abc"}).(telegram)
			ch.base = url
			return ch.Send(context.Background(), Message{Title: "x", Body: "y"})
		}},
	}
	for name, c := range cases {
		t.Run(name+" succeeds on the second try", func(t *testing.T) {
			srv, n, bodies := rateLimited(t, false, c.answer)
			if err := c.send(srv.URL); err != nil {
				t.Fatal(err)
			}
			if n.Load() != 2 || string((*bodies)[0]) != string((*bodies)[1]) || len((*bodies)[1]) == 0 {
				t.Errorf("requests = %d, bodies equal = %v", n.Load(), string((*bodies)[0]) == string((*bodies)[1]))
			}
		})
		t.Run(name+" reports a second 429", func(t *testing.T) {
			srv, n, _ := rateLimited(t, true, c.answer)
			err := c.send(srv.URL)
			if err == nil || !strings.Contains(err.Error(), "429") || n.Load() != 2 {
				t.Errorf("err = %v after %d requests", err, n.Load())
			}
		})
	}
}

func TestRateLimitWaitIsCappedAndRespectsContext(t *testing.T) {
	old := maxRetryWait
	maxRetryWait = 10 * time.Millisecond
	t.Cleanup(func() { maxRetryWait = old })
	srv, n, _ := rateLimited(t, false, `{"retry_after":3600}`)
	start := time.Now()
	if err := channel(t, "discord", nil, map[string]string{"webhook": srv.URL + "/h/T"}).Send(context.Background(), Message{Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 2*time.Second || n.Load() != 2 {
		t.Errorf("waited %v, %d requests", time.Since(start), n.Load())
	}

	maxRetryWait = time.Hour
	srv2, _, _ := rateLimited(t, false, `{"retry_after":3600}`)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start = time.Now()
	err := channel(t, "discord", nil, map[string]string{"webhook": srv2.URL + "/h/T"}).Send(ctx, Message{Title: "x"})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
}

func TestRateLimitWithoutWaitIsNotRetried(t *testing.T) {
	srv, n, _ := rateLimited(t, true, `{"message":"slow down"}`)
	err := channel(t, "discord", nil, map[string]string{"webhook": srv.URL + "/h/T"}).Send(context.Background(), Message{Title: "x"})
	if err == nil || n.Load() != 1 {
		t.Errorf("err = %v after %d requests", err, n.Load())
	}
}

func TestTelegramRequest(t *testing.T) {
	srv, got := receiver(t, 200, `{"ok":true}`)
	ch := channel(t, "telegram", map[string]string{"chatId": "-1001234"}, map[string]string{"token": "123:AB-cd_ef"}).(telegram)
	ch.base = srv.URL
	err := ch.Send(context.Background(), Message{Title: "A & B <c>", Body: "**4 GB** & <i>raw</i> [site](https://example.com/?a=1&b=2)\n\n- one\n- two\n\n1. x\n2. y", Priority: Low,
		Link: "https://flowmon.example.net/x"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "/bot123:AB-cd_ef/sendMessage" || got.Method != "POST" {
		t.Errorf("request = %s %s", got.Method, got.Path)
	}
	var body struct {
		ChatID              string `json:"chat_id"`
		Text                string
		ParseMode           string `json:"parse_mode"`
		DisableNotification bool   `json:"disable_notification"`
		ReplyMarkup         struct {
			Keyboard [][]struct{ Text, URL string } `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	if err := json.Unmarshal(got.Body, &body); err != nil {
		t.Fatal(err)
	}
	wantText := "<b>A &amp; B &lt;c&gt;</b>\n\n<b>4 GB</b> &amp; &lt;i&gt;raw&lt;/i&gt; <a href=\"https://example.com/?a=1&amp;b=2\">site</a>\n\n• one\n• two\n\n1. x\n2. y"
	if body.Text != wantText {
		t.Errorf("text = %q\nwant   %q", body.Text, wantText)
	}
	if body.ChatID != "-1001234" || body.ParseMode != "HTML" || !body.DisableNotification {
		t.Errorf("body = %+v", body)
	}
	if k := body.ReplyMarkup.Keyboard; len(k) != 1 || len(k[0]) != 1 || k[0][0].URL != "https://flowmon.example.net/x" {
		t.Errorf("keyboard = %+v", k)
	}
}

// Telegram refuses a whole message for a button whose host has no dot and isn't IPv6.
func TestTelegramWritesALinkItRefusesAsAButton(t *testing.T) {
	for _, c := range []struct {
		link   string
		button bool
	}{
		{"https://flowmon.example.org/devices/x", true},
		{"http://192.168.88.10:8080/devices/x", true},
		{"http://[2001:db8::10]:8080/devices/x", true},
		{"http://flowmon:8080/devices/x?a=1&b=2", false},
		{"http://localhost:8080/devices/x", false},
	} {
		srv, got := receiver(t, 200, `{"ok":true}`)
		ch := channel(t, "telegram", map[string]string{"chatId": "1"}, map[string]string{"token": "1:a"}).(telegram)
		ch.base = srv.URL
		if err := ch.Send(context.Background(), Message{Title: "T", Body: strings.Repeat("x", 5000), Link: c.link}); err != nil {
			t.Fatal(err)
		}
		var body struct {
			Text   string          `json:"text"`
			Markup json.RawMessage `json:"reply_markup"`
		}
		if err := json.Unmarshal(got.Body, &body); err != nil {
			t.Fatal(err)
		}
		text := html.UnescapeString(body.Text)
		if got := body.Markup != nil; got != c.button {
			t.Errorf("%s: has a button %v, want %v", c.link, got, c.button)
		}
		if got := strings.HasSuffix(text, "\n\nOpen in Flowmon: "+c.link); got == c.button {
			t.Errorf("%s: written as text %v, want %v", c.link, got, !c.button)
		}
		if strings.Contains(body.Text, "&b=") {
			t.Errorf("%s: the address isn't escaped", c.link)
		}
		if n := utf8.RuneCountInString(text) - len("<b></b>"); n > telegramMaxText {
			t.Errorf("%s: %d visible characters", c.link, n)
		}
	}
}

func TestTelegramCutsLongText(t *testing.T) {
	srv, got := receiver(t, 200, `{"ok":true}`)
	ch := channel(t, "telegram", map[string]string{"chatId": "1"}, map[string]string{"token": "1:a"}).(telegram)
	ch.base = srv.URL
	if err := ch.Send(context.Background(), Message{Title: "T", Body: strings.Repeat("**é** ", 3000)}); err != nil {
		t.Fatal(err)
	}
	var body struct{ Text string }
	_ = json.Unmarshal(got.Body, &body)
	visible := strings.NewReplacer("<b>", "", "</b>", "").Replace(body.Text)
	if n := len([]rune(visible)); n > 4096 || !strings.HasSuffix(visible, "…") {
		t.Errorf("visible text is %d runes", n)
	}
	if strings.Contains(string(got.Body), "reply_markup") {
		t.Errorf("a button without a link: %s", got.Body)
	}
}

func TestTelegramErrorsHaveNoToken(t *testing.T) {
	srv, _ := receiver(t, 401, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
	ch := channel(t, "telegram", map[string]string{"chatId": "1"}, map[string]string{"token": "123:SECRET-tok"}).(telegram)
	ch.base = srv.URL
	err := ch.Send(context.Background(), Message{Title: "x"})
	if err == nil || !strings.Contains(err.Error(), "Unauthorized") || strings.Contains(err.Error(), "SECRET-tok") {
		t.Errorf("err = %v", err)
	}
	srv.Close()
	err = ch.Send(context.Background(), Message{Title: "x"})
	if err == nil || strings.Contains(err.Error(), "SECRET-tok") {
		t.Errorf("transport err = %v", err)
	}
	// An answer that echoes the token is cleaned too.
	echo, _ := receiver(t, 400, `{"description":"bad request for bot123:SECRET-tok"}`)
	ch.base = echo.URL
	if err := ch.Send(context.Background(), Message{Title: "x"}); err == nil || strings.Contains(err.Error(), "SECRET-tok") {
		t.Errorf("echoed err = %v", err)
	}
}

func TestTelegramSettingsAreChecked(t *testing.T) {
	for _, c := range []struct{ token, chat string }{{"nope", "1"}, {"1:a", "abc"}, {"1:a", ""}} {
		if _, _, err := kinds["telegram"].prepare(map[string]string{"chatId": c.chat}, map[string]string{"token": c.token}); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
	if _, _, err := kinds["telegram"].prepare(map[string]string{"chatId": "@mychannel"}, map[string]string{"token": "1:a"}); err != nil {
		t.Error(err)
	}
}

func TestTelegramDefaultsToTheRealAPI(t *testing.T) {
	if ch := channel(t, "telegram", map[string]string{"chatId": "1"}, map[string]string{"token": "1:a"}).(telegram); ch.base != "https://api.telegram.org" {
		t.Errorf("base = %q", ch.base)
	}
}

func TestGotifyRequest(t *testing.T) {
	srv, got := receiver(t, 200, `{"id":1}`)
	for p, want := range map[Priority]float64{Low: 2, Normal: 5, High: 8, Urgent: 10} {
		ch := channel(t, "gotify", map[string]string{"server": srv.URL + "/gotify/"}, map[string]string{"token": "APP-tok"})
		if err := ch.Send(context.Background(), Message{Title: "T", Body: "**b**", Priority: p, Link: "https://flowmon.example.net/x"}); err != nil {
			t.Fatal(err)
		}
		if got.Path != "/gotify/message" || got.Header.Get("X-Gotify-Key") != "APP-tok" {
			t.Errorf("request = %s %v", got.Path, got.Header)
		}
		var body map[string]any
		_ = json.Unmarshal(got.Body, &body)
		extras := body["extras"].(map[string]any)
		display := extras["client::display"].(map[string]any)
		click := extras["client::notification"].(map[string]any)["click"].(map[string]any)
		if body["priority"] != want || body["title"] != "T" || body["message"] != "**b**" ||
			display["contentType"] != "text/markdown" || click["url"] != "https://flowmon.example.net/x" {
			t.Errorf("%v: body = %s", p, got.Body)
		}
	}
	// No link, no click action.
	_ = channel(t, "gotify", map[string]string{"server": srv.URL}, map[string]string{"token": "t"}).Send(context.Background(), Message{Title: "T", Body: "x"})
	if strings.Contains(string(got.Body), "client::notification") {
		t.Errorf("click without a link: %s", got.Body)
	}
}

func TestGotifyErrorHasNoToken(t *testing.T) {
	srv, got := receiver(t, 401, `{"error":"Unauthorized","errorCode":401,"errorDescription":"you need to provide a valid access token or user credentials to access this api"}`)
	ch := channel(t, "gotify", map[string]string{"server": srv.URL}, map[string]string{"token": "APP-tok"})
	err := ch.Send(context.Background(), Message{Title: "x"})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Unauthorized") || strings.Contains(err.Error(), "APP-tok") {
		t.Errorf("err = %v", err)
	}
	if strings.Contains(got.Path, "APP-tok") {
		t.Errorf("token in the URL: %s", got.Path)
	}
}

func TestMarkdownConversion(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                      "plain",
		"a *b* `d<e>`":               "a <i>b</i> <code>d&lt;e&gt;</code>",
		"# Head\ntext":               "<b>Head</b>\n\ntext",
		`not \*bold\*`:               "not *bold*",
		"[x](ftp://example.com) end": "[x](ftp://example.com) end",
		"snake_case_name here":       "snake_case_name here",
		"2 * 3 * 4":                  "2 * 3 * 4",
		"line one\nline two":         "line one\nline two",
	} {
		if got := telegramHTML(in); got != want {
			t.Errorf("%q\n got  %q\n want %q", in, got, want)
		}
	}
}
