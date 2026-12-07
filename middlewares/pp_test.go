package middlewares

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func ppRun(set map[string]string, mw gin.HandlerFunc, header map[string]string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/x", func(c *gin.Context) {
		for k, v := range set {
			c.Set(k, v)
		}
	}, mw, func(c *gin.Context) { c.Status(http.StatusOK) })
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	r.ServeHTTP(w, req)
	return w
}

func TestRequireParentGate(t *testing.T) {
	verify := func(token string) (string, string, error) {
		switch token {
		case "good":
			return "u1", "s1", nil
		case "empty":
			return "", "", nil
		}
		return "", "", errors.New("bad")
	}
	run := func(uid, sid, token string) int {
		return ppRun(map[string]string{"userID": uid, "sid": sid}, RequireParentGate(verify),
			map[string]string{ParentGateHeader: token}).Code
	}
	assert.Equal(t, 200, run("u1", "s1", "good"))
	assert.Equal(t, 403, run("u2", "s1", "good"), "another user")
	assert.Equal(t, 403, run("u1", "s2", "good"), "another session")
	assert.Equal(t, 403, run("u1", "s1", ""), "missing")
	assert.Equal(t, 403, run("", "", "empty"), "empty claims never match an empty context")
}

func TestUserRateLimit(t *testing.T) {
	rdb, mr := newRedisClient(t)
	mw := UserRateLimit(rdb, "t", 2, time.Minute, true)
	a, b := map[string]string{"userID": "a"}, map[string]string{"adminID": "b"}
	assert.Equal(t, 200, ppRun(a, mw, nil).Code)
	assert.Equal(t, 200, ppRun(a, mw, nil).Code)
	w := ppRun(a, mw, nil)
	assert.Equal(t, 429, w.Code)
	assert.Equal(t, "60", w.Header().Get("Retry-After"))
	assert.Contains(t, w.Body.String(), `"code":"RATE_LIMITED"`)
	assert.Contains(t, w.Body.String(), `"retry_after_s":60`)
	assert.Equal(t, 200, ppRun(b, mw, nil).Code, "another account has its own count")
	assert.True(t, mr.Exists("ratelimit:t:a"))

	mr.Set("ratelimit:t:c", "1") // a key that lost its expiry gets one back
	assert.Equal(t, 200, ppRun(map[string]string{"userID": "c"}, mw, nil).Code)
	assert.Equal(t, time.Minute, mr.TTL("ratelimit:t:c"))

	mr.Close()
	assert.Equal(t, 503, ppRun(a, mw, nil).Code, "fail closed")
	assert.Equal(t, 200, ppRun(a, UserRateLimit(rdb, "t", 2, time.Minute, false), nil).Code, "fail open")
	assert.Equal(t, 503, ppRun(a, IPRateLimit(nil, "t", 2, time.Minute, true), nil).Code)
}

func TestIPRateLimit(t *testing.T) {
	rdb, _ := newRedisClient(t)
	mw := IPRateLimit(rdb, "ip", 1, time.Minute, false)
	assert.Equal(t, 200, ppRun(nil, mw, nil).Code)
	assert.Equal(t, 429, ppRun(nil, mw, nil).Code)
}

func TestRequireFlag_CachesAndFailsClosed(t *testing.T) {
	now := time.Unix(1000, 0)
	on, fail, reads := true, false, 0
	mw := requireFlag(func(string) (bool, error) {
		reads++
		if fail {
			return true, errors.New("db down")
		}
		return on, nil
	}, "pp_sharing", func() time.Time { return now })

	assert.Equal(t, 200, ppRun(nil, mw, nil).Code)
	on = false
	assert.Equal(t, 200, ppRun(nil, mw, nil).Code, "cached")
	assert.Equal(t, 1, reads)
	now = now.Add(FlagCacheTTL + time.Second)
	w := ppRun(nil, mw, nil)
	assert.Equal(t, 403, w.Code)
	assert.Contains(t, w.Body.String(), `"flag":"pp_sharing"`)

	now = now.Add(FlagCacheTTL + time.Second)
	on, fail = true, true
	assert.Equal(t, 403, ppRun(nil, mw, nil).Code, "an error is off")
	fail = false
	assert.Equal(t, 200, ppRun(nil, mw, nil).Code, "and is not cached")
	assert.Equal(t, 200, ppRun(nil, RequireFlag(func(string) (bool, error) { return true, nil }, "x"), nil).Code)
}

func TestRequireAdminFeatureRole(t *testing.T) {
	run := func(count int, dbErr error) int {
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()
		db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}),
			&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		require.NoError(t, err)
		q := mock.ExpectQuery(`SELECT count\(\*\) FROM "admin_feature_roles"`)
		if dbErr != nil {
			q.WillReturnError(dbErr)
		} else {
			q.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(count))
		}
		return ppRun(map[string]string{"adminID": "a"}, RequireAdminFeatureRole(db, "pp_content"), nil).Code
	}
	assert.Equal(t, 200, run(1, nil))
	assert.Equal(t, 403, run(0, nil))
	assert.Equal(t, 403, run(0, errors.New("down")))
}

// One IPv6 subscriber holds a whole /64, so it counts as one client.
func TestIPRateLimitGroupsIPv6By64(t *testing.T) {
	rdb, _ := newRedisClient(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/", IPRateLimit(rdb, "v6", 1, time.Minute, true), func(c *gin.Context) { c.Status(http.StatusOK) })
	call := func(remote string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = remote
		engine.ServeHTTP(w, req)
		return w.Code
	}
	assert.Equal(t, http.StatusOK, call("[2001:db8:1:2::1]:1000"))
	assert.Equal(t, http.StatusTooManyRequests, call("[2001:db8:1:2:ffff::9]:1000"))
	assert.Equal(t, http.StatusOK, call("[2001:db8:1:3::1]:1000"))
	assert.Equal(t, http.StatusOK, call("203.0.113.1:1000"))
	assert.Equal(t, http.StatusOK, call("203.0.113.2:1000"))
}
