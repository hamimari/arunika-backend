package services

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Per-account login lockout. The per-IP rate limit on the login routes stops
// one client hammering; this stops many clients (or one rotating IPs)
// guessing the password of a single account.
const (
	LoginMaxFailures   = 10
	LoginLockoutWindow = 15 * time.Minute
)

// ErrLoginLocked means the account has had too many failed sign-ins
// recently; the caller answers 429 and the lock lapses on its own.
var ErrLoginLocked = errors.New("too many failed sign-in attempts, try again later")

type loginLockout struct {
	rdb   *redis.Client
	scope string // "user", "admin" or "reauth", so counters are not shared
	// max overrides LoginMaxFailures when set (re-auth allows fewer tries).
	max int
}

func (l loginLockout) limit() int {
	if l.max > 0 {
		return l.max
	}
	return LoginMaxFailures
}

func (l loginLockout) key(email string) string {
	return "login-failures:" + l.scope + ":" + strings.ToLower(strings.TrimSpace(email))
}

// locked reports whether the account is locked. Redis errors fail open: an
// outage must not lock everyone out.
func (l loginLockout) locked(email string) bool {
	if l.rdb == nil {
		return false
	}
	n, err := l.rdb.Get(context.Background(), l.key(email)).Int()
	return err == nil && n >= l.limit()
}

// fail counts a failed attempt. The window starts at the first failure.
func (l loginLockout) fail(email string) {
	if l.rdb == nil {
		return
	}
	ctx := context.Background()
	k := l.key(email)
	if n, err := l.rdb.Incr(ctx, k).Result(); err == nil && n == 1 {
		l.rdb.Expire(ctx, k, LoginLockoutWindow)
	}
}

func (l loginLockout) reset(email string) {
	if l.rdb == nil {
		return
	}
	l.rdb.Del(context.Background(), l.key(email))
}
