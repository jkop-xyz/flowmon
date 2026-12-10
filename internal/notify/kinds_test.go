package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// request is what a test receiver saw.
type request struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

// receiver answers every request with status and body, and records the last one.
func receiver(t *testing.T, status int, answer string) (*httptest.Server, *request) {
	t.Helper()
	got := &request{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = request{r.Method, r.URL.Path, r.Header.Clone(), b}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func channel(t *testing.T, kind Kind, settings, secrets map[string]string) Channel {
	t.Helper()
	s, sec, err := kinds[kind].prepare(settings, secrets)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := kinds[kind].New(s, sec, Env{Client: NewClient(), UserAgent: "flowmon/test"})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestNtfyRequest(t *testing.T) {
	srv, got := receiver(t, 200, `{"id":"x"}`)
	ch := channel(t, "ntfy", map[string]string{"server": srv.URL}, map[string]string{"topic": "flowmon-home", "token": "tk_secret"})
	err := ch.Send(context.Background(), Message{Title: "Phone is chatty", Body: "**4 GB** in 1 hour", Priority: Urgent,
		Link: "https://flowmon.example.net/devices/1", Tags: []string{"warning", "wifi"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != "POST" || got.Path != "/" {
		t.Errorf("request = %s %s", got.Method, got.Path)
	}
	if got.Header.Get("Authorization") != "Bearer tk_secret" || got.Header.Get("User-Agent") != "flowmon/test" ||
		got.Header.Get("Content-Type") != "application/json" {
		t.Errorf("headers = %v", got.Header)
	}
	var body map[string]any
	if err := json.Unmarshal(got.Body, &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"topic": "flowmon-home", "title": "Phone is chatty", "message": "**4 GB** in 1 hour", "priority": 5.0,
		"tags": []any{"warning", "wifi"}, "click": "https://flowmon.example.net/devices/1", "markdown": true}
	if len(body) != len(want) {
		t.Errorf("body = %s", got.Body)
	}
	for k, v := range want {
		if !jsonEqual(body[k], v) {
			t.Errorf("body[%s] = %v, want %v", k, body[k], v)
		}
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestNtfyPriorityAndOptionalFields(t *testing.T) {
	for p, want := range map[Priority]float64{Low: 2, Normal: 3, High: 4, Urgent: 5} {
		srv, got := receiver(t, 200, "")
		ch := channel(t, "ntfy", map[string]string{"server": srv.URL}, map[string]string{"topic": "t"})
		if err := ch.Send(context.Background(), Message{Title: "x", Priority: p}); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		_ = json.Unmarshal(got.Body, &body)
		if body["priority"] != want {
			t.Errorf("%v: priority = %v, want %v", p, body["priority"], want)
		}
		if _, ok := body["click"]; ok {
			t.Errorf("a message without a link sent click: %s", got.Body)
		}
		if got.Header.Get("Authorization") != "" {
			t.Errorf("no login configured, but Authorization = %q", got.Header.Get("Authorization"))
		}
	}
}

func TestNtfyBasicAuthAndServerPath(t *testing.T) {
	srv, got := receiver(t, 200, "")
	ch := channel(t, "ntfy", map[string]string{"server": srv.URL + "/ntfy", "username": "pat"}, map[string]string{"topic": "t", "password": "pw"})
	if err := ch.Send(context.Background(), Message{Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if got.Path != "/ntfy" {
		t.Errorf("path = %q", got.Path)
	}
	r := &http.Request{Header: got.Header}
	if u, p, ok := r.BasicAuth(); !ok || u != "pat" || p != "pw" {
		t.Errorf("basic auth = %q %q %v", u, p, ok)
	}
}

func TestNtfyDefaultsToNtfySh(t *testing.T) {
	s, _, err := kinds["ntfy"].prepare(nil, map[string]string{"topic": "t"})
	if err != nil || s["server"] != "https://ntfy.sh" {
		t.Errorf("server = %q, err = %v", s["server"], err)
	}
}

func TestNtfyFarEndError(t *testing.T) {
	srv, _ := receiver(t, 401, "{\"code\":40101,\n \"http\":401,\"error\":\"unauthorized\"}\n")
	ch := channel(t, "ntfy", map[string]string{"server": srv.URL}, map[string]string{"topic": "t", "token": "wrong"})
	err := ch.Send(context.Background(), Message{Title: "x"})
	if err == nil || err.Error() != `ntfy: 401 Unauthorized: {"code":40101, "http":401,"error":"unauthorized"}` {
		t.Errorf("err = %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "wrong") {
		t.Error("the error repeats the token")
	}
}

func TestFarEndErrorBodyIsTrimmed(t *testing.T) {
	srv, _ := receiver(t, 500, strings.Repeat("x", 5000))
	ch := channel(t, "webhook", map[string]string{"url": srv.URL}, nil)
	err := ch.Send(context.Background(), Message{})
	if err == nil || len(err.Error()) > 300 || !strings.HasPrefix(err.Error(), "webhook: 500 Internal Server Error: xxx") || !strings.HasSuffix(err.Error(), "…") {
		t.Errorf("err = %v", err)
	}
}

func TestUnreachableServerErrorHasNoURL(t *testing.T) {
	srv, _ := receiver(t, 200, "")
	url := srv.URL + "/hooks/secret-path"
	srv.Close()
	err := channel(t, "webhook", map[string]string{"url": url}, nil).Send(context.Background(), Message{})
	if err == nil || strings.Contains(err.Error(), "secret-path") || !strings.HasPrefix(err.Error(), "webhook: ") {
		t.Errorf("err = %v", err)
	}
}

func TestNtfyValidation(t *testing.T) {
	for name, c := range map[string]struct {
		settings, secrets map[string]string
		field             string
	}{
		"no topic":          {map[string]string{}, nil, "topic"},
		"bad topic":         {nil, map[string]string{"topic": "a/b"}, "topic"},
		"bad server":        {map[string]string{"server": "ntfy.sh"}, map[string]string{"topic": "t"}, "server"},
		"token and login":   {map[string]string{"username": "u"}, map[string]string{"topic": "t", "token": "a", "password": "b"}, "token"},
		"username only":     {map[string]string{"username": "u"}, map[string]string{"topic": "t"}, "password"},
		"password only":     {nil, map[string]string{"topic": "t", "password": "b"}, "username"},
		"unknown setting":   {map[string]string{"colour": "red"}, map[string]string{"topic": "t"}, "colour"},
		"secret as setting": {map[string]string{"token": "a"}, map[string]string{"topic": "t"}, "token"},
	} {
		_, _, err := kinds["ntfy"].prepare(c.settings, c.secrets)
		var inv *InvalidError
		if !asInvalid(err, &inv) || inv.Field != c.field {
			t.Errorf("%s: err = %v, want a problem with %s", name, err, c.field)
		}
	}
}

func asInvalid(err error, target **InvalidError) bool {
	e, ok := err.(*InvalidError)
	*target = e
	return ok
}

func TestWebhookRequest(t *testing.T) {
	srv, got := receiver(t, 204, "")
	ch := channel(t, "webhook", map[string]string{"url": srv.URL + "/hook"},
		map[string]string{"headers": "Authorization: Bearer abc\nX-Env:  home \n", "signingSecret": "s3cret"})
	event := json.RawMessage(`{"kind":"new_device","device":"Phone"}`)
	err := ch.Send(context.Background(), Message{Title: "New device", Body: "Phone joined", Priority: High,
		Link: "https://flowmon.example.net/devices/1", Tags: []string{"new"}, Event: event})
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != "POST" || got.Path != "/hook" {
		t.Errorf("request = %s %s", got.Method, got.Path)
	}
	h := got.Header
	if h.Get("Content-Type") != "application/json" || h.Get("User-Agent") != "flowmon/test" ||
		h.Get("Authorization") != "Bearer abc" || h.Get("X-Env") != "home" {
		t.Errorf("headers = %v", h)
	}
	want := `{"version":1,"title":"New device","body":"Phone joined","priority":"high","link":"https://flowmon.example.net/devices/1","tags":["new"],"event":{"kind":"new_device","device":"Phone"}}`
	if string(got.Body) != want {
		t.Errorf("body = %s\nwant   %s", got.Body, want)
	}
	// The signature is the HMAC-SHA256 of the raw body, computed here the way a receiver would.
	if sig := h.Get(SignatureHeader); sig != Sign("s3cret", got.Body) || !strings.HasPrefix(sig, "sha256=") || len(sig) != len("sha256=")+64 {
		t.Errorf("signature = %q", sig)
	}
	// Known answer: HMAC-SHA256("key", "The quick brown fox jumps over the lazy dog").
	if got, want := Sign("key", []byte("The quick brown fox jumps over the lazy dog")), "sha256=f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8"; got != want {
		t.Errorf("Sign = %s, want %s", got, want)
	}
}

func TestWebhookTestMessageAndNoSecrets(t *testing.T) {
	srv, got := receiver(t, 200, "")
	ch := channel(t, "webhook", map[string]string{"url": srv.URL}, nil)
	if err := ch.Send(context.Background(), Message{Title: "Test from Flowmon"}); err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"title":"Test from Flowmon","body":"","priority":"normal","link":"","tags":[],"event":null}`
	if string(got.Body) != want {
		t.Errorf("body = %s", got.Body)
	}
	if got.Header.Get(SignatureHeader) != "" {
		t.Error("signed without a signing secret")
	}
}

func TestWebhookValidation(t *testing.T) {
	for name, c := range map[string]struct {
		settings, secrets map[string]string
		field             string
	}{
		"no url":           {map[string]string{}, nil, "url"},
		"ftp":              {map[string]string{"url": "ftp://x.example"}, nil, "url"},
		"header no colon":  {map[string]string{"url": "http://x.example"}, map[string]string{"headers": "Authorization"}, "headers"},
		"header bad name":  {map[string]string{"url": "http://x.example"}, map[string]string{"headers": "Bad Name: x"}, "headers"},
		"header signature": {map[string]string{"url": "http://x.example"}, map[string]string{"headers": "x-flowmon-signature: x"}, "headers"},
	} {
		_, _, err := kinds["webhook"].prepare(c.settings, c.secrets)
		var inv *InvalidError
		if !asInvalid(err, &inv) || inv.Field != c.field {
			t.Errorf("%s: err = %v, want a problem with %s", name, err, c.field)
		}
	}
}

func TestEveryKindDescribesItself(t *testing.T) {
	for _, k := range Kinds() {
		spec := kinds[k.Kind]
		if k.Name == "" || len(k.Fields) == 0 || spec.New == nil {
			t.Errorf("%s: incomplete spec", k.Kind)
		}
		for _, f := range k.Fields {
			if f.Key == "" || f.Label == "" || f.Type == "" {
				t.Errorf("%s: incomplete field %+v", k.Kind, f)
			}
		}
	}
}
