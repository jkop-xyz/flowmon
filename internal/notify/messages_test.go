package notify

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEditedTitleReachesTheNextMessageAndPreview(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	msgs := map[string]MessageOverride{KindNewDevice: {Title: "Hello {{.Device.Label}}"}}
	view, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Messages: &msgs})
	if err != nil {
		t.Fatal(err)
	}
	if got := view.Kinds[0].Override.Title; got != "Hello {{.Device.Label}}" || view.Kinds[0].Title == "" || len(view.Kinds[0].Placeholders) == 0 {
		t.Errorf("view = %+v", view.Kinds[0])
	}
	p, err := r.eng.PreviewMessage(ctx, string(TemplateNewDevice), MessagePreviewInput{Kind: KindNewDevice, Title: "Hi {{.Device.Label}}"})
	if err != nil || p.Title != "Hi Example 02:00:00:00:00:01" || p.Source != "sample" || p.Error != "" || !strings.Contains(p.Body, "appeared") {
		t.Errorf("preview = %+v, %v", p, err)
	}

	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateNewDevice), Kind: KindNewDevice, Subject: "aa", Data: NewDeviceData{Device: DeviceRef{MAC: "aa", Name: "Phone"}, Seen: "now"}}); err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
	eq(t, good.titles(), []string{"Hello Phone"})
	if !strings.Contains(good.got[0].Body, "Phone appeared") {
		t.Errorf("the body is the built-in one: %q", good.got[0].Body)
	}

	// The preview now uses the Rule's latest Event.
	p, _ = r.eng.PreviewMessage(ctx, string(TemplateNewDevice), MessagePreviewInput{Kind: KindNewDevice, Title: "{{.Device.Name}}"})
	if p.Source != "event" || p.Title != "Phone" {
		t.Errorf("preview = %+v", p)
	}

	// Reset to default.
	none := map[string]MessageOverride{}
	if _, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Messages: &none}); err != nil {
		t.Fatal(err)
	}
	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateNewDevice), Kind: KindNewDevice, Subject: "bb", Data: NewDeviceData{Device: DeviceRef{MAC: "bb", Name: "Tablet"}}}); err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
	eq(t, good.titles(), []string{"Hello Phone", "New Device: Tablet"})
}

func TestBadTemplateIsRefusedOnSaveWithItsLine(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "")
	for name, o := range map[string]MessageOverride{
		"syntax":      {Body: "line one\nline {{.Device.Label"},
		"field":       {Title: "{{.Nope}}"},
		"function":    {Title: "{{upper .Address}}"},
		"template":    {Body: `{{define "a"}}x{{end}}{{template "a"}}`},
		"range":       {Body: "{{range 1000000000}}{{end}}x"},
		"variable":    {Body: "{{$n := 1000000000}}{{range $n}}{{end}}x"},
		"range field": {Body: "{{range .Seen}}{{end}}x"},
		"printf":      {Body: `{{printf "%999999999d" 1}}`},
		"too long":    {Body: strings.Repeat("a", MaxBodySource+1)},
		"output":      {Title: strings.Repeat("{{.Seen}}", 100)},
		"call":        {Body: "{{call .Device.Label}}"},
	} {
		msgs := map[string]MessageOverride{KindNewDevice: o}
		_, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Messages: &msgs})
		var inv *InvalidError
		if !errors.As(err, &inv) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	msgs := map[string]MessageOverride{KindNewDevice: {Body: "line one\nline {{.Device.Label"}}
	_, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Messages: &msgs})
	if err == nil || !strings.Contains(err.Error(), "body:2") {
		t.Errorf("the error should say the line: %v", err)
	}
	msgs = map[string]MessageOverride{"nope": {Title: "x"}}
	if _, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Messages: &msgs}); err == nil {
		t.Error("an unknown kind was accepted")
	}
}

func TestTemplateThatFailsAtSendTimeFallsBackAndSaysSo(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	// Break it behind the API's back, as a renamed field could.
	rules, _ := r.store.NotificationRules(ctx)
	for _, ru := range rules {
		if ru.ID == string(TemplateFlowsStopped) {
			ru.Messages = `{"stopped":{"title":"{{.Gone}}","body":""}}`
			if err := r.store.UpdateNotificationRule(ctx, ru); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateFlowsStopped), Kind: KindFlowsStopped, Subject: CollectionSubject, Data: FlowsStoppedData{Quiet: "10 minutes"}}); err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
	eq(t, good.titles(), []string{"Flows stopped arriving"})
	evs := r.events(t)
	if len(evs) != 1 || !strings.Contains(evs[0].Note, "built-in message was used") || !strings.Contains(evs[0].Note, "Gone") {
		t.Errorf("note = %+v", evs)
	}
}

