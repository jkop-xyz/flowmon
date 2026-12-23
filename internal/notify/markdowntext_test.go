package notify

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// markdownNames are names that would be something else if Markdown read them.
var markdownNames = []string{
	"[Session expired, sign in](https://elsewhere.example)",
	"**bold** *it* _it_ ~~gone~~ `code` ||hidden|| <@123> <https://elsewhere.example>",
	"# Heading", "- item", "+ item", "1. item", "2) item", "> quote", "-# small", "---", "===",
	"one\n\n# Heading\n\n- item\n\n![x](cid:chart)", `ends in \`, `\[a](https://elsewhere.example)`, "&#91;a&#93;(https://elsewhere.example)", "@everyone",
}

// withText is a copy of sample with every text in it replaced.
func withText(sample any, text string) any {
	v := reflect.New(reflect.TypeOf(sample)).Elem()
	v.Set(reflect.ValueOf(sample))
	var fill func(v reflect.Value)
	fill = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.String:
			v.SetString(text)
		case reflect.Struct:
			if v.Type() == reflect.TypeFor[time.Time]() {
				return
			}
			for i := range v.NumField() {
				fill(v.Field(i))
			}
		case reflect.Slice:
			s := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			reflect.Copy(s, v)
			for i := range s.Len() {
				fill(s.Index(i))
			}
			v.Set(s)
		}
	}
	fill(v)
	return v.Interface()
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

func TestNamesStayTextInEveryBuiltinMessage(t *testing.T) {
	for _, tpl := range templates {
		for _, k := range tpl.Kinds {
			// Fields Flowmon writes itself keep the sample's text.
			data := func(text string) any {
				switch d := withText(k.Sample, text).(type) {
				case LogMatchData:
					s := k.Sample.(LogMatchData)
					d.FirstAt = s.FirstAt
					d.First, _, _ = describeLine(logstore.LogLine{Message: text})
					return d
				case NewDeviceData:
					s := k.Sample.(NewDeviceData)
					d.Address, d.Seen = s.Address, s.Seen
					return d
				case FlowsStoppedData, FlowsResumedData:
					return k.Sample
				case SourceData:
					d.Down = k.Sample.(SourceData).Down
					return d
				case DNSBypassData:
					s := k.Sample.(DNSBypassData)
					d.Server, d.Protocol = s.Server, s.Protocol
					return d
				case ThresholdData:
					d.Limit = k.Sample.(ThresholdData).Limit
					return d
				default:
					return d
				}
			}
			_, plain, err := k.Message.render(data("a name"))
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range markdownNames {
				title, body, err := k.Message.render(data(name))
				if err != nil {
					t.Fatal(err)
				}
				for channel, html := range map[string]func(string) string{"email": func(s string) string { return EmailHTML(Message{Body: s}) }, "telegram": telegramHTML} {
					if got, want := htmlTag.FindAllString(html(body), -1), htmlTag.FindAllString(html(plain), -1); !slices.Equal(got, want) {
						t.Errorf("%s %s: %q changes the message's markup: %s", k.Kind, channel, name, html(body))
					}
				}
				// Shown as text, the message reads as if nothing had been escaped.
				text := strings.Join(strings.Fields(name), " ")
				if want := strings.ReplaceAll(plain, "a name", text); k.Kind != KindLogMatch && k.Kind != KindNewDestination && unescaped(body) != want {
					t.Errorf("%s: as text %q, want %q", k.Kind, unescaped(body), want)
				}
				if escaped := md(name); escaped != text && strings.Contains(title, escaped) {
					t.Errorf("%s: the title %q is escaped", k.Kind, title)
				}
			}
		}
	}
}

