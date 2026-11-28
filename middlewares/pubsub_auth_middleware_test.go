package middlewares

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type staticKeys map[string]*rsa.PublicKey

func (s staticKeys) Key(_ context.Context, kid string) (*rsa.PublicKey, error) {
	if k, ok := s[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown kid %q", kid)
}

const (
	testAudience = "https://api.example.test/payment/play/rtdn"
	testPushSA   = "rtdn-push@project.iam.gserviceaccount.com"
)

func signPushToken(t *testing.T, key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(key)
	require.NoError(t, err)
	return s
}

func validPushClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"iss":            "https://accounts.google.com",
		"aud":            testAudience,
		"email":          testPushSA,
		"email_verified": true,
		"exp":            time.Now().Add(time.Hour).Unix(),
		"iat":            time.Now().Unix(),
	}
}

func TestPubSubPushAuthMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keys := staticKeys{"k1": &key.PublicKey}

	r := gin.New()
	r.POST("/rtdn", PubSubPushAuthMiddleware(testAudience, testPushSA, keys), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	call := func(auth string) int {
		req := httptest.NewRequest(http.MethodPost, "/rtdn", nil)
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	with := func(k string, v interface{}) jwt.MapClaims {
		c := validPushClaims()
		c[k] = v
		return c
	}

	assert.Equal(t, http.StatusOK, call(signPushToken(t, key, "k1", validPushClaims())))
	assert.Equal(t, http.StatusUnauthorized, call(""), "no token")
	assert.Equal(t, http.StatusUnauthorized, call(signPushToken(t, other, "k1", validPushClaims())), "wrong signer")
	assert.Equal(t, http.StatusUnauthorized, call(signPushToken(t, key, "k1", with("aud", "https://other.test"))), "wrong audience")
	assert.Equal(t, http.StatusUnauthorized, call(signPushToken(t, key, "k1", with("email", "attacker@evil.test"))), "wrong account")
	assert.Equal(t, http.StatusUnauthorized, call(signPushToken(t, key, "k1", with("email_verified", false))), "unverified email")
	assert.Equal(t, http.StatusUnauthorized, call(signPushToken(t, key, "k1", with("iss", "https://evil.test"))), "wrong issuer")
	assert.Equal(t, http.StatusUnauthorized, call(signPushToken(t, key, "k1", with("exp", time.Now().Add(-time.Hour).Unix()))), "expired")
}

func TestPubSubPushAuthMiddleware_Unconfigured(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/rtdn", PubSubPushAuthMiddleware("", "", staticKeys{}), func(c *gin.Context) { c.Status(http.StatusOK) })
	call := func() int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rtdn", nil))
		return w.Code
	}

	t.Setenv("APP_ENV", "development")
	assert.Equal(t, http.StatusOK, call(), "skipped outside production")
	t.Setenv("APP_ENV", "production")
	assert.Equal(t, http.StatusServiceUnavailable, call(), "never open in production")
}
