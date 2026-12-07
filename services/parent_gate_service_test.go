package services

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newGate(t *testing.T) (*ParentGateService, *miniredis.Miniredis) {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-secret-which-is-long-enough-32b")
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return NewParentGateService(rdb), mr
}

func gateAnswer(t *testing.T, question string) int {
	t.Helper()
	parts := strings.Split(question, " × ")
	require.Len(t, parts, 2)
	a, err := strconv.Atoi(parts[0])
	require.NoError(t, err)
	b, err := strconv.Atoi(parts[1])
	require.NoError(t, err)
	require.True(t, a >= 12 && a <= 29 && b >= 3 && b <= 9, question)
	return a * b
}

func gateCode(t *testing.T, err error) string {
	t.Helper()
	var pe *PpError
	require.True(t, errors.As(err, &pe), "got %v", err)
	return pe.Code
}

func TestGateCorrectAnswer(t *testing.T) {
	gate, mr := newGate(t)
	ctx, user := context.Background(), uuid.New()
	ch, err := gate.Challenge(ctx, user, "s1")
	require.NoError(t, err)
	// Only a keyed hash of the answer is kept.
	assert.NotEqual(t, strconv.Itoa(gateAnswer(t, ch.Question)), mr.HGet("pgate:ch:"+ch.ID.String(), "answer"))

	token, err := gate.Verify(ctx, user, "s1", ch.ID, gateAnswer(t, ch.Question))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(10*time.Minute), token.ExpiresAt, 5*time.Second)
	uid, sid, err := gate.VerifyToken(token.Token)
	require.NoError(t, err)
	assert.Equal(t, user.String(), uid)
	assert.Equal(t, "s1", sid)

	_, err = gate.Verify(ctx, user, "s1", ch.ID, gateAnswer(t, ch.Question))
	assert.Equal(t, "GATE_CHALLENGE_EXPIRED", gateCode(t, err), "a challenge works once")
	_, _, err = gate.VerifyToken("not-a-token")
	assert.Error(t, err)
}

func TestGateThreeWrongKillChallenge(t *testing.T) {
	gate, _ := newGate(t)
	ctx, user := context.Background(), uuid.New()
	ch, err := gate.Challenge(ctx, user, "s1")
	require.NoError(t, err)
	for left := 2; left >= 0; left-- {
		_, err = gate.Verify(ctx, user, "s1", ch.ID, 1)
		var pe *PpError
		require.True(t, errors.As(err, &pe))
		assert.Equal(t, "GATE_WRONG", pe.Code)
		assert.Equal(t, left, pe.Extra["attempts_left"])
	}
	_, err = gate.Verify(ctx, user, "s1", ch.ID, gateAnswer(t, ch.Question))
	assert.Equal(t, "GATE_CHALLENGE_EXPIRED", gateCode(t, err))
}

func TestGateLockAfterTenWrongAnswers(t *testing.T) {
	gate, mr := newGate(t)
	ctx, user := context.Background(), uuid.New()
	var last error
	for i := 0; i < 10; i++ {
		ch, err := gate.Challenge(ctx, user, "s1")
		require.NoError(t, err)
		_, last = gate.Verify(ctx, user, "s1", ch.ID, 1)
	}
	assert.Equal(t, "GATE_LOCKED", gateCode(t, last))
	_, err := gate.Challenge(ctx, user, "s1")
	assert.Equal(t, "GATE_LOCKED", gateCode(t, err))
	_, err = gate.Verify(ctx, user, "s1", uuid.New(), 1)
	assert.Equal(t, "GATE_LOCKED", gateCode(t, err))
	_, err = gate.Challenge(ctx, uuid.New(), "s2")
	assert.NoError(t, err, "another account is not locked")

	mr.FastForward(15*time.Minute + time.Second)
	_, err = gate.Challenge(ctx, user, "s1")
	assert.NoError(t, err)
}

func TestGateChallengeBelongsToUserAndSession(t *testing.T) {
	gate, _ := newGate(t)
	ctx, user := context.Background(), uuid.New()
	ch, err := gate.Challenge(ctx, user, "s1")
	require.NoError(t, err)
	answer := gateAnswer(t, ch.Question)
	_, err = gate.Verify(ctx, uuid.New(), "s1", ch.ID, answer)
	assert.Equal(t, "GATE_CHALLENGE_EXPIRED", gateCode(t, err))
	_, err = gate.Verify(ctx, user, "s2", ch.ID, answer)
	assert.Equal(t, "GATE_CHALLENGE_EXPIRED", gateCode(t, err))
	_, err = gate.Verify(ctx, user, "s1", ch.ID, answer)
	assert.NoError(t, err)
}

func TestGateChallengeAndTokenExpire(t *testing.T) {
	gate, mr := newGate(t)
	ctx, user := context.Background(), uuid.New()
	ch, err := gate.Challenge(ctx, user, "s1")
	require.NoError(t, err)
	mr.FastForward(2*time.Minute + time.Second)
	_, err = gate.Verify(ctx, user, "s1", ch.ID, gateAnswer(t, ch.Question))
	assert.Equal(t, "GATE_CHALLENGE_EXPIRED", gateCode(t, err))

	now := time.Now()
	gate.SetClock(func() time.Time { return now })
	ch, err = gate.Challenge(ctx, user, "s1")
	require.NoError(t, err)
	token, err := gate.Verify(ctx, user, "s1", ch.ID, gateAnswer(t, ch.Question))
	require.NoError(t, err)
	gate.SetClock(func() time.Time { return now.Add(9 * time.Minute) })
	_, _, err = gate.VerifyToken(token.Token)
	assert.NoError(t, err)
	gate.SetClock(func() time.Time { return now.Add(10*time.Minute + 2*time.Second) })
	_, _, err = gate.VerifyToken(token.Token)
	assert.Error(t, err)
}

func TestGateChallengeRateLimit(t *testing.T) {
	gate, _ := newGate(t)
	ctx, user := context.Background(), uuid.New()
	for i := 0; i < 20; i++ {
		_, err := gate.Challenge(ctx, user, "s1")
		require.NoError(t, err)
	}
	_, err := gate.Challenge(ctx, user, "s1")
	assert.Equal(t, "RATE_LIMITED", gateCode(t, err))
}

func TestGateRedisDownUnavailable(t *testing.T) {
	gate, mr := newGate(t)
	ctx, user := context.Background(), uuid.New()
	ch, err := gate.Challenge(ctx, user, "s1")
	require.NoError(t, err)
	mr.SetError("down")
	_, err = gate.Challenge(ctx, user, "s1")
	assert.Equal(t, "GATE_UNAVAILABLE", gateCode(t, err))
	_, err = gate.Verify(ctx, user, "s1", ch.ID, gateAnswer(t, ch.Question))
	assert.Equal(t, "GATE_UNAVAILABLE", gateCode(t, err))

	none := NewParentGateService(nil)
	_, err = none.Challenge(ctx, user, "s1")
	assert.Equal(t, "GATE_UNAVAILABLE", gateCode(t, err))
}
