package routeros

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"
)

// Notice is one of MikroTik's security notices (mikrotik.com/supportsec).
type Notice struct {
	Title     string    `json:"title"`
	Link      string    `json:"link"`
	Published time.Time `json:"published"`
	// Summary is the notice's first paragraph as plain text.
	Summary string `json:"summary"`
}

// noticesLimit bounds the feed's size; it is about 70 kB with every notice since 2018.
const noticesLimit = 4 << 20

// Notices returns MikroTik's security notices, newest first.
func (c *Client) Notices(ctx context.Context) ([]Notice, error) {
	v, err := c.get(ctx, c.noticesURL, freshFor, noticesLimit, func(body string) (any, error) { return parseNotices(body) })
	ns, _ := v.([]Notice)
	return ns, err
}

func parseNotices(body string) ([]Notice, error) {
	var feed struct {
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			PubDate     string `xml:"pubDate"`
			Description string `xml:"description"`
		} `xml:"channel>item"`
	}
	if err := xml.Unmarshal([]byte(body), &feed); err != nil {
		return nil, fmt.Errorf("routeros: reading the security notices: %w", err)
	}
	out := make([]Notice, 0, len(feed.Items))
	for _, it := range feed.Items {
		at, err := time.Parse(time.RFC1123Z, strings.TrimSpace(it.PubDate))
		link := strings.TrimSpace(it.Link)
		if err != nil || it.Title == "" || !strings.HasPrefix(link, "https://") {
			continue
		}
		out = append(out, Notice{Title: strings.TrimSpace(it.Title), Link: link, Published: at.UTC(), Summary: summary(it.Description)})
	}
	if len(out) == 0 && len(feed.Items) > 0 {
		return nil, fmt.Errorf("routeros: none of the %d security notices could be read", len(feed.Items))
	}
	return out, nil
}

var (
	firstParagraph = regexp.MustCompile(`(?s)<p>(.*?)</p>`)
	tags           = regexp.MustCompile(`<[^>]*>`)
)

// summary is an HTML description's first paragraph, or its start, as plain text.
func summary(desc string) string {
	if m := firstParagraph.FindStringSubmatch(desc); m != nil {
		desc = m[1]
	}
	s := strings.Join(strings.Fields(html.UnescapeString(tags.ReplaceAllString(desc, ""))), " ")
	if r := []rune(s); len(r) > 300 {
		s = strings.TrimSpace(string(r[:300])) + "…"
	}
	return s
}
