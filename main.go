package main

import (
	"arunika_backend/config"
	"arunika_backend/models"
	"arunika_backend/registry"
	"arunika_backend/routes"
	"arunika_backend/services"
	"arunika_backend/storage"
	"context"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/joho/godotenv"
)

func main() {
	// Load .env FIRST so that all subsequent env-var reads (including
	// validateEnv) see the values defined in the file.
	// godotenv.Load() is intentionally lenient — it does not fail when
	// .env is absent (production environments supply vars via the OS).
	if err := godotenv.Load(); err != nil {
		log.Println("no .env file found, using OS environment variables")
	}

	// Initialise structured JSON logging for the whole application.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	// Validate required environment variables before making any connections
	validateEnv()

	config.Init()
	db := config.DB
	rdb := config.RDB

	svcRegistry := registry.NewServiceRegistry(db, rdb)
	r := routes.SetupRouter(svcRegistry, rdb, db)

	startPlayPurchaseReconciliation(svcRegistry.PaymentService)
	startCartSettlement(svcRegistry.PaymentService)
	startPlayPriceCheck(svcRegistry.PlayPriceSyncService)
	startGrowthPurge(svcRegistry.GrowthService)
	startAuthEventPrune(svcRegistry.AuthEventService)
	startBhMastery(svcRegistry.BhService)
	startReportJobs(svcRegistry.ReportService)
	startMomenJobs(svcRegistry)
	startPpJobs(svcRegistry.PpJobs)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Start server in a goroutine so we can listen for OS signals concurrently
	go func() {
		log.Printf("server listening on :%s", port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	// Wait for interrupt / terminate signal
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("shutting down server…")

	// Give in-flight requests up to 30 seconds to finish
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Fatalf("forced shutdown: %v", err)
	}

	// Close DB and Redis connections cleanly
	if sqlDB, err := db.DB(); err == nil {
		_ = sqlDB.Close()
	}
	if err := rdb.Close(); err != nil {
		log.Printf("redis close error: %v", err)
	}

	log.Println("server stopped")
}

// startGrowthPurge hard-deletes growth measurements soft-deleted more than 30
// days ago (the "Urungkan" window), once at startup and then daily.
func startGrowthPurge(gs *services.GrowthService) {
	purge := func() {
		n, err := gs.PurgeDeleted()
		if err != nil {
			slog.Error("growth purge failed", "error", err)
			return
		}
		if n > 0 {
			slog.Info("growth purge completed", "purged", n)
		}
	}
	go func() {
		purge()
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			purge()
		}
	}()
}

// startPlayPriceCheck compares every mapped price with Google Play once a day
// and marks drift. No-ops when Play Billing isn't configured.
func startPlayPriceCheck(sync *services.PlayPriceSyncService) {
	if os.Getenv("GOOGLE_PLAY_SERVICE_ACCOUNT_JSON") == "" {
		return
	}
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			results, err := sync.Check(ctx)
			cancel()
			if err != nil {
				slog.Error("play price check failed", "error", err)
				continue
			}
			for _, r := range results {
				if r.PlaySyncStatus != models.PlaySyncSynced || r.Error != "" {
					slog.Warn("play price check", "kind", r.Kind, "sku", r.SKU, "status", r.PlaySyncStatus, "error", r.Error)
				}
			}
		}
	}()
}

// startBhMastery recomputes Berburu Huruf letter mastery every night at
// 01:00 Asia/Jakarta, so mastery decays as checks leave the 14-day window.
func startBhMastery(bh *services.BhService) {
	wib := time.FixedZone("WIB", 7*3600)
	go func() {
		for {
			now := time.Now().In(wib)
			next := time.Date(now.Year(), now.Month(), now.Day(), 1, 0, 0, 0, wib)
			if !next.After(now) {
				next = next.AddDate(0, 0, 1)
			}
			time.Sleep(time.Until(next))
			if n, err := bh.RecomputeAll(); err != nil {
				slog.Error("berburu huruf mastery job failed", "error", err)
			} else {
				slog.Info("berburu huruf mastery job completed", "letters", n)
			}
		}
	}()
}

// startReportJobs checks every 15 minutes whether the Sunday summary is due,
// and purges old play sessions once at startup and then daily.
func startReportJobs(rs *services.ReportService) {
	go func() {
		for range time.Tick(15 * time.Minute) {
			sent, skipped, failed, err := rs.RunSummary(time.Now())
			if err != nil {
				slog.Error("report summary job failed", "error", err)
			}
			if sent+skipped+failed > 0 {
				slog.Info("report summary", "sent", sent, "skipped", skipped, "failed", failed)
			}
		}
	}()
	go func() {
		for {
			if n, err := rs.PurgePlayEvents(); err != nil {
				slog.Error("play event purge failed", "error", err)
			} else if n > 0 {
				slog.Info("play events purged", "count", n)
			}
			time.Sleep(24 * time.Hour)
		}
	}()
}

// startMomenJobs runs the Momen reminders every 15 minutes and, once at
// startup and then daily, purges old tombstones, usage events and reminder log.
func startMomenJobs(reg *registry.ServiceRegistry) {
	go func() {
		for range time.Tick(15 * time.Minute) {
			sent, skipped, failed, err := reg.MomenReminderJob.RunOnce(time.Now())
			if err != nil {
				slog.Error("momen reminder job failed", "error", err)
			}
			if sent+failed > 0 {
				slog.Info("momen reminders", "sent", sent, "skipped", skipped, "failed", failed)
			}
		}
	}()
	go func() {
		for {
			if n, err := reg.MomenRecordService.PurgeTombstones(time.Now()); err != nil {
				slog.Error("momen tombstone purge failed", "error", err)
			} else if n > 0 {
				slog.Info("momen tombstones purged", "count", n)
			}
			for _, q := range []string{
				"DELETE FROM momen_events WHERE at < now() - interval '400 days'",
				"DELETE FROM momen_reminder_log WHERE created_at < now() - interval '400 days'",
			} {
				if err := reg.DB.Exec(q).Error; err != nil {
					slog.Error("momen cleanup failed", "error", err)
				}
			}
			time.Sleep(24 * time.Hour)
		}
	}()
}

