// Package routeros asks MikroTik about RouterOS: the newest release on each update
// channel and each release's date, as the upgrade server tells routers, and the
// security notices MikroTik publishes. It also orders RouterOS versions.
package routeros

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Channels are RouterOS's update channels; a router checks one of them.
var Channels = []string{"stable", "long-term", "testing", "development"}

// DefaultChannel is the channel a router checks out of the box.
const DefaultChannel = "stable"

// Release is a RouterOS version and when it came out.
type Release struct {
	Version  string    `json:"version"`
	Released time.Time `json:"released"`
	// Changelog is the release's notes, as a router shows them before upgrading.
	Changelog string `json:"changelog"`
}

const (
	defaultUpgrade = "https://upgrade.mikrotik.com/routeros/"
	defaultNotices = "https://cdn.mikrotik.com/web-assets/supportsec/rss.xml"
	// MikroTik is asked again after freshFor, or after retryFailed when it failed.
	freshFor    = 6 * time.Hour
	retryFailed = 15 * time.Minute
)

// Client asks MikroTik and remembers the answers for a while. Use NewClient.
type Client struct {
	client     *http.Client
	upgrade    string
	noticesURL string
	userAgent  string
	now        func() time.Time

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	v   any
	err error
	at  time.Time
}

// Options configure a Client; zero values take MikroTik's addresses and defaults.
type Options struct {
	Client *http.Client
	// UpgradeURL is the upgrade server's RouterOS folder, ending in "/".
	UpgradeURL string
	NoticesURL string
	UserAgent  string
	Now        func() time.Time
}

// NewClient returns a Client.
func NewClient(o Options) *Client {
	if o.Client == nil {
		o.Client = &http.Client{Timeout: 10 * time.Second}
	}
	if o.UpgradeURL == "" {
		o.UpgradeURL = defaultUpgrade
	}
	if o.NoticesURL == "" {
		o.NoticesURL = defaultNotices
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Client{client: o.Client, upgrade: o.UpgradeURL, noticesURL: o.NoticesURL, userAgent: o.UserAgent, now: o.Now,
		cache: map[string]cached{}}
}

// Latest returns the newest release on channel for the major version installed:
// RouterOS 6 has its own feeds.
func (c *Client) Latest(ctx context.Context, installed, channel string) (Release, error) {
	if !slices.Contains(Channels, channel) {
		return Release{}, fmt.Errorf("routeros: no update channel %q", channel)
	}
	feed := "NEWESTa7." + channel
	if strings.HasPrefix(installed, "6.") {
		feed = "NEWEST6." + channel
	}
	v, err := c.get(ctx, c.upgrade+feed, freshFor, 256, func(body string) (any, error) {
		rel, err := parseFeed(body)
		if err != nil {
			return nil, err
		}
		rel.Changelog = c.changelog(rel.Version)
		return rel, nil
	})
	rel, _ := v.(Release)
	return rel, err
}

// Released returns when a version came out, from the first line of its changelog:
// "What's new in 7.25.2 (2026-11-20):". A version's changelog never changes.
func (c *Client) Released(ctx context.Context, version string) (Release, error) {
	if parseVersion(version) == nil {
		return Release{}, fmt.Errorf("routeros: %q is no RouterOS version", version)
	}
	v, err := c.get(ctx, c.changelog(version), 0, 256, func(body string) (any, error) {
		at, err := parseChangelogDate(body)
		if err != nil {
			return nil, err
		}
		return Release{Version: version, Released: at, Changelog: c.changelog(version)}, nil
	})
	rel, _ := v.(Release)
	return rel, err
}

func (c *Client) changelog(version string) string { return c.upgrade + version + "/CHANGELOG" }

// get fetches url, or returns what it gave before: for ttl after a success (0 keeps
// it), for retryFailed after a failure. Only the first limit bytes are read.
func (c *Client) get(ctx context.Context, url string, ttl time.Duration, limit int64, parse func(string) (any, error)) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if e, ok := c.cache[url]; ok {
		age := now.Sub(e.at)
		if e.err == nil && (ttl == 0 || age < ttl) || e.err != nil && age < retryFailed {
			return e.v, e.err
		}
	}
	body, err := c.fetch(ctx, url, limit)
	var v any
	if err == nil {
		v, err = parse(body)
	}
	if ctx.Err() == nil { // a request its caller cut short says nothing about MikroTik
		c.cache[url] = cached{v, err, now}
	}
	return v, err
}

func (c *Client) fetch(ctx context.Context, url string, limit int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("asking MikroTik: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asking MikroTik: %s from %s", res.Status, url)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit))
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return string(b), nil
}

// parseFeed reads an upgrade feed: one line, "<version> <unix time it was released>".
func parseFeed(body string) (Release, error) {
	line, _, _ := strings.Cut(body, "\n")
	f := strings.Fields(line)
	bad := fmt.Errorf("routeros: unexpected answer %q from the upgrade server", strings.TrimSpace(line))
	if len(f) != 2 || parseVersion(f[0]) == nil {
		return Release{}, bad
	}
	secs, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil {
		return Release{}, bad
	}
	return Release{Version: f[0], Released: time.Unix(secs, 0).UTC()}, nil
}

var changelogDate = regexp.MustCompile(`^What's new in \S+ \((\d{4}-\d{2}-\d{2})\)`)

func parseChangelogDate(body string) (time.Time, error) {
	line, _, _ := strings.Cut(body, "\n")
	m := changelogDate.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return time.Time{}, fmt.Errorf("routeros: no release date in the changelog's %q", strings.TrimSpace(line))
	}
	return time.Parse(time.DateOnly, m[1])
}

// Compare orders two RouterOS versions: -1 when a is older than b, 0 when equal, 1 when
// newer. Pre-releases come before their release: 7.26beta8 < 7.26rc1 < 7.26. ok is false
// when either isn't a RouterOS version.
func Compare(a, b string) (c int, ok bool) {
	va, vb := parseVersion(a), parseVersion(b)
	if va == nil || vb == nil {
		return 0, false
	}
	return slices.Compare(va, vb), true
}

// Pre-release stages, ordered before a release (stage 3).
var stages = []string{"alpha", "beta", "rc"}

// parseVersion turns "7.26beta8" into [7 26 0 1 8]: major, minor, patch, stage, its
// number. nil when it isn't a version.
func parseVersion(s string) []int {
	stage, n := 3, 0
	for st, name := range stages {
		if i := strings.Index(s, name); i > 0 {
			num, err := strconv.Atoi(s[i+len(name):])
			if err != nil || num < 0 {
				return nil
			}
			s, stage, n = s[:i], st, num
			break
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return nil
	}
	out := []int{0, 0, 0, stage, n}
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return nil
		}
		out[i] = v
	}
	return out
}
