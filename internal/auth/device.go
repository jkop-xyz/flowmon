package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
)

// DeviceCookieName is the cookie that marks a browser an account signed in from with
// its password. See Manager.DeviceLimiter.
const DeviceCookieName = "flowmon_device"

// DeviceTTL is how long a device cookie lasts.
const DeviceTTL = 365 * 24 * time.Hour

// deviceLabel starts every device cookie, so no other value sealed with the same key
// reads as one.
const deviceLabel = "flowmon device v1"

// passwordStamp names the password a device cookie was set with: a hash of the
// account's password hash. It is only ever read inside a sealed cookie, so it needs no
// key of its own. Any new password, set by the user or an admin, gives a new stamp and
// so ends every device cookie set before it.
func passwordStamp(passwordHash string) string {
	sum := sha256.Sum256([]byte(deviceLabel + "\n" + passwordHash))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// RememberDevice sets a new device cookie for user, such as after they change their
// own password, which ends the cookie the browser had.
func (m *Manager) RememberDevice(w http.ResponseWriter, r *http.Request, user appstore.User) {
	m.rememberDevice(w, r, user.ID, passwordStamp(user.PasswordHash), m.opts.Now())
}

// rememberDevice sets a new device cookie for userID once a sign-in is complete. stamp
// is the passwordStamp of the password it signed in with. The cookie is sealed with
// the server's secret key, so it can't be made or changed without it. Without a key
// there are no device cookies.
func (m *Manager) rememberDevice(w http.ResponseWriter, r *http.Request, userID, stamp string, now time.Time) {
	if m.opts.Box == nil {
		return
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	expires := now.Add(DeviceTTL)
	value, err := m.opts.Box.Seal(strings.Join([]string{
		deviceLabel, userID, stamp, base64.RawURLEncoding.EncodeToString(nonce), strconv.FormatInt(expires.Unix(), 10),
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
// that is unexpired and was set for user with their current password.
func (m *Manager) deviceNonce(r *http.Request, user appstore.User, now time.Time) (string, bool) {
	if m.opts.Box == nil || user.ID == "" || user.PasswordHash == "" {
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
	if len(f) != 5 || f[0] != deviceLabel || f[1] != user.ID || f[2] != passwordStamp(user.PasswordHash) {
		return "", false
	}
	expires, err := strconv.ParseInt(f[4], 10, 64)
	if err != nil || !now.Before(time.Unix(expires, 0)) {
		return "", false
	}
	return f[3], true
}
