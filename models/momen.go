package models

import (
	"time"

	"github.com/google/uuid"
)

// Momen Tumbuh. The server relays encrypted records; it never holds a photo,
// video, voice note, title or note in plain form.

const (
	MomenAuthorBunda = "bunda"
	MomenAuthorAyah  = "ayah"

	MomenKindPhone  = "phone"
	MomenKindTablet = "tablet"

	MomenDevicePending = "pending"
	MomenDeviceTrusted = "trusted"
	MomenDeviceRevoked = "revoked"

	MomenRecordMoment = "moment"
	MomenRecordLetter = "letter"

	MomenTagMilestone = "milestone"
	MomenTagBebas     = "bebas"
	MomenTagMpasi     = "mpasi"
	MomenTagTradisi   = "tradisi"
	MomenTagBulanan   = "bulanan"
	MomenTagUkur      = "ukur"

	MomenContentIdea     = "idea"
	MomenContentEvent    = "event"
	MomenContentReminder = "reminder"
	MomenContentTheme    = "theme"
	MomenContentMapTheme = "map_theme"

	MomenStatusDraft    = "draft"
	MomenStatusLive     = "live"
	MomenStatusInactive = "inactive"

	MomenTriggerMonthly    = "monthly"
	MomenTriggerBirthday   = "birthday"
	MomenTriggerLetterOpen = "letter_open"
	MomenTriggerInactive   = "inactive"

	MomenDriveNone      = "none"
	MomenDriveConnected = "connected"
	MomenDriveError     = "error"
)

// MomenErrorCodes are the allowed momen_devices.last_error values.
var MomenErrorCodes = []string{"network", "server", "decrypt", "drive_auth", "drive_quota", "drive_folder_missing", "drive_network"}

// MomenTags are the allowed moment tags.
var MomenTags = []string{MomenTagMilestone, MomenTagBebas, MomenTagMpasi, MomenTagTradisi, MomenTagBulanan, MomenTagUkur}

// MomenSources are the allowed record sources.
var MomenSources = []string{"manual", "gallery", "monthly", "measurement", "milestone", "mpasi", "tradisi", "letter"}

type MomenDevice struct {
	ID                uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID            uuid.UUID `gorm:"type:uuid;not null"`
	AuthorLabel       string    `gorm:"not null"`
	DeviceKind        string    `gorm:"not null"`
	PublicKey         []byte    `gorm:"type:bytea;not null"`
	Status            string    `gorm:"not null;default:pending"`
	DriveAccountCT    []byte    `gorm:"column:drive_account_ct;type:bytea"`
	DriveState        string    `gorm:"not null;default:none"`
	PendingUploads    int       `gorm:"not null;default:0"`
	LastSyncAt        *time.Time
	LastError         *string
	SyncFailures      int `gorm:"not null;default:0"`
	ResyncRequestedAt *time.Time
	LastSeenAt        time.Time `gorm:"not null"`
	CreatedAt         time.Time `gorm:"autoCreateTime"`
	UpdatedAt         time.Time `gorm:"autoUpdateTime"`
}

func (MomenDevice) TableName() string { return "momen_devices" }

type MomenFamilyKey struct {
	UserID     uuid.UUID  `gorm:"type:uuid;primaryKey"`
	KeyVersion int        `gorm:"primaryKey"`
	DeviceID   uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WrappedKey []byte     `gorm:"type:bytea;not null"`
	WrappedBy  *uuid.UUID `gorm:"type:uuid"`
	CreatedAt  time.Time  `gorm:"autoCreateTime"`
}

func (MomenFamilyKey) TableName() string { return "momen_family_keys" }

type MomenRecoveryKey struct {
	UserID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	KeyVersion int       `gorm:"primaryKey"`
	WrappedKey []byte    `gorm:"type:bytea;not null"`
	CreatedAt  time.Time `gorm:"autoCreateTime"`
}

func (MomenRecoveryKey) TableName() string { return "momen_recovery_keys" }

