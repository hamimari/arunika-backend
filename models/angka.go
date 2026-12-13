package models

import (
	"time"

	"github.com/google/uuid"
)

// Belajar Angka statuses. Objects, numbers and levels share Huruf's
// draft / published / hidden lifecycle.
const (
	AngkaStatusDraft     = "draft"
	AngkaStatusPublished = "published"
	AngkaStatusHidden    = "hidden"

	AngkaSessionInProgress = "in_progress"
	AngkaSessionCompleted  = "completed"
	AngkaSessionAbandoned  = "abandoned"
)

// AngkaObject is a library picture questions count ("apel"). Content is
// the published copy (nil until first published).
type AngkaObject struct {
	ID        uuid.UUID  `gorm:"type:uuid;default:uuid_generate_v4();primaryKey" json:"id"`
	Status    string     `gorm:"not null;default:draft"                          json:"status"`
	Draft     JSONB      `gorm:"type:jsonb;not null"                             json:"draft"`
	Content   JSONB      `gorm:"type:jsonb"                                      json:"content"`
	DraftRev  int        `gorm:"not null;default:1"                              json:"draft_rev"`
	UpdatedBy *uuid.UUID `gorm:"type:uuid"                                       json:"-"`
	CreatedAt time.Time  `gorm:"autoCreateTime"                                  json:"created_at"`
	UpdatedAt time.Time  `gorm:"autoUpdateTime"                                  json:"updated_at"`
}

func (AngkaObject) TableName() string { return "angka_objects" }

// AngkaNumber is one Kenal Angka card, 0–99.
type AngkaNumber struct {
	Value     int        `gorm:"primaryKey;autoIncrement:false" json:"value"`
	IsFree    bool       `gorm:"not null;default:false"         json:"is_free"`
	Status    string     `gorm:"not null;default:draft"         json:"status"`
	Draft     JSONB      `gorm:"type:jsonb;not null"            json:"draft"`
	Content   JSONB      `gorm:"type:jsonb"                     json:"content"`
	DraftRev  int        `gorm:"not null;default:1"             json:"draft_rev"`
	UpdatedBy *uuid.UUID `gorm:"type:uuid"                      json:"-"`
	UpdatedAt time.Time  `gorm:"autoUpdateTime"                 json:"updated_at"`
}

func (AngkaNumber) TableName() string { return "angka_numbers" }

// AngkaLevel is a Hitung Benda level. IsFree (set by a publisher, not
// versioned) opens it without Akses Premium. The app only ever reads the
// AngkaLevelVersion that PublishedVersionID points at.
type AngkaLevel struct {
	ID                 uuid.UUID  `gorm:"type:uuid;default:uuid_generate_v4();primaryKey" json:"id"`
	SortOrder          int        `gorm:"not null"                                        json:"sort_order"`
	Status             string     `gorm:"not null;default:draft"                          json:"status"`
	Draft              JSONB      `gorm:"type:jsonb;not null"                             json:"draft"`
	DraftRev           int        `gorm:"not null;default:1"                              json:"draft_rev"`
	PublishedVersionID *uuid.UUID `gorm:"type:uuid"                                       json:"published_version_id"`
	IsFree             bool       `gorm:"not null;default:false"                          json:"is_free"`
	UpdatedBy          *uuid.UUID `gorm:"type:uuid"                                       json:"-"`
	UpdatedAt          time.Time  `gorm:"autoUpdateTime"                                  json:"updated_at"`
}

func (AngkaLevel) TableName() string { return "angka_levels" }

// AngkaLevelVersion is an immutable published snapshot of a level.
type AngkaLevelVersion struct {
	ID          uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey" json:"id"`
	LevelID     uuid.UUID `gorm:"type:uuid;not null"                              json:"level_id"`
	Version     int       `gorm:"not null"                                        json:"version"`
	Content     JSONB     `gorm:"type:jsonb;not null"                             json:"content"`
	PublishedBy uuid.UUID `gorm:"type:uuid;not null"                              json:"-"`
	PublishedAt time.Time `gorm:"autoCreateTime"                                  json:"published_at"`
}

