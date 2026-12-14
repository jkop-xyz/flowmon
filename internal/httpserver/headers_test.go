package httpserver

import "testing"

func TestEveryResponseCarriesSecurityHeaders(t *testing.T) {
	c, _ := newAuthServer(t)
	want := map[string]string{
		"Content-Security-Policy": "frame-ancestors 'none'",
		"X-Frame-Options":         "DENY",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "same-origin",
	}
	for _, target := range []string{"/", "/login", "/api/health", "/api/exporters", "/api/nope"} {
		w := c.do("GET", target, "")
		for name, value := range want {
			if got := w.Header().Get(name); got != value {
				t.Errorf("%s: %s is %q, want %q", target, name, got, value)
			}
		}
	}
}
