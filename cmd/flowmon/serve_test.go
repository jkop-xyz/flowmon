package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

const serveInstead = "FLOWMON_TEST_SERVE"

// TestMain lets the test binary be Flowmon itself, for startFlowmon.
func TestMain(m *testing.M) {
	if os.Getenv(serveInstead) != "" {
		os.Exit(run([]string{"serve"}, nil, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// startFlowmon runs `flowmon serve` as a process of its own with an empty /data, and
// returns it, its address and a client that is signed in.
func startFlowmon(t *testing.T, logs io.Writer) (*exec.Cmd, string, *http.Client) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0])
	cmd.Env = []string{serveInstead + "=1", "PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GOMEMLIMIT=1GiB",
		"FLOWMON_DATA_DIR=" + dir, "FLOWMON_DATABASE_URL=sqlite://" + dir + "/flowmon.db", "FLOWMON_FLOW_STORE_MEMORY_LIMIT=512MB",
		"FLOWMON_HTTP_ADDR=" + addr, "FLOWMON_FLOW_UDP_ADDRS=127.0.0.1:0", "FLOWMON_GEOIP_DOWNLOAD=false",
		"FLOWMON_ADMIN_USERNAME=admin", "FLOWMON_ADMIN_PASSWORD=correct horse battery"}
	cmd.Stdout, cmd.Stderr = logs, logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	base := "http://" + addr
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		req, _ := http.NewRequest("POST", base+"/api/auth/login", strings.NewReader(`{"username":"admin","password":"correct horse battery"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", base)
		resp, err := client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return cmd, base, client
			}
			t.Fatalf("signing in: %d %s", resp.StatusCode, body)
		}
		if time.Now().After(deadline) {
			t.Fatalf("Flowmon didn't start: %v", err)
		}
	}
}

// A stop ends an open Live tail at once and by itself: it isn't cut off once the time for
// open requests is over.
func TestAStopEndsAnOpenLiveTail(t *testing.T) {
	var logs bytes.Buffer
	cmd, base, client := startFlowmon(t, &logs)
	resp, err := client.Get(base + "/api/logs/tail")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("opening the tail: %d", resp.StatusCode)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Errorf("the tail was cut off: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Errorf("Flowmon ended with %v\n%s", err, logs.String())
	}
}