func (AngkaLevelVersion) TableName() string { return "angka_level_versions" }

// AngkaSession is one play-through of a level: the seed and object snapshot
// regenerate its questions; Answers holds every try.
type AngkaSession struct {
	ID             uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	ChildID        uuid.UUID `gorm:"type:uuid;not null"`
	LevelID        uuid.UUID `gorm:"type:uuid;not null"`
	LevelVersionID uuid.UUID `gorm:"type:uuid;not null"`
	Seed           int64     `gorm:"not null"`
	ObjectIDs      JSONB     `gorm:"column:object_ids;type:jsonb;not null"`
	Answers        JSONB     `gorm:"type:jsonb;not null"`
	Status         string    `gorm:"not null;default:in_progress"`
	Stars          *int      `gorm:"type:smallint"`
	FirstCorrect   *int      `gorm:"type:smallint"`
	Unlocked       JSONB     `gorm:"type:jsonb"`
	WeakCounts     JSONB     `gorm:"column:weak_counts;type:jsonb;not null"`
	DistractorIDs  JSONB     `gorm:"column:distractor_ids;type:jsonb;not null"`
	// AgeGroupCompleted is the age group this session's completion finished.
	AgeGroupCompleted *int      `gorm:"type:smallint"`
	StartedAt         time.Time `gorm:"not null"`
	UpdatedAt         time.Time `gorm:"not null"`
	CompletedAt       *time.Time
}

func (AngkaSession) TableName() string { return "angka_sessions" }

// AngkaLevelProgress is one child's best result on one level.
type AngkaLevelProgress struct {
	ChildID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	LevelID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	BestStars        int        `gorm:"type:smallint;not null;default:0"`
	Completed        bool       `gorm:"not null;default:false"`
	CurrentSessionID *uuid.UUID `gorm:"type:uuid"`
	UpdatedAt        time.Time  `gorm:"not null"`
}

func (AngkaLevelProgress) TableName() string { return "angka_level_progress" }

// AngkaObjectContent is the shape of AngkaObject.Draft and .Content. Each
// media slot holds an uploaded asset id or an external https URL; the asset
// id wins.
type AngkaObjectContent struct {
	Name             string     `json:"name"`
	QuestionText     string     `json:"question_text"`
	ImageAssetID     *uuid.UUID `json:"image_asset_id"`
	ImageURL         string     `json:"image_url,omitempty"`
	QuestionAudioID  *uuid.UUID `json:"question_audio_id"`
	QuestionAudioURL string     `json:"question_audio_url,omitempty"`
}

// AngkaNumberContent is the shape of AngkaNumber.Draft and .Content.
// Tebalkan is the digit's tracing guide (0–9 only); nil means none yet.
type AngkaNumberContent struct {
	Name         string         `json:"name"`
	AudioAssetID *uuid.UUID     `json:"audio_asset_id"`
	AudioURL     string         `json:"audio_url,omitempty"`
	ObjectID     *uuid.UUID     `json:"object_id"`
	Tebalkan     *AngkaTebalkan `json:"tebalkan,omitempty"`
}

// Tracing tolerances: how far a finger may wander before it is guided back.
const (
	AngkaToleranceLoose  = "loose"
	AngkaToleranceMedium = "medium"
	AngkaToleranceStrict = "strict"
)

// AngkaTebalkan is a digit's tracing guide and settings. Tracing is never
// scored: mirror writing is accepted by default and stroke direction is
// only guided unless EnforceDirection is on.
type AngkaTebalkan struct {
	Enabled          bool                  `json:"enabled"`
	Strokes          []LetterStroke        `json:"strokes"`
	Tolerance        string                `json:"tolerance"`
	MirrorOK         bool                  `json:"mirror_ok"`
	EnforceDirection bool                  `json:"enforce_direction"`
	MinAge           int                   `json:"min_age"`
	Feedback         AngkaTebalkanFeedback `json:"feedback"`
}

// AngkaTebalkanFeedback is the tracing pop-up text; {n} and {next} become
// the digit and the next one.
type AngkaTebalkanFeedback struct {
	Title          string `json:"title"`
	WrongDirection string `json:"wrong_direction"`
	Body           string `json:"body"`
}

