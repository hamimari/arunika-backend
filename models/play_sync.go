package models

import "time"

// Google Play price sync states (see V74).
const (
	PlaySyncNotMapped = "NOT_MAPPED"
	PlaySyncPending   = "PENDING"
	PlaySyncSynced    = "SYNCED"
	PlaySyncMismatch  = "MISMATCH"
	PlaySyncFailed    = "FAILED"
)

// PlaySync records what Google Play charges for a mapped product or package.
// PlayPriceGrossIdr is tax-included; PlayPriceNetIdr is what was written to
// Play before tax.
type PlaySync struct {
	PlayPriceNetIdr   *int64     `gorm:"column:play_price_net_idr"   json:"play_price_net_idr,omitempty"`
	PlayPriceGrossIdr *int64     `gorm:"column:play_price_gross_idr" json:"play_price_gross_idr,omitempty"`
	PlaySyncStatus    string     `gorm:"column:play_sync_status;type:text;not null;default:NOT_MAPPED" json:"play_sync_status,omitempty"`
	PlaySyncError     *string    `gorm:"column:play_sync_error"      json:"play_sync_error,omitempty"`
	PlaySyncedAt      *time.Time `gorm:"column:play_synced_at"       json:"play_synced_at,omitempty"`
}

// PublicOnly keeps just the price the app needs.
func (p PlaySync) PublicOnly() PlaySync {
	return PlaySync{PlayPriceGrossIdr: p.PlayPriceGrossIdr}
}
