package fixtures

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// FakeGoogleAudience is the web OAuth client id tests configure as
// GOOGLE_WEB_CLIENT_ID.
const FakeGoogleAudience = "test-web-client.apps.googleusercontent.com"

// FakeGoogle stands in for Google's sign-in: it serves a JWKS endpoint (point
// GOOGLE_CERTS_URL at Server.URL) and mints RS256 ID tokens signed with the
// matching key, so tests exercise the real verifier with no Google credential.
type FakeGoogle struct {
	Server *httptest.Server
	key    *rsa.PrivateKey
}

func NewFakeGoogle() (*FakeGoogle, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	f := &FakeGoogle{key: key}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"keys": []map[string]string{{
			"kid": "fake-google-1", "kty": "RSA", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	return f, nil
}

func (f *FakeGoogle) Close() { f.Server.Close() }

// IDTokenOption adjusts the claims of a minted token.
type IDTokenOption func(jwt.MapClaims)

// WithAudience mints a token for a different OAuth client.
func WithAudience(aud string) IDTokenOption { return func(c jwt.MapClaims) { c["aud"] = aud } }

// UnverifiedEmail marks the Google account's email as unverified.
func UnverifiedEmail() IDTokenOption { return func(c jwt.MapClaims) { c["email_verified"] = false } }

// IDToken mints a Google ID token for the given account.
func (f *FakeGoogle) IDToken(sub, email, name string, opts ...IDTokenOption) string {
	claims := jwt.MapClaims{
		"iss":            "https://accounts.google.com",
		"aud":            FakeGoogleAudience,
		"sub":            sub,
		"email":          email,
		"email_verified": true,
		"name":           name,
		"iat":            time.Now().Unix(),
		"exp":            time.Now().Add(time.Hour).Unix(),
	}
	for _, o := range opts {
		o(claims)
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "fake-google-1"
	s, err := tok.SignedString(f.key)
	if err != nil {
		panic(err)
	}
	return s
}