// Answer methods.
const (
	AngkaAnswerPick3 = "pick3"
	AngkaAnswerPad   = "pad"
)

// AngkaLevelContent is the shape of AngkaLevel.Draft and version content.
// PrerequisiteID is v1's explicit prerequisite, ignored: levels open in
// (age, sort order). Age is the recommended age group, 3–6 (6 means "6 and
// up"); LegacyStage is v1.1's stage (1–4), read only to fill Age.
type AngkaLevelContent struct {
	Name           string             `json:"name"`
	PrerequisiteID *uuid.UUID         `json:"prerequisite_id,omitempty"`
	Age            int                `json:"age"`
	LegacyStage    int                `json:"stage,omitempty"`
	Range          AngkaRange         `json:"range"`
	QuestionCount  int                `json:"question_count"`
	AnswerMode     string             `json:"answer_mode"`
	ObjectIDs      []uuid.UUID        `json:"object_ids"`
	Layout         string             `json:"layout"`
	Distractors    AngkaDistractors   `json:"distractors"`
	Review         AngkaReview        `json:"review"`
	EasyFirst      bool               `json:"easy_first"`
	WeakWeighting  bool               `json:"weak_weighting"`
	MaxWrongTries  int                `json:"max_wrong_tries"`
	Stars          AngkaStars         `json:"stars"`
	Feedback       AngkaLevelFeedback `json:"feedback"`
}

// AngkaDistractors are the uncounted objects mixed into "mixed" questions.
type AngkaDistractors struct {
	Enabled   bool        `json:"enabled"`
	Min       int         `json:"min"`
	Max       int         `json:"max"`
	ObjectIDs []uuid.UUID `json:"object_ids"`
}

// AngkaReview is how many questions count below the level's range; Min and
// Max are filled by the server: 1 … range.min − 1.
type AngkaReview struct {
	Count int `json:"count"`
	Min   int `json:"min"`
	Max   int `json:"max"`
}

type AngkaRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// AngkaStars are the first-try-correct thresholds for 3 and 2 stars.
type AngkaStars struct {
	Three int `json:"three"`
	Two   int `json:"two"`
}

type AngkaLevelFeedback struct {
	Success string `json:"success"`
	Retry   string `json:"retry"`
	Hint    string `json:"hint"`
}

// AngkaAnswer is every try on one question (1-based Q).
type AngkaAnswer struct {
	Q     int   `json:"q"`
	Tries []int `json:"tries"`
}

// AngkaChildSettings were a parent's Pengaturan Angka choices. Pengaturan
// Angka is removed for now: the rows are kept (and deleted with the account)
// but not read.
type AngkaChildSettings struct {
	ChildID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	StartStage     *int      `gorm:"type:smallint"`
	TracingEnabled *bool
	UpdatedAt      time.Time `gorm:"not null"`
}

func (AngkaChildSettings) TableName() string { return "angka_child_settings" }

// AngkaQuestionResult is a child's first try on one question.
type AngkaQuestionResult struct {
	SessionID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	Q            int       `gorm:"type:smallint;primaryKey;autoIncrement:false"`
	ChildID      uuid.UUID `gorm:"type:uuid;not null"`
	LevelID      uuid.UUID `gorm:"type:uuid;not null"`
	Count        int       `gorm:"type:smallint;not null"`
	AnswerMode   string    `gorm:"not null"`
	FirstCorrect bool      `gorm:"not null"`
	Review       bool      `gorm:"not null"`
	AnsweredAt   time.Time `gorm:"not null"`
}

func (AngkaQuestionResult) TableName() string { return "angka_question_results" }

// AngkaTracingProgress records that a child traced a number. Digit holds the
// number, 0–99; the name is from when only digits could be traced.
type AngkaTracingProgress struct {
	ChildID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	Digit       int       `gorm:"type:smallint;primaryKey;autoIncrement:false"`
	CompletedAt time.Time `gorm:"not null"`
}

func (AngkaTracingProgress) TableName() string { return "angka_tracing_progress" }
