package services

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// GoogleCertsURL serves the public keys Google signs ID tokens with (JWKS).
// GOOGLE_CERTS_URL overrides it so API tests can point at a local fake.
const GoogleCertsURL = "https://www.googleapis.com/oauth2/v3/certs"

var googleIssuers = map[string]bool{
	"accounts.google.com":         true,
	"https://accounts.google.com": true,
}

var (
	// ErrGoogleNotConfigured means GOOGLE_WEB_CLIENT_ID is unset, so there is
	// no audience to check tokens against.
	ErrGoogleNotConfigured = errors.New("google sign-in is not configured")
	// ErrGoogleTokenInvalid covers a bad signature, wrong audience or issuer,
	// expiry, or a malformed token. The reason is logged, never returned.
	ErrGoogleTokenInvalid = errors.New("google id token is invalid")
	// ErrGoogleEmailUnverified means Google itself has not verified the
	// account's email, so it cannot be trusted for linking (PRD R2.5).
	ErrGoogleEmailUnverified = errors.New("google account email is not verified")
)

// GoogleClaims is the identity a verified Google ID token vouches for.
// Subject (`sub`) is the stable account id; the email can change.
type GoogleClaims struct {
	Subject       string
	Email         string
	Name          string
	EmailVerified bool
}

// GoogleTokenVerifier checks a Google ID token. Tests substitute a fake.
type GoogleTokenVerifier interface {
	Verify(ctx context.Context, idToken string) (GoogleClaims, error)
}

// googleJWKSVerifier verifies RS256 ID tokens against Google's published
// keys, which it caches for as long as Google's Cache-Control allows.
//
// It uses golang-jwt (already a dependency) rather than
// google.golang.org/api/idtoken, which would pull in the Google API client
// tree for one call; the checks are the same: signature, `aud`, `iss`, `exp`.
type googleJWKSVerifier struct {
	audience string
	certsURL string
	client   *http.Client
	now      func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	expires   time.Time
	lastFetch time.Time
}

// NewGoogleTokenVerifier returns a verifier for tokens issued to the web
// OAuth client audience (the app's serverClientId). certsURL empty means
// Google's real endpoint.
func NewGoogleTokenVerifier(audience, certsURL string) GoogleTokenVerifier {
	if certsURL == "" {
		certsURL = GoogleCertsURL
	}
	return &googleJWKSVerifier{
		audience: audience,
		certsURL: certsURL,
		client:   &http.Client{Timeout: 10 * time.Second},
		now:      time.Now,
	}
}

func (v *googleJWKSVerifier) Verify(ctx context.Context, raw string) (GoogleClaims, error) {
	if v.audience == "" {
		return GoogleClaims{}, ErrGoogleNotConfigured
	}
	token, err := jwt.Parse(raw, func(t *jwt.Token) (interface{}, error) {
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("token has no kid")
		}
		return v.key(ctx, kid)
	},
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithAudience(v.audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second),
		jwt.WithTimeFunc(v.now),
	)
	if err != nil || !token.Valid {
		return GoogleClaims{}, fmt.Errorf("%w: %v", ErrGoogleTokenInvalid, err)
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return GoogleClaims{}, ErrGoogleTokenInvalid
	}
	if iss, _ := claims["iss"].(string); !googleIssuers[iss] {
		return GoogleClaims{}, fmt.Errorf("%w: unexpected issuer %q", ErrGoogleTokenInvalid, iss)
	}
	sub, _ := claims["sub"].(string)
	if sub == "" {
		return GoogleClaims{}, fmt.Errorf("%w: no subject", ErrGoogleTokenInvalid)
	}
	email, _ := claims["email"].(string)
	name, _ := claims["name"].(string)
	return GoogleClaims{
		Subject:       sub,
		Email:         email,
		Name:          name,
		EmailVerified: claimBool(claims["email_verified"]),
	}, nil
}

// claimBool reads email_verified, which Google has sent both as a JSON
// boolean and as the string "true".
func claimBool(v interface{}) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return b == "true"
	}
	return false
}

// key returns the public key for kid. Keys are refetched when the cache has
// expired, or — for an unknown kid, which happens when Google rotates keys —
// at most once a minute, so garbage kids cannot make us hammer Google.
func (v *googleJWKSVerifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	now := v.now()
	fresh := now.Before(v.expires)
	if k, ok := v.keys[kid]; ok && fresh {
		return k, nil
	}
	if fresh && now.Sub(v.lastFetch) < time.Minute {
		return nil, fmt.Errorf("unknown key id %q", kid)
	}
	if err := v.fetch(ctx, now); err != nil {
		// Serve a stale key rather than failing every sign-in while Google's
		// endpoint is unreachable.
		if k, ok := v.keys[kid]; ok {
			return k, nil
		}
		return nil, err
	}
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown key id %q", kid)
}

var maxAgeRe = regexp.MustCompile(`max-age=(\d+)`)

func (v *googleJWKSVerifier) fetch(ctx context.Context, now time.Time) error {
	v.lastFetch = now
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.certsURL, nil)
	if err != nil {
		return err
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch google certs: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch google certs: status %d", resp.StatusCode)
	}

	var body struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return fmt.Errorf("decode google certs: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(body.Keys))
	for _, k := range body.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		pub, err := rsaPublicKey(k.N, k.E)
		if err != nil {
			continue
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return errors.New("google certs contained no usable keys")
	}

	maxAge := time.Hour
	if m := maxAgeRe.FindStringSubmatch(resp.Header.Get("Cache-Control")); m != nil {
		if secs, err := strconv.Atoi(m[1]); err == nil && secs > 0 {
			maxAge = time.Duration(secs) * time.Second
		}
	}
	v.keys = keys
	v.expires = now.Add(maxAge)
	return nil
}

func rsaPublicKey(nB64, eB64 string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(nB64)
	if err != nil {
		return nil, err
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(eB64)
	if err != nil {
		return nil, err
	}
	e := new(big.Int).SetBytes(eBytes)
	if !e.IsInt64() || e.Int64() < 3 {
		return nil, errors.New("invalid RSA exponent")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: int(e.Int64())}, nil
}
