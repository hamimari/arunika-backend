package middlewares

import (
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"arunika_backend/models"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// ParentGateHeader carries the token of the server parent gate.
const ParentGateHeader = "X-Parent-Gate"

// RequireParentGate lets a request through only with a gate token minted for
// the same user and the same session as the access token. verify checks the
// signature, purpose and expiry.
func RequireParentGate(verify func(token string) (userID, sessionID string, err error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, sid, err := verify(c.GetHeader(ParentGateHeader))
		if err != nil || uid == "" || sid == "" || uid != c.GetString("userID") || sid != c.GetString("sid") {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "parent gate required", "code": "PARENT_GATE_REQUIRED"})
			return
		}
		c.Next()
	}
}

// UserRateLimit limits a route per signed-in user (or admin). With failClosed,
// an unreachable Redis refuses the request instead of letting it through.
func UserRateLimit(rdb *redis.Client, prefix string, limit int, window time.Duration, failClosed bool) gin.HandlerFunc {
	return keyedRateLimit(rdb, limit, window, failClosed, func(c *gin.Context) string {
		id := c.GetString("userID")
		if id == "" {
			id = c.GetString("adminID")
		}
		return "ratelimit:" + prefix + ":" + id
	})
}

// clientNetwork is the address a limit is keyed by. An IPv6 subscriber holds a
// whole /64, so single addresses would be free to rotate.
func clientNetwork(address string) string {
	ip := net.ParseIP(address)
	if ip == nil || ip.To4() != nil {
		return address
	}
	return ip.Mask(net.CIDRMask(64, 128)).String()
}

// IPRateLimit is the same, per client address (per /64 for IPv6).
func IPRateLimit(rdb *redis.Client, prefix string, limit int, window time.Duration, failClosed bool) gin.HandlerFunc {
	return keyedRateLimit(rdb, limit, window, failClosed, func(c *gin.Context) string {
		return "ratelimit:" + prefix + ":ip:" + clientNetwork(c.ClientIP())
	})
}

func keyedRateLimit(rdb *redis.Client, limit int, window time.Duration, failClosed bool, keyOf func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		count, ttl, err := countRequest(c.Request.Context(), rdb, keyOf(c), window)
		if err != nil {
			if failClosed {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "try again later", "code": "LIMITER_UNAVAILABLE"})
				return
			}
			c.Next()
			return
		}
		if count > int64(limit) {
			retry := int(math.Ceil(ttl.Seconds()))
			c.Header("Retry-After", strconv.Itoa(retry))
			c.AbortWithStatusJSON(http.StatusTooManyRequests,
				gin.H{"error": "too many requests", "code": "RATE_LIMITED", "retry_after_s": retry})
			return
		}
		c.Next()
	}
}

func countRequest(ctx context.Context, rdb *redis.Client, key string, window time.Duration) (int64, time.Duration, error) {
	if rdb == nil {
		return 0, 0, errors.New("redis is not configured")
	}
	count, err := rdb.Incr(ctx, key).Result()
	if err != nil {
		return 0, 0, err
	}
	ttl, err := rdb.TTL(ctx, key).Result()
	if err != nil {
		return 0, 0, err
	}
	// Covers the first hit and a key that lost its expiry.
	if ttl < 0 {
		if err := rdb.Expire(ctx, key, window).Err(); err != nil {
			return 0, 0, err
		}
		ttl = window
	}
	return count, ttl, nil
}

// FlagCacheTTL is how long a flag value is reused.
const FlagCacheTTL = 30 * time.Second

// RequireFlag refuses the route while the flag is off. A read error counts as
// off and is not cached.
func RequireFlag(isEnabled func(key string) (bool, error), key string) gin.HandlerFunc {
	return requireFlag(isEnabled, key, time.Now)
}

func requireFlag(isEnabled func(string) (bool, error), key string, now func() time.Time) gin.HandlerFunc {
	var (
		mu    sync.Mutex
		on    bool
		until time.Time
	)
	read := func() bool {
		mu.Lock()
		defer mu.Unlock()
		if now().Before(until) {
			return on
		}
		v, err := isEnabled(key)
		if err != nil {
			return false
		}
		on, until = v, now().Add(FlagCacheTTL)
		return on
	}
	return func(c *gin.Context) {
		if !read() {
			c.AbortWithStatusJSON(http.StatusForbidden,
				gin.H{"error": "feature is not available", "code": "FEATURE_DISABLED", "flag": key})
			return
		}
		c.Next()
	}
}

// RequireAdminFeatureRole allows an admin holding any of the feature roles. It
// reads the database on every request, so a revoked grant stops at once. Must
// run after AdminAuthMiddleware.
func RequireAdminFeatureRole(db *gorm.DB, roles ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var n int64
		err := db.Model(&models.AdminFeatureRole{}).
			Joins("JOIN admin_users a ON a.id = admin_feature_roles.admin_id AND a.is_deleted = false").
			Where("admin_feature_roles.admin_id = ? AND admin_feature_roles.role IN ?", c.GetString("adminID"), roles).
			Count(&n).Error
		if err != nil || n == 0 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "role required", "code": "ROLE_REQUIRED"})
			return
		}
		c.Next()
	}
}
