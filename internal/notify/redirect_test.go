package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
)

// redirecting answers every request with a redirect of status to the same path on target.
func redirecting(t *testing.T, status int, target string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.RequestURI(), status)
	}))
	t.Cleanup(srv.Close)
	return srv
}

const urlSecret = "s3cr3t-token"

// senders are the Channels that POST to an address the user enters, set up to send to base.
func senders(t *testing.T, base string) map[string]Channel {
	return map[string]Channel{
		"ntfy":    channel(t, "ntfy", map[string]string{"server": base}, map[string]string{"topic": urlSecret}),
		"gotify":  channel(t, "gotify", map[string]string{"server": base}, map[string]string{"token": urlSecret}),
		"webhook": channel(t, "webhook", map[string]string{"url": strings.Replace(base, "http://", "http://me:"+urlSecret+"@", 1) + "/hooks/" + urlSecret + "?key=" + urlSecret}, nil),
	}
}

// A redirect that makes the POST a GET drops the message, though the far end's page
// answers 200: the send fails, and says what to change.
func TestRedirectThatDropsTheMessageFails(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther} {
		end, got := receiver(t, 200, "<html>welcome</html>")
		for name, ch := range senders(t, redirecting(t, status, end.URL).URL) {
			err := ch.Send(context.Background(), Message{Title: "t", Body: "b"})
			if err == nil {
				t.Errorf("%s behind a %d: sent, and the far end got %s with %d bytes", name, status, got.Method, len(got.Body))
				continue
			}
			for _, want := range []string{name, http.StatusText(status), "https"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s behind a %d: %q doesn't say %q", name, status, err, want)
				}
			}
			if raw := diagnosis.Classify(err).Raw; strings.Contains(raw, urlSecret) || strings.Contains(raw, "127.0.0.1") {
				t.Errorf("%s behind a %d: %q shows the URL", name, status, raw)
			}
		}
		if got.Method != "" {
			t.Errorf("a %d was followed with a %s", status, got.Method)
		}
	}
}

func TestRedirectThatKeepsTheMessageIsFollowed(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		end, got := receiver(t, 200, "{}")
		for name, ch := range senders(t, redirecting(t, status, end.URL).URL) {
			*got = request{}
			if err := ch.Send(context.Background(), Message{Title: "t", Body: "b"}); err != nil {
				t.Errorf("%s behind a %d: %v", name, status, err)
			}
			if got.Method != http.MethodPost || len(got.Body) == 0 {
				t.Errorf("%s behind a %d: the far end got %q with %d bytes", name, status, got.Method, len(got.Body))
			}
		}
	}
}

func TestRedirectAdvice(t *testing.T) {
	policy := NewClient().CheckRedirect
	if policy == nil {
		t.Fatal("the shared client follows every redirect")
	}
	req := func(method, u string) *http.Request {
		p, err := url.Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{Method: method, URL: p, Response: &http.Response{StatusCode: 301}}
	}
	first := req("POST", "http://ntfy.example.net/x")
	if err := policy(req("GET", "https://ntfy.example.net/x"), []*http.Request{first}); err == nil || !strings.Contains(err.Error(), "https:// instead of http://") {
		t.Errorf("http to https: %v", err)
	}
	if err := policy(req("GET", "https://www.example.net/x"), []*http.Request{first}); err == nil || strings.Contains(err.Error(), "example") || !strings.Contains(err.Error(), "it redirects to") {
		t.Errorf("to another host: %v", err)
	}
	loop := make([]*http.Request, 10)
	for i := range loop {
		loop[i] = first
	}
	if err := policy(first, loop); err == nil {
		t.Error("a redirect loop never ends")
	}
}

// A personal Channel follows no redirect, and its owner is told what to change too.
func TestPersonalRedirectAdvice(t *testing.T) {
	end, got := receiver(t, 200, "ok")
	c := newPersonalClient()
	c.Transport = http.DefaultTransport // so the loopback receiver can be reached
	env := Env{Client: c, UserAgent: "flowmon/test", Personal: true}
	ch, err := kinds["webhook"].New(map[string]string{"url": redirecting(t, 301, end.URL).URL}, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	err = ch.Send(context.Background(), Message{Title: "t"})
	if _, ok := errors.AsType[*deliveryFailed](err); !ok || !strings.Contains(err.Error(), "301 Moved Permanently") || !strings.Contains(err.Error(), "https") {
		t.Errorf("personal Channel behind a redirect: %v", err)
	}
	if got.Method != "" {
		t.Errorf("the redirect was followed with a %s", got.Method)
	}
}
