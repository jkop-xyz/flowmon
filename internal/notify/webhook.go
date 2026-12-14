package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

// SignatureHeader carries the HMAC-SHA256 of the request body when a signing secret is set.
const SignatureHeader = "X-Flowmon-Signature"

// WebhookVersion is the version of the JSON body; it changes only for breaking changes.
const WebhookVersion = 1

var webhookSpec = KindSpec{
	Name: "Webhook",
	Fields: []Field{
		{Key: "url", Label: "URL", Type: FieldURL, Required: true, Endpoint: true, Placeholder: "https://example.net/hooks/flowmon"},
		{Key: "headers", Label: "Extra headers", Type: FieldSecret, Multiline: true, Placeholder: "Authorization: Bearer …",
			Help: "One per line as Name: value, for a login the receiver wants. Stored sealed."},
		{Key: "signingSecret", Label: "Signing secret", Type: FieldSecret,
			Help: "When set, each request carries X-Flowmon-Signature, an HMAC-SHA256 of the body the receiver can check."},
	},
	Validate: func(_, secrets map[string]string) error {
		_, err := parseHeaders(secrets["headers"])
		return err
	},
	New: func(settings, secrets map[string]string, env Env) (Channel, error) {
		h, err := parseHeaders(secrets["headers"])
		if err != nil {
			return nil, err
		}
		return webhook{url: settings["url"], headers: h, signingSecret: secrets["signingSecret"], env: env}, nil
	},
}

var headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

type header struct{ name, value string }

// parseHeaders reads "Name: value" lines.
func parseHeaders(s string) ([]header, error) {
	var out []header
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		switch {
		case !ok || !headerName.MatchString(name) || value == "":
			return nil, invalid("headers", "each line must look like Name: value")
		case strings.EqualFold(name, SignatureHeader), strings.EqualFold(name, "Content-Length"), strings.EqualFold(name, "Host"):
			return nil, invalid("headers", "%s is set by Flowmon", name)
		}
		out = append(out, header{name, value})
	}
	return out, nil
}

type webhook struct {
	url           string
	headers       []header
	signingSecret string
	env           Env
}

// webhookBody is the JSON a webhook receives; docs/notifications.md describes it.
type webhookBody struct {
	Version  int             `json:"version"`
	Title    string          `json:"title"`
	Body     string          `json:"body"`
	Priority string          `json:"priority"`
	Link     string          `json:"link"`
	Tags     []string        `json:"tags"`
	Event    json.RawMessage `json:"event"`
}

func (w webhook) Send(ctx context.Context, m Message) error {
	tags := m.Tags
	if tags == nil {
		tags = []string{}
	}
	b, err := json.Marshal(webhookBody{WebhookVersion, m.Title, m.Body, m.Priority.String(), m.Link, tags, m.Event})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	for _, h := range w.headers {
		req.Header.Add(h.name, h.value)
	}
	req.Header.Set("Content-Type", "application/json")
	if w.signingSecret != "" {
		req.Header.Set(SignatureHeader, Sign(w.signingSecret, b))
	}
	return w.env.do(req, "webhook")
}

// Sign returns the X-Flowmon-Signature value for body: "sha256=" and the hex HMAC-SHA256.
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}
