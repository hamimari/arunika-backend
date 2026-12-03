package models

import (
	"time"

	"github.com/google/uuid"
)

// Safety levels, least to most severe. The order matters: see
// nature.SafetyRank.
const (
	SafetyOK        = "ok"
	SafetyCare      = "care"
	SafetyNoTouch   = "no_touch"
	SafetyPoisonEat = "poison_eat"
)

// Species statuses.
const (
	SpeciesDraft    = "draft"
	SpeciesInReview = "in_review"
	SpeciesLive     = "live"
)

// Content sources of an answer.
const (
	ContentCurated  = "curated"
	ContentTemplate = "template"
)

// Confidence bands.
const (
	BandHigh    = "high"
	BandMedium  = "medium"
	BandLow     = "low"
	BandRefused = "refused"
)

// NatureSpecies is one reviewed library entry. Its words live in versions.
type NatureSpecies struct {
	ID                 uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ScientificName     string     `gorm:"not null"                                       json:"scientific_name"`
	Rank               string     `gorm:"not null;default:species"                       json:"rank"`
	ParentID           *uuid.UUID `gorm:"type:uuid"                                      json:"parent_id"`
	GroupCode          string     `gorm:"not null"                                       json:"group_code"`
	GbifKey            *int64     `json:"gbif_key"`
	SafetyLevel        string     `gorm:"not null;default:care"                          json:"safety_level"`
	NeverSafe          bool       `gorm:"not null;default:false"                         json:"never_safe"`
	ARCardID           *uuid.UUID `gorm:"column:ar_card_id;type:uuid"                    json:"ar_card_id"`
	Status             string     `gorm:"not null;default:draft"                         json:"status"`
	CurrentVersionID   *uuid.UUID `gorm:"type:uuid"                                      json:"current_version_id"`
	ReviewedBy         *uuid.UUID `gorm:"type:uuid"                                      json:"reviewed_by"`
	ReviewedAt         *time.Time `json:"reviewed_at"`
	SubmittedVersionID *uuid.UUID `gorm:"type:uuid" json:"submitted_version_id"`
	SubmittedBy        *uuid.UUID `gorm:"type:uuid" json:"submitted_by"`
	SubmittedAt        *time.Time `json:"submitted_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

func (NatureSpecies) TableName() string { return "nature_species" }

// NatureSpeciesVersion is an immutable snapshot of a species' child-facing
// content. Clips are JSON objects {"text","url","text_hash"}; facts are arrays
// of them.
type NatureSpeciesVersion struct {
	ID            uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	SpeciesID     uuid.UUID  `gorm:"type:uuid;not null"                             json:"species_id"`
	Version       int        `gorm:"not null"                                       json:"version"`
	ChildName     string     `gorm:"not null"                                       json:"child_name"`
	OtherNames    StringList `gorm:"type:text[];not null;default:'{}'"              json:"other_names"`
	NameClip      JSONB      `gorm:"type:jsonb;not null;default:'{}'"               json:"name_clip"`
	SafetyMessage string     `gorm:"not null;default:''"                            json:"safety_message"`
	SafetyClip    JSONB      `gorm:"type:jsonb;not null;default:'{}'"               json:"safety_clip"`
	FirstAidNote  string     `gorm:"not null;default:''"                            json:"first_aid_note"`
	TalkPrompt    string     `gorm:"not null;default:''"                            json:"talk_prompt"`
	FactsYoung    JSONB      `gorm:"type:jsonb;not null;default:'[]'"               json:"facts_young"`
	FactsOlder    JSONB      `gorm:"type:jsonb;not null;default:'[]'"               json:"facts_older"`
	Lifecycle     JSONB      `gorm:"type:jsonb"                                     json:"lifecycle"`
	CreatedBy     *uuid.UUID `gorm:"type:uuid"                                      json:"created_by"`
	CreatedAt     time.Time  `json:"created_at"`
}

func (NatureSpeciesVersion) TableName() string { return "nature_species_versions" }

// NatureGroupTemplate is the answer used when the library has no live species.
type NatureGroupTemplate struct {
	GroupCode     string     `gorm:"primaryKey"                       json:"group_code"`
	ChildName     string     `gorm:"not null"                         json:"child_name"`
	SafetyLevel   string     `gorm:"not null"                         json:"safety_level"`
	NeverSafe     bool       `gorm:"not null;default:false"           json:"never_safe"`
	SafetyMessage string     `gorm:"not null"                         json:"safety_message"`
	SafetyClip    JSONB      `gorm:"type:jsonb;not null;default:'{}'" json:"safety_clip"`
	Facts         JSONB      `gorm:"type:jsonb;not null;default:'[]'" json:"facts"`
	UpdatedBy     *uuid.UUID `gorm:"type:uuid"                        json:"updated_by"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (NatureGroupTemplate) TableName() string { return "nature_group_templates" }

// NatureIdentification logs one identify call.
type NatureIdentification struct {
	ID              uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ChildID         uuid.UUID  `gorm:"type:uuid;not null"                             json:"child_id"`
	UserID          uuid.UUID  `gorm:"type:uuid;not null"                             json:"user_id"`
	GroupHint       string     `gorm:"not null;default:''"                            json:"group_hint"`
	RouteGroup      string     `gorm:"not null;default:unknown"                       json:"route_group"`
	Provider        string     `gorm:"not null;default:''"                            json:"provider"`
	FallbackUsed    bool       `gorm:"not null;default:false"                         json:"fallback_used"`
	Candidates      JSONB      `gorm:"type:jsonb;not null;default:'[]'"               json:"candidates"`
	Band            string     `gorm:"not null"                                       json:"band"`
	SafetyLevel     string     `gorm:"not null;default:care"                          json:"safety_level"`
	SpeciesID       *uuid.UUID `gorm:"type:uuid"                                      json:"species_id"`
	ChildPickID     *uuid.UUID `gorm:"type:uuid"                                      json:"child_pick_id"`
	ChildPickedNone bool       `gorm:"not null;default:false"                         json:"child_picked_none"`
	ContentSource   string     `gorm:"not null;default:template"                      json:"content_source"`
	PhotoKey        *string    `json:"photo_key"`
	LatencyMS       int        `gorm:"column:latency_ms;not null;default:0"           json:"latency_ms"`
	CostEUR         float64    `gorm:"column:cost_eur;not null;default:0"             json:"cost_eur"`
	WrongFlag       bool       `gorm:"not null;default:false"                         json:"wrong_flag"`
	Error           string     `gorm:"not null;default:''"                            json:"error"`
	CreatedAt       time.Time  `json:"created_at"`
}

func (NatureIdentification) TableName() string { return "nature_identifications" }

// NatureJournalEntry is one species a child has found.
type NatureJournalEntry struct {
	ID           uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ChildID      uuid.UUID  `gorm:"type:uuid;not null"                             json:"child_id"`
	SpeciesID    uuid.UUID  `gorm:"type:uuid;not null"                             json:"species_id"`
	PlaceLabel   string     `gorm:"not null;default:''"                            json:"place_label"`
	PhotoKey     *string    `json:"photo_key"`
	TimesFound   int        `gorm:"not null;default:1"                             json:"times_found"`
	FirstFoundAt time.Time  `json:"first_found_at"`
	LastFoundAt  time.Time  `json:"last_found_at"`
	DeletedAt    *time.Time `json:"-"`
}

func (NatureJournalEntry) TableName() string { return "nature_journal_entries" }

// NatureMission is a weekly goal definition.
type NatureMission struct {
	ID          uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	Code        string    `gorm:"not null;uniqueIndex"                           json:"code"`
	Title       string    `gorm:"not null"                                       json:"title"`
	Rule        JSONB     `gorm:"type:jsonb;not null"                            json:"rule"`
	StickerCode string    `gorm:"not null;default:''"                            json:"sticker_code"`
	Active      bool      `gorm:"not null;default:true"                          json:"active"`
	CreatedAt   time.Time `json:"created_at"`
}

func (NatureMission) TableName() string { return "nature_missions" }

// ChildNatureMission is a child's progress on a mission in one week.
type ChildNatureMission struct {
	ChildID     uuid.UUID  `gorm:"type:uuid;primaryKey" json:"child_id"`
	MissionID   uuid.UUID  `gorm:"type:uuid;primaryKey" json:"mission_id"`
	WeekStart   time.Time  `gorm:"type:date;primaryKey" json:"week_start"`
	Progress    int        `gorm:"not null;default:0"   json:"progress"`
	CompletedAt *time.Time `json:"completed_at"`
	ClaimedAt   *time.Time `json:"claimed_at"`
}

func (ChildNatureMission) TableName() string { return "child_nature_missions" }

// ChildCardFind marks a Kartu Koleksi card a child found in nature ("Penemu").
type ChildCardFind struct {
	ChildID  uuid.UUID `gorm:"type:uuid;primaryKey" json:"child_id"`
	ARCardID uuid.UUID `gorm:"column:ar_card_id;type:uuid;primaryKey" json:"ar_card_id"`
	FoundAt  time.Time `gorm:"autoCreateTime" json:"found_at"`
}

func (ChildCardFind) TableName() string { return "child_card_finds" }

// NatureEvaluation is one run of a labelled photo set against providers. The
// set itself is URLs and labels: no photo is stored. Items and outcomes are
// JSON arrays of services.EvalItem / services.EvalOutcome; metrics is an array
// of services.EvalMetrics, one per provider.
type NatureEvaluation struct {
	ID         uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	Name       string     `gorm:"not null"                                       json:"name"`
	Providers  StringList `gorm:"type:text[];not null"                               json:"providers"`
	Status     string     `gorm:"not null;default:running"                       json:"status"`
	Total      int        `gorm:"not null;default:0"                             json:"total"`
	Done       int        `gorm:"not null;default:0"                             json:"done"`
	Items      JSONB      `gorm:"type:jsonb;not null;default:'[]'"               json:"-"`
	Outcomes   JSONB      `gorm:"type:jsonb;not null;default:'[]'"               json:"-"`
	Metrics    JSONB      `gorm:"type:jsonb;not null;default:'[]'"               json:"-"`
	Error      string     `gorm:"not null;default:''"                            json:"error,omitempty"`
	CreatedBy  *uuid.UUID `gorm:"type:uuid"                                      json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

func (NatureEvaluation) TableName() string { return "nature_evaluations" }