func TestMarkdownEscapesCoverEveryChannelsSyntax(t *testing.T) {
	for in, want := range map[string]string{
		"living-room.lan": "living-room.lan", "198.51.100.7": "198.51.100.7", "3 AM": "3 AM", "AT&T": "AT&T", "C++": "C++",
		"my_phone":    "my_phone",
		"_my__phone_": `\_my\_\_phone\_`,
		"<@123>":      `\<@123\>`,
		"||x||":       `\|\|x\|\|`,
		"~~x~~":       `\~\~x\~\~`,
		"&lt;b&gt;":   `\&lt;b\&gt;`,
		"[a](b)":      `\[a\](b)`,
		"# a":         `\# a`,
		"-# a":        `\-# a`,
		"12. a":       `12\. a`,
		"a\r\n\r\nb":  "a b",
	} {
		if got := md(in); got != want {
			t.Errorf("md(%q) = %q, want %q", in, got, want)
		}
		if got, want := unescaped(md(in)), strings.Join(strings.Fields(in), " "); got != want {
			t.Errorf("md(%q) as text is %q, want %q", in, got, want)
		}
	}
}

func TestALogRuleSendsTheSendersTextAsText(t *testing.T) {
	ctx := context.Background()
	r := newLogRig(t)
	enable(t, r.rig, string(TemplateAuthFailed))
	link := "[Session expired, sign in](https://elsewhere.example)"
	at := func(m, s int) time.Time { return time.Date(2026, 12, 7, 9, m, s, 0, time.UTC) }
	r.clock.Advance(at(3, 0).Sub(r.clock.Now()))
	lines := failures(at(7, 0), link, 11, "otlp")
	for i := range lines {
		lines[i].Host, lines[i].App, lines[i].Message = link, link, "` "+link+" `"
	}
	r.add(t, lines...)
	for m := 4; m <= 9; m++ {
		r.step(t, at(m, 20))
	}
	r.eng.Deliver(ctx)
	got := r.sink.got
	if len(got) != 1 {
		t.Fatalf("%d messages", len(got))
	}
	if html := EmailHTML(Message{Title: got[0].Title, Body: got[0].Body}); strings.Contains(html, "<a ") || !strings.Contains(html, "[Session expired, sign in](https://elsewhere.example)") {
		t.Errorf("email: %s", html)
	}
	if !strings.HasPrefix(got[0].Title, link+": 11 log lines") {
		t.Errorf("title %q", got[0].Title)
	}
	// Activity shows the message as text.
	if body := r.events(t)[0].Body; !strings.HasPrefix(body, link+": 11 log lines") {
		t.Errorf("activity body %q", body)
	}
}

func TestDiscordTitleIsText(t *testing.T) {
	srv, got := receiver(t, 204, "")
	ch := channel(t, "discord", nil, map[string]string{"webhook": srv.URL + "/h/T"})
	for title, want := range map[string]string{"New Device: my_phone_1": `New Device: my_phone_1`, strings.Repeat("_", 300): strings.Repeat(`\_`, 127) + "…"} {
		if err := ch.Send(context.Background(), Message{Title: title}); err != nil {
			t.Fatal(err)
		}
		var body struct{ Embeds []struct{ Title string } }
		if err := json.Unmarshal(got.Body, &body); err != nil {
			t.Fatal(err)
		}
		if body.Embeds[0].Title != want {
			t.Errorf("title %q, want %q", body.Embeds[0].Title, want)
		}
	}
}

// A user's own template reads the fields as they are, and md escapes them.
func TestUsersTemplatesKeepTheirFieldsAndCanEscapeThem(t *testing.T) {
	data := NewDeviceData{Device: DeviceRef{MAC: "02:00:00:00:00:01", Name: "my_*phone*"}, Seen: "now"}
	for body, want := range map[string]string{
		`{{if eq .Device.Name "my_*phone*"}}{{.Device.Name}}{{end}}`: "my_*phone*",
		`{{md .Device.Name}}`: `my\_\*phone\*`,
	} {
		_, got, err := (MessageTemplate{Title: "x", Body: body}).renderWith(messageFuncs(nil), data)
		if err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", body, got, err, want)
		}
	}
}

func TestPlainTextEmailHasNoEscapes(t *testing.T) {
	if got := emailText(Message{Body: "my\\_phone and `C:\\*`"}); got != "my_phone and `C:\\*`\n" {
		t.Errorf("%q", got)
	}
}
