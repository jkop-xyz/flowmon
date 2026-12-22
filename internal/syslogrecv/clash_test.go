package syslogrecv_test

import (
	"context"
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/ownlog/ownlogtest"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storetest"
	"github.com/jkop-xyz/flowmon/internal/syslogrecv"
)

type discard struct{}

func (discard) Append(string, []logstore.LogLine) error { return nil }

// Two Syslog Sources on one UDP port: the second can't bind it, and its diagnosis names
// the first, which holds it.
func TestPortClashNamesTheSourceThatHoldsThePort(t *testing.T) {
	dir := t.TempDir()
	store, err := storetest.Open(context.Background(), filepath.Join(dir, "flows.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	kind := syslogrecv.New(syslogrecv.Options{Sink: discard{}, DataDir: dir, Logger: ownlogtest.Logger(t)})
	m, err := datasource.New(datasource.Options{Store: store, Box: box, Kinds: []datasource.Kind{kind}, Logger: ownlogtest.Logger(t)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m.Start(ctx)

	pc, err := net.ListenPacket("udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(pc.LocalAddr().(*net.UDPAddr).Port)
	pc.Close()
	src := func(name string) datasource.Source {
		return datasource.Source{Kind: "syslog", Name: name, Enabled: true, Settings: datasource.Settings{
			syslogrecv.FieldAllow: "127.0.0.1", syslogrecv.FieldUDP: "true", syslogrecv.FieldUDPPort: port,
			syslogrecv.FieldTCP: "false"}}
	}
	first, err := m.Create(ctx, src("Network devices"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // the first binds the port as it starts
	second, err := m.Create(ctx, src("Old access point"))
	if err != nil {
		t.Fatal(err)
	}

	var h datasource.Health
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		st, _ := m.Get(second.ID)
		if h = st.Health; h.Diagnosis != nil {
			break
		}
	}
	d := h.Diagnosis
	if d == nil || d.Code != diagnosis.PortInUse {
		t.Fatalf("diagnosis = %+v, want port_in_use (error %q)", d, h.Error)
	}
	want := map[string]string{"port": port, "proto": "udp", "owner_source_id": first.ID, "owner_source_name": "Network devices",
		"owner_source_kind": "syslog", "owner_source_kind_title": "Syslog"}
	for k, v := range want {
		if d.Params[k] != v {
			t.Errorf("params[%s] = %q, want %q (all: %v)", k, d.Params[k], v, d.Params)
		}
	}
	if d.Raw != h.Error {
		t.Errorf("raw = %q, want the error %q", d.Raw, h.Error)
	}
	if st, _ := m.Get(first.ID); st.Health.Diagnosis != nil {
		t.Errorf("the first Source has a diagnosis too: %+v", st.Health.Diagnosis)
	}
}
