package services

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	purposeParentGate = "parent_gate"

	gateTokenTTL        = 10 * time.Minute
	gateChallengeTTL    = 2 * time.Minute
	gateTriesPerTask    = 3
	gateWrongLimit      = 10
	gateWrongWindow     = 15 * time.Minute
	gateLockTTL         = 15 * time.Minute
	gateChallengeLimit  = 20
	gateChallengeWindow = 10 * time.Minute
)

// ParentGateService asks a sum a young child cannot do and, for the right
// answer, hands out a ten-minute token bound to the user and session. It is an
// age gate, not authentication. Without Redis it refuses (fail closed).
type ParentGateService struct {
	rdb *redis.Client
	now func() time.Time
}

func NewParentGateService(rdb *redis.Client) *ParentGateService {
	return &ParentGateService{rdb: rdb, now: time.Now}
}

// SetClock replaces the clock in tests.
func (s *ParentGateService) SetClock(now func() time.Time) { s.now = now }

type GateChallenge struct {
	ID        uuid.UUID `json:"challenge_id"`
	Question  string    `json:"question"`
	ExpiresAt time.Time `json:"expires_at"`
}

type GateToken struct {
	Token     string    `json:"gate_token"`
	ExpiresAt time.Time `json:"expires_at"`
}

func gateUnavailable() *PpError {
	return ppFail(http.StatusServiceUnavailable, "GATE_UNAVAILABLE", "try again later")
}

func gateExpired() *PpError {
	return ppFail(http.StatusGone, "GATE_CHALLENGE_EXPIRED", "ask for a new question")
}