type MomenRecord struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID          uuid.UUID `gorm:"type:uuid;not null"`
	ChildID         uuid.UUID `gorm:"type:uuid;not null"`
	Kind            string    `gorm:"not null"`
	Tag             *string
	Source          string     `gorm:"not null;default:manual"`
	MomentDate      time.Time  `gorm:"type:date;not null"`
	Ciphertext      []byte     `gorm:"type:bytea;not null"`
	Nonce           []byte     `gorm:"type:bytea;not null"`
	KeyVersion      int        `gorm:"not null"`
	Version         int        `gorm:"not null;default:1"`
	ChangeSeq       int64      `gorm:"not null"`
	UpdatedByDevice *uuid.UUID `gorm:"type:uuid"`
	CreatedAt       time.Time  `gorm:"autoCreateTime"`
	UpdatedAt       time.Time  `gorm:"autoUpdateTime"`
	DeletedAt       *time.Time
}

func (MomenRecord) TableName() string { return "momen_records" }

type MomenLetterLock struct {
	RecordID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID      uuid.UUID `gorm:"type:uuid;not null"`
	WriterLabel string    `gorm:"not null"`
	OpenOn      time.Time `gorm:"type:date;not null"`
	WrappedKey  []byte    `gorm:"type:bytea;not null"`
	KeyVersion  int       `gorm:"not null"`
	ReleasedAt  *time.Time
	CreatedAt   time.Time `gorm:"autoCreateTime"`
	UpdatedAt   time.Time `gorm:"autoUpdateTime"`
}

func (MomenLetterLock) TableName() string { return "momen_letter_locks" }

type MomenDriveLink struct {
	UserID        uuid.UUID  `gorm:"type:uuid;primaryKey"`
	OwnerDeviceID *uuid.UUID `gorm:"type:uuid"`
	FolderID      string     `gorm:"not null"`
	SharedWith    JSONB      `gorm:"type:jsonb;not null"`
	Status        string     `gorm:"not null;default:connected"`
	LastBackupAt  *time.Time
	UpdatedAt     time.Time `gorm:"autoUpdateTime"`
}

func (MomenDriveLink) TableName() string { return "momen_drive_links" }

type MomenChildSettings struct {
	ChildID       uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID        uuid.UUID `gorm:"type:uuid;not null"`
	RemindersOn   bool      `gorm:"not null"`
	PublicCheckOn bool      `gorm:"not null"`
	HiddenEvents  TextArray `gorm:"type:text[];not null"`
	UpdatedAt     time.Time `gorm:"autoUpdateTime"`
}

func (MomenChildSettings) TableName() string { return "momen_child_settings" }

type MomenContent struct {
	ID          int64      `gorm:"primaryKey"`
	Type        string     `gorm:"not null"`
	Payload     JSONB      `gorm:"type:jsonb;not null"`
	Status      string     `gorm:"not null;default:draft"`
	Sort        int        `gorm:"not null;default:0"`
	UpdatedBy   *uuid.UUID `gorm:"type:uuid"`
	PublishedBy *uuid.UUID `gorm:"type:uuid"`
	PublishedAt *time.Time
	CreatedAt   time.Time `gorm:"autoCreateTime"`
	UpdatedAt   time.Time `gorm:"autoUpdateTime"`
}

func (MomenContent) TableName() string { return "momen_content" }

type MomenEvent struct {
	ID     int64     `gorm:"primaryKey"`
	UserID uuid.UUID `gorm:"type:uuid;not null"`
	Event  string    `gorm:"not null"`
	Props  JSONB     `gorm:"type:jsonb;not null"`
	At     time.Time `gorm:"not null"`
}

func (MomenEvent) TableName() string { return "momen_events" }

type MomenReminderLog struct {
	ChildID        uuid.UUID  `gorm:"type:uuid;primaryKey"`
	UserID         uuid.UUID  `gorm:"type:uuid;not null"`
	Trigger        string     `gorm:"primaryKey"`
	PeriodKey      string     `gorm:"primaryKey"`
	Status         string     `gorm:"not null"`
	NotificationID *uuid.UUID `gorm:"type:uuid"`
	CreatedAt      time.Time  `gorm:"autoCreateTime"`
}

func (MomenReminderLog) TableName() string { return "momen_reminder_log" }
