package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

var gotifySpec = KindSpec{
	Name: "Gotify",
	Fields: []Field{
		{Key: "server", Label: "Server", Type: FieldURL, Required: true, Endpoint: true, Placeholder: "https://gotify.example.net", Help: "Where your Gotify server is reached."},
		{Key: "token", Label: "App token", Type: FieldSecret, Required: true, Help: "From the server: Apps, Create Application, then its token."},
	},
	New: func(settings, secrets map[string]string, env Env) (Channel, error) {
		return gotify{server: strings.TrimRight(settings["server"], "/"), token: secrets["token"], env: env}, nil
	},
}

type gotify struct {
	server, token string
	env           Env
}

// gotifyPriority maps to Gotify's 0 to 10.
func gotifyPriority(p Priority) int {
	switch p {
	case Low:
		return 2
	case High:
		return 8
	case Urgent:
		return 10
	default:
		return 5
	}
}

func (g gotify) Send(ctx context.Context, m Message) error {
	extras := map[string]any{
		"client::display": map[string]string{"contentType": "text/markdown"},
	}
	if m.Link != "" {
		extras["client::notification"] = map[string]any{"click": map[string]string{"url": m.Link}}
	}
	b, err := json.Marshal(map[string]any{"title": m.Title, "message": m.Body, "priority": gotifyPriority(m.Priority), "extras": extras})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.server+"/message", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// The header keeps the token out of the URL, and so out of error messages.
	req.Header.Set("X-Gotify-Key", g.token)
	return redact(g.env.do(req, "gotify"), g.token)
}
