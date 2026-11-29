package models

import (
	"time"

	"github.com/google/uuid"
)

// Results recorded in auth_events. "cancelled" happens in the app (the parent
// closed the Google account picker) and never reaches the server.
const (
	AuthResultSuccess       = "success"
	AuthResultWrongPassword = "wrong_password"
	AuthResultRejectedToken = "rejected_token"
	AuthResultLocked        = "locked"
	AuthResultError         = "error"
)

// AuthEvent is one server-side sign-in attempt, kept 90 days for support and
// abuse detection. It never holds a raw IP (only a salted hash) or a token.
type AuthEvent struct {
	ID        uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	UserID    *uuid.UUID `gorm:"column:user_id"                                 json:"user_id"`
	Provider  string     `gorm:"column:provider;not null"                       json:"provider"`
	Result    string     `gorm:"column:result;not null"                         json:"result"`
	Reason    string     `gorm:"column:reason"                                  json:"reason,omitempty"`
	Device    string     `gorm:"column:device"                                  json:"device,omitempty"`
	IPHash    string     `gorm:"column:ip_hash"                                 json:"-"`
	CreatedAt time.Time  `gorm:"column:created_at;autoCreateTime"               json:"created_at"`
}

func (AuthEvent) TableName() string { return "auth_events" }
