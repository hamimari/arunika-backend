package models

import (
	"time"

	"github.com/google/uuid"
)

// Badge is a reward definition. Its rule is a typed JSON object evaluated by
// services.BadgeService; see services.ParseBadgeRule for the known types.
type Badge struct {
	ID          uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	Code        string    `gorm:"not null;uniqueIndex"                           json:"code"`
	Feature     string    `gorm:"not null"                                       json:"feature"`
	Title       string    `gorm:"not null"                                       json:"title"`
	Description string    `gorm:"not null;default:''"                            json:"description"`
	ImageURL    string    `gorm:"not null;default:''"                            json:"image_url"`
	Rule        JSONB     `gorm:"type:jsonb;not null"                            json:"rule"`
	Sort        int       `gorm:"not null;default:0"                             json:"sort"`
	Active      bool      `gorm:"not null;default:true"                          json:"active"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (Badge) TableName() string { return "badges" }

// ChildBadge records a badge a child earned, once.
type ChildBadge struct {
	ChildID  uuid.UUID `gorm:"type:uuid;primaryKey" json:"child_id"`
	BadgeID  uuid.UUID `gorm:"type:uuid;primaryKey" json:"badge_id"`
	EarnedAt time.Time `gorm:"not null;autoCreateTime" json:"earned_at"`
}

func (ChildBadge) TableName() string { return "child_badges" }
