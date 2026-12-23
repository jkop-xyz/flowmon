package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Discord limits: https://discord.com/developers/docs/resources/message#embed-object-embed-limits
const (
	discordMaxTitle       = 256
	discordMaxDescription = 4096
)

var discordSpec = KindSpec{
	Name: "Discord",
	Fields: []Field{
		{Key: "webhook", Label: "Webhook URL", Type: FieldSecret, Required: true, Placeholder: "https://discord.com/api/webhooks/…",
			Help: "In Discord: channel settings, Integrations, Webhooks, New Webhook, Copy Webhook URL. It contains a token, so it is stored sealed."},
	},
	Validate: func(_, secrets map[string]string) error {
		return validHTTPURL("webhook", "Webhook URL", secrets["webhook"])
	},
	New: func(_, secrets map[string]string, env Env) (Channel, error) {
		return discord{url: secrets["webhook"], env: env}, nil
	},
}

func validHTTPURL(key, label, v string) error {
	if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return invalid(key, "%s must be an address starting with http:// or https://", label)
	}
	return nil
}

type discord struct {
	url string
	env Env
}

// discordColor is the embed's left stripe.
func discordColor(p Priority) int {
	switch p {
	case Low:
		return 0x95a5a6
	case High:
		return 0xf39c12
	case Urgent:
		return 0xe74c3c
	default:
		return 0x3498db
	}
}

// cut shortens s to at most n runes, ending in "…" when it cut something.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func (d discord) Send(ctx context.Context, m Message) error {
	type embed struct {
		Title       string `json:"title,omitempty"`
		Description string `json:"description,omitempty"`
		URL         string `json:"url,omitempty"`
		Color       int    `json:"color"`
		Footer      struct {
			Text string `json:"text"`
		} `json:"footer"`
	}
	// The title is plain text, and Discord reads Markdown in it.
	e := embed{Title: mdCut(m.Title, discordMaxTitle), Description: cut(m.Body, discordMaxDescription), URL: m.Link, Color: discordColor(m.Priority)}
	e.Footer.Text = "Flowmon"
	body := struct {
		Embeds []embed `json:"embeds"`
		// An empty parse list stops a message from pinging @everyone or a role.
		AllowedMentions struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}{Embeds: []embed{e}}
	body.AllowedMentions.Parse = []string{}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	err = d.env.doRetrying(ctx, req, "discord", func(r reply) time.Duration {
		var v struct {
			RetryAfter float64 `json:"retry_after"`
		}
		_ = json.Unmarshal(r.body, &v)
		if v.RetryAfter <= 0 {
			return secondsHeader(r.header.Get("Retry-After"))
		}
		return time.Duration(v.RetryAfter * float64(time.Second))
	})
	return redact(err, d.url, lastSegment(d.url))
}

func secondsHeader(v string) time.Duration {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return 0
	}
	return time.Duration(f * float64(time.Second))
}

func lastSegment(u string) string {
	u, _, _ = strings.Cut(u, "?")
	return u[strings.LastIndex(u, "/")+1:]
}