// startPpJobs ends expired shares and deletes queued recordings.
func startPpJobs(jobs *services.PpJobs) {
	go func() {
		for range time.Tick(5 * time.Minute) {
			jobs.RunOnce(context.Background(), time.Now())
		}
	}()
}

// startAuthEventPrune deletes sign-in history older than 90 days, once at
// startup and then daily.
func startAuthEventPrune(es *services.AuthEventService) {
	prune := func() {
		n, err := es.Prune()
		if err != nil {
			slog.Error("auth event prune failed", "error", err)
			return
		}
		if n > 0 {
			slog.Info("auth event prune completed", "deleted", n)
		}
	}
	go func() {
		prune()
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			prune()
		}
	}()
}

// startPlayPurchaseReconciliation periodically polls Google Play's Voided
// Purchases API and revokes entitlement for any order whose purchase
// Google has since refunded/canceled/charged-back — including its own
// automatic refund of a Play Billing purchase left unacknowledged for 3
// days, which RTDN isn't guaranteed to report on its own. No-ops when
// Play Billing isn't configured. See services.PaymentService.ReconcileVoidedPurchases.
func startPlayPurchaseReconciliation(ps *services.PaymentService) {
	if os.Getenv("GOOGLE_PLAY_SERVICE_ACCOUNT_JSON") == "" {
		return
	}
	const interval = 6 * time.Hour
	const lookback = 3 * 24 * time.Hour // covers the 3-day auto-refund window plus slack

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			count, err := ps.ReconcileVoidedPurchases(ctx, time.Now().Add(-lookback))
			cancel()
			if err != nil {
				slog.Error("play purchase reconciliation failed", "error", err)
				continue
			}
			if count > 0 {
				slog.Info("play purchase reconciliation completed", "reconciled", count)
			}
		}
	}()
}

// startCartSettlement runs the cart worker every minute: it retries the
// grant of paid cart orders, retries consuming granted purchases and
// alerts on orders paid but not granted for 10 minutes. See
// services.PaymentService.RunCartSettlement.
func startCartSettlement(ps *services.PaymentService) {
	if os.Getenv("GOOGLE_PLAY_SERVICE_ACCOUNT_JSON") == "" {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
			ps.RunCartSettlement(ctx)
			cancel()
			if n, err := ps.ExpireCartOrders(); err != nil {
				slog.Error("expire cart orders failed", "error", err)
			} else if n > 0 {
				slog.Info("expired unpaid cart orders", "count", n)
			}
		}
	}()
}

// validateEnv checks that all required environment variables are present and
// fails fast before any connections are made.
func validateEnv() {
	required := []string{
		"DB_HOST", "DB_PORT", "DB_USER", "DB_PASSWORD", "DB_NAME",
		"REDIS_HOST",
		"JWT_SECRET",
		"SMTP_HOST", "SMTP_PORT", "SMTP_USER", "SMTP_PASS",
		"APP_DOMAIN",
		"MIDTRANS_SERVER_KEY", "MIDTRANS_CLIENT_KEY",
		"FIREBASE_SERVICE_ACCOUNT_JSON",
	}
	missing := false
	for _, key := range required {
		if os.Getenv(key) == "" {
			log.Printf("ERROR: required environment variable %q is not set", key)
			missing = true
		}
	}
	if missing {
		log.Fatal("aborting: one or more required environment variables are missing")
	}

	// APP_DOMAIN prefixes every emailed link (verify-email, reset-password).
	// Without a scheme, mail clients render it as plain text, not a link.
	if domain := os.Getenv("APP_DOMAIN"); !strings.HasPrefix(domain, "http://") && !strings.HasPrefix(domain, "https://") {
		log.Fatalf("aborting: APP_DOMAIN %q must start with http:// or https://", domain)
	}

	// Production must not fall back to the development defaults that are
	// only safe on a laptop: CORS open to every origin, and RTDN accepted
	// without checking that Pub/Sub sent it.
	if os.Getenv("APP_ENV") == "production" {
		origins := strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS"))
		if origins == "" || strings.Contains(origins, "*") {
			log.Fatal("aborting: CORS_ALLOWED_ORIGINS must list the allowed origins in production (no '*')")
		}
		if os.Getenv("GOOGLE_PLAY_SERVICE_ACCOUNT_JSON") != "" &&
			(os.Getenv("PUBSUB_PUSH_AUDIENCE") == "" || os.Getenv("PUBSUB_PUSH_SERVICE_ACCOUNT") == "") {
			log.Fatal("aborting: PUBSUB_PUSH_AUDIENCE and PUBSUB_PUSH_SERVICE_ACCOUNT are required in production when Play Billing is configured")
		}
	}

	// Media uploads: production must store on R2 behind a custom domain.
	if err := storage.ConfigFromEnv().Validate(); err != nil {
		log.Fatalf("aborting: %v", err)
	}
	// Recordings of families must never land in the public bucket.
	if err := storage.PrivateConfigFromEnv().Validate(); err != nil {
		log.Fatalf("aborting: %v", err)
	}

	// Warn if JWT_SECRET is too short (minimum 32 characters recommended)
	if len(os.Getenv("JWT_SECRET")) < 32 {
		log.Println("WARNING: JWT_SECRET should be at least 32 characters for adequate security")
	}
}
