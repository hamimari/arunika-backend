package middlewares

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

// googleCertsURL serves the JWKs Google signs its OIDC ID tokens with,
// including the ones Pub/Sub attaches to authenticated push requests.
const googleCertsURL = "https://www.googleapis.com/oauth2/v3/certs"

// KeySource returns the RSA public key for a JWT key id.
type KeySource interface {
	Key(ctx context.Context, kid string) (*rsa.PublicKey, error)
}

// GoogleKeySource fetches and caches Google's OIDC signing keys. An unknown
// kid triggers a refetch (Google rotates keys), at most once a minute.
type GoogleKeySource struct {
	URL    string
	Client *http.Client

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

func NewGoogleKeySource() *GoogleKeySource {
	return &GoogleKeySource{URL: googleCertsURL, Client: &http.Client{Timeout: 5 * time.Second}}
}

func (g *GoogleKeySource) Key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if k, ok := g.keys[kid]; ok && time.Since(g.fetchedAt) < time.Hour {
		return k, nil
	}
	if time.Since(g.fetchedAt) > time.Minute || g.keys == nil {
		if err := g.refresh(ctx); err != nil {
			return nil, err
		}
	}
	if k, ok := g.keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown key id %q", kid)
}

func (g *GoogleKeySource) refresh(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.URL, nil)
	if err != nil {
		return err
	}
	res, err := g.Client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch google certs: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch google certs: status %d", res.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&set); err != nil {
		return fmt.Errorf("decode google certs: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return errors.New("google certs: no usable keys")
	}
	g.keys, g.fetchedAt = keys, time.Now()
	return nil
}

// PubSubPushAuthMiddleware accepts only Pub/Sub push requests carrying a
// Google-signed OIDC token for audience, issued to serviceAccount (the
// account configured on the push subscription). Without it, anyone could
// post a forged Play notification to an unauthenticated endpoint.
//
// When audience is empty the check is skipped outside production (local
// testing with a hand-made payload); in production it answers 503, and
// validateEnv refuses to start in that state anyway.
func PubSubPushAuthMiddleware(audience, serviceAccount string, keys KeySource) gin.HandlerFunc {
	return func(c *gin.Context) {
		if audience == "" {
			if os.Getenv("APP_ENV") == "production" {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "push authentication not configured"})
				return
			}
			c.Next()
			return
		}
		raw := strings.TrimSpace(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "))
		if raw == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}
		if err := verifyPubSubToken(c.Request.Context(), raw, audience, serviceAccount, keys); err != nil {
			slog.Warn("pubsub push rejected", "error", err)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}
		c.Next()
	}
}

func verifyPubSubToken(ctx context.Context, raw, audience, serviceAccount string, keys KeySource) error {
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (interface{}, error) {
		kid, _ := t.Header["kid"].(string)
		return keys.Key(ctx, kid)
	},
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second),
	)
	if err != nil {
		return err
	}
	if iss, _ := claims["iss"].(string); iss != "https://accounts.google.com" && iss != "accounts.google.com" {
		return fmt.Errorf("unexpected issuer %q", iss)
	}
	if verified, _ := claims["email_verified"].(bool); !verified {
		return errors.New("email not verified")
	}
	if email, _ := claims["email"].(string); serviceAccount == "" || !strings.EqualFold(email, serviceAccount) {
		return fmt.Errorf("unexpected service account %q", email)
	}
	return nil
}
