package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/config"
)

// The server logs appStoreConfig's error, and the admin command prints it.
func TestABrokenDatabaseURLIsReportedWithoutItsPassword(t *testing.T) {
	for _, pw := range []string{"qzjx%up-vkwp", "qzjx#vkwp", "qzjx/vkwp", "qzjx?vkwp", "7341#vkwp", "7341/vkwp", "qzjx vkwp"} {
		raw := "postgres://flowmon:" + pw + "@192.0.2.10:5432/lab"
		t.Setenv("FLOWMON_DATA_DIR", t.TempDir())
		t.Setenv("FLOWMON_DATABASE_URL", raw)
		var out, errOut bytes.Buffer
		if code := run([]string{"admin", "reset-password", "admin"}, strings.NewReader(""), &out, &errOut); code != 1 {
			t.Errorf("%s: exit %d", raw, code)
		}
		_, _, err := appStoreConfig(config.Config{DatabaseURL: raw})
		text := fmt.Sprint(out.String(), errOut.String(), err)
		for _, part := range []string{"qzjx", "vkwp", "7341"} {
			if strings.Contains(text, part) {
				t.Errorf("%s: %q has %q", raw, text, part)
			}
		}
		if !strings.Contains(text, "FLOWMON_DATABASE_URL: ") {
			t.Errorf("%q doesn't name the setting", text)
		}
	}
}
