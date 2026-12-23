// Package otlplogs receives logs over OTLP/HTTP as a Data Source kind (ADR 0008): Stalwart
// and any app with an OpenTelemetry exporter post to Flowmon's HTTP port, with a key
// that belongs to one Data Source. The receiver is a boundary: it checks the key, parses
// protobuf or JSON, maps records to Log Lines and hands the batch to the Log Store's queue.
package otlplogs

import (
	"log/slog"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logreceive"
)

// Options configure the kind.
type Options struct {
	// Sink takes the Log Lines, normally the Log Store's queue.
	Sink Sink
	// MaxBody limits a request's bytes on the wire; MaxDecoded once decompressed. 0 uses
	// DefaultMaxBody and DefaultMaxDecoded.
	MaxBody, MaxDecoded int64
	Logger              *slog.Logger
	Now                 func() time.Time
}

// Kind is the OTLP logs Data Source kind. Its Sources are keys the receiver accepts
// while enabled (see logreceive).
type Kind struct {
	*logreceive.Receivers
	opts Options
}

// New returns the kind.
func New(opts Options) *Kind {
	if opts.MaxBody <= 0 {
		opts.MaxBody = DefaultMaxBody
	}
	if opts.MaxDecoded <= 0 {
		opts.MaxDecoded = DefaultMaxDecoded
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Kind{Receivers: logreceive.New(opts.Now), opts: opts}
}

// KeyField is the setting that holds a Source's key.
const KeyField = logreceive.KeyField

// Info describes the kind.
func (k *Kind) Info() datasource.KindInfo {
	return datasource.KindInfo{
		Name:         "otlp",
		Title:        "OTLP logs",
		Category:     datasource.CategoryLogs,
		Push:         true,
		SuccessLabel: "Last line received",
		ReceivePath:  "/otlp",
		Description: "Receives logs over OTLP/HTTP, from Stalwart or any app with an OpenTelemetry exporter. " +
			"The sender posts to the address below plus /v1/logs, with the key as a Bearer token. " +
			"Log lines are kept for the log retention under Settings › Retention (30 days unless changed), apart from Flows. " +
			"Logs can hold personal data, so only Admins and Operators read them.",
		Fields: []datasource.Field{
			{Key: KeyField, Label: "Key", Type: datasource.FieldSecret, Required: true, Generated: true,
				Help: "Flowmon makes it and shows it once. Rotate it to replace it; senders then need the new one."},
			{Key: logreceive.HostField, Label: "Host", Type: datasource.FieldText,
				Help: "Optional. The host of lines that don't name one. Stalwart, for one, sends no host.name."},
		},
	}
}
