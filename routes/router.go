package routes

import (
	"arunika_backend/handlers"
	"arunika_backend/middlewares"
	"arunika_backend/models"
	"arunika_backend/registry"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// allowedOrigins parses a comma-separated origin list. Unset means any origin,
// which keeps local development and the E2E stack working.
func allowedOrigins(raw string) []string {
	var origins []string
	for _, o := range strings.Split(raw, ",") {
		if o = strings.TrimSpace(o); o != "" {
			origins = append(origins, strings.TrimSuffix(o, "/"))
		}
	}
	if len(origins) == 0 {
		return []string{"*"}
	}
	return origins
}

// defaultTrustedProxies are the hops allowed to set X-Forwarded-For when
// TRUSTED_PROXIES is unset: loopback and the private ranges Docker bridge
// networks use, which is where Caddy reaches the app from. A request from
// any other address is keyed by its own address, whatever headers it sends.
var defaultTrustedProxies = []string{
	"127.0.0.1/32", "::1/128",
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
}

// trustedProxies parses TRUSTED_PROXIES (comma-separated IPs or CIDRs). The
// value "none" trusts no proxy, so ClientIP is always the socket address.
func trustedProxies(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultTrustedProxies
	}
	if strings.EqualFold(raw, "none") {
		return nil
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func SetupRouter(reg *registry.ServiceRegistry, rdb *redis.Client, db *gorm.DB) *gin.Engine {
	// Media tokens are part of the path, so those routes are never logged.
	r := gin.New()
	r.Use(gin.Recovery(), middlewares.AccessLogMiddleware(skipAccessLog))

	// Gin trusts every proxy by default, which made ClientIP — the key of
	// every rate limit — come from the client-controlled X-Forwarded-For.
	if err := r.SetTrustedProxies(trustedProxies(os.Getenv("TRUSTED_PROXIES"))); err != nil {
		panic(fmt.Sprintf("invalid TRUSTED_PROXIES: %v", err))
	}
	r.RemoteIPHeaders = []string{"X-Forwarded-For"}

	// Outermost middleware: panic recovery → consistent JSON errors
	r.Use(middlewares.ErrorMiddleware())
	// Security headers on every response
	r.Use(middlewares.SecurityHeadersMiddleware())
	// Global 1 MB request-body cap. Admin asset upload enforces its own cap.
	r.Use(middlewares.MaxBodyMiddleware(1<<20, "/admin/assets"))

	// CORS — only browsers enforce it (the mobile app sends no Origin), so in
	// production CORS_ALLOWED_ORIGINS lists the backoffice and landing sites.
	r.Use(cors.New(cors.Config{
		AllowOrigins:     allowedOrigins(os.Getenv("CORS_ALLOWED_ORIGINS")),
		AllowMethods:     []string{"GET", "POST", "PUT", "DELETE", "PATCH", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", middlewares.ParentGateHeader, "If-Match"},
		ExposeHeaders:    []string{"Content-Length", "ETag", "Retry-After"},
		AllowCredentials: false,
		MaxAge:           12 * time.Hour,
	}))

	// Health-check endpoint (unauthenticated — used by load balancers / uptime monitors)
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	authHandler := handlers.NewAuthHandler(reg.AuthService).WithAuthEvents(reg.AuthEventService)
	googleAuthHandler := handlers.NewGoogleAuthHandler(reg.GoogleAuthService)
	loginMethodsHandler := handlers.NewLoginMethodsHandler(reg.LoginMethodsService)
	auth := r.Group("/auth")
	{
		// Per-IP limits, generous enough for a carrier NAT. Repeated wrong
		// passwords for one account are also locked out per email, whatever
		// the IP (AuthService.ValidateCredentials).
		auth.POST("/login", middlewares.RateLimitMiddleware(rdb, "login", 30, 15*time.Minute), authHandler.Login)
		auth.POST("/signup", middlewares.RateLimitMiddleware(rdb, "signup", 10, time.Hour), authHandler.SignUp)
		// Answers whether an email or phone is registered, so the limit is
		// what keeps it from being used to enumerate accounts in bulk.
		auth.GET("/check-availability", middlewares.RateLimitMiddleware(rdb, "check-availability", 30, 15*time.Minute), authHandler.CheckAvailability)
		// No JWT middleware: an expired access token is exactly when a
		// refresh is needed, and the refresh token in the body is the
		// credential. Rate-limited so the endpoint can't be used to probe
		// for valid tokens.
		// The limit is per client IP and generous, since a carrier NAT can
		// put many legitimate users behind one address; a single app
		// refreshes at most once per access-token lifetime (15 minutes).
		auth.POST("/refresh-token", middlewares.RateLimitMiddleware(rdb, "refresh-token", 120, 15*time.Minute), authHandler.RefreshToken)
		auth.POST("/logout", middlewares.JWTAuthMiddleware(rdb), authHandler.Logout)
		// Opened from a mail client, so no auth: the token in the query
		// string is the credential. Renders an HTML confirmation page.
		auth.GET("/verify-email", authHandler.VerifyEmail)
		// Rate-limited to match forgot-password: without a limit this is a
		// mail-bombing primitive aimed at the signed-in user's address.
		auth.POST("/resend-verification",
			middlewares.JWTAuthMiddleware(rdb),
			middlewares.RateLimitMiddleware(rdb, "resend-verification", 5, 15*time.Minute),
			authHandler.ResendVerification)

		// Masuk dengan Google. Limits follow docs/rfc/masuk-dengan-google.md;
		// the ticket endpoints are also single-use per ticket.
		auth.POST("/google", middlewares.RateLimitMiddleware(rdb, "auth-google", 20, time.Minute), googleAuthHandler.SignIn)
		auth.POST("/google/link", middlewares.RateLimitMiddleware(rdb, "auth-google-link", 5, 15*time.Minute), googleAuthHandler.Link)
		auth.POST("/complete-signup", middlewares.RateLimitMiddleware(rdb, "complete-signup", 5, 15*time.Minute), googleAuthHandler.CompleteSignup)
		// Wrong answers also lock re-auth per user after 5 tries.
		auth.POST("/reauth",
			middlewares.JWTAuthMiddleware(rdb),
			middlewares.RateLimitMiddleware(rdb, "reauth", 20, 15*time.Minute),
			loginMethodsHandler.Reauth)
	}
	r.POST("/forgot-password", middlewares.RateLimitMiddleware(rdb, "forgot-password", 5, 15*time.Minute), authHandler.ForgotPassword)
	r.POST("/reset-password", middlewares.RateLimitMiddleware(rdb, "reset-password", 10, 15*time.Minute), authHandler.ResetPassword)
	// Serves the static reset-password page the emailed link opens — same
	// path as the POST above, different HTTP method, no conflict.
	r.GET("/reset-password", authHandler.ResetPasswordPage)

	userHandler := handlers.NewUserHandler(reg.UserService, reg.AccountDeletionService, reg.AuthService).
		WithConsent(reg.ConsentService).WithCart(reg.CartService).WithReauth(reg.LoginMethodsService)
	user := r.Group("/user")
	user.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		user.GET("/:id", userHandler.GetUserByID)
		user.PUT("", userHandler.UpdateUser)
		user.DELETE("/me", userHandler.DeleteAccount)
		user.POST("/consent", userHandler.RecordConsent)

		// Profil › Keamanan akun
		user.GET("/login-methods", loginMethodsHandler.List)
		user.POST("/login-methods/google", loginMethodsHandler.LinkGoogle)
		user.DELETE("/login-methods/:provider", loginMethodsHandler.Unlink)
		user.POST("/password", middlewares.RateLimitMiddleware(rdb, "set-password", 10, 15*time.Minute), loginMethodsHandler.SetPassword)
	}

	arHandler := handlers.NewArHandler(reg.ArService)
	r.GET("/ar/cards", middlewares.OptionalAuthMiddleware(rdb), arHandler.GetAll)
	r.GET("/ar/cards/:id", middlewares.OptionalAuthMiddleware(rdb), arHandler.FindById)
	r.GET("/ar/categories", arHandler.GetCategories)

	categoryHandler := handlers.NewCategoryHandler(reg.CategoryService)
	// Public: guests see the Belajar hub too.
	r.GET("/categories", categoryHandler.GetCategories)

	dongengHandler := handlers.NewDongengHandler(reg.DongengService)
	r.GET("/dongeng-categories", dongengHandler.GetCategories)
	r.GET("/fairy-tales", middlewares.OptionalAuthMiddleware(rdb), dongengHandler.GetFairyTales)
	r.GET("/fairy-tales/history", middlewares.JWTAuthMiddleware(rdb), dongengHandler.GetHistory)
	r.GET("/fairy-tales/:id", middlewares.OptionalAuthMiddleware(rdb), dongengHandler.GetFairyTaleByID)
	r.POST("/fairy-tales/:id/play", middlewares.OptionalAuthMiddleware(rdb), dongengHandler.RecordPlay)
	r.PUT("/fairy-tales/:id/play", middlewares.JWTAuthMiddleware(rdb), dongengHandler.UpdateProgressHandler)

	// Printable PDF — accessible to guests, but filtered to what the
	// requester is entitled to (see PrintableCardHandler.GetPrintablePDF).
	printableHandler := handlers.NewPrintableCardHandler(db, reg.ProductService, reg.EntitlementService)
	r.GET("/ar/printable-pdf", middlewares.OptionalAuthMiddleware(rdb), middlewares.RateLimitMiddleware(rdb, "printable-pdf", 10, time.Minute), printableHandler.GetPrintablePDF)

	// ── Tracing ──────────────────────────────────────────────────────────────
	tracingHandler := handlers.NewTracingHandler(reg.TracingService)
	tracing := r.Group("/tracing")
	tracing.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		tracing.GET("/items", tracingHandler.GetItems)
		tracing.POST("/progress", tracingHandler.SaveProgress)
	}

	// ── Counting ─────────────────────────────────────────────────────────────
	countingHandler := handlers.NewCountingHandler(reg.CountingService)
	counting := r.Group("/counting")
	counting.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		counting.GET("/questions", countingHandler.GetQuestions)
		counting.POST("/progress", middlewares.SubscriptionMiddleware(reg.DB), countingHandler.SaveProgress)
	}

	// ── Badges ───────────────────────────────────────────────────────────────
	badgeHandler := handlers.NewBadgeHandler(reg.BadgeService)
	r.GET("/badges", middlewares.JWTAuthMiddleware(rdb), badgeHandler.GetBadges)

	// ── Payment ──────────────────────────────────────────────────────────────
	paymentHandler := handlers.NewPaymentHandler(reg.PaymentService, reg.NotificationService, reg.PremiumPackService, reg.UserService, reg.ProductService, reg.FeatureFlagService)
	r.POST("/payment/webhook", paymentHandler.Webhook) // no JWT — called by Midtrans
	// No JWT — called by Google Cloud Pub/Sub, authenticated by the OIDC
	// token Pub/Sub attaches to push requests.
	r.POST("/payment/play/rtdn",
		middlewares.PubSubPushAuthMiddleware(os.Getenv("PUBSUB_PUSH_AUDIENCE"), os.Getenv("PUBSUB_PUSH_SERVICE_ACCOUNT"), middlewares.NewGoogleKeySource()),
		paymentHandler.PlayRTDN)
	payment := r.Group("/payment")
	payment.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		payment.POST("/create", paymentHandler.CreateTransaction)
		payment.POST("/create-product", paymentHandler.CreateProductTransaction)
		payment.POST("/play/create", paymentHandler.CreatePlayOrder)
		payment.POST("/play/create-product", paymentHandler.CreatePlayProductOrder)
		payment.POST("/play/verify", paymentHandler.VerifyPlayPurchase)
		payment.POST("/play/report-external", paymentHandler.ReportExternalTransaction)
	}

	// ── Orders ───────────────────────────────────────────────────────────────
	orderHandler := handlers.NewOrderHandler(reg.OrderService, reg.PaymentService)
	r.GET("/orders", middlewares.JWTAuthMiddleware(rdb), orderHandler.List)
	r.GET("/orders/:id", middlewares.JWTAuthMiddleware(rdb), orderHandler.GetByID)

	// ── Keranjang Belanja ────────────────────────────────────────────────────
	cartHandler := handlers.NewCartHandler(reg.CartService, reg.PaymentService)
	cart := r.Group("/cart")
	cart.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		cart.GET("", cartHandler.Get)
		cart.DELETE("", cartHandler.Clear)
		cart.POST("/items", cartHandler.AddItem)
		cart.DELETE("/items/:product_id", cartHandler.RemoveItem)
	}
	r.POST("/orders", middlewares.JWTAuthMiddleware(rdb), middlewares.RateLimitMiddleware(rdb, "orders", 10, time.Minute), cartHandler.CreateOrder)
	r.POST("/orders/:id/verify", middlewares.JWTAuthMiddleware(rdb), cartHandler.VerifyOrder)
	r.GET("/entitlements", middlewares.JWTAuthMiddleware(rdb), cartHandler.Entitlements)

	// ── App feature flags ─────────────────────────────────────────────────────
	featureFlagHandler := handlers.NewFeatureFlagHandler(reg.FeatureFlagService)
	r.GET("/app/feature-flags", featureFlagHandler.GetPublic)

	// ── Premium Packs ─────────────────────────────────────────────────────────
	premiumPackHandler := handlers.NewPremiumPackHandler(reg.PremiumPackService)
	// Public — no auth required, but OptionalAuthMiddleware attaches a userID
	// when a valid token is present so already-purchased content packs can be
	// filtered out of the response.
	r.GET("/premium/packs", middlewares.OptionalAuthMiddleware(rdb), premiumPackHandler.GetActivePacks)

	// ── Notifications ─────────────────────────────────────────────────────────
	notifHandler := handlers.NewNotificationHandler(reg.NotificationService)
	notif := r.Group("/notifications")
	notif.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		notif.GET("", notifHandler.GetNotifications)
		notif.PATCH("/:id/read", notifHandler.MarkRead)
		notif.POST("/token", notifHandler.RegisterToken)
		notif.GET("/preferences", notifHandler.Preferences)
		notif.PATCH("/preferences", notifHandler.UpdatePreferences)
	}

	// ── Growth ────────────────────────────────────────────────────────────────
	growthHandler := handlers.NewGrowthHandler(reg.GrowthService)
	growth := r.Group("/children/:childId/growth")
	growth.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		growth.GET("", growthHandler.Summary)
		growth.POST("/measurements", growthHandler.Create)
		growth.PATCH("/measurements/:id", growthHandler.Update)
		growth.DELETE("/measurements/:id", growthHandler.Delete)
		growth.POST("/measurements/:id/restore", growthHandler.Restore)
	}

	// Belajar Huruf (app). Every basic letter is free to signed-in users
	// (Berburu Huruf, design D8).
	hurufHandler := handlers.NewHurufHandler(reg.HurufService)
	huruf := r.Group("/learn/huruf")
	huruf.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		huruf.GET("/manifest", hurufHandler.Manifest)
		huruf.GET("/letters/:id", hurufHandler.Letter)
	}
	hurufProgress := r.Group("/children/:childId/huruf/progress")
	hurufProgress.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		hurufProgress.GET("", hurufHandler.Progress)
		hurufProgress.PUT("/:letterId", hurufHandler.UpdateProgress)
	}

	// Belajar Angka (app). Non-free numbers and levels need Akses Premium,
	// checked by AngkaService (402 PREMIUM_REQUIRED); a level whose
	// prerequisite isn't completed answers 409 LEVEL_LOCKED.
	angkaHandler := handlers.NewAngkaHandler(reg.AngkaService)
	angka := r.Group("/learn/angka")
	angka.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		angka.GET("/manifest", angkaHandler.Manifest)
		angka.GET("/numbers/:value", angkaHandler.Number)
		angka.GET("/levels/:id", angkaHandler.Level)
	}
	angkaChild := r.Group("/children/:childId/angka")
	angkaChild.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		angkaChild.GET("/progress", angkaHandler.Progress)
		angkaChild.POST("/sessions", angkaHandler.StartSession)
		angkaChild.PATCH("/sessions/:id", angkaHandler.RecordTry)
		angkaChild.POST("/sessions/:id/complete", angkaHandler.CompleteSession)
		angkaChild.GET("/report", angkaHandler.Report)
		angkaChild.POST("/tracing/:digit/complete", angkaHandler.CompleteTracing)
	}

	// Laporan Orang Tua (app). Premium fields are cut by ReportService.
	reportHandler := handlers.NewReportHandler(reg.ReportService)
	report := r.Group("/children/:childId/report")
	report.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		report.GET("", reportHandler.Weekly)
		report.GET("/huruf", reportHandler.Huruf)
		report.GET("/angka", reportHandler.Angka)
	}
	r.POST("/children/:childId/play-events", middlewares.JWTAuthMiddleware(rdb),
		middlewares.RateLimitMiddleware(rdb, "play-events", 60, time.Minute), reportHandler.IngestPlayEvents)

	// Momen Tumbuh (app). Records are ciphertext; every call except
	// /momen/content and device registration names its device in
	// X-Momen-Device.
	momenHandler := handlers.NewMomenHandler(reg.MomenDeviceService, reg.MomenRecordService, reg.MomenLetterService,
		reg.MomenSettingsService, reg.MomenContentService, reg.MomenEventService)
	momenAuth := middlewares.JWTAuthMiddleware(rdb)
	momenDev := middlewares.MomenDevice(db, false)
	momenDevPending := middlewares.MomenDevice(db, true)
	{
		r.POST("/momen/devices", momenAuth, momenHandler.RegisterDevice)
		r.GET("/momen/devices", momenAuth, momenDevPending, momenHandler.ListDevices)
		r.POST("/momen/devices/:id/approve", momenAuth, momenDev, momenHandler.ApproveDevice)
		r.POST("/momen/devices/:id/reject", momenAuth, momenDev, momenHandler.RejectDevice)
		r.DELETE("/momen/devices/:id", momenAuth, momenDevPending, momenHandler.RevokeDevice)
		r.PUT("/momen/devices/me/drive-account", momenAuth, momenDev, momenHandler.PutDriveAccount)
		r.GET("/momen/keys", momenAuth, momenDevPending, momenHandler.GetKeys)
		r.PUT("/momen/keys", momenAuth, momenDevPending, momenHandler.PutKeys)
		r.GET("/momen/recovery", momenAuth, momenDevPending, momenHandler.GetRecovery)
		r.PUT("/momen/recovery", momenAuth, momenDev, momenHandler.PutRecovery)
		r.GET("/momen/records", momenAuth, momenDev, momenHandler.PullRecords)
		r.PUT("/momen/records/:id", momenAuth, momenDev,
			middlewares.RateLimitMiddleware(rdb, "momen-put", 600, time.Minute), momenHandler.PutRecord)
		r.DELETE("/momen/records/:id", momenAuth, momenDev, momenHandler.DeleteRecord)
		r.PUT("/momen/letters/:id/lock", momenAuth, momenDev, momenHandler.LockLetter)
		r.GET("/momen/letters/:id/key", momenAuth, momenDev, momenHandler.LetterKey)
		r.GET("/momen/drive-link", momenAuth, momenDev, momenHandler.GetDriveLink)
		r.PUT("/momen/drive-link", momenAuth, momenDev, momenHandler.PutDriveLink)
		r.POST("/momen/heartbeat", momenAuth, momenDevPending, momenHandler.Heartbeat)
		r.GET("/children/:childId/momen/settings", momenAuth, momenDev, momenHandler.GetSettings)
		r.PUT("/children/:childId/momen/settings", momenAuth, momenDev, momenHandler.PutSettings)
		r.GET("/momen/content", momenAuth, momenHandler.Content)
		r.POST("/momen/events", momenAuth, momenDev,
			middlewares.RateLimitMiddleware(rdb, "momen-events", 60, time.Minute), momenHandler.PostEvents)
	}

	// Berburu Huruf (app). Quota and Premium gates are enforced by BhService.
	bhHandler := handlers.NewBhHandler(reg.BhService)
	r.GET("/bh/pack", middlewares.JWTAuthMiddleware(rdb), bhHandler.Pack)
	bhChild := r.Group("/children/:childId/bh")
	bhChild.Use(middlewares.JWTAuthMiddleware(rdb))
	{
		bhChild.GET("/quota", bhHandler.Quota)
		bhChild.POST("/hunts", bhHandler.StartHunt)
		bhChild.POST("/checks", bhHandler.RecordCheck)
		bhChild.POST("/checks/server", bhHandler.ServerCheck)
		bhChild.POST("/checks/:id/report", bhHandler.ReportCheck)
		bhChild.GET("/kamus", bhHandler.Kamus)
		bhChild.PUT("/kamus", bhHandler.SyncKamus)
		bhChild.POST("/kamus/export", bhHandler.ExportKamus)
		bhChild.GET("/report", bhHandler.ParentReport)
	}

	// Uploaded media, served by the API only with the local driver (dev and
	// e2e); in production files are served from the R2 custom domain.
	if dir := reg.MediaLocalDir; dir != "" {
		r.GET("/media/huruf/:file", func(c *gin.Context) {
			c.File(filepath.Join(dir, "huruf", filepath.Base(c.Param("file"))))
		})
	}

	// ── Admin ─────────────────────────────────────────────────────────────────
	registerPp(r, reg, rdb)
	if dir := reg.MediaLocalDir; dir != "" {
		registerPpMedia(r, dir)
	}

	adminAuthHandler := handlers.NewAdminAuthHandler(reg.AdminAuthService)
	adminContentHandler := handlers.NewAdminContentHandler(reg.AdminContentService)
	adminAnalyticsHandler := handlers.NewAdminAnalyticsHandler(reg.AdminAnalyticsService)
	adminUserHandler := handlers.NewAdminUserHandler(reg.AdminUserService)
	adminCampaignHandler := handlers.NewAdminCampaignHandler(reg.AdminCampaignService)
	adminPaymentHandler := handlers.NewAdminPaymentHandler(reg.AdminPaymentService)
	adminProductHandler := handlers.NewAdminProductHandler(reg.ProductService)
	adminOrderHandler := handlers.NewAdminOrderHandler(reg.OrderService, reg.PaymentService).WithAudit(reg.AuditService)
	strikePriceHandler := handlers.NewStrikePriceHandler(reg.StrikePriceService)
	bannerHandler := handlers.NewBannerHandler(reg.BannerService)

	// Public banner endpoint for mobile app home screen
	r.GET("/banners", bannerHandler.GetActiveBanners)

	adminAuth := r.Group("/admin/auth")
	{
		adminAuth.POST("/login", middlewares.RateLimitMiddleware(rdb, "admin-login", 10, 15*time.Minute), adminAuthHandler.Login)
		adminAuth.POST("/refresh", middlewares.RateLimitMiddleware(rdb, "admin-refresh", 60, 15*time.Minute), adminAuthHandler.Refresh)
		adminAuth.POST("/logout", middlewares.AdminAuthMiddleware(rdb), adminAuthHandler.Logout)
	}

	admin := r.Group("/admin")
	admin.Use(middlewares.AdminAuthMiddleware(rdb))
	{
		// Analytics
		admin.GET("/analytics/dau", adminAnalyticsHandler.GetDAU)
		admin.GET("/analytics/new-users", adminAnalyticsHandler.GetNewUsers)
		admin.GET("/analytics/popular-features", adminAnalyticsHandler.GetPopularFeatures)
		admin.GET("/analytics/payments", adminAnalyticsHandler.GetPaymentMetrics)
		admin.GET("/analytics/subscription-stats", adminAnalyticsHandler.GetSubscriptionStats)
		admin.GET("/analytics/growth", adminAnalyticsHandler.GetGrowthMetrics)

		// Payments (individual transaction history)
		admin.GET("/payments", adminPaymentHandler.List)
		admin.GET("/payments/:id", adminPaymentHandler.Get)

		// Products & Orders
		admin.GET("/products", adminProductHandler.List)
		admin.POST("/products", adminProductHandler.Create)
		admin.GET("/products/:id", adminProductHandler.Get)
		admin.PUT("/products/:id", adminProductHandler.Update)
		admin.DELETE("/products/:id", adminProductHandler.Delete)
		admin.PATCH("/products/:id/active", adminProductHandler.ToggleActive)

		// Google Play price sync
		playSyncHandler := handlers.NewPlaySyncHandler(reg.PlayPriceSyncService)
		admin.POST("/products/:id/play-sync", playSyncHandler.RetryProduct)
		admin.POST("/packages/:id/play-sync", playSyncHandler.RetryPackage)
		admin.GET("/play-sync/check", playSyncHandler.Check)
		admin.GET("/orders", adminOrderHandler.List)
		admin.POST("/orders/:id/sync", adminOrderHandler.Sync)
		admin.POST("/orders/:id/recover-play", adminOrderHandler.RecoverPlayPurchase)
		admin.POST("/orders/:id/regrant", adminOrderHandler.Regrant)
		admin.GET("/store-products", adminOrderHandler.StoreProducts)
		admin.POST("/orders/reconcile-play", adminOrderHandler.ReconcilePlayPurchases)
		admin.POST("/orders/:id/refund", adminOrderHandler.Refund)
		admin.GET("/orders/:id/refunds", adminOrderHandler.ListRefunds)
		admin.POST("/order-refunds/:id/sync", adminOrderHandler.SyncRefund)

		// Users
		admin.GET("/users", adminUserHandler.ListUsers)
		admin.GET("/users/:id", adminUserHandler.GetUserDetail)
		admin.PATCH("/users/:id/permission", adminUserHandler.UpdatePermission)

		// Akun pengguna (sign-in support). Never exposes secrets.
		adminAccounts := handlers.NewAdminAccountHandler(reg.LoginMethodsService, reg.ConsentService, reg.AuthEventService).
			WithPasswordReset(reg.AuthService, reg.AuditService)
		admin.GET("/users/:id/login-methods", adminAccounts.ListLoginMethods)
		admin.GET("/users/:id/consents", adminAccounts.ListConsents)
		admin.GET("/users/:id/auth-events", adminAccounts.ListAuthEvents)
		admin.DELETE("/users/:id/login-methods/google", adminAccounts.UnlinkGoogle)
		admin.POST("/users/:id/password-reset", adminAccounts.SendPasswordReset)

		// Campaigns
		admin.GET("/campaigns", adminCampaignHandler.List)
		admin.POST("/campaigns", adminCampaignHandler.Dispatch)

		// App feature flags
		// Belajar Huruf content. Editors edit drafts and upload; publishing
		// actions need the publisher role (checked against the DB per request).
		adminHuruf := handlers.NewAdminHurufHandler(reg.HurufAdminService)
		adminAssets := handlers.NewAdminAssetHandler(reg.AssetService)
		adminRoles := handlers.NewAdminRoleHandler(reg.AdminRoleService, reg.AuditService)
		publisher := middlewares.RequireAdminRole(db, models.AdminRolePublisher)
		// Berburu Huruf word bank and recognition quality. Putting a word
		// live needs the publisher role (checked in the handler).
		adminBh := handlers.NewAdminBhHandler(reg.BhAdminService, db)
		admin.GET("/bh/words", adminBh.List)
		admin.POST("/bh/words", adminBh.Create)
		admin.POST("/bh/words/import", adminBh.Import)
		admin.PUT("/bh/words/:id", adminBh.Update)
		admin.GET("/bh/quality", adminBh.Quality)
		// Laporan Orang Tua. Making a tip live needs the publisher role
		// (checked in the handler).
		adminReport := handlers.NewAdminReportHandler(reg.ReportAdminService, db)
		admin.GET("/report/tips", adminReport.ListTips)
		admin.POST("/report/tips", adminReport.CreateTip)
		admin.PUT("/report/tips/:id", adminReport.UpdateTip)
		admin.GET("/report/health", adminReport.Health)
		admin.GET("/users/:id/report-state", adminReport.UserState)
		// Momen Tumbuh. Publishing needs the publisher role (checked in the handler).
		adminMomen := handlers.NewAdminMomenHandler(reg.MomenAdminService, db)
		admin.GET("/momen/content", adminMomen.ListContent)
		admin.POST("/momen/content", adminMomen.CreateContent)
		admin.PUT("/momen/content/:id", adminMomen.UpdateContent)
		admin.POST("/momen/content/:id/publish", adminMomen.PublishContent)
		admin.POST("/momen/content/:id/deactivate", adminMomen.DeactivateContent)
		admin.GET("/momen/usage", adminMomen.Usage)
		admin.GET("/users/:id/momen-state", adminMomen.UserState)
		admin.POST("/users/:id/momen/resync", adminMomen.Resync)
		admin.POST("/users/:id/momen/drive-guide", adminMomen.DriveGuide)
		admin.GET("/huruf/letters", adminHuruf.List)
		admin.GET("/huruf/letters/:id/draft", adminHuruf.GetDraft)
		admin.PUT("/huruf/letters/:id/draft", adminHuruf.SaveDraft)
		admin.POST("/huruf/letters/:id/preview", adminHuruf.Preview)
		admin.GET("/huruf/letters/:id/versions", adminHuruf.Versions)
		admin.POST("/huruf/letters/:id/publish", publisher, adminHuruf.Publish)
		admin.POST("/huruf/letters/:id/rollback/:version", publisher, adminHuruf.Rollback)
		admin.POST("/huruf/letters/:id/hide", publisher, adminHuruf.Hide)
		admin.POST("/huruf/letters/:id/unhide", publisher, adminHuruf.Unhide)
		admin.PUT("/huruf/order", publisher, adminHuruf.Reorder)
		// Belajar Angka content, with the same editor / publisher split.
		adminAngka := handlers.NewAdminAngkaHandler(reg.AngkaAdminService)
		admin.GET("/angka/objects", adminAngka.ListObjects)
		admin.POST("/angka/objects", adminAngka.CreateObject)
		admin.GET("/angka/objects/:id/draft", adminAngka.GetObjectDraft)
		admin.PUT("/angka/objects/:id/draft", adminAngka.SaveObjectDraft)
		admin.POST("/angka/objects/:id/publish", publisher, adminAngka.PublishObject)
		admin.POST("/angka/objects/:id/hide", publisher, adminAngka.HideObject)
		admin.POST("/angka/objects/:id/unhide", publisher, adminAngka.UnhideObject)
		admin.DELETE("/angka/objects/:id", publisher, adminAngka.DeleteObject)
		admin.GET("/angka/numbers", adminAngka.ListNumbers)
		admin.POST("/angka/numbers", adminAngka.CreateNumber)
		admin.PUT("/angka/numbers/:value/draft", adminAngka.SaveNumberDraft)
		admin.POST("/angka/numbers/:value/publish", publisher, adminAngka.PublishNumber)
		admin.POST("/angka/numbers/:value/hide", publisher, adminAngka.HideNumber)
		admin.POST("/angka/numbers/:value/unhide", publisher, adminAngka.UnhideNumber)
		admin.POST("/angka/numbers/:value/set-free", publisher, adminAngka.SetNumberFree)
		admin.POST("/angka/numbers/:value/unset-free", publisher, adminAngka.UnsetNumberFree)
		admin.GET("/angka/levels", adminAngka.ListLevels)
		admin.POST("/angka/levels", adminAngka.CreateLevel)
		admin.PUT("/angka/levels/order", publisher, adminAngka.ReorderLevels)
		admin.GET("/angka/levels/:id/draft", adminAngka.GetLevelDraft)
		admin.PUT("/angka/levels/:id/draft", adminAngka.SaveLevelDraft)
		admin.POST("/angka/levels/:id/preview", adminAngka.PreviewLevel)
		admin.GET("/angka/levels/:id/versions", adminAngka.LevelVersions)
		admin.POST("/angka/levels/:id/publish", publisher, adminAngka.PublishLevel)
		admin.POST("/angka/levels/:id/rollback/:version", publisher, adminAngka.RollbackLevel)
		admin.POST("/angka/levels/:id/hide", publisher, adminAngka.HideLevel)
		admin.POST("/angka/levels/:id/unhide", publisher, adminAngka.UnhideLevel)
		admin.POST("/angka/levels/:id/set-free", publisher, adminAngka.SetLevelFree)
		admin.POST("/angka/levels/:id/unset-free", publisher, adminAngka.UnsetLevelFree)
		admin.DELETE("/angka/levels/:id", publisher, adminAngka.DeleteLevel)
		if reg.MediaUploadsEnabled {
			admin.POST("/assets", adminAssets.Upload)
		} else {
			admin.POST("/assets", func(c *gin.Context) {
				c.JSON(http.StatusGone, gin.H{"error": "uploads are disabled; enter an https URL instead", "code": "UPLOADS_DISABLED"})
			})
		}
		admin.GET("/audit-log", adminRoles.AuditLog)
		admin.GET("/admins", adminRoles.List)
		admin.PATCH("/admins/:id/role", publisher, adminRoles.SetRole)

		registerPpAdmin(admin, reg, rdb, db)

		admin.GET("/feature-flags", featureFlagHandler.AdminList)
		admin.PATCH("/feature-flags/:key", featureFlagHandler.AdminToggle)

		// Promotional strike prices (global rules; per-item overrides live on
		// the product / package update endpoints)
		admin.GET("/strike-price-rules", strikePriceHandler.AdminList)
		admin.PUT("/strike-price-rules/:scope", strikePriceHandler.AdminUpdate)

		// Content — Banners
		admin.GET("/content/banners", bannerHandler.List)
		admin.POST("/content/banners", bannerHandler.Create)
		admin.GET("/content/banners/:id", bannerHandler.Get)
		admin.PUT("/content/banners/:id", bannerHandler.Update)
		admin.DELETE("/content/banners/:id", bannerHandler.Delete)
		admin.PATCH("/content/banners/:id/visibility", bannerHandler.ToggleVisibility)
		admin.PATCH("/content/banners/:id/active", bannerHandler.ToggleActive)

		// Content — Fairy Tales
		admin.GET("/content/fairy-tales", adminContentHandler.ListFairyTales)
		admin.POST("/content/fairy-tales", adminContentHandler.CreateFairyTale)
		admin.GET("/content/fairy-tales/:id", adminContentHandler.GetFairyTale)
		admin.PUT("/content/fairy-tales/:id", adminContentHandler.UpdateFairyTale)
		admin.DELETE("/content/fairy-tales/:id", adminContentHandler.DeleteFairyTale)
		admin.PATCH("/content/fairy-tales/:id/visibility", adminContentHandler.ToggleFairyTaleVisibility)
		admin.PATCH("/content/fairy-tales/:id/free", adminContentHandler.SetFairyTaleFree)

		// Content — AR Cards
		admin.GET("/content/ar-cards", adminContentHandler.ListArCards)
		admin.POST("/content/ar-cards", adminContentHandler.CreateArCard)
		admin.GET("/content/ar-cards/:id", adminContentHandler.GetArCard)
		admin.PUT("/content/ar-cards/:id", adminContentHandler.UpdateArCard)
		admin.DELETE("/content/ar-cards/:id", adminContentHandler.DeleteArCard)
		admin.PATCH("/content/ar-cards/:id/visibility", adminContentHandler.ToggleArCardVisibility)
		admin.PATCH("/content/ar-cards/:id/free", adminContentHandler.SetArCardFree)

		// Content — Tracing Items
		admin.GET("/content/tracing-items", adminContentHandler.ListTracingItems)
		admin.POST("/content/tracing-items", adminContentHandler.CreateTracingItem)
		admin.GET("/content/tracing-items/:id", adminContentHandler.GetTracingItem)
		admin.PUT("/content/tracing-items/:id", adminContentHandler.UpdateTracingItem)
		admin.DELETE("/content/tracing-items/:id", adminContentHandler.DeleteTracingItem)
		admin.PATCH("/content/tracing-items/:id/visibility", adminContentHandler.ToggleTracingItemVisibility)

		// Content — Counting Questions
		admin.GET("/content/counting-questions", adminContentHandler.ListCountingQuestions)
		admin.POST("/content/counting-questions", adminContentHandler.CreateCountingQuestion)
		admin.GET("/content/counting-questions/:id", adminContentHandler.GetCountingQuestion)
		admin.PUT("/content/counting-questions/:id", adminContentHandler.UpdateCountingQuestion)
		admin.DELETE("/content/counting-questions/:id", adminContentHandler.DeleteCountingQuestion)
		admin.PATCH("/content/counting-questions/:id/visibility", adminContentHandler.ToggleCountingQuestionVisibility)

		// Content — Badges
		admin.GET("/content/badges", adminContentHandler.ListBadges)
		admin.POST("/content/badges", adminContentHandler.CreateBadge)
		admin.GET("/content/badges/:id", adminContentHandler.GetBadge)
		admin.PUT("/content/badges/:id", adminContentHandler.UpdateBadge)
		admin.DELETE("/content/badges/:id", adminContentHandler.DeleteBadge)
		admin.PATCH("/content/badges/:id/visibility", adminContentHandler.ToggleBadgeVisibility)

		// Content — Categories
		admin.GET("/content/categories", adminContentHandler.ListCategories)
		admin.POST("/content/categories", adminContentHandler.CreateCategory)
		admin.GET("/content/categories/:id", adminContentHandler.GetCategory)
		admin.PUT("/content/categories/:id", adminContentHandler.UpdateCategory)
		admin.DELETE("/content/categories/:id", adminContentHandler.DeleteCategory)
		admin.PATCH("/content/categories/:id/visibility", adminContentHandler.ToggleCategoryVisibility)

		// Content — Dongeng Pages
		admin.GET("/content/dongen-pages", adminContentHandler.ListDongengPages)
		admin.GET("/content/dongen-pages/:id", adminContentHandler.GetDongengPage)
		admin.POST("/content/dongen-pages", adminContentHandler.CreateDongengPage)
		admin.PUT("/content/dongen-pages/:id", adminContentHandler.UpdateDongengPage)
		admin.DELETE("/content/dongen-pages/:id", adminContentHandler.DeleteDongengPage)

		// Content — AR Card Categories
		admin.GET("/content/ar-card-categories", adminContentHandler.ListArCardCategories)
		admin.POST("/content/ar-card-categories", adminContentHandler.CreateArCardCategory)
		admin.GET("/content/ar-card-categories/:id", adminContentHandler.GetArCardCategory)
		admin.PUT("/content/ar-card-categories/:id", adminContentHandler.UpdateArCardCategory)
		admin.DELETE("/content/ar-card-categories/:id", adminContentHandler.DeleteArCardCategory)
		admin.PATCH("/content/ar-card-categories/:id/visibility", adminContentHandler.ToggleArCardCategoryVisibility)

		// Content — Dongeng Categories
		admin.GET("/content/dongeng-categories", adminContentHandler.ListDongengCategories)
		admin.POST("/content/dongeng-categories", adminContentHandler.CreateDongengCategory)
		admin.GET("/content/dongeng-categories/:id", adminContentHandler.GetDongengCategory)
		admin.PUT("/content/dongeng-categories/:id", adminContentHandler.UpdateDongengCategory)
		admin.DELETE("/content/dongeng-categories/:id", adminContentHandler.DeleteDongengCategory)
		admin.PATCH("/content/dongeng-categories/:id/visibility", adminContentHandler.ToggleDongengCategoryVisibility)

		// Premium Packs
		admin.GET("/premium/packs", premiumPackHandler.AdminListPacks)
		admin.POST("/premium/packs", premiumPackHandler.AdminCreatePack)
		admin.PUT("/premium/packs/:id", premiumPackHandler.AdminUpdatePack)
		admin.DELETE("/premium/packs/:id", premiumPackHandler.AdminDeletePack)
		admin.PATCH("/premium/packs/:id/visibility", premiumPackHandler.AdminToggleVisibility)
		admin.GET("/premium/packs/:id/items", premiumPackHandler.AdminListPackItems)
		admin.POST("/premium/packs/:id/items", premiumPackHandler.AdminAddPackItem)
		admin.DELETE("/premium/packs/:id/items/:product_id", premiumPackHandler.AdminRemovePackItem)
	}

	return r
}
