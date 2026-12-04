package models

import (
	"time"

	"github.com/google/uuid"
)

// Berburu Huruf (letter hunt). Child photos are never stored: only words,
// outcomes and counts.

const (
	BhStatusDraft  = "draft"
	BhStatusReview = "review"
	BhStatusLive   = "live"

	BhSourceDevice = "device"
	BhSourceServer = "server"
	BhSourcePicker = "picker"

	BhOutcomeRight       = "right"
	BhOutcomeOtherLetter = "other_letter"
	BhOutcomeUnsafe      = "unsafe"
	BhOutcomeFailed      = "failed"

	BhMasteryBelum   = "belum"
	BhMasteryBelajar = "belajar"
	BhMasteryLancar  = "lancar"
)

// BhAudio holds the three clips of a word. Each slot is an uploaded asset id
// or an external https URL; the asset wins when both are set.
type BhAudio struct {
	Word      BhMedia `json:"word"`
	Syllables BhMedia `json:"syllables"`
	En        BhMedia `json:"en"`
}

// BhMedia is one media slot.
type BhMedia struct {
	AssetID *uuid.UUID `json:"asset_id,omitempty"`
	URL     string     `json:"url,omitempty"`
}

// Empty reports whether the slot has no media.
func (m BhMedia) Empty() bool { return m.AssetID == nil && m.URL == "" }

// BhWord is one word of the closed word bank.
type BhWord struct {
	ID           int64      `gorm:"primaryKey"                json:"id"`
	Letter       string     `gorm:"not null"                  json:"letter"`
	Word         string     `gorm:"not null;unique"           json:"word"`
	Syllables    TextArray  `gorm:"type:text[];not null"      json:"syllables"`
	English      *string    `                                 json:"english"`
	Synonyms     TextArray  `gorm:"type:text[];not null"      json:"synonyms"`
	ModelLabels  TextArray  `gorm:"type:text[];not null"      json:"model_labels"`
	MinAge       int        `gorm:"not null;default:3"        json:"min_age"`
	RareLetter   bool       `gorm:"not null;default:false"    json:"rare_letter"`
	Unsafe       bool       `gorm:"not null;default:false"    json:"unsafe"`
	Status       string     `gorm:"not null;default:draft"    json:"status"`
	Audio        JSONB      `gorm:"type:jsonb;not null"       json:"audio"`
	ImageURL     *string    `                                 json:"image_url"`
	ImageAssetID *uuid.UUID `gorm:"type:uuid"                 json:"image_asset_id"`
	PackVersion  int        `gorm:"not null;default:1"        json:"pack_version"`
	UpdatedAt    time.Time  `gorm:"autoUpdateTime"            json:"updated_at"`
}

func (BhWord) TableName() string { return "bh_words" }

// BhHunt is one mission: find an object for Letter (and Syllable at level 2).
type BhHunt struct {
	ID        uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey" json:"id"`
	ChildID   uuid.UUID `gorm:"type:uuid;not null"                              json:"child_id"`
	Letter    string    `gorm:"not null"                                        json:"letter"`
	Level     int       `gorm:"not null"                                        json:"level"`
	Syllable  *string   `                                                       json:"syllable"`
	Offline   bool      `gorm:"not null;default:false"                          json:"offline"`
	CreatedAt time.Time `gorm:"autoCreateTime"                                  json:"created_at"`
}

func (BhHunt) TableName() string { return "bh_hunts" }

// BhCheck is one finished photo check.
type BhCheck struct {
	ID           uuid.UUID  `gorm:"type:uuid;default:uuid_generate_v4();primaryKey" json:"id"`
	ChildID      uuid.UUID  `gorm:"type:uuid;not null"                              json:"child_id"`
	HuntID       *uuid.UUID `gorm:"type:uuid"                                       json:"hunt_id"`
	Letter       string     `gorm:"not null"                                        json:"letter"`
	Level        int        `gorm:"not null"                                        json:"level"`
	Source       string     `gorm:"not null"                                        json:"source"`
	WordID       *int64     `                                                       json:"word_id"`
	Outcome      string     `gorm:"not null"                                        json:"outcome"`
	Confidence   *float32   `                                                       json:"confidence"`
	Built        bool       `gorm:"not null;default:false"                          json:"built"`
	Reported     bool       `gorm:"not null;default:false"                          json:"reported"`
	ActualWordID *int64     `                                                       json:"actual_word_id"`
	CreatedAt    time.Time  `gorm:"autoCreateTime"                                  json:"created_at"`
}

func (BhCheck) TableName() string { return "bh_checks" }

// BhKamus is one Kamus Rumahku entry (metadata only, never the photo).
type BhKamus struct {
	ChildID uuid.UUID `gorm:"type:uuid;primaryKey" json:"-"`
	WordID  int64     `gorm:"primaryKey"           json:"word_id"`
	FirstAt time.Time `gorm:"not null"             json:"first_at"`
	Count   int       `gorm:"not null;default:1"   json:"count"`
}

func (BhKamus) TableName() string { return "bh_kamus" }

// BhLetterStats is a child's mastery of one letter over the last 14 days.
type BhLetterStats struct {
	ChildID    uuid.UUID `gorm:"type:uuid;primaryKey" json:"-"`
	Letter     string    `gorm:"primaryKey"           json:"letter"`
	Found      int       `gorm:"not null"             json:"found"`
	Built      int       `gorm:"not null"             json:"built"`
	Confusions JSONB     `gorm:"type:jsonb;not null"  json:"confusions"`
	Mastery    string    `gorm:"not null"             json:"mastery"`
	UpdatedAt  time.Time `gorm:"autoUpdateTime"       json:"updated_at"`
}

func (BhLetterStats) TableName() string { return "bh_letter_stats" }

// BhHuntQuota marks the one counted free hunt of a child's local day.
type BhHuntQuota struct {
	ChildID uuid.UUID `gorm:"type:uuid;primaryKey"`
	Day     time.Time `gorm:"type:date;primaryKey"`
	HuntID  uuid.UUID `gorm:"type:uuid;not null"`
}

func (BhHuntQuota) TableName() string { return "bh_hunt_quota" }

// BhMissingLabel is an on-device label that matched no word.
type BhMissingLabel struct {
	Label   string    `gorm:"primaryKey"`
	ChildID uuid.UUID `gorm:"type:uuid;primaryKey"`
	Day     time.Time `gorm:"type:date;primaryKey"`
}

func (BhMissingLabel) TableName() string { return "bh_missing_labels" }
