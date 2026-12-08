// Package storetest opens the Flow Store's state and its DuckDB Flow Data engine on one
// temporary file, for tests of packages that read or write both.
package storetest

import (
	"context"
	"time"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowdata/duckdb"
	"github.com/jkop-xyz/flowmon/internal/flowjoin"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/series"
)

type state = flowstore.Store

// Stores is the state and the Flow Data of one file. Methods of both are promoted, so a
// test uses it as the one store it needs.
type Stores struct {
	File *duckfile.File
	*state
	*flowjoin.Joined
	Cap flowdata.Cap
}

// Open opens or creates the file at path with small memory limits.
func Open(ctx context.Context, path string) (*Stores, error) {
	f, err := duckfile.Open(ctx, path, duckfile.Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		return nil, err
	}
	st, err := flowstore.New(ctx, f)
	if err != nil {
		f.Close()
		return nil, err
	}
	d, err := duckdb.New(ctx, f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Stores{File: f, state: st, Joined: &flowjoin.Joined{Store: d, State: st}}, nil
}

// State is the settings and state.
func (s *Stores) State() *flowstore.Store { return s.state }

// Data is the Flow Data.
func (s *Stores) Data() flowdata.Store { return s.Joined.Store }

// Close closes the file.
func (s *Stores) Close() error { return s.File.Close() }

// Write writes Flows and the addresses their Devices used, as ingest does.
func (s *Stores) Write(ctx context.Context, flows []flow.Flow) error {
	if err := s.Joined.Write(ctx, flows); err != nil {
		return err
	}
	return s.state.SaveDeviceAddresses(ctx, flows)
}

// WriteInterfaces writes interfaces as they are now and their samples, as the SNMP kind does.
func (s *Stores) WriteInterfaces(ctx context.Context, now time.Time, ifaces []series.Interface, samples []series.InterfaceSample) error {
	if err := s.state.SaveInterfaces(ctx, now, ifaces); err != nil {
		return err
	}
	return s.Joined.WriteInterfaceSamples(ctx, samples)
}

// WriteHealth writes a poll's readings and what it says about the device.
func (s *Stores) WriteHealth(ctx context.Context, h series.Health) (time.Time, error) {
	if err := s.Joined.WriteHealth(ctx, h); err != nil {
		return time.Time{}, err
	}
	return s.state.NoteHealth(ctx, h)
}

// Disk, Memory and Snapshot are the file's.
func (s *Stores) Disk(ctx context.Context) (duckfile.Disk, error)     { return s.File.Disk(ctx) }
func (s *Stores) Memory(ctx context.Context) (duckfile.Memory, error) { return s.File.Memory(ctx) }
func (s *Stores) Snapshot(ctx context.Context) (*duckfile.Snapshot, error) {
	return s.File.Snapshot(ctx)
}

// CapStatus says what the disk cap last did.
func (s *Stores) CapStatus() flowdata.CapStatus { return s.Cap.Status() }
