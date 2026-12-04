package models

import (
	"time"

	"github.com/google/uuid"
)

// Laporan Orang Tua. Nothing here stores photos, words, places or names.

const (
	PlayFeatureHuruf        = "huruf"
	PlayFeatureBerburuHuruf = "berburu_huruf"
	PlayFeatureAngka        = "angka"
	PlayFeatureDongeng      = "dongeng"
	PlayFeatureKartuAr      = "kartu_ar"

	ReportStateStrong   = "strong"
	ReportStateNearly   = "nearly"
	ReportStatePractice = "practice"

	SummaryPending      = "pending"
	SummarySent         = "sent"
	SummarySkippedOff   = "skipped_off"
	SummarySkippedEmpty = "skipped_empty"
	SummaryFailed       = "failed"

	TipFeatureHuruf = "huruf"
	TipFeatureAngka = "angka"
	TipFeatureUmum  = "umum"

	TipRuleHurufConfusion  = "huruf_confusion"
	TipRuleHurufNextLetter = "huruf_next_letter"
	TipRuleAngkaAge        = "angka_age"
	TipRuleUmum            = "umum"

	TipStatusDraft  = "draft"
	TipStatusReview = "review"
	TipStatusLive   = "live"
)

// PlayEvent is one foreground play session of a feature.
type PlayEvent struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	ChildID    uuid.UUID `gorm:"type:uuid;not null"`
	DeviceID   uuid.UUID `gorm:"type:uuid;not null"`
	DeviceKind string    `gorm:"not null"`
	Feature    string    `gorm:"not null"`
	Kind       string    `gorm:"not null;default:session"`
	StartedAt  time.Time `gorm:"not null"`
	DurationS  int       `gorm:"column:duration_s;not null"`
	LocalDay   time.Time `gorm:"type:date;not null"`
	ReceivedAt time.Time `gorm:"autoCreateTime"`
}

func (PlayEvent) TableName() string { return "play_events" }

// ReportTip is a PAUD-reviewed weekly tip.
type ReportTip struct {
	ID         int64      `gorm:"primaryKey"`
	Feature    string     `gorm:"not null"`
	RuleKind   string     `gorm:"column:rule_kind;not null"`
	Letters    TextArray  `gorm:"type:text[];not null"`
	Age        *int       ``
	Text       string     `gorm:"not null"`
	MinAge     *int       ``
	MaxAge     *int       ``
	Status     string     `gorm:"not null;default:draft"`
	ReviewedBy *uuid.UUID `gorm:"type:uuid"`
	ReviewedAt *time.Time ``
	UpdatedBy  *uuid.UUID `gorm:"type:uuid"`
	CreatedAt  time.Time  `gorm:"autoCreateTime"`
	UpdatedAt  time.Time  `gorm:"autoUpdateTime"`
}

func (ReportTip) TableName() string { return "report_tips" }

// NotificationPreference is a parent's notification opt-outs.
type NotificationPreference struct {
	UserID                 uuid.UUID `gorm:"type:uuid;primaryKey"`
	WeeklySummary          bool      `gorm:"not null"`
	WeeklySummaryChangedAt *time.Time
	UpdatedAt              time.Time `gorm:"autoUpdateTime"`
}

func (NotificationPreference) TableName() string { return "notification_preferences" }

// ReportSummaryLog makes the Sunday summary idempotent per parent and week.
type ReportSummaryLog struct {
	UserID         uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WeekStart      time.Time  `gorm:"type:date;primaryKey"`
	Status         string     `gorm:"not null"`
	ChildrenCount  int        `gorm:"not null"`
	NotificationID *uuid.UUID `gorm:"type:uuid"`
	Delivered      int        `gorm:"not null"`
	Failed         int        `gorm:"not null"`
	CreatedAt      time.Time  `gorm:"autoCreateTime"`
	SentAt         *time.Time
}

func (ReportSummaryLog) TableName() string { return "report_summary_log" }
