package httpserver

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// openTail opens a tail stream at path and returns its events and a channel that closes
// when the server ends the stream. headers are request header pairs.
func openTail(t *testing.T, s *logServer, path string, headers ...string) (<-chan []logLineJSON, <-chan struct{}) {
	t.Helper()
	srv := httptest.NewServer(s.h)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("open tail: %d", resp.StatusCode)
	}
	in := readEvents(t, bufio.NewScanner(resp.Body))
	events := make(chan []logLineJSON, 16)
	ended := make(chan struct{})
	go func() {
		for ls := range in {
			events <- ls
		}
		close(ended)
	}()
	return events, ended
}

// A stream that has delivered a line ends once its caller loses access, and delivers
// nothing more.
func TestLogTailEndsWhenAccessIsLost(t *testing.T) {
	type tail struct {
		path string
		// open returns the request headers that authenticate the stream's caller.
		open func(s *logServer) []string
		// revoke takes the access away.
		revoke func(s *logServer)
	}
	bearer := func(secret string) []string { return []string{"Authorization", "Bearer " + secret} }
	put := func(s *logServer, id, body string) {
		if w := s.admin.do("PUT", "/api/users/"+id, body); w.Code != http.StatusOK {
			s.t.Fatalf("PUT user: %d %s", w.Code, w.Body.String())
		}
	}
	cases := map[string]func(s *logServer) tail{
		"session of a disabled user": func(s *logServer) tail {
			c, id := s.signedIn("sam", "operator")
			return tail{"/api/logs/tail?backlog=0",
				func(*logServer) []string { return []string{"Cookie", c.cookies[0].Name + "=" + c.cookies[0].Value} },
				func(s *logServer) { put(s, id, `{"disabled":true}`) }}
		},
		"token of a disabled user": func(s *logServer) tail {
			c, id := s.signedIn("sam", "operator")
			secret, _ := issue(t, c, "tail", "30d", "read", "logs:read")
			return tail{"/api/logs/tail?backlog=0", func(*logServer) []string { return bearer(secret) },
				func(s *logServer) { put(s, id, `{"disabled":true}`) }}
		},
		"revoked token": func(s *logServer) tail {
			secret, id := issue(t, s.admin, "tail", "30d", "read", "logs:read")
			return tail{"/api/logs/tail?backlog=0", func(*logServer) []string { return bearer(secret) },
				func(s *logServer) {
					if w := s.admin.do("DELETE", "/api/me/tokens/"+id, ""); w.Code != http.StatusOK {
						s.t.Fatalf("revoke: %d", w.Code)
					}
				}}
		},
		"role lowered below logs:read": func(s *logServer) tail {
			c, id := s.signedIn("sam", "operator")
			secret, _ := issue(t, c, "tail", "30d", "read", "logs:read")
			return tail{"/api/logs/tail?backlog=0", func(*logServer) []string { return bearer(secret) },
				func(s *logServer) { put(s, id, `{"role":"viewer"}`) }}
		},
		"role lowered below system:logs": func(s *logServer) tail {
			c, id := s.signedIn("sam", "admin")
			secret, _ := issue(t, c, "tail", "30d", "read", "system:logs")
			return tail{"/api/system-logs/tail?backlog=0", func(*logServer) []string { return bearer(secret) },
				func(s *logServer) { put(s, id, `{"role":"operator"}`) }}
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			s := newSystemLogsServer(t)
			s.seed()
			tl := mk(s.logServer)
			events, ended := openTail(t, s.logServer, tl.path, tl.open(s.logServer)...)
			line := func(msg string) {
				if strings.Contains(tl.path, "system-logs") {
					s.ring.Add(logstore.LogLine{Time: s.now, Source: logstore.FlowmonSource, App: "collector", Message: msg})
					return
				}
				s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", App: "collector", Message: msg})
			}
			line("before")
			select {
			case ls := <-events:
				if got := messages(ls); !slices.Equal(got, []string{"before"}) {
					t.Fatalf("first event %v", got)
				}
			case <-time.After(3 * time.Second):
				select {
				case <-ended:
					t.Fatal("stream ended while access was held")
				default:
					t.Fatal("no event while access was held")
				}
			}
			tl.revoke(s.logServer)
			s.now = s.now.Add(time.Second)
			line("after")
			select {
			case <-ended:
			case <-time.After(3 * time.Second):
				t.Fatal("the stream is still open after access was lost")
			}
		})
	}
}

func TestLogTailEndsAtItsMaximumAge(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{TailPoll: 20 * time.Millisecond, TailMaxAge: 300 * time.Millisecond})
	secret, _ := issue(t, s.admin, "tail", "30d", "read", "logs:read")
	_, ended := openTail(t, s, "/api/logs/tail?backlog=0", "Authorization", "Bearer "+secret)
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("the stream outlived its maximum age")
	}
}

// A token that read Flowmon's own lines on the Logs tail through system:logs stops
// receiving them when its owner loses that permission, even though logs:read remains.
func TestLogsTailEndsWhenSystemLogsIsLost(t *testing.T) {
	s := newSystemLogsServer(t)
	s.seed()
	c, id := s.signedIn("sam", "admin")
	secret, _ := issue(t, c, "tail", "30d", "read", "logs:read", "system:logs")
	events, ended := openTail(t, s.logServer, "/api/logs/tail?backlog=0", "Authorization", "Bearer "+secret)
	s.append(logstore.LogLine{Time: s.now, Source: logstore.FlowmonSource, App: "collector", Message: "own-before"})
	select {
	case ls := <-events:
		if got := messages(ls); !slices.Equal(got, []string{"own-before"}) {
			t.Fatalf("first event %v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no event while access was held")
	}
	if w := s.admin.do("PUT", "/api/users/"+id, `{"role":"operator"}`); w.Code != http.StatusOK {
		t.Fatalf("demote: %d", w.Code)
	}
	s.now = s.now.Add(time.Second)
	s.append(logstore.LogLine{Time: s.now, Source: logstore.FlowmonSource, App: "collector", Message: "own-after"})
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("the stream is still open after system:logs was lost")
	}
}

func TestRefusalAppliesTheSessionGates(t *testing.T) {
	admin := auth.Principal{Role: auth.RoleAdmin}
	if why := refusal(admin, true, auth.LogsRead, routeGate{}); why != "" {
		t.Errorf("admin refused: %q", why)
	}
	mc, tf := admin, admin
	mc.MustChangePassword, tf.MustSetUpTwoFactor = true, true
	for name, p := range map[string]auth.Principal{"password": mc, "two-factor": tf} {
		if why := refusal(p, true, auth.LogsRead, routeGate{}); why == "" {
			t.Errorf("%s: not refused", name)
		}
	}
	if why := refusal(admin, false, auth.LogsRead, routeGate{}); why == "" {
		t.Error("no principal: not refused")
	}
}
