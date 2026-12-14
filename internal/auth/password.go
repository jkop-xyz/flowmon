// Package auth implements local accounts: argon2id passwords, server-side sessions,
// login rate limiting and client addresses behind trusted proxies.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters (RFC 9106 / OWASP guidance for interactive logins), small
// enough for a home server.
const (
	argonTime    = 2
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 2
	argonKeyLen  = 32
	saltLen      = 16
)

// hashSlots bounds how many passwords are hashed at once: each hash holds argonMemory.
var hashSlots = make(chan struct{}, 4)

// hashWait is how long a password check waits for a free slot before giving up.
var hashWait = 2 * time.Second

// ErrBusy means too many passwords were being checked at once; the check wasn't made.
var ErrBusy = errors.New("auth: too many password checks at once")

// MinPasswordLength is enforced when passwords are set.
const MinPasswordLength = 10

// ErrWeakPassword is returned for passwords shorter than MinPasswordLength.
var ErrWeakPassword = fmt.Errorf("password must be at least %d characters", MinPasswordLength)

// ValidUsername reports whether name is 1 to 64 letters, digits, dots, dashes or
// underscores.
func ValidUsername(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// HashPassword returns a PHC-format argon2id hash.
func HashPassword(password string) (string, error) {
	if len([]rune(password)) < MinPasswordLength {
		return "", ErrWeakPassword
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hashSlots <- struct{}{}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	<-hashSlots
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

var errBadHash = errors.New("auth: unrecognised password hash")

// VerifyPassword reports whether password matches a hash made by HashPassword. The
// parameters stored in the hash are used, so older hashes keep working if the
// defaults change. When others hold every hashing slot for longer than hashWait, it
// returns ErrBusy without checking.
func VerifyPassword(hash, password string) (bool, error) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errBadHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errBadHash
	}
	var memory, iterations uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil {
		return false, errBadHash
	}
	if memory > 1<<20 || iterations > 16 || threads == 0 { // refuse absurd parameters
		return false, errBadHash
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, errBadHash
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, errBadHash
	}
	select {
	case hashSlots <- struct{}{}:
	case <-time.After(hashWait):
		return false, ErrBusy
	}
	got := argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	<-hashSlots
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// dummyHash is verified against when a username doesn't exist, so a failed login takes
// the same time whether or not the user exists.
var dummyHash, _ = HashPassword("not-a-real-password-for-timing")