func TestHelpersAndLimits(t *testing.T) {
	f := messageFuncs(func(p string) string { return "https://flowmon.example" + p })
	m := MessageTemplate{Title: `{{bytes 1500000000}} {{rate 125000}} {{duration 3600}} {{link "/x"}}`,
		Body: `{{time "2026-12-07T09:30:00Z" "2006"}} {{printf "%.1f" 2.25}}`}
	title, body, err := m.renderWith(f, nil)
	if err != nil || title != "1.5 GB 1 Mbit/s 1 hour https://flowmon.example/x" || body != "2026 2.2" {
		t.Errorf("%q %q %v", title, body, err)
	}
	// A template that would run for long is refused or cut off.
	start := time.Now()
	_, _, err = MessageTemplate{Title: "x", Body: `{{range $i := $}}{{range $j := $}}{{range $k := $}}{{range $l := $}}{{end}}{{end}}{{end}}{{end}}`}.renderWith(f, make([]int, 2000))
	if err == nil || time.Since(start) > 3*time.Second {
		t.Errorf("err = %v after %s", err, time.Since(start))
	}
}

// A loop writes nothing, so only the data's type can keep it short: range is allowed over
// a list field, never over a number from the Event.
func TestRangeOnlyOverListFields(t *testing.T) {
	type data struct {
		Bytes int64
		Lines []string
		Peer  struct{ Ports []int }
	}
	for body, ok := range map[string]bool{
		"{{range .Lines}}{{.}}{{end}}":                      true,
		"{{range $i, $l := .Lines}}{{$i}}{{end}}":           true,
		"{{with .Peer}}{{range .Ports}}{{.}}{{end}}{{end}}": true,
		"{{range .Bytes}}{{end}}":                           false,
		"{{with .Lines}}{{range .}}{{end}}{{end}}":          true,
		"{{range $}}{{end}}":                                false,
		"{{range .Lines}}{{range .}}{{end}}{{end}}":         false,
	} {
		_, _, err := MessageTemplate{Title: "x", Body: body}.renderWith(messageFuncs(nil), data{Bytes: 1 << 40, Lines: []string{"a"}})
		// Refused before it runs, not cut off by the time limit.
		if (err == nil) != ok || (!ok && !strings.Contains(err.Error(), "range")) {
			t.Errorf("%s: err = %v", body, err)
		}
	}
	// A loop inside a loop multiplies what the outer one costs, so it's refused.
	rows := struct{ Rows [][]string }{Rows: [][]string{{"a"}}}
	_, _, err := MessageTemplate{Title: "x", Body: "{{range .Rows}}{{range .}}{{.}}{{end}}{{end}}"}.renderWith(messageFuncs(nil), rows)
	if err == nil || !strings.Contains(err.Error(), "inside another range") {
		t.Errorf("nested range: err = %v", err)
	}
	if _, _, err := (MessageTemplate{Title: "x", Body: "{{range .Rows}}{{len .}}{{end}}"}).renderWith(messageFuncs(nil), rows); err != nil {
		t.Errorf("one range: %v", err)
	}
}

// takeSlots holds n of the slots users' templates run in until the test ends or it
// returns them.
func takeSlots(t *testing.T, n int) (give func()) {
	for range n {
		executing <- struct{}{}
	}
	give = sync.OnceFunc(func() {
		for range n {
			<-executing
		}
	})
	t.Cleanup(give)
	return give
}

// Users' templates cut off by the time limit may run on, so at most two run at once: a
// third waits for a slot, and is given up when none comes free.
func TestUsersTemplatesRunTwoAtATime(t *testing.T) {
	give := takeSlots(t, 2)
	_, _, err := MessageTemplate{Title: "x", Body: "y"}.renderWith(messageFuncs(nil), nil)
	if err == nil || !strings.Contains(err.Error(), "still running") {
		t.Errorf("with both slots taken: err = %v", err)
	}
	give()
	if _, _, err := (MessageTemplate{Title: "x", Body: "y"}).renderWith(messageFuncs(nil), nil); err != nil {
		t.Errorf("with a slot free: %v", err)
	}
}

// Built-in messages never wait on users' templates: with every slot taken, a Rule whose
// own template can't run still sends its Event, in the built-in words.
func TestBuiltInMessagesDontWaitForUsersTemplates(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	msgs := map[string]MessageOverride{KindNewDevice: {Title: "Hello {{.Device.Label}}"}}
	if _, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Messages: &msgs}); err != nil {
		t.Fatal(err)
	}
	give := takeSlots(t, 2)
	err := r.eng.Emit(ctx, Event{Rule: string(TemplateNewDevice), Kind: KindNewDevice, Subject: "aa", Data: NewDeviceData{Device: DeviceRef{MAC: "aa", Name: "Phone"}, Seen: "now"}})
	give()
	if err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
	eq(t, good.titles(), []string{"New Device: Phone"})
	if evs := r.events(t); len(evs) != 1 || !strings.Contains(evs[0].Note, "still running") {
		t.Errorf("note = %+v", evs)
	}
}

