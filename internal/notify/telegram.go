package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// telegramAPI is where bots are served. Only tests point a Channel elsewhere.
const telegramAPI = "https://api.telegram.org"

// telegramMaxText is the most visible characters of one message.
const telegramMaxText = 4096

var (
	telegramToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	telegramChat  = regexp.MustCompile(`^(-?[0-9]+|@[A-Za-z0-9_]{4,})$`)
)

var telegramSpec = KindSpec{
	Name: "Telegram",
	Fields: []Field{
		{Key: "token", Label: "Bot token", Type: FieldSecret, Required: true, Placeholder: "123456789:AA…", Help: "From @BotFather when you create the bot."},
		{Key: "chatId", Label: "Chat ID", Type: FieldText, Required: true, Placeholder: "123456789",
			Help: "Send your bot a message, then open https://api.telegram.org/bot<token>/getUpdates and copy the number after \"chat\":{\"id\":."},
	},
	Validate: func(settings, secrets map[string]string) error {
		if !telegramToken.MatchString(secrets["token"]) {
			return invalid("token", "a bot token looks like 123456789:AA…")
		}
		if !telegramChat.MatchString(settings["chatId"]) {
			return invalid("chatId", "a chat ID is a number such as 123456789 or -1001234567890, or @channelname")
		}
		return nil
	},
	New: func(settings, secrets map[string]string, env Env) (Channel, error) {
		return telegram{base: telegramAPI, token: secrets["token"], chat: settings["chatId"], env: env}, nil
	},
}

type telegram struct {
	base, token, chat string
	env               Env
}

// telegramTakesButton says whether a button may open link. Telegram refuses the whole
// message for one whose host has no dot and isn't IPv6, such as http://flowmon:8080.
func telegramTakesButton(link string) bool {
	u, err := url.Parse(link)
	return err == nil && strings.ContainsAny(u.Hostname(), ".:")
}

func (t telegram) Send(ctx context.Context, m Message) error {
	// A link that can't be a button is written under the message, for copying.
	written := ""
	if m.Link != "" && !telegramTakesButton(m.Link) {
		written = "\n\nOpen in Flowmon: " + m.Link
		if utf8.RuneCountInString(written) > telegramMaxText/2 {
			written = ""
		}
	}
	limit := telegramMaxText - utf8.RuneCountInString(written)
	title := cut(m.Title, limit-1)
	text := "<b>" + html.EscapeString(title) + "</b>"
	if room := limit - utf8.RuneCountInString(title) - 2; m.Body != "" && room > 0 {
		// Markup is never shorter than the text it makes, so cutting the Markdown keeps
		// the visible text within the limit.
		text += "\n\n" + telegramHTML(cut(strings.TrimSpace(m.Body), room))
	}
	text += html.EscapeString(written)
	type button struct {
		Text string `json:"text"`
		URL  string `json:"url"`
	}
	body := struct {
		ChatID              string `json:"chat_id"`
		Text                string `json:"text"`
		ParseMode           string `json:"parse_mode"`
		DisableNotification bool   `json:"disable_notification,omitempty"`
		LinkPreview         struct {
			Disabled bool `json:"is_disabled"`
		} `json:"link_preview_options"`
		ReplyMarkup *struct {
			Keyboard [][]button `json:"inline_keyboard"`
		} `json:"reply_markup,omitempty"`
	}{ChatID: t.chat, Text: text, ParseMode: "HTML", DisableNotification: m.Priority == Low}
	body.LinkPreview.Disabled = true
	if m.Link != "" && telegramTakesButton(m.Link) {
		body.ReplyMarkup = &struct {
			Keyboard [][]button `json:"inline_keyboard"`
		}{[][]button{{{"Open in Flowmon", m.Link}}}}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+t.token+"/sendMessage", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	err = t.env.doRetrying(ctx, req, "telegram", func(r reply) time.Duration {
		var v struct {
			Parameters struct {
				RetryAfter float64 `json:"retry_after"`
			} `json:"parameters"`
		}
		_ = json.Unmarshal(r.body, &v)
		if v.Parameters.RetryAfter <= 0 {
			return secondsHeader(r.header.Get("Retry-After"))
		}
		return time.Duration(v.Parameters.RetryAfter * float64(time.Second))
	})
	return redact(err, t.token)
}
