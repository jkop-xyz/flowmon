package auth

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DeviceCookieName is the cookie that marks a browser an account signed in from with
// its password. See Manager.DeviceLimiter.
const DeviceCookieName = "flowmon_device"

// DeviceTTL is how long a device cookie lasts.
const DeviceTTL = 365 * 24 * time.Hour

// deviceLabel starts every device cookie, so no other value sealed with the same key
// reads as one.
const deviceLabel = "flowmon device v1"

// rememberDevice sets a new device cookie for userID, after a right password. The
// cookie is sealed with the server's secret key, so it can't be made or changed
// without it. Without a key there are no device cookies.
func (m *Manager) rememberDevice(w http.ResponseWriter, r *http.Request, userID string, now time.Time) {
	if m.opts.Box == nil {
		return
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	expires := now.Add(DeviceTTL)
	value, err := m.opts.Box.Seal(strings.Join([]string{
		deviceLabel, userID, base64.RawURLEncoding.EncodeToString(nonce), strconv.FormatInt(expires.Unix(), 10),
	}, "\n"))
	if err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: DeviceCookieName, Value: value, Path: "/", Expires: expires,
		HttpOnly: true, Secure: m.SecureCookie(r), SameSite: http.SameSiteStrictMode,
	})
}

// deviceNonce returns the nonce of the request's device cookie, if it carries one
// that is unexpired and was set for userID.
func (m *Manager) deviceNonce(r *http.Request, userID string, now time.Time) (string, bool) {
	if m.opts.Box == nil || userID == "" {
		return "", false
	}
	c, err := r.Cookie(DeviceCookieName)
	if err != nil {
		return "", false
	}
	plain, err := m.opts.Box.Open(c.Value)
	if err != nil {
		return "", false
	}
	f := strings.Split(plain, "\n")
	if len(f) != 4 || f[0] != deviceLabel || f[1] != userID {
		return "", false
	}
	expires, err := strconv.ParseInt(f[3], 10, 64)
	if err != nil || !now.Before(time.Unix(expires, 0)) {
		return "", false
	}
	return f[2], true
}
