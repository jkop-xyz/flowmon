package httpserver

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/classify"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/settings"
)

func TestPublicURLSetting(t *testing.T) {
	env := settings.Env{LocalNetworks: classify.DefaultLocalNetworks(), Retention: flowstore.DefaultRetention()}
	m, err := settings.Load(context.Background(), memSettings{}, env)
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{UI: builtUI, Settings: m})
	c := &client{t: t, h: h}
	if rec := get(t, h, "/api/settings"); !strings.Contains(rec.Body.String(), `"publicUrl":{"value":"","locked":false,"env":"FLOWMON_PUBLIC_URL"}`) {
		t.Errorf("settings: %s", rec.Body)
	}
	if rec := c.do("PUT", "/api/settings", `{"publicUrl":"flowmon.lan"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "absolute http or https") {
		t.Errorf("bad URL: %d %s", rec.Code, rec.Body)
	}
	if rec := c.do("PUT", "/api/settings", `{"publicUrl":"https://flowmon.lan/"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"value":"https://flowmon.lan"`) {
		t.Errorf("set: %d %s", rec.Code, rec.Body)
	}
	if rec := c.do("PUT", "/api/settings", `{"publicUrl":""}`); rec.Code != http.StatusOK || m.Current().PublicURL != "" {
		t.Errorf("clear: %d %s", rec.Code, rec.Body)
	}
}
