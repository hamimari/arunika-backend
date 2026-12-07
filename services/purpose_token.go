package services

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Short-lived tokens the server hands out between steps of a flow. Each
// purpose is signed with its own key derived from JWT_SECRET, so a sign-up
// ticket can never verify as a link ticket, a re-auth token, or an access
// token (access tokens are signed with JWT_SECRET itself and are what
// JWTAuthMiddleware accepts).
const (
	purposeGoogleSignup = "google_signup"
	purposeGoogleLink   = "google_link"
	purposeReauth       = "reauth"

	googleTicketTTL = 15 * time.Minute
	reauthTTL       = 5 * time.Minute
)

var (
	// ErrTicketInvalid covers an expired, tampered or wrong-purpose ticket.
	ErrTicketInvalid = errors.New("ticket is invalid or expired")
	// ErrTicketSpent means a single-use ticket was already used.
	ErrTicketSpent = errors.New("ticket has already been used")
	// ErrTicketStoreUnavailable means single use cannot be enforced (Redis
	// is down), so ticket endpoints fail closed.
	ErrTicketStoreUnavailable = errors.New("ticket store unavailable")
)

type purposeClaims struct {
	Purpose   string `json:"typ"`
	UserID    string `json:"uid,omitempty"`
	GoogleSub string `json:"gsub,omitempty"`
	Email     string `json:"email,omitempty"`
	Name      string `json:"name,omitempty"`
	// SID binds a parent-gate token to one session.
	SID string `json:"sid,omitempty"`
	// Key is the private object a media token serves.
	Key string `json:"k,omitempty"`
	// ShareID and Digest bind a share lookup token to one share and code.
	ShareID string `json:"shr,omitempty"`
	Digest  string `json:"dig,omitempty"`
	jwt.RegisteredClaims
}

func purposeKey(purpose string) ([]byte, error) {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		return nil, errors.New("JWT_SECRET is not set")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("arunika/purpose-token/" + purpose))
	return mac.Sum(nil), nil
}

func signPurposeToken(purpose string, c purposeClaims, ttl time.Duration) (string, error) {
	return signPurposeTokenAt(purpose, c, ttl, time.Now())
}

func signPurposeTokenAt(purpose string, c purposeClaims, ttl time.Duration, now time.Time) (string, error) {
	key, err := purposeKey(purpose)
	if err != nil {
		return "", err
	}
	c.Purpose = purpose
	c.ID = uuid.NewString()
	c.IssuedAt = jwt.NewNumericDate(now)
	c.ExpiresAt = jwt.NewNumericDate(now.Add(ttl))
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(key)
}

func parsePurposeToken(purpose, raw string) (*purposeClaims, error) {
	return parsePurposeTokenAt(purpose, raw, time.Now)
}

func parsePurposeTokenAt(purpose, raw string, now func() time.Time) (*purposeClaims, error) {
	if raw == "" {
		return nil, ErrTicketInvalid
	}
	key, err := purposeKey(purpose)
	if err != nil {
		return nil, err
	}
	c := &purposeClaims{}
	token, err := jwt.ParseWithClaims(raw, c, func(*jwt.Token) (interface{}, error) {
		return key, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithTimeFunc(now))
	if err != nil || !token.Valid || c.Purpose != purpose || c.ID == "" {
		return nil, ErrTicketInvalid
	}
	return c, nil
}

// ticketSpender makes tickets single-use by recording their id in Redis
// until shortly after they expire.
type ticketSpender struct {
	rdb *redis.Client
}

func (s ticketSpender) spend(ctx context.Context, c *purposeClaims) error {
	if s.rdb == nil {
		return ErrTicketStoreUnavailable
	}
	ttl := time.Minute
	if c.ExpiresAt != nil {
		ttl += time.Until(c.ExpiresAt.Time)
	}
	ok, err := s.rdb.SetNX(ctx, "spent-ticket:"+c.ID, 1, ttl).Result()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTicketStoreUnavailable, err)
	}
	if !ok {
		return ErrTicketSpent
	}
	return nil
}
