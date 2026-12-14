package notify

import (
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Kind names a type of Channel.
type Kind string

// KindEmail is the SMTP Channel, the one kind a user can't add for themselves.
const KindEmail Kind = "email"

// FieldType says how the UI shows a setting and whether it is a secret.
type FieldType string

// The field types. A secret is stored sealed and never sent back to the browser.
const (
	FieldText   FieldType = "text"
	FieldURL    FieldType = "url"
	FieldSecret FieldType = "secret"
	FieldSelect FieldType = "select"
	// FieldNumber is a whole number, such as a port.
	FieldNumber FieldType = "number"
	// FieldList is several values, one per line or separated by commas, such as addresses.
	// It is stored as typed.
	FieldList FieldType = "list"
	// FieldDecimal is a number above zero that may have a fraction, such as 1.5.
	FieldDecimal FieldType = "decimal"
	// FieldDevice is the MAC address of a Device; the UI offers the known Devices by name.
	FieldDevice FieldType = "device"
	// FieldLogFilter is a filter of Log Lines, written as the log search API takes it:
	// "severity=error&host=mail". The UI offers the Logs page's controls for it.
	FieldLogFilter FieldType = "logfilter"
)

// Option is one choice of a select field.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Field is one setting of a kind. The UI renders its form from these.
type Field struct {
	Key         string    `json:"key"`
	Label       string    `json:"label"`
	Type        FieldType `json:"type"`
	Required    bool      `json:"required,omitempty"`
	Default     string    `json:"default,omitempty"`
	Options     []Option  `json:"options,omitempty"`
	Placeholder string    `json:"placeholder,omitempty"`
	Help        string    `json:"help,omitempty"`
	// Multiline asks for a text area.
	Multiline bool `json:"multiline,omitempty"`
	// When shows the field only while another one has one of some values, such as
	// "subject=device,host". Rule Templates use it; a hidden field is not required.
	When string `json:"when,omitempty"`
	// Endpoint marks where or how the Channel connects, such as a URL or whether it checks
	// certificates. An edit that changes it has to enter the secrets again, so that
	// stored ones aren't sent elsewhere.
	Endpoint bool `json:"endpoint,omitempty"`
}

// KindSpec is everything Flowmon knows about a kind of Channel.
type KindSpec struct {
	// Name is what the UI calls it, such as "ntfy".
	Name   string
	Fields []Field
	// Validate checks what the fields' own types can't: settings that depend on each
	// other. It runs after defaults are filled in and each field's type is checked.
	Validate func(settings, secrets map[string]string) error
	// New builds a Channel from validated settings.
	New func(settings, secrets map[string]string, env Env) (Channel, error)
}

// kinds is the registry. Adding a kind is one file and one line here.
var kinds = map[Kind]KindSpec{
	"ntfy":     ntfySpec,
	"webhook":  webhookSpec,
	"email":    emailSpec,
	"discord":  discordSpec,
	"telegram": telegramSpec,
	"gotify":   gotifySpec,
}

// KindInfo is a kind as the API describes it.
type KindInfo struct {
	Kind   Kind    `json:"kind"`
	Name   string  `json:"name"`
	Fields []Field `json:"fields"`
}

// Kinds describes the registered kinds, by name.
func Kinds() []KindInfo {
	out := make([]KindInfo, 0, len(kinds))
	for k, s := range kinds {
		out = append(out, KindInfo{Kind: k, Name: s.Name, Fields: s.Fields})
	}
	slices.SortFunc(out, func(a, b KindInfo) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// PersonalKinds describes the kinds a user can add as a personal Channel: every kind but
// email, which they reach through the SMTP Channel an admin chose.
func PersonalKinds() []KindInfo {
	return slices.DeleteFunc(Kinds(), func(k KindInfo) bool { return k.Kind == KindEmail })
}

// InvalidError is a setting the user has to correct.
type InvalidError struct {
	// Field is the key at fault, or "" for the Channel as a whole.
	Field string
	Msg   string
}

func (e *InvalidError) Error() string {
	if e.Field == "" {
		return e.Msg
	}
	return e.Field + ": " + e.Msg
}

func invalid(field, format string, args ...any) *InvalidError {
	return &InvalidError{Field: field, Msg: fmt.Sprintf(format, args...)}
}

// prepare trims the values, drops empty ones, fills in defaults and checks them against
// the kind's fields. The maps it returns are new.
func (s KindSpec) prepare(settings, secrets map[string]string) (map[string]string, map[string]string, error) {
	outSettings, outSecrets := map[string]string{}, map[string]string{}
	for _, f := range s.Fields {
		in, out := settings, outSettings
		if f.Type == FieldSecret {
			in, out = secrets, outSecrets
		}
		v := strings.TrimSpace(in[f.Key])
		if v == "" {
			v = f.Default
		}
		if v == "" {
			if f.Required {
				return nil, nil, invalid(f.Key, "%s is required", f.Label)
			}
			continue
		}
		switch f.Type {
		case FieldURL:
			if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, nil, invalid(f.Key, "%s must be an address starting with http:// or https://", f.Label)
			}
		case FieldNumber:
			if n, err := strconv.Atoi(v); err != nil || n < 0 {
				return nil, nil, invalid(f.Key, "%s must be a whole number", f.Label)
			}
		case FieldDecimal:
			if n, err := strconv.ParseFloat(v, 64); err != nil || n <= 0 || n > 1e15 {
				return nil, nil, invalid(f.Key, "%s must be a number above zero", f.Label)
			}
		case FieldDevice:
			hw, err := net.ParseMAC(v)
			if err != nil || len(hw) != 6 {
				return nil, nil, invalid(f.Key, "%s must be a MAC address such as 02:00:00:00:00:01", f.Label)
			}
			v = hw.String()
		case FieldSelect:
			if !slices.ContainsFunc(f.Options, func(o Option) bool { return o.Value == v }) {
				return nil, nil, invalid(f.Key, "%s is not one of the choices", f.Label)
			}
		}
		out[f.Key] = v
	}
	for _, in := range []map[string]string{settings, secrets} {
		for k := range in {
			if !slices.ContainsFunc(s.Fields, func(f Field) bool { return f.Key == k }) {
				return nil, nil, invalid(k, "%s has no setting %q", s.Name, k)
			}
		}
	}
	for k := range settings {
		if f := s.field(k); f.Type == FieldSecret {
			return nil, nil, invalid(k, "%s is a secret and goes in secrets", f.Label)
		}
	}
	for k := range secrets {
		if f := s.field(k); f.Type != FieldSecret {
			return nil, nil, invalid(k, "%s is not a secret and goes in settings", f.Label)
		}
	}
	if s.Validate != nil {
		if err := s.Validate(outSettings, outSecrets); err != nil {
			return nil, nil, err
		}
	}
	return outSettings, outSecrets, nil
}

// moved is the first Endpoint field whose value in settings differs from prev, nil when
// the Channel still connects where it did.
func (s KindSpec) moved(settings, prev map[string]string) *Field {
	norm := func(f Field, v string) string {
		if f.Type == FieldURL {
			return strings.TrimRight(v, "/")
		}
		return v
	}
	for _, f := range s.Fields {
		if f.Endpoint && norm(f, settings[f.Key]) != norm(f, prev[f.Key]) {
			return &f
		}
	}
	return nil
}

func (s KindSpec) field(key string) Field {
	for _, f := range s.Fields {
		if f.Key == key {
			return f
		}
	}
	return Field{}
}
