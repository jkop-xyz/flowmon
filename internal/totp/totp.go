// Package totp implements time-based one-time passwords (RFC 6238 over RFC 4226 HOTP)
// with the parameters every authenticator app supports: SHA-1, 6 digits, 30 seconds.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Parameters of the codes Flowmon issues and accepts.
const (
	Digits = 6
	Period = 30 * time.Second
	// Skew is how many steps either side of the current one are accepted, for clock
	// drift between the server and the phone.
	Skew = 1
	// SecretBytes is the size of a new secret: 160 bits, as RFC 4226 recommends.
	SecretBytes = 20
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns a random secret.
func NewSecret() ([]byte, error) {
	s := make([]byte, SecretBytes)
	if _, err := rand.Read(s); err != nil {
		return nil, err
	}
	return s, nil
}

// EncodeSecret is the base32 text authenticator apps take.
func EncodeSecret(secret []byte) string { return b32.EncodeToString(secret) }

// DecodeSecret reads EncodeSecret's output, tolerating case, spaces and padding.
func DecodeSecret(s string) ([]byte, error) {
	s = strings.ToUpper(strings.NewReplacer(" ", "", "-", "", "=", "").Replace(s))
	return b32.DecodeString(s)
}

// URI is the otpauth:// address an authenticator app scans as a QR code.
func URI(issuer, account string, secret []byte) string {
	q := url.Values{}
	q.Set("secret", EncodeSecret(secret))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(Digits))
	q.Set("period", fmt.Sprint(int(Period.Seconds())))
	label := url.PathEscape(issuer + ":" + account)
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// Step is the number of the time step containing t.
func Step(t time.Time) int64 { return t.Unix() / int64(Period.Seconds()) }

// code computes the HOTP value for a counter with the given number of digits.
func code(secret []byte, counter uint64, digits int) string {
	mac := hmac.New(sha1.New, secret)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for range digits {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, bin%mod)
}

// Code returns the 6-digit code for a time step.
func Code(secret []byte, step int64) string { return code(secret, uint64(step), Digits) }

// Verify checks a code against the steps around now and returns the step it matched.
// Callers must refuse a step they have already accepted, or the same code could be
// used twice.
func Verify(secret []byte, submitted string, now time.Time) (step int64, ok bool) {
	submitted = strings.ReplaceAll(submitted, " ", "")
	if len(submitted) != Digits {
		return 0, false
	}
	cur := Step(now)
	// Every candidate is compared, so the time taken doesn't say which step matched.
	for d := int64(-Skew); d <= Skew; d++ {
		if subtle.ConstantTimeCompare([]byte(submitted), []byte(Code(secret, cur+d))) == 1 {
			step, ok = cur+d, true
		}
	}
	return step, ok
}
