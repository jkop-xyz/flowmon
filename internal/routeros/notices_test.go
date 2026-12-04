package routeros

import (
	"context"
	"strings"
	"testing"
	"time"
)

// noticesFeed is shaped like MikroTik's: HTML descriptions, escaped, and one item a
// reader can't use (no date).
const noticesFeed = `<?xml version="1.0" encoding="utf-8" standalone="yes"?>
<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom">
  <channel>
    <title>MikroTik Security Notices</title>
    <item>
      <title>CVE-2026-00002</title>
      <link>https://mikrotik.com/supportsec/cve-2026-00002/</link>
      <pubDate>Tue, 03 Nov 2026 00:00:00 +0000</pubDate>
      <description>&lt;p&gt;A flaw in the &lt;code&gt;/snmp&lt;/code&gt; service &amp;ldquo;quoted&amp;rdquo;.&lt;/p&gt;&#xA;&lt;p&gt;&lt;strong&gt;Fix status:&lt;/strong&gt;&lt;/p&gt;</description>
    </item>
    <item>
      <title>Winbox vulnerability</title>
      <link>https://mikrotik.com/supportsec/winbox/</link>
      <pubDate>Thu, 12 Jul 2018 00:00:00 +0000</pubDate>
      <description>Plain text, no paragraphs.</description>
    </item>
    <item>
      <title>Undated</title>
      <link>https://mikrotik.com/supportsec/undated/</link>
      <description>&lt;p&gt;No date.&lt;/p&gt;</description>
    </item>
    <item>
      <title>Odd link</title>
      <link>javascript:alert(1)</link>
      <pubDate>Thu, 12 Jul 2018 00:00:00 +0000</pubDate>
    </item>
  </channel>
</rss>`

func TestNotices(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	c, m, _ := newTestClient(t, &now)
	ns, err := c.Notices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Notice{
		{Title: "CVE-2026-00002", Link: "https://mikrotik.com/supportsec/cve-2026-00002/", Published: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC),
			Summary: "A flaw in the /snmp service “quoted”."},
		{Title: "Winbox vulnerability", Link: "https://mikrotik.com/supportsec/winbox/", Published: time.Date(2018, 7, 12, 0, 0, 0, 0, time.UTC),
			Summary: "Plain text, no paragraphs."},
	}
	if len(ns) != len(want) {
		t.Fatalf("notices %+v", ns)
	}
	for i := range want {
		if ns[i] != want[i] {
			t.Errorf("notice %d = %+v, want %+v", i, ns[i], want[i])
		}
	}
	if _, err := c.Notices(context.Background()); err != nil || len(m.asked) != 1 {
		t.Errorf("not remembered: %v %v", m.asked, err)
	}
}

func TestParseNoticesBroken(t *testing.T) {
	if _, err := parseNotices("<html>maintenance</html"); err == nil {
		t.Error("not a feed")
	}
	if _, err := parseNotices(`<rss><channel><item><title>x</title></item></channel></rss>`); err == nil {
		t.Error("a feed none of whose notices can be read")
	}
	if ns, err := parseNotices(`<rss><channel></channel></rss>`); err != nil || len(ns) != 0 {
		t.Errorf("an empty feed: %v %v", ns, err)
	}
	if s := summary("<p>" + strings.Repeat("word ", 100) + "</p>"); len([]rune(s)) != 300 || !strings.HasSuffix(s, "…") {
		t.Errorf("long summary %q", s)
	}
}
