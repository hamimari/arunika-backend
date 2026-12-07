package services

import (
	"arunika_backend/models"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type PremiumPackService struct {
	db           *gorm.DB
	orderService *OrderService
	strike       *StrikePriceService
	play         *PlayPriceSyncService
}

func NewPremiumPackService(db *gorm.DB, orderService *OrderService) *PremiumPackService {
	return &PremiumPackService{db: db, orderService: orderService}
}

// WithStrikePricing enables promotional strike prices on package responses.
// Without it, packages are served with no strike price.
func (s *PremiumPackService) WithStrikePricing(strike *StrikePriceService) *PremiumPackService {
	s.strike = strike
	return s
}

// WithPlaySync pushes content package price and SKU changes to Google Play.
func (s *PremiumPackService) WithPlaySync(play *PlayPriceSyncService) *PremiumPackService {
	s.play = play
	return s
}

// applyStrike fills each package's display-only strike price from the
// PACKAGE rule and its own override. When public is true the stored
// override is cleared from the response — the app only needs the result,
// not how marketing configured it.
func (s *PremiumPackService) applyStrike(packs []models.PremiumPackage, public bool) error {
	rules, err := s.strike.LoadRules()
	if err != nil {
		return err
	}
	now := time.Now()
	for i := range packs {
		packs[i].StrikeDisplay = rules.Resolve(models.StrikeScopePackage, int64(packs[i].PriceIdr), packs[i].StrikeOverride, now)
		if public {
			packs[i].StrikeOverride = models.StrikeOverride{}
			packs[i].PlaySync = packs[i].PublicOnly()
		}
	}
	return nil
}

// GetActivePacks returns active packages, optionally filtered by type. When
// userID is non-nil, content packages the user already holds a PAID order
// for are excluded — a content package is a one-time, permanent purchase,
// so there's no reason to re-offer it. Subscription packages are always
// included so the user can renew/resubscribe.
func (s *PremiumPackService) GetActivePacks(packType string, userID *uuid.UUID) ([]models.PremiumPackage, error) {
	packs, err := models.FindActivePremiumPackages(s.db, packType)
	if err != nil {
		return nil, err
	}
	if err := s.applyStrike(packs, true); err != nil {
		return nil, err
	}
	if userID == nil {
		return packs, nil
	}

	purchased, err := s.orderService.PurchasedPackageIDs(*userID)
	if err != nil {
		return nil, err
	}

	filtered := packs[:0]
	for _, p := range packs {
		if p.Type == "content" && purchased[p.ID] {
			continue
		}
		filtered = append(filtered, p)
	}
	return filtered, nil
}

// GetAllPacks returns all packages including inactive (admin use).
func (s *PremiumPackService) GetAllPacks() ([]models.PremiumPackage, error) {
	packs, err := models.FindAllPremiumPackages(s.db)
	if err != nil {
		return nil, err
	}
	if err := s.applyStrike(packs, false); err != nil {
		return nil, err
	}
	return packs, nil
}

type CreatePremiumPackInput struct {
	Name          string  `json:"name"          binding:"required"`
	Subtitle      string  `json:"subtitle"      binding:"required"`
	Description   *string `json:"description"`
	ImageURL      *string `json:"image_url"`
	PlayProductID *string `json:"play_product_id"`
	PriceIdr      int     `json:"price_idr" binding:"required,min=1"`
	Type          string  `json:"type"          binding:"required,oneof=content subscription"`
	BadgeLabel    *string `json:"badge_label"`
	IsBestValue   bool    `json:"is_best_value"`
	SortOrder     int     `json:"sort_order"`
	DurationDays  *int    `json:"duration_days"`
	StrikeInput
}

// validateDurationDays enforces that duration_days is set (and positive) for
// subscription packs, and unset for content packs — mirrors the DB CHECK
// constraint so callers get a clean 400 instead of a raw SQL error.
func validateDurationDays(packType string, durationDays *int) error {
	if packType == "subscription" {
		if durationDays == nil || *durationDays <= 0 {
			return validationErrorf("duration_days is required and must be positive for subscription packages")
		}
	}
	return nil
}

// CreatePack inserts a new premium package.
func (s *PremiumPackService) CreatePack(input CreatePremiumPackInput) (*models.PremiumPackage, error) {
	if err := validateDurationDays(input.Type, input.DurationDays); err != nil {
		return nil, err
	}
	strike, err := input.ToOverride(time.Now())
	if err != nil {
		return nil, err
	}
	pack := models.PremiumPackage{
		Name:          input.Name,
		Subtitle:      input.Subtitle,
		Description:   input.Description,
		ImageURL:      input.ImageURL,
		PlayProductID: input.PlayProductID,
		PriceIdr:      input.PriceIdr,
		Type:          input.Type,
		BadgeLabel:    input.BadgeLabel,
		IsBestValue:   input.IsBestValue,
		SortOrder:     input.SortOrder,
		DurationDays:  input.DurationDays,
		IsActive:      true,

		StrikeOverride: strike,
	}
	if err := s.db.Create(&pack).Error; err != nil {
		return &pack, err
	}
	if s.play == nil || normalizeSKU(pack.PlayProductID) == nil {
		return &pack, nil
	}
	s.play.Changed(PlaySyncPackage, pack.ID, true)
	return models.FindPremiumPackageByID(s.db, pack.ID)
}

type UpdatePremiumPackInput struct {
	Name          string  `json:"name"          binding:"required"`
	Subtitle      string  `json:"subtitle"      binding:"required"`
	Description   *string `json:"description"`
	ImageURL      *string `json:"image_url"`
	PlayProductID *string `json:"play_product_id"`
	PriceIDR      int     `json:"price_idr"     binding:"required,min=1"`
	Type          string  `json:"type"          binding:"required,oneof=content subscription"`
	BadgeLabel    *string `json:"badge_label"`
	IsBestValue   bool    `json:"is_best_value"`
	SortOrder     int     `json:"sort_order"`
	DurationDays  *int    `json:"duration_days"`
	StrikeInput
}

// UpdatePack updates an existing premium package. Returns nil if not found.
func (s *PremiumPackService) UpdatePack(id string, input UpdatePremiumPackInput) (*models.PremiumPackage, error) {
	if err := validateDurationDays(input.Type, input.DurationDays); err != nil {
		return nil, err
	}
	strike, err := input.ToOverride(time.Now())
	if err != nil {
		return nil, err
	}
	pack, err := models.FindPremiumPackageByID(s.db, id)
	if err != nil {
		return nil, err
	}
	skuChanged := !sameSKU(pack.PlayProductID, input.PlayProductID)
	// A package that stops or starts being "content" changes what is synced.
	changed := skuChanged || pack.PriceIdr != input.PriceIDR || pack.Type != input.Type
	pack.Name = input.Name
	pack.Subtitle = input.Subtitle
	pack.Description = input.Description
	pack.ImageURL = input.ImageURL
	pack.PlayProductID = input.PlayProductID
	pack.PriceIdr = input.PriceIDR
	pack.Type = input.Type
	pack.BadgeLabel = input.BadgeLabel
	pack.IsBestValue = input.IsBestValue
	pack.SortOrder = input.SortOrder
	pack.DurationDays = input.DurationDays
	pack.StrikeOverride = strike
	// The sync columns belong to PlayPriceSyncService.
	err = s.db.Omit("PlayPriceNetIdr", "PlayPriceGrossIdr", "PlaySyncStatus", "PlaySyncError", "PlaySyncedAt").
		Save(pack).Error
	if err != nil || s.play == nil || !changed {
		return pack, err
	}
	s.play.Changed(PlaySyncPackage, pack.ID, skuChanged)
	return models.FindPremiumPackageByID(s.db, pack.ID)
}

// DeletePack removes a premium package by ID. Returns gorm.ErrRecordNotFound if missing.
func (s *PremiumPackService) DeletePack(id string) error {
	result := s.db.Delete(&models.PremiumPackage{}, "id = ?", id)
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

type ToggleVisibilityInput struct {
	IsActive bool `json:"is_active"`
}

// ToggleVisibility updates the is_active field for a package.
func (s *PremiumPackService) ToggleVisibility(id string, isActive bool) (*models.PremiumPackage, error) {
	if err := s.db.Model(&models.PremiumPackage{}).Where("id = ?", id).Update("is_active", isActive).Error; err != nil {
		return nil, err
	}
	return models.FindPremiumPackageByID(s.db, id)
}

func (s *PremiumPackService) GetByName(name string) (*models.PremiumPackage, error) {
	return models.FindPremiumPackageByName(s.db, name)
}

func (s *PremiumPackService) GetByID(id string) (*models.PremiumPackage, error) {
	return models.FindPremiumPackageByID(s.db, id)
}

// ListItems returns every product bundled in a package.
func (s *PremiumPackService) ListItems(packageID string) ([]models.PremiumPackageItem, error) {
	id, err := uuid.Parse(packageID)
	if err != nil {
		return nil, errors.New("invalid package id")
	}
	return models.FindPackageItems(s.db, id)
}

// AddItem bundles a product into a package. Idempotent.
func (s *PremiumPackService) AddItem(packageID, productID string) error {
	pid, err := uuid.Parse(packageID)
	if err != nil {
		return errors.New("invalid package id")
	}
	prodID, err := uuid.Parse(productID)
	if err != nil {
		return errors.New("invalid product id")
	}
	return models.AddPackageItem(s.db, pid, prodID)
}

// RemoveItem un-bundles a product from a package.
func (s *PremiumPackService) RemoveItem(packageID, productID string) error {
	pid, err := uuid.Parse(packageID)
	if err != nil {
		return errors.New("invalid package id")
	}
	prodID, err := uuid.Parse(productID)
	if err != nil {
		return errors.New("invalid product id")
	}
	return models.RemovePackageItem(s.db, pid, prodID)
}