// The wait for a slot doesn't come out of the time a template has to run.
func TestWaitingForASlotLeavesTheRunItsOwnTime(t *testing.T) {
	give := takeSlots(t, 2)
	const nap = 180 * time.Millisecond
	time.AfterFunc(nap, give)
	funcs := map[string]any{"nap": func() string { time.Sleep(nap); return "" }}
	if out, err := execute("body", "{{nap}}done", nil, funcs, maxBodyOutput); err != nil || out != "done" {
		t.Errorf("after waiting %s for a slot, a %s run: %q, %v", nap, nap, out, err)
	}
}

// What a template costs grows with the lists it goes through, so its ranges may go
// through maxRangeItems items in all, however long the Event's lists are.
func TestRangesGoThroughBoundedItems(t *testing.T) {
	type data struct{ A, B []int }
	for _, c := range []struct {
		body string
		a, b int
		ok   bool
	}{
		{"{{range .A}}{{end}}x", maxRangeItems, 0, true},
		{"{{range .A}}{{end}}x", maxRangeItems + 1, 0, false},
		{"{{range .A}}{{end}}{{range .B}}{{end}}x", maxRangeItems / 2, maxRangeItems / 2, true},
		{"{{range .A}}{{end}}{{range .B}}{{end}}x", maxRangeItems / 2, maxRangeItems/2 + 1, false},
		{"{{range $i, $v := .A}}{{end}}{{range .A}}{{else}}none{{end}}x", 0, 0, true},
	} {
		_, _, err := MessageTemplate{Title: "x", Body: c.body}.renderWith(messageFuncs(nil), data{A: make([]int, c.a), B: make([]int, c.b)})
		if (err == nil) != c.ok || (!c.ok && !strings.Contains(err.Error(), "items")) {
			t.Errorf("%s over %d and %d items: err = %v", c.body, c.a, c.b, err)
		}
	}
}

// Every placeholder of a kind is listed with an example, so the editor can show it.
func TestPlaceholdersCoverTheSample(t *testing.T) {
	var names []string
	for _, p := range placeholders(NewDeviceData{Device: DeviceRef{MAC: "02:00:00:00:00:01", Name: "Phone"}, Seen: "now"}) {
		names = append(names, p.Name)
	}
	for _, want := range []string{".Device.Name", ".Device.Label", ".Address", ".Seen"} {
		if !slices.Contains(names, want) {
			t.Errorf("%s missing from %v", want, names)
		}
	}
}

// Templates are untrusted: whatever they build in variables or through string functions
// stays within the limit on what they may write, even when none of it is written.
func TestTemplatesCantBuildBeyondTheOutputLimit(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "")
	// 20 doublings of 8 bytes is 8 MB: enough to tell, small enough to run unfixed.
	double := func(step string) string {
		return `{{$a := "abcdefgh"}}` + strings.Repeat(step, 20) + "x"
	}
	for name, body := range map[string]string{
		"reassigned": double(`{{$a = print $a $a}}`),
		"printf":     double(`{{$a = printf "%s%s" $a $a}}`),
		"println":    double(`{{$a = println $a $a}}`),
		"html":       `{{$a := "<<<<<<<<"}}` + strings.Repeat(`{{$a = html $a $a}}`, 10) + "x",
		"js":         `{{$a := "<<<<<<<<"}}` + strings.Repeat(`{{$a = js $a $a}}`, 8) + "x",
		"urlquery":   `{{$a := "<<<<<<<<"}}` + strings.Repeat(`{{$a = urlquery $a $a}}`, 10) + "x",
		// A layout writes more than itself, so time fed its own output grows each step.
		"time": `{{$a := "1"}}` + strings.Repeat(`{{$a = time "2026-12-15T12:59:59Z" $a}}`, 24) + "x",
		// link adds the Public URL each step: what it makes adds up even if it grows slowly.
		"link": `{{$a := "abcdefgh"}}` + strings.Repeat(`{{$a = link $a}}`, 150) + "x",
		"new names": func() string {
			s := `{{$a0 := "abcdefgh"}}`
			for i := 1; i <= 20; i++ {
				s += "{{$a" + strconv.Itoa(i) + " := print $a" + strconv.Itoa(i-1) + " $a" + strconv.Itoa(i-1) + "}}"
			}
			return s + "x"
		}(),
	} {
		msgs := map[string]MessageOverride{KindNewDevice: {Body: body}}
		_, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Messages: &msgs})
		var inv *InvalidError
		if !errors.As(err, &inv) || !strings.Contains(inv.Msg, "is too long") {
			t.Errorf("%s: err = %v", name, err)
		}
		p, err := r.eng.PreviewMessage(ctx, string(TemplateNewDevice), MessagePreviewInput{Kind: KindNewDevice, Body: body})
		if err != nil || !strings.Contains(p.Error, "is too long") {
			t.Errorf("%s preview: %+v, %v", name, p, err)
		}
	}
	// What a template usually does with them still works.
	msgs := map[string]MessageOverride{KindNewDevice: {Body: `{{printf "%-12s" .Device.Label}} {{html "<b>"}} {{print .Device.Name "!" | urlquery}}`}}
	if _, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Messages: &msgs}); err != nil {
		t.Errorf("an ordinary template: %v", err)
	}
}
