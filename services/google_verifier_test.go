package services

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testAudience = "web-client.apps.googleusercontent.com"

type fakeJWKS struct {
	key    *rsa.PrivateKey
	kid    string
	hits   atomic.Int32
	server *httptest.Server
}

func newFakeJWKS(t *testing.T) *fakeJWKS {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	f := &fakeJWKS{key: key, kid: "kid-1"}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"keys": []map[string]string{{
			"kid": f.kid, "kty": "RSA", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeJWKS) sign(t *testing.T, claims jwt.MapClaims, kid string) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(f.key)
	require.NoError(t, err)
	return s
}

func validGoogleClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"iss":            "https://accounts.google.com",
		"aud":            testAudience,
		"sub":            "110169484474386276334",
		"email":          "rahma.putri@gmail.com",
		"email_verified": true,
		"name":           "Rahma Putri",
		"iat":            time.Now().Unix(),
		"exp":            time.Now().Add(time.Hour).Unix(),
	}
}

func TestGoogleVerifier_ValidToken(t *testing.T) {
	f := newFakeJWKS(t)
	v := NewGoogleTokenVerifier(testAudience, f.server.URL)

	c, err := v.Verify(context.Background(), f.sign(t, validGoogleClaims(), f.kid))

	require.NoError(t, err)
	assert.Equal(t, GoogleClaims{
		Subject: "110169484474386276334", Email: "rahma.putri@gmail.com",
		Name: "Rahma Putri", EmailVerified: true,
	}, c)
}

func TestGoogleVerifier_KeysAreCached(t *testing.T) {
	f := newFakeJWKS(t)
	v := NewGoogleTokenVerifier(testAudience, f.server.URL)

	for i := 0; i < 3; i++ {
		_, err := v.Verify(context.Background(), f.sign(t, validGoogleClaims(), f.kid))
		require.NoError(t, err)
	}
	assert.EqualValues(t, 1, f.hits.Load(), "Google's keys are fetched once and cached")
}

func TestGoogleVerifier_EmailVerifiedAsString(t *testing.T) {
	f := newFakeJWKS(t)
	v := NewGoogleTokenVerifier(testAudience, f.server.URL)
	claims := validGoogleClaims()
	claims["email_verified"] = "true"

	c, err := v.Verify(context.Background(), f.sign(t, claims, f.kid))

	require.NoError(t, err)
	assert.True(t, c.EmailVerified)
}

func TestGoogleVerifier_Rejects(t *testing.T) {
	f := newFakeJWKS(t)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	cases := map[string]func() string{
		"wrong audience": func() string {
			c := validGoogleClaims()
			c["aud"] = "someone-elses-app.apps.googleusercontent.com"
			return f.sign(t, c, f.kid)
		},
		"wrong issuer": func() string {
			c := validGoogleClaims()
			c["iss"] = "https://evil.example.com"
			return f.sign(t, c, f.kid)
		},
		"expired": func() string {
			c := validGoogleClaims()
			c["exp"] = time.Now().Add(-time.Hour).Unix()
			return f.sign(t, c, f.kid)
		},
		"no expiry": func() string {
			c := validGoogleClaims()
			delete(c, "exp")
			return f.sign(t, c, f.kid)
		},
		"no subject": func() string {
			c := validGoogleClaims()
			delete(c, "sub")
			return f.sign(t, c, f.kid)
		},
		"unknown kid": func() string { return f.sign(t, validGoogleClaims(), "kid-unknown") },
		"signed by another key": func() string {
			tok := jwt.NewWithClaims(jwt.SigningMethodRS256, validGoogleClaims())
			tok.Header["kid"] = f.kid
			s, err := tok.SignedString(other)
			require.NoError(t, err)
			return s
		},
		"HS256 with the public modulus as secret": func() string {
			tok := jwt.NewWithClaims(jwt.SigningMethodHS256, validGoogleClaims())
			tok.Header["kid"] = f.kid
			s, err := tok.SignedString(f.key.N.Bytes())
			require.NoError(t, err)
			return s
		},
		"garbage": func() string { return "not.a.jwt" },
	}
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			v := NewGoogleTokenVerifier(testAudience, f.server.URL)
			_, err := v.Verify(context.Background(), token())
			assert.ErrorIs(t, err, ErrGoogleTokenInvalid)
		})
	}
}

func TestGoogleVerifier_NotConfigured(t *testing.T) {
	v := NewGoogleTokenVerifier("", "http://127.0.0.1:1")
	_, err := v.Verify(context.Background(), "anything")
	assert.ErrorIs(t, err, ErrGoogleNotConfigured)
}

func TestGoogleVerifier_UnknownKidRefetchIsThrottled(t *testing.T) {
	f := newFakeJWKS(t)
	v := NewGoogleTokenVerifier(testAudience, f.server.URL)
	_, err := v.Verify(context.Background(), f.sign(t, validGoogleClaims(), f.kid))
	require.NoError(t, err)

	for i := 0; i < 5; i++ {
		_, _ = v.Verify(context.Background(), f.sign(t, validGoogleClaims(), "rotated-away"))
	}
	assert.EqualValues(t, 1, f.hits.Load(), "unknown kids must not trigger a fetch per request")
}
