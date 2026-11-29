package services

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPurposeToken_RoundTrip(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-at-least-32-chars!!")
	raw, err := signPurposeToken(purposeGoogleSignup, purposeClaims{GoogleSub: "sub-1", Email: "a@b.c"}, time.Minute)
	require.NoError(t, err)

	c, err := parsePurposeToken(purposeGoogleSignup, raw)

	require.NoError(t, err)
	assert.Equal(t, "sub-1", c.GoogleSub)
	assert.Equal(t, "a@b.c", c.Email)
	assert.NotEmpty(t, c.ID)
}

func TestPurposeToken_PurposesDoNotCross(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-at-least-32-chars!!")
	raw, err := signPurposeToken(purposeGoogleSignup, purposeClaims{GoogleSub: "sub-1"}, time.Minute)
	require.NoError(t, err)

	_, err = parsePurposeToken(purposeGoogleLink, raw)
	assert.ErrorIs(t, err, ErrTicketInvalid)
	_, err = parsePurposeToken(purposeReauth, raw)
	assert.ErrorIs(t, err, ErrTicketInvalid)
}

// A ticket must never pass as an access token: JWTAuthMiddleware verifies
// with JWT_SECRET itself, and tickets are signed with a derived key.
func TestPurposeToken_IsNotVerifiableWithTheAccessTokenSecret(t *testing.T) {
	secret := "test-secret-key-at-least-32-chars!!"
	t.Setenv("JWT_SECRET", secret)
	raw, err := signPurposeToken(purposeReauth, purposeClaims{UserID: "u-1"}, time.Minute)
	require.NoError(t, err)

	_, err = jwt.Parse(raw, func(*jwt.Token) (interface{}, error) { return []byte(secret), nil })
	assert.Error(t, err)
}

func TestPurposeToken_Expired(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-at-least-32-chars!!")
	raw, err := signPurposeToken(purposeGoogleSignup, purposeClaims{}, -time.Minute)
	require.NoError(t, err)

	_, err = parsePurposeToken(purposeGoogleSignup, raw)
	assert.ErrorIs(t, err, ErrTicketInvalid)
}

func TestPurposeToken_Tampered(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-at-least-32-chars!!")
	raw, err := signPurposeToken(purposeGoogleSignup, purposeClaims{}, time.Minute)
	require.NoError(t, err)

	_, err = parsePurposeToken(purposeGoogleSignup, raw+"x")
	assert.ErrorIs(t, err, ErrTicketInvalid)
	_, err = parsePurposeToken(purposeGoogleSignup, "")
	assert.ErrorIs(t, err, ErrTicketInvalid)
}

func TestTicketSpender_SingleUse(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-key-at-least-32-chars!!")
	mr := miniredis.RunT(t)
	spender := ticketSpender{rdb: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	raw, err := signPurposeToken(purposeGoogleSignup, purposeClaims{}, time.Minute)
	require.NoError(t, err)
	c, err := parsePurposeToken(purposeGoogleSignup, raw)
	require.NoError(t, err)

	require.NoError(t, spender.spend(context.Background(), c))
	assert.ErrorIs(t, spender.spend(context.Background(), c), ErrTicketSpent)
}

func TestTicketSpender_FailsClosedWithoutRedis(t *testing.T) {
	c := &purposeClaims{RegisteredClaims: jwt.RegisteredClaims{ID: "x"}}
	assert.ErrorIs(t, ticketSpender{}.spend(context.Background(), c), ErrTicketStoreUnavailable)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	mr.Close()
	assert.ErrorIs(t, ticketSpender{rdb: rdb}.spend(context.Background(), c), ErrTicketStoreUnavailable)
}
