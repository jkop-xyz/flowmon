package routeros

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"7.24.5", "7.25.2", -1},
		{"7.25.2", "7.25.2", 0},
		{"7.25", "7.25.0", 0},
		{"7.9", "7.10", -1},
		{"7.26beta8", "7.25.2", 1},
		{"7.26beta8", "7.26rc1", -1},
		{"7.26rc1", "7.26", -1},
		{"7.26beta10", "7.26beta9", 1},
		{"6.49.23", "7.1", -1},
	} {
		got, ok := Compare(c.a, c.b)
		if !ok || got != c.want {
			t.Errorf("Compare(%s, %s) = %d %v, want %d", c.a, c.b, got, ok, c.want)
		}
	}
	for _, bad := range []string{"", "7", "v7.25", "7.25.2.1", "7.x", "7.26beta"} {
		if _, ok := Compare(bad, "7.25"); ok {
			t.Errorf("%q taken for a version", bad)
		}
	}
}

// mikrotik serves an upgrade server and the notices feed; down makes it fail.
type mikrotik struct {
	asked []string
	down  bool
}

func (m *mikrotik) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.asked = append(m.asked, r.URL.Path+" "+r.UserAgent())
	if m.down {
		http.Error(w, "down", http.StatusBadGateway)
		return
	}
	switch r.URL.Path {
	case "/routeros/NEWESTa7.stable":
		_, _ = w.Write([]byte("7.25.2 1795173070\n"))
	case "/routeros/NEWEST6.long-term":
		_, _ = w.Write([]byte("6.49.23 1791389116"))
	case "/routeros/7.24.5/CHANGELOG":
		_, _ = w.Write([]byte("What's new in 7.24.5 (2026-09-30):\n\n*) bgp - fix things;\n"))
	case "/routeros/7.24.6/CHANGELOG":
		_, _ = w.Write([]byte("<html>moved</html>"))
	case "/supportsec/rss.xml":
		_, _ = w.Write([]byte(noticesFeed))
	default:
		http.NotFound(w, r)
	}
}

func newTestClient(t *testing.T, now *time.Time) (*Client, *mikrotik, string) {
	m := &mikrotik{}
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	c := NewClient(Options{UpgradeURL: srv.URL + "/routeros/", NoticesURL: srv.URL + "/supportsec/rss.xml", UserAgent: "flowmon/test",
		Now: func() time.Time { return *now }})
	return c, m, srv.URL
}

func TestLatest(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	c, m, base := newTestClient(t, &now)
	ctx := context.Background()

	got, err := c.Latest(ctx, "7.24.5", "stable")
	want := Release{Version: "7.25.2", Released: time.Unix(1795173070, 0).UTC(), Changelog: base + "/routeros/7.25.2/CHANGELOG"}
	if err != nil || got != want {
		t.Fatalf("Latest = %+v %v, want %+v", got, err, want)
	}
	if m.asked[0] != "/routeros/NEWESTa7.stable flowmon/test" {
		t.Errorf("asked %v", m.asked)
	}
	// RouterOS 6 has its own feeds.
	if got, err := c.Latest(ctx, "6.48.6", "long-term"); err != nil || got.Version != "6.49.23" {
		t.Errorf("v6 = %+v %v", got, err)
	}
	if _, err := c.Latest(ctx, "7.24.5", "nightly"); err == nil {
		t.Error("an unknown channel")
	}

	// Remembered for hours: MikroTik is not asked again, even while it is down.
	m.down = true
	now = now.Add(time.Hour)
	if got, err := c.Latest(ctx, "7.24.5", "stable"); err != nil || got.Version != "7.25.2" || len(m.asked) != 2 {
		t.Errorf("cached = %+v %v, asked %v", got, err, m.asked)
	}
	// Once stale it asks again; a failure is reported, then remembered briefly.
	now = now.Add(freshFor)
	if _, err := c.Latest(ctx, "7.24.5", "stable"); err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("failure: %v", err)
	}
	if _, err := c.Latest(ctx, "7.24.5", "stable"); err == nil || len(m.asked) != 3 {
		t.Errorf("failure not remembered: asked %v", m.asked)
	}
	m.down = false
	now = now.Add(retryFailed)
	if got, err := c.Latest(ctx, "7.24.5", "stable"); err != nil || got.Version != "7.25.2" {
		t.Errorf("after the retry = %+v %v", got, err)
	}
}

func TestReleased(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	c, m, base := newTestClient(t, &now)
	ctx := context.Background()
	got, err := c.Released(ctx, "7.24.5")
	want := Release{Version: "7.24.5", Released: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC), Changelog: base + "/routeros/7.24.5/CHANGELOG"}
	if err != nil || got != want {
		t.Fatalf("Released = %+v %v, want %+v", got, err, want)
	}
	// A release's date never changes: it is kept, however long.
	now = now.Add(30 * 24 * time.Hour)
	if _, err := c.Released(ctx, "7.24.5"); err != nil || len(m.asked) != 1 {
		t.Errorf("asked again: %v %v", m.asked, err)
	}
	if _, err := c.Released(ctx, "7.24.6"); err == nil {
		t.Error("a changelog without a date")
	}
	if _, err := c.Released(ctx, "../NEWESTa7.stable"); err == nil || len(m.asked) != 2 {
		t.Errorf("a path taken for a version: %v", m.asked)
	}
}

func TestParseFeed(t *testing.T) {
	for _, bad := range []string{"", "7.25.2", "<html>", "7.25.2 soon", "hello 1795173070"} {
		if _, err := parseFeed(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}
