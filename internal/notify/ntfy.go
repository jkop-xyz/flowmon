package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
)

// ntfy publishes with JSON to the server's root, which carries any title and tags
// without header encoding. https://docs.ntfy.sh/publish/#publish-as-json
var ntfySpec = KindSpec{
	Name: "ntfy",
	Fields: []Field{
		{Key: "server", Label: "Server", Type: FieldURL, Required: true, Endpoint: true, Default: "https://ntfy.sh", Help: "Your own ntfy server, or ntfy.sh."},
		{Key: "topic", Label: "Topic", Type: FieldSecret, Required: true, Placeholder: "flowmon-home",
			Help: "Anyone who knows the topic of a public server can read it, so it is stored sealed. Pick a long one, or use an access token."},
		{Key: "token", Label: "Access token", Type: FieldSecret, Help: "For a topic that needs a login. Use this or a username and password."},
		{Key: "username", Label: "Username", Type: FieldText},
		{Key: "password", Label: "Password", Type: FieldSecret},
	},
	Validate: func(settings, secrets map[string]string) error {
		if !ntfyTopic.MatchString(secrets["topic"]) {
			return invalid("topic", "a topic is 1 to 64 letters, digits, - or _")
		}
		switch {
		case secrets["token"] != "" && (settings["username"] != "" || secrets["password"] != ""):
			return invalid("token", "use an access token or a username and password, not both")
		case settings["username"] != "" && secrets["password"] == "":
			return invalid("password", "a password is needed with a username")
		case settings["username"] == "" && secrets["password"] != "":
			return invalid("username", "a username is needed with a password")
		}
		return nil
	},
	New: func(settings, secrets map[string]string, env Env) (Channel, error) {
		return ntfy{settings: settings, secrets: secrets, env: env}, nil
	},
}

var ntfyTopic = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type ntfy struct {
	settings, secrets map[string]string
	env               Env
}

// ntfyPriority maps to ntfy's 1 (min) to 5 (max); Low is 2 and Urgent 5, so a message is
// never silent and never default-loud by accident.
func ntfyPriority(p Priority) int {
	switch p {
	case Low:
		return 2
	case High:
		return 4
	case Urgent:
		return 5
	default:
		return 3
	}
}

func (n ntfy) Send(ctx context.Context, m Message) error {
	body := struct {
		Topic    string   `json:"topic"`
		Title    string   `json:"title,omitempty"`
		Message  string   `json:"message"`
		Priority int      `json:"priority"`
		Tags     []string `json:"tags,omitempty"`
		Click    string   `json:"click,omitempty"`
		Markdown bool     `json:"markdown"`
	}{n.secrets["topic"], m.Title, m.Body, ntfyPriority(m.Priority), m.Tags, m.Link, true}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.settings["server"], bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if t := n.secrets["token"]; t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	} else if u := n.settings["username"]; u != "" {
		req.SetBasicAuth(u, n.secrets["password"])
	}
	return n.env.do(req, "ntfy")
}
