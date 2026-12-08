package totp

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA-1, secret "12345678901234567890", 8 digits.
func TestRFC6238Vectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	for _, v := range []struct {
		unix int64
		want string
	}{
		{59, "94287082"}, {1111111109, "07081804"}, {1111111111, "14050471"},
		{1234567890, "89005924"}, {2000000000, "69279037"}, {20000000000, "65353130"},
	} {
		if got := code(secret, uint64(v.unix/30), 8); got != v.want {
			t.Errorf("t=%d: %s, want %s", v.unix, got, v.want)
		}
	}
}

func TestVerifyWindowAndGarbage(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1111111111, 0)
	cur := Step(now)
	for d, want := range map[int64]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		step, ok := Verify(secret, Code(secret, cur+d), now)
		if ok != want || (ok && step != cur+d) {
			t.Errorf("offset %d: step %d ok %v, want ok %v", d, step, ok, want)
		}
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "000000 0"} {
		if _, ok := Verify(secret, bad, now); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	c := Code(secret, cur)
	if _, ok := Verify(secret, c[:3]+" "+c[3:], now); !ok {
		t.Error("a code typed with a space was refused")
	}
}

func TestSecretRoundTripAndURI(t *testing.T) {
	s, err := NewSecret()
	if err != nil || len(s) != SecretBytes {
		t.Fatal(err, len(s))
	}
	enc := EncodeSecret(s)
	back, err := DecodeSecret(strings.ToLower(enc[:8] + " " + enc[8:]))
	if err != nil || string(back) != string(s) {
		t.Fatalf("round trip: %v", err)
	}
	u := URI("Flowmon", "ann@home", s)
	for _, want := range []string{"otpauth://totp/Flowmon:ann@home?", "secret=" + enc, "issuer=Flowmon", "digits=6", "period=30", "algorithm=SHA1"} {
		if !strings.Contains(u, want) {
			t.Errorf("%s lacks %s", u, want)
		}
	}
}
