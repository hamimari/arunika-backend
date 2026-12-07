package registry

import (
	"log/slog"
	"os"
	"strings"

	"arunika_backend/services"
	"arunika_backend/storage"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type ServiceRegistry struct {
	DB                     *gorm.DB
	AuthService            *services.AuthService
	AdminAuthService       *services.AdminAuthService
	AdminContentService    *services.AdminContentService
	AdminAnalyticsService  *services.AdminAnalyticsService
	AdminUserService       *services.AdminUserService
	AdminCampaignService   *services.AdminCampaignService
	AdminPaymentService    *services.AdminPaymentService
	BannerService          *services.BannerService
	UserService            *services.UserService
	ArService              *services.ArService
	CategoryService        *services.CategoryService
	DongengService         *services.DongengService
	TracingService         *services.TracingService
	CountingService        *services.CountingService
	BadgeService           *services.BadgeService
	PaymentService         *services.PaymentService
	NotificationService    *services.NotificationService
	GrowthService          *services.GrowthService
	PremiumPackService     *services.PremiumPackService
	PlayPriceSyncService   *services.PlayPriceSyncService
	ProductService         *services.ProductService
	EntitlementService     *services.EntitlementService
	OrderService           *services.OrderService
	CartService            *services.CartService
	FeatureFlagService     *services.FeatureFlagService
	StrikePriceService     *services.StrikePriceService
	AccountDeletionService *services.AccountDeletionService
	ConsentService         *services.ConsentService
	AuditService           *services.AuditService
	AdminRoleService       *services.AdminRoleService
	AssetService           *services.AssetService
	HurufService           *services.HurufService
	HurufAdminService      *services.HurufAdminService
	AngkaService           *services.AngkaService
	AngkaAdminService      *services.AngkaAdminService
	BhService              *services.BhService
	BhAdminService         *services.BhAdminService
	ReportService          *services.ReportService
	ReportAdminService     *services.ReportAdminService
	MomenDeviceService     *services.MomenDeviceService
	MomenRecordService     *services.MomenRecordService
	MomenLetterService     *services.MomenLetterService
	MomenSettingsService   *services.MomenSettingsService
	MomenContentService    *services.MomenContentService
	MomenEventService      *services.MomenEventService
	MomenReminderJob       *services.MomenReminderJob
	MomenAdminService      *services.MomenAdminService
	GoogleAuthService      *services.GoogleAuthService
	LoginMethodsService    *services.LoginMethodsService
	AuthEventService       *services.AuthEventService
	ParentGateService      *services.ParentGateService
	PpService              *services.PpService
	PpAdminService         *services.PpAdminService
	PpJobs                 *services.PpJobs
	// MediaLocalDir is set when media are stored on local disk (dev, e2e)
	// and served by the API under /media.
	MediaLocalDir string
	// MediaUploadsEnabled turns on POST /admin/assets
	// (MEDIA_UPLOADS_ENABLED=true). Off by default: media are https URLs
	// entered in the backoffice and stored in the content JSON.
	MediaUploadsEnabled bool
}

func NewServiceRegistry(db *gorm.DB, redis *redis.Client) *ServiceRegistry {
	notificationSvc := services.NewNotificationService(db)
	entitlementSvc := services.NewEntitlementService(db)
	strikeSvc := services.NewStrikePriceService(db)
	playSyncSvc := services.NewPlayPriceSyncService(db, services.NewFeatureFlagService(db),
		services.NewPlayCatalogService(services.NewGooglePlayVerifier()))
	productSvc := services.NewProductService(db).WithStrikePricing(strikeSvc).WithPlaySync(playSyncSvc)
	orderSvc := services.NewOrderService(db, productSvc)
	featureFlagSvc := services.NewFeatureFlagService(db)
	mediaCfg := storage.ConfigFromEnv()
	store := storage.MustNew(mediaCfg)
	mediaDir := ""
	if mediaCfg.Driver == storage.DriverLocal {
		mediaDir = mediaCfg.LocalDir
	}
	auditSvc := services.NewAuditService(db)
	assetSvc := services.NewAssetService(db, store, auditSvc)

	authSvc := services.NewAuthService(db, redis)
	authEventSvc := services.NewAuthEventService(db)
	identityStore := services.NewIdentityStore(db)
	authMailer := services.NewAuthMailer()
	googleVerifier := googleVerifierFromEnv()
	bhSvc := services.NewBhService(db, redis, assetSvc, entitlementSvc, services.VisionClassifierFromEnv())
	reportSvc := services.NewReportService(db, redis, entitlementSvc, bhSvc, featureFlagSvc, notificationSvc)
	momenContentSvc := services.NewMomenContentService(db, redis, assetSvc)
	privateStore := storage.MustNewPrivate(storage.PrivateConfigFromEnv())
	ppDeps := services.PpDeps{
		DB: db, Redis: redis, Private: privateStore, Public: store, Entitlement: entitlementSvc,
		Assets: assetSvc, Audit: auditSvc, Notify: notificationSvc,
		// No speech-to-text yet: shared recordings wait for a moderator.
		Transcriber: services.NoTranscriber{}, BaseURL: os.Getenv("APP_DOMAIN"),
	}
	var ppJobs *services.PpJobs
	if db != nil {
		ppJobs = services.NewPpJobs(db, privateStore)
	}
	return &ServiceRegistry{
		ParentGateService:      services.NewParentGateService(redis),
		PpService:              services.NewPpService(ppDeps),
		PpAdminService:         services.NewPpAdminService(ppDeps),
		PpJobs:                 ppJobs,
		MomenDeviceService:     services.NewMomenDeviceService(db),
		MomenRecordService:     services.NewMomenRecordService(db),
		MomenLetterService:     services.NewMomenLetterService(db),
		MomenSettingsService:   services.NewMomenSettingsService(db),
		MomenContentService:    momenContentSvc,
		MomenEventService:      services.NewMomenEventService(db),
		MomenReminderJob:       services.NewMomenReminderJob(db, featureFlagSvc, notificationSvc, momenContentSvc),
		MomenAdminService:      services.NewMomenAdminService(db, redis, auditSvc, notificationSvc),
		ReportService:          reportSvc,
		ReportAdminService:     services.NewReportAdminService(db, redis, auditSvc, reportSvc),
		DB:                     db,
		AuthService:            authSvc,
		AdminAuthService:       services.NewAdminAuthService(db, redis),
		AdminContentService:    services.NewAdminContentService(db),
		AdminAnalyticsService:  services.NewAdminAnalyticsService(db, redis),
		AdminUserService:       services.NewAdminUserService(db),
		AdminCampaignService:   services.NewAdminCampaignService(db, notificationSvc),
		AdminPaymentService:    services.NewAdminPaymentService(db),
		BannerService:          services.NewBannerService(db),
		UserService:            services.NewUserService(db),
		ArService:              services.NewArService(db, productSvc, entitlementSvc).WithStrikePricing(strikeSvc),
		CategoryService:        services.NewCategoryService(db),
		DongengService:         services.NewDongengService(db, productSvc, entitlementSvc).WithStrikePricing(strikeSvc),
		TracingService:         services.NewTracingService(db),
		CountingService:        services.NewCountingService(db),
		BadgeService:           services.NewBadgeService(db),
		PaymentService:         services.NewPaymentService(db, entitlementSvc).WithNotifications(notificationSvc),
		NotificationService:    notificationSvc,
		GrowthService:          services.NewGrowthService(db),
		PremiumPackService:     services.NewPremiumPackService(db, orderSvc).WithStrikePricing(strikeSvc).WithPlaySync(playSyncSvc),
		PlayPriceSyncService:   playSyncSvc,
		ProductService:         productSvc,
		EntitlementService:     entitlementSvc,
		OrderService:           orderSvc,
		FeatureFlagService:     featureFlagSvc,
		CartService:            services.NewCartService(db, entitlementSvc, strikeSvc, featureFlagSvc),
		StrikePriceService:     strikeSvc,
		AccountDeletionService: services.NewAccountDeletionService(db),
		ConsentService:         services.NewConsentService(db),
		AuditService:           auditSvc,
		AdminRoleService:       services.NewAdminRoleService(db, auditSvc),
		AssetService:           assetSvc,
		HurufService:           services.NewHurufService(db, assetSvc, entitlementSvc),
		HurufAdminService:      services.NewHurufAdminService(db, assetSvc, auditSvc),
		AngkaService:           services.NewAngkaService(db, assetSvc, entitlementSvc),
		AngkaAdminService:      services.NewAngkaAdminService(db, assetSvc, auditSvc),
		BhService:              bhSvc,
		BhAdminService:         services.NewBhAdminService(db, assetSvc, auditSvc),
		MediaLocalDir:          mediaDir,
		MediaUploadsEnabled:    os.Getenv("MEDIA_UPLOADS_ENABLED") == "true",
		GoogleAuthService: services.NewGoogleAuthService(googleVerifier, identityStore, authSvc,
			featureFlagSvc, authEventSvc, authMailer, redis),
		LoginMethodsService: services.NewLoginMethodsService(googleVerifier, identityStore,
			featureFlagSvc, authEventSvc, authMailer, auditSvc, redis),
		AuthEventService: authEventSvc,
	}
}

// googleVerifierFromEnv builds the Google ID token verifier. Without
// GOOGLE_WEB_CLIENT_ID (the web OAuth client id the app passes as
// serverClientId) there is no audience to check, so Google sign-in answers
// 503 instead of accepting tokens minted for someone else's app.
// GOOGLE_CERTS_URL is for tests only.
func googleVerifierFromEnv() services.GoogleTokenVerifier {
	clientID := strings.TrimSpace(os.Getenv("GOOGLE_WEB_CLIENT_ID"))
	if clientID == "" {
		slog.Warn("GOOGLE_WEB_CLIENT_ID is not set: Google sign-in is disabled")
		return nil
	}
	return services.NewGoogleTokenVerifier(clientID, os.Getenv("GOOGLE_CERTS_URL"))
}
