// Package datasource runs Data Sources: configured integrations other than Exporters,
// such as an AdGuard Home instance (ADR 0005). A Kind is one integration type; a Source
// is one configured integration of a kind. There can be any number of Sources of a kind.
//
// Sources are stored in the Flow Store with their secret fields sealed by secret.key, so
// collection never depends on the App Store (ADR 0001). Sources given by environment
// variables are not stored and can't be changed in the UI.
package datasource

import (
	"context"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
)

// Kind is one integration type. Registering a Kind with the Manager is all it takes to
// configure, run and show Sources of it: the UI draws its form from Info().Fields.
type Kind interface {
	Info() KindInfo
	// Validate checks settings beyond what Fields say (required fields and types are
	// checked before). Its error is shown to the user as is.
	Validate(s Settings) error
	// Test connects once with s and says what it found, for the Sources page's "Test".
	Test(ctx context.Context, s Settings) (string, error)
	// Run collects for src until ctx ends, reporting each attempt through r. If it
	// returns before ctx ends, the Manager starts it again after RestartDelay.
	Run(ctx context.Context, src Source, r Reporter)
}

// Listener is a Kind whose Sources listen on ports of their own, such as Syslog. The
// Manager uses it to name the Source that holds a port another one can't bind.
type Listener interface {
	Listens(s Settings) []Port
}

// Port is one port a Source listens on.
type Port struct {
	// Proto is "udp" or "tcp".
	Proto string
	Port  int
}

// Category groups Kinds on the Sources page.
type Category string

// Categories, in the order the Sources page shows them.
const (
	// CategoryEnrichment kinds add context to Flows: DNS lookups, device health.
	CategoryEnrichment Category = "enrichment"
	// CategoryLogs kinds collect log lines.
	CategoryLogs Category = "logs"
)

// KindInfo describes a Kind.
type KindInfo struct {
	// Name identifies the kind in storage, environment variables and the API: "adguard".
	Name string `json:"name"`
	// Title is the kind's name for people: "AdGuard Home".
	Title string `json:"title"`
	// Category is the heading the Sources page lists the kind under.
	Category Category `json:"category"`
	// Description says what a Source of this kind collects, and what is kept for how long.
	Description string `json:"description"`
	// SuccessLabel names a Source's last success on its row: "Last line received". Empty
	// means "Last success".
	SuccessLabel string `json:"successLabel,omitempty"`
	// ReceivePath is set by kinds that senders push to: the path on Flowmon's own address
	// that the sender is given, such as "/otlp". The page shows it after the Public URL.
	ReceivePath string `json:"receivePath,omitempty"`
	// KeyInPath means the sender can't send a header, so the key is the last part of the
	// address it is given: ReceivePath + "/" + key. The page then shows the whole address
	// when it issues the key.
	KeyInPath bool `json:"keyInPath,omitempty"`
	// Push is set by kinds that senders push lines to and that report them through
	// Reporter.Received. The Manager adds a "quiet after" setting to such a kind and turns
	// its Source unhealthy when no line arrives for that long (see push.go).
	Push   bool    `json:"push,omitempty"`
	Fields []Field `json:"fields"`
}

// FieldType is how a setting is entered and checked.
type FieldType string

// Field types. Secret fields are sealed at rest and never sent back to the UI.
const (
	FieldText   FieldType = "text"
	FieldURL    FieldType = "url"
	FieldSecret FieldType = "secret"
	FieldBool   FieldType = "bool"
	// FieldSelect is one of Field.Options.
	FieldSelect FieldType = "select"
)

// Field is one setting of a Kind.
type Field struct {
	// Key names the setting in Settings, and in environment variables upper-cased:
	// key "skip_tls_verify" is FLOWMON_SOURCE_<ID>_SKIP_TLS_VERIFY.
	Key      string    `json:"key"`
	Label    string    `json:"label"`
	Help     string    `json:"help,omitempty"`
	Type     FieldType `json:"type"`
	Required bool      `json:"required,omitempty"`
	// Default fills an empty setting.
	Default string `json:"default,omitempty"`
	// Options are a FieldSelect's choices; "" may be one, meaning none.
	Options []string `json:"options,omitempty"`
	// Endpoint marks where or how the Kind connects, such as a URL or whether it checks
	// certificates. An edit that changes it has to enter the secret settings again, so
	// that stored ones aren't sent elsewhere.
	Endpoint bool `json:"endpoint,omitempty"`
	// Generated marks a secret that Flowmon makes: a key for the sender to use. Adding
	// the Source makes it and returns it once in Status.Generated; the user can't choose
	// or edit it, and rotating the Source makes a new one. A Kind with one has no secrets
	// that are entered: a Source that lost both couldn't be repaired (Manager.Rotate).
	Generated bool `json:"generated,omitempty"`
	// Used says whether a secret is used at all with these settings, as an SNMP community is
	// only with v2c; nil means it always is. A Source isn't held up for one that isn't.
	Used func(Settings) bool `json:"-"`
	// EnabledBy names the FieldBool, listed before it, that turns this field on, such as a
	// port's "Listen on UDP". The form draws the field beside that switch and disables it
	// while the switch is off.
	EnabledBy string `json:"enabledBy,omitempty"`
	// Docs is the section of Flowmon's docs that says more, as a path under docs/ such as
	// "logs.md#ports-and-docker". The form links it after Help.
	Docs string `json:"docs,omitempty"`
}

// Settings are a Source's settings by Field key. Booleans are "true" or "false".
type Settings map[string]string

// Bool reads a boolean setting.
func (s Settings) Bool(key string) bool { return s[key] == "true" }

// Source is one configured integration.
type Source struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Enabled  bool      `json:"enabled"`
	Settings Settings  `json:"settings"`
	Created  time.Time `json:"created"`
}

// Reporter is how a running Source reports its health.
type Reporter interface {
	// Succeeded records a successful attempt. detail says what it did: "312 new queries".
	Succeeded(detail string)
	// Failed records a failed attempt.
	Failed(err error)
	// Received records n lines that a sender pushed, for a Push kind. It reports success
	// and counts the lines of the last minute, and ends the unhealthy state of a Source
	// that had gone quiet. It never hides a failure reported through Failed: a Source stays
	// unhealthy for that cause until Succeeded says it is over.
	Received(n int)
	// Warn replaces the Source's warnings: problems that don't stop collection, such as
	// "nearly all queries come from the router". nil clears them.
	Warn(warnings []string)
}

// State is a Source's health in one word.
type State string

// States.
const (
	StateDisabled State = "disabled"
	// StateStarting is an enabled Source that hasn't reported yet.
	StateStarting State = "starting"
	StateOK       State = "ok"
	StateFailing  State = "failing"
)

// Health is how a Source is doing.
type Health struct {
	State State `json:"state"`
	// Since is when State began.
	Since       time.Time  `json:"since"`
	LastSuccess *time.Time `json:"lastSuccess,omitempty"`
	Detail      string     `json:"detail,omitempty"`
	LastError   *time.Time `json:"lastError,omitempty"`
	Error       string     `json:"error,omitempty"`
	// Diagnosis is Error classified, for the UI to word; set whenever Error is.
	Diagnosis *diagnosis.Diagnosis `json:"diagnosis,omitempty"`
	Warnings  []string             `json:"warnings,omitempty"`
}
