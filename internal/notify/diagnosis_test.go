package notify

import (
	"context"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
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

// The Activity keeps what a failure was when it happened: a delivery's error and a Data
// Source failing Event's error keep their diagnosis after a restart and after the Source
// is healthy again.
func TestStoredErrorsKeepTheirDiagnosis(t *testing.T) {
	ctx := context.Background()
	gone := newSink(t, 200)
	gone.srv.Close()
	dir := t.TempDir()
	r := newRig(t, dir, gone)
	failing := diagnosis.Diagnosis{Code: diagnosis.Timeout, Params: map[string]string{"host": "192.0.2.7"}, Raw: "dial tcp 192.0.2.7:80: i/o timeout"}
	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateSourceUnhealthy), Kind: KindSourceUnhealthy, Subject: "s1",
		Data: SourceData{Name: "Home", Kind: "AdGuard Home", KindID: "adguard", Error: failing.Raw}, Diagnosis: &failing}); err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
	r.store.Close()

	r = newRig(t, dir)
	evs := r.events(t)
	if len(evs) != 1 || len(evs[0].Deliveries) != 1 {
		t.Fatalf("events = %+v", evs)
	}
	if d := evs[0].Diagnosis; d == nil || d.Code != diagnosis.Timeout || d.Params["host"] != "192.0.2.7" || d.Raw != failing.Raw {
		t.Errorf("event diagnosis = %+v, want the timeout it was born with", d)
	}
	dv := evs[0].Deliveries[0]
	if d := dv.Diagnosis; d == nil || d.Code != diagnosis.ConnectionRefused || d.Params["host"] != "127.0.0.1" || d.Raw != dv.Error {
		t.Errorf("delivery diagnosis = %+v, want connection_refused with the error's text (%q)", d, dv.Error)
	}
}

// Rows logged before diagnoses were kept have only their text, and read as it says.
func TestOldRowsAreClassifiedFromTheirText(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	ch := r.channelIDs()[0]
	if err := r.store.AddNotificationEvent(ctx, flowstore.NotificationEvent{ID: "old", At: r.clock.Now(), Rule: string(TemplateSourceUnhealthy),
		Kind: KindSourceUnhealthy, Subject: "s1", Title: "t", Body: "b", Payload: `{"Error":"refused"}`},
		[]flowstore.NotificationDelivery{{Event: "old", Channel: ch, State: flowstore.DeliveryFailed, Attempts: 4, Error: "sink says no", Batch: "old"}}); err != nil {
		t.Fatal(err)
	}
	evs := r.events(t)
	if evs[0].Diagnosis != nil {
		t.Errorf("event diagnosis = %+v, want none", evs[0].Diagnosis)
	}
	if d := evs[0].Deliveries[0].Diagnosis; d == nil || d.Code != diagnosis.Unknown || d.Raw != "sink says no" {
		t.Errorf("delivery diagnosis = %+v, want unknown with its text", d)
	}
}
