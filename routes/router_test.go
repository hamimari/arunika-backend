package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redismock/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"arunika_backend/registry"
)

func setupRouterDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	dialector := postgres.New(postgres.Config{Conn: db, DriverName: "postgres"})
	gormDB, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	return gormDB, mock
}

// TestRoutes_AdminEndpointsRegistered verifies that all admin routes return
// something other than 404, proving they are registered in the router.
// The requests will return 401 (missing/invalid auth) — that's expected and correct.
func TestRoutes_AdminEndpointsRegistered(t *testing.T) {
	db, _ := setupRouterDB(t)
	rdb, _ := redismock.NewClientMock()
	reg := registry.NewServiceRegistry(db, rdb)
	r := SetupRouter(reg, rdb, db)

	routes := []struct {
		method string
		path   string
	}{
		// Auth
		{http.MethodPost, "/admin/auth/login"},
		{http.MethodPost, "/admin/auth/refresh"},
		{http.MethodPost, "/admin/auth/logout"},
		// Analytics
		{http.MethodGet, "/admin/analytics/dau"},
		{http.MethodGet, "/admin/analytics/new-users"},
		{http.MethodGet, "/admin/analytics/popular-features"},
		{http.MethodGet, "/admin/analytics/payments"},
		{http.MethodGet, "/admin/analytics/subscription-stats"},
		// Payments
		{http.MethodGet, "/admin/payments"},
		{http.MethodGet, "/admin/payments/some-id"},
		// Users
		{http.MethodGet, "/admin/users"},
		{http.MethodGet, "/admin/users/some-id"},
		{http.MethodPatch, "/admin/users/some-id/permission"},
		// Campaigns
		{http.MethodGet, "/admin/campaigns"},
		{http.MethodPost, "/admin/campaigns"},
		// Feature flags
		{http.MethodGet, "/admin/feature-flags"},
		{http.MethodPatch, "/admin/feature-flags/qr_scan"},
		// Banners (admin)
		{http.MethodGet, "/admin/content/banners"},
		{http.MethodPost, "/admin/content/banners"},
		{http.MethodGet, "/admin/content/banners/some-id"},
		{http.MethodPut, "/admin/content/banners/some-id"},
		{http.MethodDelete, "/admin/content/banners/some-id"},
		{http.MethodPatch, "/admin/content/banners/some-id/visibility"},
		{http.MethodPatch, "/admin/content/banners/some-id/active"},
		// Content — Fairy Tales
		{http.MethodGet, "/admin/content/fairy-tales"},
		{http.MethodPost, "/admin/content/fairy-tales"},
		{http.MethodGet, "/admin/content/fairy-tales/some-id"},
		{http.MethodPut, "/admin/content/fairy-tales/some-id"},
		{http.MethodDelete, "/admin/content/fairy-tales/some-id"},
		{http.MethodPatch, "/admin/content/fairy-tales/some-id/visibility"},
		// Content — AR Cards
		{http.MethodGet, "/admin/content/ar-cards"},
		{http.MethodPost, "/admin/content/ar-cards"},
		// Content — Tracing Items
		{http.MethodGet, "/admin/content/tracing-items"},
		{http.MethodPost, "/admin/content/tracing-items"},
		// Content — Counting Questions
		{http.MethodGet, "/admin/content/counting-questions"},
		{http.MethodPost, "/admin/content/counting-questions"},
		// Content — Badges
		{http.MethodGet, "/admin/content/badges"},
		{http.MethodPost, "/admin/content/badges"},
		// Content — Categories
		{http.MethodGet, "/admin/content/categories"},
		{http.MethodPost, "/admin/content/categories"},
	}

	for _, tc := range routes {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, nil)
			r.ServeHTTP(w, req)
			// 404 means the route is NOT registered — any other status is acceptable.
			assert.NotEqual(t, http.StatusNotFound, w.Code,
				"route %s %s returned 404 — it is not registered in the router", tc.method, tc.path)
		})
	}
}

// TestRoutes_PublicBannersEndpoint verifies the mobile-facing banner endpoint.
func TestRoutes_PublicBannersEndpoint(t *testing.T) {
	db, _ := setupRouterDB(t)
	rdb, _ := redismock.NewClientMock()
	reg := registry.NewServiceRegistry(db, rdb)
	r := SetupRouter(reg, rdb, db)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/banners", nil)
	r.ServeHTTP(w, req)

	assert.NotEqual(t, http.StatusNotFound, w.Code)
}

