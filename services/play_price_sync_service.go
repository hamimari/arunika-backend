package services

import (
	"arunika_backend/models"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"gorm.io/gorm"
)

// PlaySyncKind names the table a synced price lives in.
type PlaySyncKind string

const (
	PlaySyncProduct PlaySyncKind = "product"
	PlaySyncPackage PlaySyncKind = "package"

	playPushTimeout = time.Minute
)

var (
	ErrPlaySyncDisabled = errors.New("play_price_sync is off")
	ErrPlayNotSyncable  = errors.New("item has no google play product to sync (subscriptions are not synced yet)")
)

// PlayPriceSyncService keeps Google Play's price equal to the backoffice
// price, for single products and content packages.
type PlayPriceSyncService struct {
	db      *gorm.DB
	flags   *FeatureFlagService
	catalog *PlayCatalogService
	// mu serialises pushes, so that an older price can't land after a newer one.
	mu sync.Mutex
}

func NewPlayPriceSyncService(db *gorm.DB, flags *FeatureFlagService, catalog *PlayCatalogService) *PlayPriceSyncService {
	return &PlayPriceSyncService{db: db, flags: flags, catalog: catalog}
}

type playItem struct {
	Kind          PlaySyncKind `gorm:"-"`
	ID            string
	PriceIdr      int64
	PlayProductID *string
	models.PlaySync
}

func (i playItem) sku() string {
	if sku := normalizeSKU(i.PlayProductID); sku != nil {
		return *sku
	}
	return ""
}

func (s *PlayPriceSyncService) query(kind PlaySyncKind) *gorm.DB {
	if kind == PlaySyncPackage {
		return s.db.Table("premium_packages").Where("type = ?", "content")
	}
	return s.db.Table("products")
}

func (s *PlayPriceSyncService) table(kind PlaySyncKind) *gorm.DB {
	if kind == PlaySyncPackage {
		return s.db.Table("premium_packages")
	}
	return s.db.Table("products")
}

func (s *PlayPriceSyncService) load(kind PlaySyncKind, id string) (playItem, error) {
	var item playItem
	err := s.query(kind).Where("id = ?", id).Take(&item).Error
	item.Kind = kind
	return item, err
}

// save writes sync columns, but only while the item still has the price and
// SKU they were worked out from.
func (s *PlayPriceSyncService) save(item playItem, updates map[string]any) error {
	return s.table(item.Kind).
		Where("id = ? AND price_idr = ? AND play_product_id = ?", item.ID, item.PriceIdr, item.PlayProductID).
		Updates(updates).Error
}

// Changed is called after a price or SKU change commits. It never fails the
// save: problems end up in the item's sync status or the log. A nil service
// does nothing.
func (s *PlayPriceSyncService) Changed(kind PlaySyncKind, id string, skuChanged bool) {
	if s == nil {
		return
	}
	item, err := s.load(kind, id)
	syncable := err == nil && item.sku() != ""
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		slog.Error("play price sync: load failed", "kind", kind, "id", id, "error", err)
		return
	}

	updates := map[string]any{"play_sync_status": models.PlaySyncPending, "play_sync_error": nil}
	if !syncable {
		updates["play_sync_status"] = models.PlaySyncNotMapped
	}
	if !syncable || skuChanged {
		updates["play_price_net_idr"] = nil
		updates["play_price_gross_idr"] = nil
		updates["play_synced_at"] = nil
	}
	if err := s.table(kind).Where("id = ?", id).Updates(updates).Error; err != nil {
		slog.Error("play price sync: mark failed", "kind", kind, "id", id, "error", err)
		return
	}
	if !syncable || !s.enabled() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), playPushTimeout)
		defer cancel()
		if err := s.push(ctx, kind, id); err != nil {
			slog.Error("play price push failed", "kind", kind, "id", id, "error", err)
		}
	}()
}

func (s *PlayPriceSyncService) enabled() bool {
	on, err := s.flags.IsEnabled(models.FeatureFlagPlayPriceSync)
	if err != nil {
		slog.Error("play price sync: read flag failed", "error", err)
	}
	return on
}

