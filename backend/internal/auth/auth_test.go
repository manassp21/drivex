package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testSecret = "unit-test-secret-that-is-at-least-32-chars"

func sign(t *testing.T, m jwt.SigningMethod, claims jwt.MapClaims, key any) string {
	t.Helper()
	s, err := jwt.NewWithClaims(m, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAccessTokenRoundTrip(t *testing.T) {
	t.Setenv("JWT_SECRET", testSecret)
	tok, err := GenerateAccessToken("user-1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ValidateToken(tok)
	if err != nil || got != "user-1" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestExpiredTokenRejected(t *testing.T) {
	t.Setenv("JWT_SECRET", testSecret)
	tok := sign(t, jwt.SigningMethodHS256,
		jwt.MapClaims{"user_id": "u", "exp": time.Now().Add(-time.Minute).Unix()}, []byte(testSecret))
	if _, err := ValidateToken(tok); err == nil {
		t.Fatal("expired token was accepted")
	}
}

func TestTokenWithoutExpRejected(t *testing.T) {
	t.Setenv("JWT_SECRET", testSecret)
	tok := sign(t, jwt.SigningMethodHS256, jwt.MapClaims{"user_id": "u"}, []byte(testSecret))
	if _, err := ValidateToken(tok); err == nil {
		t.Fatal("token with no exp was accepted")
	}
}

func TestAlgNoneRejected(t *testing.T) {
	t.Setenv("JWT_SECRET", testSecret)
	tok := sign(t, jwt.SigningMethodNone,
		jwt.MapClaims{"user_id": "u", "exp": time.Now().Add(time.Hour).Unix()},
		jwt.UnsafeAllowNoneSignatureType)
	if _, err := ValidateToken(tok); err == nil {
		t.Fatal("alg=none token was accepted")
	}
}

func TestWrongSecretRejected(t *testing.T) {
	t.Setenv("JWT_SECRET", testSecret)
	tok := sign(t, jwt.SigningMethodHS256,
		jwt.MapClaims{"user_id": "u", "exp": time.Now().Add(time.Hour).Unix()},
		[]byte("a-different-secret-that-is-also-32-chars-long"))
	if _, err := ValidateToken(tok); err == nil {
		t.Fatal("token signed with another secret was accepted")
	}
}

func TestShortSecretRefused(t *testing.T) {
	t.Setenv("JWT_SECRET", "short")
	if err := CheckConfig(); err == nil {
		t.Fatal("short secret passed CheckConfig")
	}
	if _, err := GenerateAccessToken("u"); err == nil {
		t.Fatal("token was signed with a short secret")
	}
}

func TestRefreshTokenHashing(t *testing.T) {
	a, ah, err := NewRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := NewRefreshToken()
	if a == b {
		t.Fatal("two refresh tokens were identical")
	}
	if a == ah || strings.Contains(ah, a) {
		t.Fatal("stored value must not contain the raw token")
	}
	if HashRefreshToken(a) != ah {
		t.Fatal("hash is not reproducible")
	}
	if len(a) < 43 {
		t.Fatalf("token too short: %d chars", len(a))
	}
}