func ppTooMany(code string, wait time.Duration) *PpError {
	seconds := int((wait + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return ppFail(http.StatusTooManyRequests, code, "too many attempts", "retry_after_s", seconds)
}

func randomInt(lo, hi int64) (int64, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(hi-lo+1))
	if err != nil {
		return 0, err
	}
	return lo + n.Int64(), nil
}

// ppHMAC is hex HMAC-SHA256 under a key derived from JWT_SECRET for label.
func ppHMAC(label, message string) (string, error) {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		return "", errors.New("JWT_SECRET is not set")
	}
	derive := hmac.New(sha256.New, []byte(secret))
	derive.Write([]byte(label))
	mac := hmac.New(sha256.New, derive.Sum(nil))
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// lockedFor reports how long the user's gate stays locked.
func (s *ParentGateService) lockedFor(ctx context.Context, userID uuid.UUID) error {
	if s.rdb == nil {
		return gateUnavailable()
	}
	ttl, err := s.rdb.TTL(ctx, "pgate:lock:"+userID.String()).Result()
	if err != nil {
		return gateUnavailable()
	}
	if ttl > 0 {
		return ppTooMany("GATE_LOCKED", ttl)
	}
	return nil
}

// bump increments a counter that expires window after its first use.
func bump(ctx context.Context, rdb *redis.Client, key string, window time.Duration) (int64, error) {
	n, err := rdb.Incr(ctx, key).Result()
	if err != nil {
		return 0, err
	}
	ttl, err := rdb.TTL(ctx, key).Result()
	if err != nil {
		return 0, err
	}
	if ttl < 0 {
		err = rdb.Expire(ctx, key, window).Err()
	}
	return n, err
}

// Challenge creates a question for this user and session.
func (s *ParentGateService) Challenge(ctx context.Context, userID uuid.UUID, sessionID string) (*GateChallenge, error) {
	if err := s.lockedFor(ctx, userID); err != nil {
		return nil, err
	}
	rateKey := "pgate:rate:" + userID.String()
	n, err := bump(ctx, s.rdb, rateKey, gateChallengeWindow)
	if err != nil {
		return nil, gateUnavailable()
	}
	if n > gateChallengeLimit {
		return nil, ppTooMany("RATE_LIMITED", s.rdb.TTL(ctx, rateKey).Val())
	}
	a, err := randomInt(12, 29)
	if err != nil {
		return nil, err
	}
	b, err := randomInt(3, 9)
	if err != nil {
		return nil, err
	}
	id := uuid.New()
	answer, err := ppHMAC("arunika/pp-gate-answer", id.String()+":"+strconv.FormatInt(a*b, 10))
	if err != nil {
		return nil, err
	}
	key := "pgate:ch:" + id.String()
	pipe := s.rdb.TxPipeline()
	pipe.HSet(ctx, key, "uid", userID.String(), "sid", sessionID, "answer", answer, "attempts", 0)
	pipe.Expire(ctx, key, gateChallengeTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, gateUnavailable()
	}
	return &GateChallenge{
		ID: id, Question: fmt.Sprintf("%d × %d", a, b),
		ExpiresAt: s.now().Add(gateChallengeTTL).UTC().Truncate(time.Second),
	}, nil
}

// Verify checks an answer. Attempts are counted before the answer is compared,
// so parallel guesses cannot exceed the limits.
func (s *ParentGateService) Verify(ctx context.Context, userID uuid.UUID, sessionID string, challengeID uuid.UUID, answer int) (*GateToken, error) {
	if err := s.lockedFor(ctx, userID); err != nil {
		return nil, err
	}
	key := "pgate:ch:" + challengeID.String()
	stored, err := s.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, gateUnavailable()
	}
	if stored["uid"] != userID.String() || stored["sid"] != sessionID || stored["answer"] == "" {
		return nil, gateExpired()
	}
	wrongKey, lockKey := "pgate:wrong:"+userID.String(), "pgate:lock:"+userID.String()
	wrong, err := bump(ctx, s.rdb, wrongKey, gateWrongWindow)
	if err != nil {
		return nil, gateUnavailable()
	}
	lock := func() error {
		if err := s.rdb.Set(ctx, lockKey, 1, gateLockTTL).Err(); err != nil {
			return gateUnavailable()
		}
		return ppTooMany("GATE_LOCKED", gateLockTTL)
	}
	if wrong > gateWrongLimit {
		return nil, lock()
	}
	attempts, err := s.rdb.HIncrBy(ctx, key, "attempts", 1).Result()
	if err != nil {
		return nil, gateUnavailable()
	}
	if attempts > gateTriesPerTask {
		s.rdb.Del(ctx, key)
		return nil, gateExpired()
	}
	given, err := ppHMAC("arunika/pp-gate-answer", challengeID.String()+":"+strconv.Itoa(answer))
	if err != nil {
		return nil, err
	}
	if !hmac.Equal([]byte(given), []byte(stored["answer"])) {
		if attempts >= gateTriesPerTask {
			s.rdb.Del(ctx, key)
		}
		if wrong >= gateWrongLimit {
			return nil, lock()
		}
		return nil, ppFail(http.StatusUnprocessableEntity, "GATE_WRONG", "wrong answer",
			"attempts_left", int(gateTriesPerTask-attempts))
	}
	// Only the request that removes the challenge gets a token.
	removed, err := s.rdb.Del(ctx, key).Result()
	if err != nil {
		return nil, gateUnavailable()
	}
	if removed != 1 {
		return nil, gateExpired()
	}
	s.rdb.Decr(ctx, wrongKey)

	now := s.now()
	token, err := signPurposeTokenAt(purposeParentGate,
		purposeClaims{UserID: userID.String(), SID: sessionID}, gateTokenTTL, now)
	if err != nil {
		return nil, err
	}
	return &GateToken{Token: token, ExpiresAt: now.Add(gateTokenTTL).UTC().Truncate(time.Second)}, nil
}

// VerifyToken returns who a gate token was minted for. It needs no Redis.
func (s *ParentGateService) VerifyToken(raw string) (userID, sessionID string, err error) {
	c, err := parsePurposeTokenAt(purposeParentGate, raw, s.now)
	if err != nil {
		return "", "", err
	}
	return c.UserID, c.SID, nil
}
