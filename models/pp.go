package models

import (
	"time"

	"github.com/google/uuid"
)

// Peta Petualangan (V79). Columns with a database default of TRUE carry no
// gorm default tag, so a false value is always written.

const (
	FeatureFlagPetaPetualangan = "peta_petualangan"
	FeatureFlagPpSharing       = "pp_sharing"

	AdminFeatureRoleContent   = "pp_content"
	AdminFeatureRoleModerator = "pp_moderator"

	PpStatusDraft  = "draft"
	PpStatusLive   = "live"
	PpStatusHidden = "hidden"

	PpHuntReady       = "ready"
	PpHuntNeedsReview = "needs_review"

	PpSharePendingReview = "pending_review"
	PpShareActive        = "active"
	PpShareEnded         = "ended"
	PpShareRevoked       = "revoked"

	PpMemberRequested = "requested"
	PpMemberInvited   = "invited"
	PpMemberApproved  = "approved"
	PpMemberDeclined  = "declined"
	PpMemberLeft      = "left"

	PpHoldOpen    = "open"
	PpHoldAllowed = "allowed"
	PpHoldHidden  = "hidden"
)

type AdminFeatureRole struct {
	AdminID   uuid.UUID  `gorm:"type:uuid;primaryKey"`
	Role      string     `gorm:"primaryKey"`
	GrantedBy *uuid.UUID `gorm:"type:uuid"`
	GrantedAt time.Time  `gorm:"autoCreateTime"`
}

func (AdminFeatureRole) TableName() string { return "admin_feature_roles" }

// PpComponentFields is a component without its artwork: the shape the admin
// API takes and the pack manifest carries.
type PpComponentFields struct {
	ID         string `gorm:"primaryKey" json:"id"`
	Name       string `json:"name"`
	Grp        string `json:"grp"`
	AppTab     string `json:"app_tab"`
	Layer      string `json:"layer"`
	W          int    `json:"w"`
	H          int    `json:"h"`
	IsPath     bool   `json:"is_path"`
	Unsafe     bool   `json:"unsafe"`
	Blocking   bool   `json:"blocking"`
	Rotatable  bool   `json:"rotatable"`
	Connects   bool   `json:"connects"`
	LinksLayer bool   `json:"links_layer"`
	Visible    bool   `json:"visible"`
	Sort       int    `json:"sort"`
}

type PpComponent struct {
	PpComponentFields
	SvgKey    *string    `json:"-"`
	SvgSha256 *string    `gorm:"column:svg_sha256" json:"-"`
	SvgBytes  *int       `json:"svg_bytes"`
	UpdatedBy *uuid.UUID `gorm:"type:uuid" json:"-"`
	CreatedAt time.Time  `json:"-"`
	UpdatedAt time.Time  `json:"-"`
}

// Fields returns the component without its artwork.
func (c PpComponent) Fields() PpComponentFields { return c.PpComponentFields }

func (PpComponent) TableName() string { return "pp_components" }

