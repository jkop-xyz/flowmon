package notify

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"text/template"
	"time"
)

// TemplateID names a Rule Template.
type TemplateID string

// MessageTemplate is the title and body of a message, written in Go's text/template
// against the typed data of the Event kind it belongs to.
type MessageTemplate struct {
	Title string
	// Body is Markdown.
	Body string
}

// EventKind is one thing a Rule Template reports, such as "stopped" or "resumed".
type EventKind struct {
	Kind string
	// Label names it for people: "Flows stopped".
	Label string
	// Recovery marks an Event that clears a problem an earlier one reported. It is never
	// held back by a cooldown, and the Event after it is never held back either.
	Recovery bool
	Priority Priority
	// Tags are the message's short labels; ntfy shows known ones as emoji.
	Tags    []string
	Message MessageTemplate
	// Sample is a filled-in data value of the kind's type; tests render Message with it.
	Sample any
	// Link is the Flowmon path the message is about, such as "/devices/aa:bb:...", from
	// the Event's data. Nil for none.
	Link func(data any) string
}

// RuleTemplate is a kind of Rule defined in code: its parameters, the Events it
// reports, and their messages. Adding one is one value in the templates list; the
// pipeline that records, holds back and sends Events doesn't change.
type RuleTemplate struct {
	ID   TemplateID
	Name string
	// Sentence says in words what the Rule does, for the Rules tab.
	Sentence string
	Params   []Field
	Kinds    []EventKind
	// Batch holds an alert for BatchWindow, so Events of the same Rule and subject that
	// arrive meanwhile go out with it as one message.
	Batch bool
	// Builtin Rules are created on first start and can't be deleted.
	Builtin bool
	// Enabled is whether a built-in Rule starts on.
	Enabled bool
}

func (t RuleTemplate) kind(name string) (EventKind, bool) {
	for _, k := range t.Kinds {
		if k.Kind == name {
			return k, true
		}
	}
	return EventKind{}, false
}

// templates lists every Rule Template. Order is the order of the Rules tab.
var templates = []RuleTemplate{
	newDeviceTemplate,
	flowsStoppedTemplate,
	sourceUnhealthyTemplate,
	dnsBypassTemplate,
	newDestinationTemplate,
	newDomainTemplate,
	newInboundPortTemplate,
	trafficOverTemplate,
	trafficWithTemplate,
	sustainedTemplate,
	lineBusyTemplate,
}

// Templates returns the Rule Templates.
func Templates() []RuleTemplate { return slices.Clone(templates) }

func templateByID(id TemplateID) (RuleTemplate, bool) {
	for _, t := range templates {
		if t.ID == id {
			return t, true
		}
	}
	return RuleTemplate{}, false
}

// Batch and cooldown defaults.
const (
	// BatchWindow is how long an alert waits for others of its Rule and subject.
	BatchWindow = 10 * time.Minute
	// DefaultCooldown is how long a Rule stays quiet about a subject after it notified.
	DefaultCooldown = time.Hour
)

// render fills in a message template.
func (m MessageTemplate) render(data any) (title, body string, err error) {
	title, err = execute("title", m.Title, data)
	if err != nil {
		return "", "", err
	}
	body, err = execute("body", m.Body, data)
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(title), strings.TrimSpace(body), nil
}

func execute(name, text string, data any) (string, error) {
	t, err := template.New(name).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("message template %s: %w", name, err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return "", fmt.Errorf("message template %s: %w", name, err)
	}
	return b.String(), nil
}