// push sends the item's current price to Google Play and records the result.
func (s *PlayPriceSyncService) push(ctx context.Context, kind PlaySyncKind, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	item, err := s.load(kind, id)
	if err != nil {
		return err
	}
	if item.sku() == "" {
		return nil
	}
	bp, err := playPPNBasisPoints()
	var net int64
	if err == nil {
		net = playNetFor(item.PriceIdr, bp)
		if net <= 0 {
			err = fmt.Errorf("price Rp %d is too low for google play", item.PriceIdr)
		}
	}
	if err == nil {
		err = s.catalog.PushPrice(ctx, item.sku(), net)
	}
	if err != nil {
		if saveErr := s.save(item, map[string]any{
			"play_sync_status": models.PlaySyncFailed, "play_sync_error": err.Error(),
		}); saveErr != nil {
			return saveErr
		}
		return err
	}
	gross := playGross(net, bp)
	status := models.PlaySyncSynced
	if !playPriceMatches(item.PriceIdr, gross) {
		status = models.PlaySyncMismatch
	}
	return s.save(item, map[string]any{
		"play_price_net_idr":   net,
		"play_price_gross_idr": gross,
		"play_sync_status":     status,
		"play_sync_error":      nil,
		"play_synced_at":       time.Now(),
	})
}

// Retry pushes one item now and returns its new sync state. A Google error is
// reported in the state (FAILED), not as an error.
func (s *PlayPriceSyncService) Retry(ctx context.Context, kind PlaySyncKind, id string) (*models.PlaySync, error) {
	item, err := s.load(kind, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Either unknown, or a subscription package (not synced).
		var count int64
		if err := s.table(kind).Where("id = ?", id).Count(&count).Error; err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, ErrPlayNotSyncable
		}
		return nil, gorm.ErrRecordNotFound
	}
	if err != nil {
		return nil, err
	}
	if item.sku() == "" {
		return nil, ErrPlayNotSyncable
	}
	if !s.enabled() {
		return nil, ErrPlaySyncDisabled
	}
	pushErr := s.push(ctx, kind, id)
	item, err = s.load(kind, id)
	if err != nil {
		return nil, err
	}
	if pushErr != nil && item.PlaySyncStatus != models.PlaySyncFailed {
		return nil, fmt.Errorf("push price: %w", pushErr)
	}
	return &item.PlaySync, nil
}

// PlayCheckResult is one mapped item compared with Google Play.
type PlayCheckResult struct {
	Kind           PlaySyncKind `json:"kind"`
	ID             string       `json:"id"`
	SKU            string       `json:"sku"`
	PriceIdr       int64        `json:"price_idr"`
	PlayGrossIdr   *int64       `json:"play_price_gross_idr"`
	PlaySyncStatus string       `json:"play_sync_status"`
	Error          string       `json:"error,omitempty"`
}

// Check reads the current Google Play price of every mapped item and records
// whether it matches. It never writes to Google Play. An item that can't be
// read keeps its status and reports the error.
func (s *PlayPriceSyncService) Check(ctx context.Context) ([]PlayCheckResult, error) {
	bp, err := playPPNBasisPoints()
	if err != nil {
		return nil, err
	}
	results := []PlayCheckResult{}
	for _, kind := range []PlaySyncKind{PlaySyncProduct, PlaySyncPackage} {
		var items []playItem
		if err := s.query(kind).Where("COALESCE(TRIM(play_product_id), '') <> ''").
			Order("play_product_id").Find(&items).Error; err != nil {
			return nil, err
		}
		for _, item := range items {
			item.Kind = kind
			result := PlayCheckResult{Kind: kind, ID: item.ID, SKU: item.sku(), PriceIdr: item.PriceIdr,
				PlayGrossIdr: item.PlayPriceGrossIdr, PlaySyncStatus: item.PlaySyncStatus}
			net, err := s.catalog.CurrentPrice(ctx, item.sku())
			if err != nil {
				result.Error = err.Error()
				results = append(results, result)
				continue
			}
			gross := playGross(net, bp)
			status := models.PlaySyncSynced
			if !playPriceMatches(item.PriceIdr, gross) {
				status = models.PlaySyncMismatch
			}
			if err := s.save(item, map[string]any{
				"play_price_net_idr":   net,
				"play_price_gross_idr": gross,
				"play_sync_status":     status,
				"play_sync_error":      nil,
				"play_synced_at":       time.Now(),
			}); err != nil {
				return nil, err
			}
			result.PlayGrossIdr, result.PlaySyncStatus = &gross, status
			results = append(results, result)
		}
	}
	return results, nil
}