type PpBase struct {
	ID        string     `gorm:"primaryKey" json:"id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	SvgKey    *string    `json:"-"`
	SvgSha256 *string    `gorm:"column:svg_sha256" json:"-"`
	SvgBytes  *int       `json:"svg_bytes"`
	UpdatedBy *uuid.UUID `gorm:"type:uuid" json:"-"`
	UpdatedAt time.Time  `json:"-"`
}

func (PpBase) TableName() string { return "pp_bases" }

type PpPack struct {
	Version     int `gorm:"primaryKey;autoIncrement:false"`
	Manifest    JSONB
	ZipKey      string
	Sha256      string `gorm:"column:sha256"`
	SizeBytes   int
	PublishedBy *uuid.UUID `gorm:"type:uuid"`
	PublishedAt time.Time
}

func (PpPack) TableName() string { return "pp_packs" }

type PpTemplate struct {
	ID          string     `gorm:"primaryKey" json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Layers      TextArray  `json:"layers"`
	Doc         JSONB      `json:"doc"`
	Premium     bool       `json:"premium"`
	AgeMin      *int       `json:"age_min"`
	AgeMax      *int       `json:"age_max"`
	Status      string     `json:"status"`
	Sort        int        `json:"sort"`
	UpdatedBy   *uuid.UUID `gorm:"type:uuid" json:"-"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func (PpTemplate) TableName() string { return "pp_templates" }

type PpRiddle struct {
	ID           uuid.UUID  `gorm:"type:uuid;default:uuid_generate_v4();primaryKey" json:"id"`
	ComponentID  string     `json:"component_id"`
	Text         string     `json:"text"`
	AgeMin       int        `json:"age_min"`
	AgeMax       int        `json:"age_max"`
	VoiceAssetID *uuid.UUID `gorm:"type:uuid" json:"voice_asset_id"`
	Status       string     `json:"status"`
	UpdatedBy    *uuid.UUID `gorm:"type:uuid" json:"-"`
	CreatedAt    time.Time  `json:"-"`
	UpdatedAt    time.Time  `json:"-"`
}

func (PpRiddle) TableName() string { return "pp_riddles" }

type PpHuntIdea struct {
	ID        uuid.UUID  `gorm:"type:uuid;default:uuid_generate_v4();primaryKey" json:"id"`
	Name      string     `json:"name"`
	Steps     JSONB      `json:"steps"`
	AgeMin    int        `json:"age_min"`
	AgeMax    int        `json:"age_max"`
	Premium   bool       `json:"premium"`
	Status    string     `json:"status"`
	UpdatedBy *uuid.UUID `gorm:"type:uuid" json:"-"`
	UpdatedAt time.Time  `json:"-"`
}

func (PpHuntIdea) TableName() string { return "pp_hunt_ideas" }

type PpMap struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	AccountID   uuid.UUID  `gorm:"type:uuid"`
	ChildID     *uuid.UUID `gorm:"type:uuid"`
	Name        string
	Template    string
	Layers      TextArray
	Doc         JSONB
	Rev         int
	PackVersion int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   *time.Time
}

func (PpMap) TableName() string { return "pp_maps" }

type PpHunt struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	MapID     uuid.UUID `gorm:"type:uuid"`
	AccountID uuid.UUID `gorm:"type:uuid"`
	Title     string
	CreatedBy string
	Status    string
	Checklist JSONB
	MapRev    int
	Rev       int
	ReadyAt   *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (PpHunt) TableName() string { return "pp_hunts" }

type PpClue struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey"`
	HuntID          uuid.UUID `gorm:"type:uuid"`
	Position        int
	IsTreasure      bool
	Kind            string
	Layer           string
	X               int
	Y               int
	AnchorItem      *string
	RoomID          *string
	RiddleID        *uuid.UUID `gorm:"type:uuid"`
	Text            *string
	VoiceKey        *string
	VoiceMs         *int
	VoiceVersion    int
	VoiceTranscript *string
	CrossesDoor     *string
	NeedsMove       bool
}

func (PpClue) TableName() string { return "pp_clues" }

type PpShare struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	HuntID        uuid.UUID `gorm:"type:uuid"`
	OwnerAccount  uuid.UUID `gorm:"type:uuid"`
	Status        string
	CodeHash      *string
	CodeExpiresAt *time.Time
	MaxFamilies   int
	ShowNickname  bool
	Nickname      *string
	Snapshot      JSONB
	ActivatedAt   *time.Time
	AccessUntil   *time.Time
	RevokedAt     *time.Time
	EndedAt       *time.Time
	CreatedAt     time.Time
}

func (PpShare) TableName() string { return "pp_shares" }

type PpShareMember struct {
	ID           uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	ShareID      uuid.UUID `gorm:"type:uuid"`
	GuestAccount uuid.UUID `gorm:"type:uuid"`
	GuestLabel   string
	Status       string
	RequestedAt  time.Time
	DecidedAt    *time.Time
}

func (PpShareMember) TableName() string { return "pp_share_members" }

type PpShareVoice struct {
	ShareID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	ClueID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	VoiceKey string
	VoiceMs  int
}

func (PpShareVoice) TableName() string { return "pp_share_voices" }

type PpFamilyLink struct {
	ID            uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	AccountID     uuid.UUID `gorm:"type:uuid"`
	PeerAccountID uuid.UUID `gorm:"type:uuid"`
	PeerLabel     string
	CreatedAt     time.Time
}

func (PpFamilyLink) TableName() string { return "pp_family_links" }

type PpClueHold struct {
	ID        uuid.UUID  `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	ShareID   uuid.UUID  `gorm:"type:uuid"`
	ClueID    *uuid.UUID `gorm:"type:uuid"`
	Field     string
	Reasons   TextArray
	Status    string
	DecidedBy *uuid.UUID `gorm:"type:uuid"`
	DecidedAt *time.Time
	CreatedAt time.Time
}

func (PpClueHold) TableName() string { return "pp_clue_holds" }

type PpPlay struct {
	ID             uuid.UUID  `gorm:"type:uuid;primaryKey"`
	HuntID         *uuid.UUID `gorm:"type:uuid"`
	ShareID        *uuid.UUID `gorm:"type:uuid"`
	PlayerAccount  uuid.UUID  `gorm:"type:uuid"`
	ChildID        *uuid.UUID `gorm:"type:uuid"`
	TitleSnapshot  string
	ClueCount      int
	Found          int
	CrossedLayers  bool
	StartedAt      time.Time
	LastProgressAt *time.Time
	FinishedAt     *time.Time
	DurationS      *int
}

func (PpPlay) TableName() string { return "pp_plays" }
