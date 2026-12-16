package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/exporters"
	"github.com/jkop-xyz/flowmon/internal/interfaces"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

// A role can be set on an Interface before it has a name, and it moves onto the name when
// one is given.
func TestRoleOnAnUnnamedInterface(t *testing.T) {
	ctx := context.Background()
	store, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, _ := exporters.Load(ctx, exporters.Options{Persister: store})
	ifs, _ := interfaces.Load(ctx, store)
	router := netip.MustParseAddr("192.168.88.1")
	_, _ = reg.Approve(ctx, router, exporters.Counting{}, exporters.ByAddress, "MikroTik", "admin")
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	c := &client{t: t, h: New(Options{UI: builtUI, Exporters: reg, Now: func() time.Time { return now },
		Interfaces: &InterfaceOptions{Registry: ifs, Stats: fakeStats{}, Changes: store, RawRetention: func() time.Duration { return 7 * 24 * time.Hour }}})}

	w := c.do("PUT", "/api/exporters/192.168.88.1/classification", `{"classificationMode":"interface","indexRoles":{"1":"wan","2":"lan"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("classification: %d %s", w.Code, w.Body.String())
	}
	var res InterfacesResponse
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.Interfaces[0].Name != "" || res.Interfaces[0].Role != interfaces.RoleWAN || res.Interfaces[1].Role != interfaces.RoleLAN {
		t.Fatalf("roles on unnamed interfaces: %+v", res.Interfaces)
	}
	if w := c.do("PUT", "/api/exporters/192.168.88.1/interfaces/1", `{"name":"ether1-WAN"}`); w.Code != http.StatusOK {
		t.Fatalf("name: %d %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(c.do("GET", "/api/exporters/192.168.88.1/interfaces", "").Body.Bytes(), &res)
	if res.Interfaces[0].Name != "ether1-WAN" || res.Interfaces[0].Role != interfaces.RoleWAN {
		t.Errorf("the role stays after naming: %+v", res.Interfaces[0])
	}
	if got := ifs.Roles(router); got["ether1-WAN"] != interfaces.RoleWAN {
		t.Errorf("the role moved onto the name: %+v", got)
	}
	if w := c.do("PUT", "/api/exporters/192.168.88.1/classification", `{"classificationMode":"interface","indexRoles":{"1":"dmz"}}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad role: %d", w.Code)
	}
}
