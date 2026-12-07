package settings

import (
	"context"
	"errors"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/config"
)

func TestPublicURL(t *testing.T) {
	ctx := context.Background()
	store := memStore{}
	m, err := Load(ctx, store, env())
	if err != nil {
		t.Fatal(err)
	}
	if m.Current().PublicURL != "" {
		t.Errorf("default Public URL = %q", m.Current().PublicURL)
	}
	for _, bad := range []string{"flowmon.lan", "ftp://flowmon.lan", "https://flowmon.lan/?a=b", "https://flowmon.lan/#x", "https://u:p@flowmon.lan", "/relative"} {
		if _, err := m.Update(ctx, Update{PublicURL: &bad}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: err = %v, want ErrInvalid", bad, err)
		}
	}
	good := " https://flowmon.lan:8443/app/ "
	if _, err := m.Update(ctx, Update{PublicURL: &good}); err != nil {
		t.Fatal(err)
	}
	if got := m.Current().PublicURL; got != "https://flowmon.lan:8443/app" {
		t.Errorf("Public URL = %q", got)
	}
	m2, err := Load(ctx, store, env())
	if err != nil || m2.Current().PublicURL != "https://flowmon.lan:8443/app" {
		t.Errorf("after reload: %q, %v", m2.Current().PublicURL, err)
	}
	empty := ""
	if _, err := m.Update(ctx, Update{PublicURL: &empty}); err != nil || m.Current().PublicURL != "" {
		t.Errorf("clearing: %q, %v", m.Current().PublicURL, err)
	}
}

func TestPublicURLFromEnvironmentIsLocked(t *testing.T) {
	ctx := context.Background()
	e, err := FromConfig(config.Config{PublicURL: "https://flowmon.example.net/", RetentionRaw: day, RetentionMinute: day, RetentionHour: day, RetentionDNS: day})
	if err != nil {
		t.Fatal(err)
	}
	m, err := Load(ctx, memStore{keyPublicURL: "https://stored.example.net"}, e)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Current().PublicURL; got != "https://flowmon.example.net" || !m.Locks().PublicURL {
		t.Errorf("Public URL = %q, locked = %v", got, m.Locks().PublicURL)
	}
	other := "https://other.example.net"
	if _, err := m.Update(ctx, Update{PublicURL: &other}); !errors.Is(err, ErrLocked) {
		t.Errorf("err = %v, want ErrLocked", err)
	}
	if _, err := FromConfig(config.Config{PublicURL: "nonsense"}); err == nil {
		t.Error("an invalid FLOWMON_PUBLIC_URL should be a configuration error")
	}
}
