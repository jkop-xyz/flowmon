package clickhouse

import (
	"crypto/rand"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

func shortReads(t *testing.T) {
	old := chconn.ReadTimeout
	chconn.ReadTimeout = time.Second
	t.Cleanup(func() { chconn.ReadTimeout = old })
}

// Upkeep, exports and migrations may each have a statement that says nothing for longer than
// ReadTimeout. A page's read may not.
func TestLongStatementsOutliveTheReadTimeout(t *testing.T) {
	shortReads(t)
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	s := open(t, v)
	oldQuiet := compactQuiet
	compactQuiet = 0
	t.Cleanup(func() { compactQuiet = oldQuiet })
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	f := outbound(t0)
	f.Domain, f.LocalMAC = "example.com", flow.MAC{2, 0, 0, 0, 0, 1}
	if err := s.Write(ctx, []flow.Flow{f}); err != nil {
		t.Fatal(err)
	}
	discard := func([]flowdata.Row) error { return nil }
	name := func(netip.Addr, netip.Addr, time.Time) string { return "example.com" }
	unnamed := outbound(time.Now().Add(-time.Minute))
	late := t0.Add(48 * time.Hour)
	for _, c := range []struct {
		name, statement string
		call            func() error
	}{
		{"export of a day", "WHERE _partition_id", func() error { return s.ExportDay(ctx, flowdata.TableFlows, day, discard) }},
		{"export of a Set", "GROUP BY mac, dimension, value", func() error { return s.ExportSet(ctx, flowdata.SetFirstSeen, discard) }},
		{"count of a day", "SELECT count() FROM", func() error { _, err := s.CountDay(ctx, flowdata.TableRollupHour, day); return err }},
		{"sums of a day", "SELECT toFloat64(sum(", func() error { _, err := s.SumDay(ctx, flowdata.TableFlows, day); return err }},
		{"newest arrival", "max(received)", func() error { _, err := s.NewestReceived(ctx); return err }},
		{"merge", "OPTIMIZE TABLE", func() error { return s.Compact(ctx) }},
		{"Domain Rollups", "SELECT exporter, ifNull(local_host", func() error { _, err := s.BuildDomainRollups(ctx, t0.Add(30*time.Minute)); return err }},
		{"Domain Rollups again", "DELETE FROM", func() error { return s.RebuildDomainRollups(ctx, exp, day) }},
		{"names", "UPDATE domain", func() error {
			if err := s.Write(ctx, []flow.Flow{unnamed}); err != nil {
				return err
			}
			_, err := s.FillDomains(ctx, unnamed.End.Add(-time.Minute), name)
			return err
		}},
		{"replaced day", "REPLACE PARTITION", func() error {
			return s.ReplaceDay(ctx, flowdata.TableRollupHour, day, func(func([]flowdata.Row) error) error { return nil })
		}},
		{"Top Remote IPs before a drop", "WITH", func() error { _, err := s.DropDay(ctx, flowdata.TableFlows, day); return err }},
		{"drop", "DROP PARTITION", func() error { _, err := s.DropDay(ctx, flowdata.TableRollupMinute, day); return err }},
	} {
		t.Run(c.name, func(t *testing.T) {
			proxy.Slow(c.statement, 1200*time.Millisecond)
			defer proxy.Slow("", 0)
			began := time.Now()
			if err := c.call(); err != nil {
				t.Error(err)
			}
			if time.Since(began) < 1200*time.Millisecond {
				t.Errorf("no statement with %q was slow", c.statement)
			}
		})
	}
	t.Run("migration", func(t *testing.T) {
		if err := s.write.Exec(ctx, `DELETE FROM `+s.qual("flowdata_migrations")+` WHERE version = 3`); err != nil {
			t.Fatal(err)
		}
		s.Close()
		proxy.Slow("INSERT INTO "+s.qual(tblDNSNames), 1200*time.Millisecond)
		defer proxy.Slow("", 0)
		open(t, v)
	})
	t.Run("a page's read", func(t *testing.T) {
		s := open(t, v)
		proxy.Slow("SELECT", 5*time.Second)
		defer proxy.Slow("", 0)
		began := time.Now()
		if _, err := s.SNMPHours(ctx, exp, "ether1", t0, late); err == nil || time.Since(began) > 3*time.Second {
			t.Errorf("a page's read ended after %s: %v", time.Since(began), err)
		}
	})
}

// userWith is v with a user of its own that has settings.
func userWith(t *testing.T, v storeengine.Values, settings string) storeengine.Values {
	t.Helper()
	u := clickhousetest.NewUser(t, v, "test")
	conn := clickhousetest.Open(t, v)
	for _, q := range []string{
		`ALTER USER ` + u[chconn.User] + ` SETTINGS ` + settings,
		`GRANT CURRENT GRANTS ON *.* TO ` + u[chconn.User],
	} {
		if err := conn.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func smallExports(t *testing.T) {
	old := exportBatch
	exportBatch = 100
	t.Cleanup(func() { exportBatch = old })
}

// An export waits for as long as what it feeds is busy: past the client's time limit, and
// past the time the server gives a client that takes nothing.
func TestAnExportWaitsForItsConsumer(t *testing.T) {
	shortReads(t)
	smallExports(t)
	s := open(t, userWith(t, clickhousetest.NewDatabase(t), "send_timeout = 1, max_block_size = 100"))
	// More than the buffers on the way hold, so the server has to wait too.
	const flows, size = 6000, 10_000
	blob := make([]byte, flows*size)
	_, _ = rand.Read(blob)
	var fs []flow.Flow
	for i := range flows {
		f := outbound(t0)
		f.SrcPort, f.Fields = uint16(i), blob[i*size:(i+1)*size]
		fs = append(fs, f)
	}
	if err := s.Write(ctx, fs); err != nil {
		t.Fatal(err)
	}
	got := 0
	err := s.ExportDay(ctx, flowdata.TableFlows, day, func(b []flowdata.Row) error {
		if got == 0 {
			time.Sleep(4 * time.Second)
		}
		got += len(b)
		return nil
	})
	if err != nil || got != flows {
		t.Errorf("%d of %d rows, %v", got, flows, err)
	}
}
