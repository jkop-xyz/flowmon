package notify

import (
	"context"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
)

// A far end that refuses the token is diagnosed as rejected credentials, through each
// sender's own path, and the secret stays out of the raw text.
func TestRefusedTokenIsDiagnosedAsCredentials(t *testing.T) {
	srv, _ := receiver(t, 401, `{"error":"Unauthorized"}`)
	const secret = "SECRET-tok"
	telegram := channel(t, "telegram", map[string]string{"chatId": "1"}, map[string]string{"token": "123:" + secret}).(telegram)
	telegram.base = srv.URL
	for name, ch := range map[string]Channel{
		"ntfy":     channel(t, "ntfy", map[string]string{"server": srv.URL}, map[string]string{"topic": "t", "token": secret}),
		"gotify":   channel(t, "gotify", map[string]string{"server": srv.URL}, map[string]string{"token": secret}),
		"webhook":  channel(t, "webhook", map[string]string{"url": srv.URL + "/hook"}, map[string]string{"headers": "Authorization: Bearer " + secret}),
		"discord":  channel(t, "discord", nil, map[string]string{"webhook": srv.URL + "/api/webhooks/1/" + secret}),
		"telegram": telegram,
	} {
		err := ch.Send(context.Background(), Message{Title: "x"})
		if err == nil {
			t.Fatalf("%s: sent to a server that answers 401", name)
		}
		d := diagnosis.Classify(err)
		if d.Code != diagnosis.CredentialsRejected {
			t.Errorf("%s: code = %q, want credentials_rejected (%v)", name, d.Code, err)
		}
		if d.Raw != err.Error() {
			t.Errorf("%s: raw = %q, want the error's own text", name, d.Raw)
		}
	}
}

func TestRefusedEmailLoginIsDiagnosedAsCredentials(t *testing.T) {
	f := startFakeSMTP(t, &fakeSMTP{user: "me", pass: "right"})
	st := emailSettings(f, "none")
	st["username"] = "me"
	err := channel(t, "email", st, map[string]string{"password": "wrong"}).Send(context.Background(), Message{Title: "x", Body: "y"})
	if d := diagnosis.Classify(err); d.Code != diagnosis.CredentialsRejected {
		t.Errorf("code = %q, want credentials_rejected (%v)", d.Code, err)
	}
}

func TestClosedPortIsDiagnosedAsRefused(t *testing.T) {
	srv, _ := receiver(t, 200, ``)
	url := srv.URL
	srv.Close()
	err := channel(t, "gotify", map[string]string{"server": url}, map[string]string{"token": "APP-tok"}).Send(context.Background(), Message{Title: "x"})
	if d := diagnosis.Classify(err); d.Code != diagnosis.ConnectionRefused || d.Params["host"] != "127.0.0.1" {
		t.Errorf("diagnosis = %+v, want connection_refused to 127.0.0.1 (%v)", d, err)
	}
}

// A personal Channel's error says only that delivery failed, so its diagnosis can't say
// more: which port refused, or that a host timed out, would map places its owner can't
// reach.
func TestPersonalChannelDiagnosisSaysNoMore(t *testing.T) {
	srv, _ := receiver(t, 200, ``)
	url := srv.URL
	srv.Close()
	s, sec, err := kinds["gotify"].prepare(map[string]string{"server": url}, map[string]string{"token": "APP-tok"})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := kinds["gotify"].New(s, sec, Env{Client: NewClient(), UserAgent: "flowmon/test", Personal: true})
	if err != nil {
		t.Fatal(err)
	}
	err = ch.Send(context.Background(), Message{Title: "x"})
	if d := diagnosis.Classify(err); d.Code != diagnosis.Unknown || len(d.Params) > 0 {
		t.Errorf("diagnosis = %+v, want unknown with nothing more (%v)", d, err)
	}

	refused, _ := receiver(t, 401, `{"error":"Unauthorized"}`)
	s, sec, _ = kinds["gotify"].prepare(map[string]string{"server": refused.URL}, map[string]string{"token": "APP-tok"})
	ch, _ = kinds["gotify"].New(s, sec, Env{Client: NewClient(), UserAgent: "flowmon/test", Personal: true})
	err = ch.Send(context.Background(), Message{Title: "x"})
	if d := diagnosis.Classify(err); d.Code != diagnosis.CredentialsRejected {
		t.Errorf("diagnosis = %+v, want credentials_rejected (%v)", d, err)
	}
}
