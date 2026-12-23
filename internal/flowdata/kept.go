package flowdata

import (
	"bufio"
	"compress/flate"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// How much is kept for the new engine while a day is copied.
var (
	// maxKept is how many rows are kept in memory. What comes after them goes to a file.
	maxKept = 300_000
	// maxSpill is how big that file may get.
	maxSpill int64 = 4 << 30
	// minFree is how much of its disk the file leaves free, for the store that may be on it.
	minFree int64 = 1 << 30
)

// ErrCopyBuffer means more was written while a day was copied than can be kept for the new
// engine, so the copy is repeated.
var ErrCopyBuffer = errors.New("flowdata: more was written while the day was copied than there is room to keep")

// op is one write, as it can be made again on another engine. One field is set.
type op struct {
	Flows   []flow.Flow
	DNS     []DNSQuery
	Samples []series.InterfaceSample
	Health  *series.Health
	SNMP    *snmpDelta
	Seen    []Seen
}

// snmpDelta is what AddSNMPDelta is called with.
type snmpDelta struct {
	Exporter netip.Addr
	IfName   string
	Delta    SNMPHour
}

func (o op) apply(ctx context.Context, s Store) error {
	switch {
	case o.Flows != nil:
		return s.Write(ctx, o.Flows)
	case o.DNS != nil:
		return s.WriteDNS(ctx, o.DNS)
	case o.Samples != nil:
		return s.WriteInterfaceSamples(ctx, o.Samples)
	case o.Health != nil:
		return s.WriteHealth(ctx, *o.Health)
	case o.SNMP != nil:
		return s.AddSNMPDelta(ctx, o.SNMP.Exporter, o.SNMP.IfName, o.SNMP.Delta)
	case o.Seen != nil:
		return s.RecordSeen(ctx, o.Seen)
	}
	return nil
}

// own is o with nothing in it that belongs to the caller, whose buffers are reused when the
// call returns.
func (o op) own() op {
	o.Flows, o.DNS, o.Samples, o.Seen = slices.Clone(o.Flows), slices.Clone(o.DNS), slices.Clone(o.Samples), slices.Clone(o.Seen)
	return o
}

func (o op) rows() int {
	n := len(o.Flows) + len(o.DNS) + len(o.Samples) + len(o.Seen)
	if o.Health != nil {
		n += len(o.Health.Metrics) + 1
	}
	if o.SNMP != nil {
		n++
	}
	return n
}

// days are the days o's rows go to.
func (o op) days() []time.Time {
	out := flowDays(o.Flows)
	for i := range o.DNS {
		out = append(out, o.DNS[i].Time)
	}
	for i := range o.Samples {
		out = append(out, o.Samples[i].At)
	}
	if o.Health != nil {
		out = append(out, o.Health.At)
	}
	if o.SNMP != nil {
		out = append(out, o.SNMP.Delta.Hour)
	}
	if len(o.Seen) > 0 {
		out = append(out, SetsDay)
	}
	return out
}

// kept are writes in the order they were made: the first in memory, the rest in a file in
// dir. A copy of a busy day takes long enough for millions of Flows to arrive.
type kept struct {
	dir   string
	ops   []op
	rows  int
	spill *spill
}

// add keeps o. After an error nothing more may be added.
func (k *kept) add(o op) error {
	k.rows += o.rows()
	if k.spill == nil {
		if k.rows <= maxKept {
			k.ops = append(k.ops, o)
			return nil
		}
		s, err := newSpill(k.dir)
		if err != nil {
			return err
		}
		k.spill = s
	}
	return k.spill.add(o)
}

// each calls fn with every write kept, in order, and frees them.
func (k *kept) each(fn func(op) error) error {
	defer k.close()
	for _, o := range k.ops {
		if err := fn(o); err != nil {
			return err
		}
	}
	if k.spill == nil {
		return nil
	}
	return k.spill.each(fn)
}

func (k *kept) close() {
	if k.spill != nil {
		_ = k.spill.f.Close()
	}
	k.ops, k.spill = nil, nil
}

// spill is a file of writes. It has no name, so it is gone once it is closed, or Flowmon ends.
type spill struct {
	f    *os.File
	size int64
	n    int
	buf  *bufio.Writer
	zip  *flate.Writer
	enc  *gob.Encoder
}

func newSpill(dir string) (*spill, error) {
	f, err := os.CreateTemp(dir, "flowmon-move-*")
	if err != nil {
		return nil, fmt.Errorf("keeping what arrives while the day is copied: %w", err)
	}
	if err := os.Remove(f.Name()); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("keeping what arrives while the day is copied: %w", err)
	}
	s := &spill{f: f}
	s.buf = bufio.NewWriterSize(s, 64<<10)
	s.zip, _ = flate.NewWriter(s.buf, flate.BestSpeed) // fails only for an unknown level
	s.enc = gob.NewEncoder(s.zip)
	return s, nil
}

// Write is where the encoded, compressed writes go.
func (s *spill) Write(p []byte) (int, error) {
	if s.size+int64(len(p)) > maxSpill || diskFree(s.f) < minFree {
		return 0, ErrCopyBuffer
	}
	n, err := s.f.Write(p)
	s.size += int64(n)
	return n, err
}

func (s *spill) add(o op) error {
	if err := s.enc.Encode(o); err != nil {
		return fmt.Errorf("keeping what arrives while the day is copied: %w", err)
	}
	s.n++
	return nil
}

func (s *spill) each(fn func(op) error) error {
	err := s.zip.Close()
	if err == nil {
		err = s.buf.Flush()
	}
	if err == nil {
		_, err = s.f.Seek(0, io.SeekStart)
	}
	if err != nil {
		return fmt.Errorf("keeping what arrives while the day is copied: %w", err)
	}
	dec := gob.NewDecoder(flate.NewReader(bufio.NewReaderSize(s.f, 64<<10)))
	for range s.n {
		var o op
		if err := dec.Decode(&o); err != nil {
			return fmt.Errorf("reading what arrived while the day was copied: %w", err)
		}
		if err := fn(o); err != nil {
			return err
		}
	}
	return nil
}
