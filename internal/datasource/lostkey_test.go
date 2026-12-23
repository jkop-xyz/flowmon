package datasource_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/journalupload"
	"github.com/jkop-xyz/flowmon/internal/otlplogs"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/snmp"
)

// loadManager is a Manager that read what is stored; nothing runs.
func (e *env) loadManager(t *testing.T, kinds ...datasource.Kind) *datasource.Manager {
	t.Helper()
	m, err := datasource.New(datasource.Options{Store: e.store, Box: e.box, Kinds: kinds})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m
}

// loseKey replaces secret.key, as a /data restored without it does.
func (e *env) loseKey(t *testing.T) {
	t.Helper()
	path := filepath.Join(e.dir, "secret.key")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	var err error
	if e.box, err = secret.LoadOrCreate(path); err != nil {
		t.Fatal(err)
	}
}

func invalidField(err error) string {
	var inv *datasource.InvalidError
	if errors.As(err, &inv) {
		return inv.Field
	}
	return ""
}

// A Source whose key Flowmon made is repaired with Rotate: it keeps its ID and settings, and
// is off until it is turned on.
func TestALostGeneratedKeyIsRotated(t *testing.T) {
	ctx := context.Background()
	for _, k := range []datasource.Kind{otlplogs.New(otlplogs.Options{}), journalupload.New(journalupload.Options{})} {
		t.Run(k.Info().Name, func(t *testing.T) {
			e := newEnv(t)
			made, err := e.loadManager(t, k).Create(ctx, datasource.Source{Kind: k.Info().Name, Name: "Mail", Enabled: true,
				Settings: datasource.Settings{datasource.QuietAfterKey: "2h"}})
			if err != nil {
				t.Fatal(err)
			}
			e.loseKey(t)

			m := e.loadManager(t, k)
			got, err := m.Get(made.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Enabled || got.Health.State != datasource.StateFailing || !strings.Contains(got.Health.Error, "Rotate the key") || strings.Contains(got.Health.Error, "Enter") {
				t.Errorf("enabled %v, health %+v; want it off and asking to rotate the key", got.Enabled, got.Health)
			}
			if d := got.Health.Diagnosis; d == nil || d.Code != diagnosis.SecretsUnreadable || d.Params["generated"] != "true" {
				t.Errorf("diagnosis %+v", d)
			}
			if got.Settings[datasource.QuietAfterKey] != "2h" || len(got.SecretsSet) != 0 {
				t.Errorf("settings %v, secrets set %v", got.Settings, got.SecretsSet)
			}
			if _, err := m.Update(ctx, made.ID, datasource.Source{Name: "Mail", Enabled: true, Settings: got.Settings}); invalidField(err) != "key" || !strings.Contains(err.Error(), "Rotate the key") {
				t.Errorf("turning it on without a key: %v", err)
			}

			rotated, err := m.Rotate(ctx, made.ID)
			if err != nil {
				t.Fatal(err)
			}
			if rotated.ID != made.ID || rotated.Generated["key"] == "" || rotated.Generated["key"] == made.Generated["key"] {
				t.Errorf("rotated %+v", rotated)
			}
			if rotated.Enabled || rotated.Health.State != datasource.StateDisabled || rotated.Health.Diagnosis != nil {
				t.Errorf("after rotating: enabled %v, health %+v; want it off with nothing wrong", rotated.Enabled, rotated.Health)
			}
			if rotated.Settings[datasource.QuietAfterKey] != "2h" {
				t.Errorf("rotating lost the settings: %v", rotated.Settings)
			}
			if on, err := m.Update(ctx, made.ID, datasource.Source{Name: "Mail", Enabled: true, Settings: rotated.Settings}); err != nil || !on.Enabled {
				t.Errorf("turning it on: %+v, %v", on, err)
			}
			if got, err := e.loadManager(t, k).Get(made.ID); err != nil || !got.Enabled || got.Health.State != datasource.StateStarting || !slices.Contains(got.SecretsSet, "key") {
				t.Errorf("after a restart: %+v, %v", got, err)
			}
		})
	}
}

// A Source with a password someone entered keeps its other settings, and can't be saved or
// tested as if it had none: the password has to be entered again, though it is optional.
func TestALostPasswordIsAskedForAgain(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	k := &fakeKind{}
	made, err := e.loadManager(t, k).Create(ctx, fakeSource)
	if err != nil {
		t.Fatal(err)
	}
	e.loseKey(t)

	m := e.loadManager(t, k)
	got, _ := m.Get(made.ID)
	if got.Settings["url"] != "https://dns.example" || got.Settings["user"] != "admin" || len(got.SecretsSet) != 0 {
		t.Errorf("settings %v, secrets set %v; want all but the password", got.Settings, got.SecretsSet)
	}
	if d := got.Health.Diagnosis; !strings.Contains(got.Health.Error, "Enter them again") || d == nil || d.Params["generated"] != "" {
		t.Errorf("health %+v", got.Health)
	}
	edit := datasource.Source{Name: "Home", Enabled: true, Settings: got.Settings}
	if _, err := m.Update(ctx, made.ID, edit); invalidField(err) != "password" {
		t.Errorf("saved without the password: %v", err)
	}
	if _, err := m.Test(ctx, made.ID, edit); invalidField(err) != "password" {
		t.Errorf("tested without the password: %v", err)
	}
	if _, err := m.Rotate(ctx, made.ID); err == nil {
		t.Error("rotated a Source that has no key")
	}
	if still, _ := m.Get(made.ID); still.Enabled || still.Health.State != datasource.StateFailing {
		t.Errorf("after the refused edits: %+v", still)
	}
	edit.Settings["password"] = "new"
	if saved, err := m.Update(ctx, made.ID, edit); err != nil || !saved.Enabled || len(saved.SecretsSet) != 1 {
		t.Fatalf("with the password: %+v, %v", saved, err)
	}
	edit.Settings["password"] = "" // the stored one from now on
	if _, err := m.Update(ctx, made.ID, edit); err != nil {
		t.Errorf("a later edit: %v", err)
	}
}

// An SNMP device that went from v2c to v3 still holds its community, which v3 doesn't use.
// Only what is used is asked for again, after secret.key was lost and for another address.
func TestASecretThatIsNotUsedIsNotAskedForAgain(t *testing.T) {
	ctx := context.Background()
	k := snmp.NewSourceKind(snmp.SourceOptions{})
	v2 := datasource.Settings{"address": "192.168.88.2", "version": "v2c", "community": "public"}
	v3 := datasource.Settings{"address": "192.168.88.2", "version": "v3", "user": "mon",
		"auth_protocol": "SHA", "auth_password": "auth-pass-1", "priv_protocol": "AES", "priv_password": "priv-pass-1"}
	with := func(s datasource.Settings, key, value string) datasource.Settings {
		s = maps.Clone(s)
		s[key] = value
		return s
	}
	for _, c := range []struct {
		name     string
		settings datasource.Settings
		asks     string
	}{
		{"v3 without its authentication password", with(v3, "auth_password", ""), "auth_password"},
		{"v3 without its privacy password", with(v3, "priv_password", ""), "priv_password"},
		{"v2c without its community", with(v2, "community", ""), "community"},
		{"v3 with both passwords", v3, ""},
		{"v3 without privacy", with(with(v3, "priv_protocol", ""), "priv_password", ""), ""},
		{"v2c with its community", v2, ""},
	} {
		for _, lost := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, key lost %v", c.name, lost), func(t *testing.T) {
				e := newEnv(t)
				m := e.loadManager(t, k)
				made, err := m.Create(ctx, datasource.Source{Kind: "snmp", Name: "Switch", Settings: v2})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := m.Update(ctx, made.ID, datasource.Source{Name: "Switch", Settings: v3}); err != nil {
					t.Fatal(err)
				}
				settings, why := c.settings, "secret.key changed"
				if lost {
					e.loseKey(t)
					m = e.loadManager(t, k)
				} else {
					settings, why = with(settings, "address", "192.168.88.3"), "Address changed"
				}
				saved, err := m.Update(ctx, made.ID, datasource.Source{Name: "Switch", Settings: settings})
				if c.asks == "" {
					if err != nil {
						t.Fatal(err)
					}
					for _, f := range k.Info().Fields {
						if f.Type == datasource.FieldSecret && slices.Contains(saved.SecretsSet, f.Key) != (settings[f.Key] != "") {
							t.Errorf("secrets set %v, want those that were entered", saved.SecretsSet)
						}
					}
				} else if invalidField(err) != c.asks || !strings.Contains(err.Error(), why) {
					t.Errorf("%v, want it to ask for %s", err, c.asks)
				}
			})
		}
	}
}
