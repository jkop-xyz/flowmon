package config

import (
	"log/slog"
	"os"
	"testing"
	"time"
)

func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestDefaults(t *testing.T) {
	cfg, err := fromLookup(lookupFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != DefaultHTTPAddr || cfg.DataDir != DefaultDataDir {
		t.Errorf("got addr %q, data dir %q", cfg.HTTPAddr, cfg.DataDir)
	}
	if cfg.LogLevel != slog.LevelInfo || cfg.LogFormat != "text" {
		t.Errorf("got level %v, format %q", cfg.LogLevel, cfg.LogFormat)
	}
	if len(cfg.FlowUDPAddrs) != 2 || cfg.FlowUDPAddrs[0] != ":2055" || cfg.FlowUDPAddrs[1] != ":4739" {
		t.Errorf("flow addrs %v", cfg.FlowUDPAddrs)
	}
	if cfg.DebugCapture != "" || cfg.DebugCaptureMaxBytes != 64<<20 || cfg.DebugCaptureMaxDuration != time.Hour || cfg.DebugCaptureFiles != 3 {
		t.Errorf("debug capture defaults %+v", cfg)
	}
	if cfg.MaxExporters != 64 {
		t.Errorf("max exporters %d", cfg.MaxExporters)
	}
	if cfg.GeoIPDir != "/data/geoip" || !cfg.GeoIPDownload || cfg.MaxMindAccountID != "" {
		t.Errorf("geoip dir %q, download %v, maxmind %q", cfg.GeoIPDir, cfg.GeoIPDownload, cfg.MaxMindAccountID)
	}
	if cfg.RetentionRaw != 7*24*time.Hour || cfg.RetentionMinute != 90*24*time.Hour || cfg.RetentionHour != 730*24*time.Hour || cfg.WatermarkOverride != 0 {
		t.Errorf("retention %v %v %v, watermark %v", cfg.RetentionRaw, cfg.RetentionMinute, cfg.RetentionHour, cfg.WatermarkOverride)
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"7d": 7 * 24 * time.Hour, "36h": 36 * time.Hour, "90m": 90 * time.Minute} {
		if got, err := ParseDuration(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	if _, err := ParseDuration("xd"); err == nil {
		t.Error("expected an error")
	}
}

func TestOverrides(t *testing.T) {
	cfg, err := fromLookup(lookupFrom(map[string]string{
		"FLOWMON_HTTP_ADDR":      "127.0.0.1:9000",
		"FLOWMON_DATA_DIR":       " /srv/flowmon ",
		"FLOWMON_LOG_LEVEL":      "debug",
		"FLOWMON_LOG_FORMAT":     "JSON",
		"FLOWMON_FLOW_UDP_ADDRS": " 127.0.0.1:9995 ,, ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != "127.0.0.1:9000" || cfg.DataDir != "/srv/flowmon" {
		t.Errorf("got addr %q, data dir %q", cfg.HTTPAddr, cfg.DataDir)
	}
	if cfg.GeoIPDir != "/srv/flowmon/geoip" {
		t.Errorf("geoip dir follows the data dir: %q", cfg.GeoIPDir)
	}
	if cfg.LogLevel != slog.LevelDebug || cfg.LogFormat != "json" {
		t.Errorf("got level %v, format %q", cfg.LogLevel, cfg.LogFormat)
	}
	if len(cfg.FlowUDPAddrs) != 1 || cfg.FlowUDPAddrs[0] != "127.0.0.1:9995" {
		t.Errorf("flow addrs %v", cfg.FlowUDPAddrs)
	}
}

func TestEmptyValueUsesDefault(t *testing.T) {
	cfg, err := fromLookup(lookupFrom(map[string]string{"FLOWMON_HTTP_ADDR": "  "}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != DefaultHTTPAddr {
		t.Errorf("got %q", cfg.HTTPAddr)
	}
}

func TestInvalidValues(t *testing.T) {
	for _, env := range []map[string]string{
		{"FLOWMON_LOG_LEVEL": "loud"},
		{"FLOWMON_LOG_FORMAT": "xml"},
		{"FLOWMON_MAX_EXPORTERS": "0"},
		{"FLOWMON_DEBUG_CAPTURE_MAX_MB": "lots"},
		{"FLOWMON_DEBUG_CAPTURE_MAX_DURATION": "-5m"},
		{"FLOWMON_RETENTION_RAW": "forever"},
		{"FLOWMON_WATERMARK": "0s"},
		{"FLOWMON_GEOIP_DOWNLOAD": "sometimes"},
		{"FLOWMON_MAXMIND_ACCOUNT_ID": "12345"},
		{"FLOWMON_MAXMIND_LICENSE_KEY_FILE": "/does/not/exist"},
		{"FLOWMON_UDP_RECEIVE_BUFFER_MB": "0"},
		{"FLOWMON_NO_FLOWS_WARNING": "soon"},
		{"FLOWMON_FLOW_STORE_MAX_GB": "0"},
		{"FLOWMON_FLOW_STORE_MAX_GB": "lots"},
		{"FLOWMON_LOG_STORE_MAX_GB": "0"},
		{"FLOWMON_LOG_STORE_THREADS": "0"},
		{"FLOWMON_RETENTION_LOGS": "soon"},
		{"FLOWMON_BACKUP_TOKEN_FILE": "/does/not/exist"},
	} {
		if _, err := fromLookup(lookupFrom(env)); err == nil {
			t.Errorf("%v: expected an error", env)
		}
	}
}

func TestMaxMindKeyFromFile(t *testing.T) {
	p := t.TempDir() + "/key"
	if err := os.WriteFile(p, []byte("abc123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := fromLookup(lookupFrom(map[string]string{"FLOWMON_MAXMIND_ACCOUNT_ID": "12345", "FLOWMON_MAXMIND_LICENSE_KEY_FILE": p, "FLOWMON_GEOIP_DOWNLOAD": "false"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxMindLicenseKey != "abc123" || cfg.GeoIPDownload {
		t.Errorf("key %q, download %v", cfg.MaxMindLicenseKey, cfg.GeoIPDownload)
	}
}

func TestLocalDNSServer(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.88.1":      "192.168.88.1:53",
		"192.168.88.1:5353": "192.168.88.1:5353",
		"fd00::1":           "[fd00::1]:53",
		"[fd00::1]":         "[fd00::1]:53",
		"[fd00::1]:53":      "[fd00::1]:53",
		"pihole.lan":        "pihole.lan:53",
	} {
		cfg, err := fromLookup(lookupFrom(map[string]string{"FLOWMON_LOCAL_DNS_SERVER": in}))
		if err != nil || cfg.LocalDNSServer != want {
			t.Errorf("%q: got %q, %v; want %q", in, cfg.LocalDNSServer, err, want)
		}
	}
	for _, in := range []string{"10.0.0.1:0", "10.0.0.1:dns", "10.0.0.0/24"} {
		if _, err := fromLookup(lookupFrom(map[string]string{"FLOWMON_LOCAL_DNS_SERVER": in})); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestCollectorHealthSettings(t *testing.T) {
	cfg, err := fromLookup(lookupFrom(nil))
	if err != nil || cfg.UDPReceiveBuffer != 8<<20 || cfg.NoFlowsWarning != 5*time.Minute || cfg.MetricsToken != "" {
		t.Fatalf("defaults %d %v %q %v", cfg.UDPReceiveBuffer, cfg.NoFlowsWarning, cfg.MetricsToken, err)
	}
	cfg, err = fromLookup(lookupFrom(map[string]string{"FLOWMON_UDP_RECEIVE_BUFFER_MB": "32", "FLOWMON_NO_FLOWS_WARNING": "off", "FLOWMON_METRICS_TOKEN": "s3cret"}))
	if err != nil || cfg.UDPReceiveBuffer != 32<<20 || cfg.NoFlowsWarning != 0 || cfg.MetricsToken != "s3cret" {
		t.Fatalf("set %d %v %q %v", cfg.UDPReceiveBuffer, cfg.NoFlowsWarning, cfg.MetricsToken, err)
	}
}

func TestFlowStoreSettings(t *testing.T) {
	cfg, err := fromLookup(lookupFrom(nil))
	if err != nil || cfg.FlowStoreMaxBytes != 0 || cfg.BackupToken != "" {
		t.Fatalf("defaults %d %q %v", cfg.FlowStoreMaxBytes, cfg.BackupToken, err)
	}
	p := t.TempDir() + "/token"
	if err := os.WriteFile(p, []byte("b4ckup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = fromLookup(lookupFrom(map[string]string{"FLOWMON_FLOW_STORE_MAX_GB": "2.5", "FLOWMON_BACKUP_TOKEN_FILE": p}))
	if err != nil || cfg.FlowStoreMaxBytes != 5<<29 || cfg.BackupToken != "b4ckup" {
		t.Fatalf("set %d %q %v", cfg.FlowStoreMaxBytes, cfg.BackupToken, err)
	}
}

func TestLogStoreSettings(t *testing.T) {
	cfg, err := fromLookup(lookupFrom(nil))
	if err != nil || cfg.RetentionLogs != 30*24*time.Hour || cfg.RetentionFromEnv.Logs || cfg.LogStoreMaxBytes != 0 || cfg.LogStoreMemoryLimit != "512MB" || cfg.LogStoreThreads != 2 {
		t.Fatalf("defaults %v %v %d %q %d", cfg.RetentionLogs, cfg.RetentionFromEnv.Logs, cfg.LogStoreMaxBytes, cfg.LogStoreMemoryLimit, cfg.LogStoreThreads)
	}
	cfg, err = fromLookup(lookupFrom(map[string]string{"FLOWMON_LOG_STORE_MAX_GB": "1.5", "FLOWMON_RETENTION_LOGS": "14d", "FLOWMON_LOG_STORE_THREADS": "4", "FLOWMON_LOG_STORE_MEMORY_LIMIT": "1GB"}))
	if err != nil || cfg.LogStoreMaxBytes != 3<<29 || cfg.RetentionLogs != 14*24*time.Hour || !cfg.RetentionFromEnv.Logs || cfg.LogStoreThreads != 4 || cfg.LogStoreMemoryLimit != "1GB" {
		t.Fatalf("set %+v %v", cfg, err)
	}
}

func TestOIDCFromEnvironment(t *testing.T) {
	cfg, err := fromLookup(lookupFrom(nil))
	if err != nil || cfg.OIDC.Issuer != "" {
		t.Fatalf("unset: %+v %v", cfg.OIDC, err)
	}
	file := t.TempDir() + "/secret"
	if err := os.WriteFile(file, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = fromLookup(lookupFrom(map[string]string{
		"FLOWMON_OIDC_ISSUER": "https://id.example.com/", "FLOWMON_OIDC_CLIENT_ID": "flowmon",
		"FLOWMON_OIDC_CLIENT_SECRET_FILE": file, "FLOWMON_OIDC_ADMIN_GROUP": "admins", "FLOWMON_OIDC_CREATE_USERS": "true",
		"FLOWMON_OIDC_SCOPES": "openid,email",
	}))
	o := cfg.OIDC
	if err != nil || o.ClientSecret != "from-file" || o.AdminGroup != "admins" || !o.CreateUsers || o.GroupsClaim != "groups" ||
		len(o.Scopes) != 2 || o.ButtonLabel != DefaultOIDCButtonLabel {
		t.Errorf("%+v %v", o, err)
	}
	for name, env := range map[string]map[string]string{
		"no client id": {"FLOWMON_OIDC_ISSUER": "https://id.example.com", "FLOWMON_OIDC_CLIENT_SECRET": "x"},
		"no secret":    {"FLOWMON_OIDC_ISSUER": "https://id.example.com", "FLOWMON_OIDC_CLIENT_ID": "x"},
		"bad bool":     {"FLOWMON_OIDC_ISSUER": "https://id.example.com", "FLOWMON_OIDC_CLIENT_ID": "x", "FLOWMON_OIDC_CLIENT_SECRET": "x", "FLOWMON_OIDC_CREATE_USERS": "maybe"},
	} {
		if _, err := fromLookup(lookupFrom(env)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
