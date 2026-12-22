// Package storeengine is the registry of external storage engines (ADR 0010). An engine
// says what connecting to it takes and how to check a connection; Flowmon builds the
// settings form, stores the connection and tests it from that, so a new engine needs no
// code outside its own package and the one line that registers it.
//
// The embedded DuckDB is not in the registry: it needs no connection.
package storeengine

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
)

// FieldType says how the form shows a field and how its value is read.
type FieldType string

// Field types.
const (
	Text   FieldType = "text"
	Number FieldType = "number"
	Bool   FieldType = "bool"
)

// Field is one connection setting.
type Field struct {
	Key   string    `json:"key"`
	Label string    `json:"label"`
	Type  FieldType `json:"type"`
	// Secret fields are sealed at rest and never sent back to the browser.
	Secret   bool   `json:"secret,omitempty"`
	Required bool   `json:"required,omitempty"`
	Default  string `json:"default,omitempty"`
	Help     string `json:"help,omitempty"`
	// Min and Max bound a Number field; Max 0 means no upper bound.
	Min int `json:"min,omitempty"`
	Max int `json:"max,omitempty"`
	// Endpoint marks a setting that says where the connection goes or how it is
	// protected (host, port, TLS, user). A stored secret goes only to the endpoint it
	// was entered for, so changing one of these means typing the secret again.
	Endpoint bool `json:"-"`
	// Check, when set, rejects a value with a message for the person who typed it.
	Check func(value string) string `json:"-"`
}

// Values are the settings of one connection, by field key. Bool fields are "true" or
// "false".
type Values map[string]string

// Outcome is what Ping found.
type Outcome string

// Outcomes of a Ping.
const (
	OK          Outcome = "ok"
	Unreachable Outcome = "unreachable"
	// WrongLogin is a refused user name or password.
	WrongLogin Outcome = "wrong-login"
	// MissingRight is a user who can sign in but may not do something Flowmon needs.
	MissingRight Outcome = "missing-right"
	TooOld       Outcome = "too-old"
	Failed       Outcome = "failed"
)

// Result is a Ping's answer, with a Message in plain words for the person who pressed Test.
type Result struct {
	Outcome Outcome `json:"outcome"`
	Message string  `json:"message"`
	// Version is the server's version when it answered.
	Version string `json:"version,omitempty"`
	// Diagnosis is the error behind a failure, classified; absent when Message is all
	// there is, such as a server that is too old.
	Diagnosis *diagnosis.Diagnosis `json:"diagnosis,omitempty"`
}

// Engine describes one external storage engine.
type Engine struct {
	// Name is the short name /api/status reports, such as "clickhouse".
	Name string
	// Label is how the UI writes it, such as "ClickHouse".
	Label  string
	Fields []Field
	// Ping checks the server, the user's rights and the server's version, using
	// settings that Resolve accepted. It never panics and never returns an error: a
	// problem is a Result.
	Ping func(ctx context.Context, v Values) Result
}

// EnvPrefix is the start of this engine's environment variables: FLOWMON_CLICKHOUSE_
// for "clickhouse", then the field key in capitals.
func (e Engine) EnvPrefix() string { return "FLOWMON_" + strings.ToUpper(e.Name) + "_" }

// InvalidError is a setting the user can fix.
type InvalidError struct{ Field, Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// Resolve fills defaults, trims values and checks required fields and types. Settings
// the engine doesn't declare are dropped.
func (e Engine) Resolve(in Values) (Values, error) {
	out := make(Values, len(e.Fields))
	for _, f := range e.Fields {
		v := in[f.Key]
		if !f.Secret {
			v = strings.TrimSpace(v)
		}
		if v == "" {
			v = f.Default
		}
		if v == "" && f.Required {
			return nil, &InvalidError{f.Key, f.Label + " is required."}
		}
		switch {
		case v == "":
		case f.Type == Number:
			n, err := strconv.Atoi(v)
			if err != nil || strings.HasPrefix(v, "+") || n < f.Min || (f.Max > 0 && n > f.Max) {
				msg := f.Label + " must be a whole number"
				if f.Max > 0 {
					msg += fmt.Sprintf(" from %d to %d", f.Min, f.Max)
				}
				return nil, &InvalidError{f.Key, msg + "."}
			}
		case f.Type == Bool:
			b, err := strconv.ParseBool(v)
			if err != nil {
				return nil, &InvalidError{f.Key, f.Label + " must be true or false."}
			}
			v = strconv.FormatBool(b)
		}
		if f.Check != nil && v != "" {
			if msg := f.Check(v); msg != "" {
				return nil, &InvalidError{f.Key, msg}
			}
		}
		out[f.Key] = v
	}
	return out, nil
}

// Registry is the engines Flowmon can connect to.
type Registry struct{ engines []Engine }

// NewRegistry lists engines in the order the UI shows them.
func NewRegistry(engines ...Engine) *Registry { return &Registry{engines: engines} }

// Engines returns the registered engines.
func (r *Registry) Engines() []Engine { return r.engines }

// Engine finds an engine by name.
func (r *Registry) Engine(name string) (Engine, bool) {
	for _, e := range r.engines {
		if e.Name == name {
			return e, true
		}
	}
	return Engine{}, false
}

// Test resolves v and pings the engine.
func (r *Registry) Test(ctx context.Context, name string, v Values) (Result, error) {
	e, ok := r.Engine(name)
	if !ok {
		return Result{}, &InvalidError{"engine", fmt.Sprintf("Unknown engine %q.", name)}
	}
	rv, err := e.Resolve(v)
	if err != nil {
		return Result{}, err
	}
	return e.Ping(ctx, rv), nil
}