// TestRoutes_EmailVerificationEndpointsRegistered covers the two routes added
// with email verification. GET /auth/verify-email takes no auth — it is
// opened from a mail client, where the token in the query string is the
// credential — so it must not 404 or 401 with no header.
func TestRoutes_EmailVerificationEndpointsRegistered(t *testing.T) {
	// Without a secret, JWTAuthMiddleware short-circuits to 500
	// ("server misconfiguration") before it ever looks at the Authorization
	// header — so the auth assertion below would be vacuous.
	t.Setenv("JWT_SECRET", "test-secret-key-at-least-32-chars!!")

	db, _ := setupRouterDB(t)
	rdb, _ := redismock.NewClientMock()
	reg := registry.NewServiceRegistry(db, rdb)
	r := SetupRouter(reg, rdb, db)

	t.Run("verify-email is public", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/auth/verify-email?token=nope", nil)
		r.ServeHTTP(w, req)

		assert.NotEqual(t, http.StatusNotFound, w.Code, "route is not registered")
		assert.NotEqual(t, http.StatusUnauthorized, w.Code,
			"verify-email must be reachable without an Authorization header")
	})

	t.Run("resend-verification requires auth", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/auth/resend-verification", nil)
		r.ServeHTTP(w, req)

		assert.NotEqual(t, http.StatusNotFound, w.Code, "route is not registered")
		assert.Equal(t, http.StatusUnauthorized, w.Code,
			"resend-verification must reject an unauthenticated caller")
	})
}

// TestAllowedOrigins covers parsing CORS_ALLOWED_ORIGINS.
func TestAllowedOrigins(t *testing.T) {
	assert.Equal(t, []string{"*"}, allowedOrigins(""), "unset allows any origin")
	assert.Equal(t, []string{"*"}, allowedOrigins(" , "))
	assert.Equal(t,
		[]string{"https://admin.haloarunika.com", "https://haloarunika.com"},
		allowedOrigins(" https://admin.haloarunika.com/ ,https://haloarunika.com"))
}

// TestRoutes_CORSRestrictsOrigins checks that a configured list lets the
// backoffice through and gives any other site no CORS grant.
func TestRoutes_CORSRestrictsOrigins(t *testing.T) {
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://admin.haloarunika.com,https://haloarunika.com")

	db, _ := setupRouterDB(t)
	rdb, _ := redismock.NewClientMock()
	reg := registry.NewServiceRegistry(db, rdb)
	r := SetupRouter(reg, rdb, db)

	preflight := func(origin string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodOptions, "/admin/auth/login", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", http.MethodPost)
		r.ServeHTTP(w, req)
		return w
	}

	ok := preflight("https://admin.haloarunika.com")
	assert.Equal(t, "https://admin.haloarunika.com", ok.Header().Get("Access-Control-Allow-Origin"))

	other := preflight("https://evil.example")
	assert.Empty(t, other.Header().Get("Access-Control-Allow-Origin"))
}

// Rate limits key on ClientIP, so X-Forwarded-For may only be honoured when
// it comes from the reverse proxy, never from an arbitrary client.
func TestRoutes_ClientIPIgnoresForwardedForFromUntrustedPeers(t *testing.T) {
	db, _ := setupRouterDB(t)
	rdb, _ := redismock.NewClientMock()
	reg := registry.NewServiceRegistry(db, rdb)
	r := SetupRouter(reg, rdb, db)
	r.GET("/__client-ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })

	cases := []struct{ remote, want string }{
		{"203.0.113.5:4000", "203.0.113.5"}, // direct client: header ignored
		{"172.18.0.1:4000", "198.51.100.7"}, // Caddy via the Docker bridge
		{"127.0.0.1:4000", "198.51.100.7"},  // Caddy on loopback
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/__client-ip", nil)
		req.RemoteAddr = tc.remote
		req.Header.Set("X-Forwarded-For", "198.51.100.7")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, tc.want, w.Body.String(), tc.remote)
	}
}

func TestTrustedProxies(t *testing.T) {
	assert.Equal(t, defaultTrustedProxies, trustedProxies(""))
	assert.Nil(t, trustedProxies("none"))
	assert.Equal(t, []string{"10.0.0.2", "172.20.0.0/16"}, trustedProxies(" 10.0.0.2 , 172.20.0.0/16 "))
}

func TestRoutes_InvalidTrustedProxiesStopsStartup(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "not-an-ip")

	db, _ := setupRouterDB(t)
	rdb, _ := redismock.NewClientMock()
	reg := registry.NewServiceRegistry(db, rdb)

	assert.Panics(t, func() { SetupRouter(reg, rdb, db) })
}

func TestRoutes_AssetUploadGoneWhenUploadsDisabled(t *testing.T) {
	secret := "test-secret-key-at-least-32-chars!!"
	t.Setenv("JWT_SECRET", secret)
	t.Setenv("MEDIA_UPLOADS_ENABLED", "")

	db, _ := setupRouterDB(t)
	rdb, _ := redismock.NewClientMock()
	reg := registry.NewServiceRegistry(db, rdb)
	r := SetupRouter(reg, rdb, db)

	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "admin-1", "role": "admin", "jti": "jti-1",
		"exp": time.Now().Add(time.Minute).Unix(),
	}).SignedString([]byte(secret))
	require.NoError(t, err)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/assets", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusGone, w.Code)
	assert.Contains(t, w.Body.String(), "UPLOADS_DISABLED")
}
