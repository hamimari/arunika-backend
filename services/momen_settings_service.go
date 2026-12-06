package services

import (
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var momenKeyPattern = regexp.MustCompile(`^[a-z0-9_]{2,40}$`)

// MomenSettingsService holds the Drive link and per-child settings.
type MomenSettingsService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewMomenSettingsService(db *gorm.DB) *MomenSettingsService {
	return &MomenSettingsService{db: db, now: time.Now}
}

// DriveShare is one entry of the sharing list.
type DriveShare struct {
	DeviceID string    `json:"device_id"`
	At       time.Time `json:"at"`
}

// DriveLinkInput is the body of PUT /momen/drive-link.
type DriveLinkInput struct {
	FolderID     string       `json:"folder_id"`
	Status       string       `json:"status"`
	LastBackupAt *time.Time   `json:"last_backup_at"`
	SharedWith   []DriveShare `json:"shared_with"`
}

// DriveLinkView is the Drive link as the app sees it.
type DriveLinkView struct {
	FolderID      string       `json:"folder_id"`
	OwnerDeviceID *uuid.UUID   `json:"owner_device_id"`
	SharedWith    []DriveShare `json:"shared_with"`
	Status        string       `json:"status"`
	LastBackupAt  *time.Time   `json:"last_backup_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

func driveLinkView(l *models.MomenDriveLink) DriveLinkView {
	shared := []DriveShare{}
	_ = json.Unmarshal(l.SharedWith, &shared)
	if shared == nil {
		shared = []DriveShare{}
	}
	return DriveLinkView{FolderID: l.FolderID, OwnerDeviceID: l.OwnerDeviceID, SharedWith: shared,
		Status: l.Status, LastBackupAt: l.LastBackupAt, UpdatedAt: l.UpdatedAt}
}

// DriveLink returns the link, or nil when none is set.
func (s *MomenSettingsService) DriveLink(userID uuid.UUID) (*DriveLinkView, error) {
	var l models.MomenDriveLink
	err := s.db.Where("user_id = ?", userID).First(&l).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := driveLinkView(&l)
	return &v, nil
}

// PutDriveLink upserts the link; the first writer becomes the owner device.
func (s *MomenSettingsService) PutDriveLink(userID uuid.UUID, device *models.MomenDevice, in DriveLinkInput) (*DriveLinkView, error) {
	if device.Status != models.MomenDeviceTrusted {
		return nil, ErrMomenNotTrusted
	}
	if n := len(in.FolderID); n < 10 || n > 200 {
		return nil, momenInvalid("folder_id", "must be 10 to 200 characters")
	}
	if in.Status == "" {
		in.Status = "connected"
	}
	if in.Status != "connected" && in.Status != "revoked" && in.Status != "error" {
		return nil, momenInvalid("status", "must be connected, revoked or error")
	}
	if len(in.SharedWith) > 20 {
		return nil, momenInvalid("shared_with", "at most 20 entries")
	}
	for _, sh := range in.SharedWith {
		if _, err := uuid.Parse(sh.DeviceID); err != nil {
			return nil, momenInvalid("shared_with.device_id", "must be a UUID")
		}
	}
	if in.SharedWith == nil {
		in.SharedWith = []DriveShare{}
	}
	shared, _ := json.Marshal(in.SharedWith)
	owner := device.ID
	row := models.MomenDriveLink{
		UserID: userID, OwnerDeviceID: &owner, FolderID: in.FolderID, SharedWith: shared,
		Status: in.Status, LastBackupAt: in.LastBackupAt, UpdatedAt: s.now(),
	}
	err := s.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"folder_id": row.FolderID, "shared_with": gorm.Expr("?::jsonb", string(shared)), "status": row.Status,
			"last_backup_at": gorm.Expr("COALESCE(?, momen_drive_links.last_backup_at)", row.LastBackupAt),
			"updated_at":     row.UpdatedAt,
		}),
	}).Create(&row).Error
	if err != nil {
		return nil, err
	}
	return s.DriveLink(userID)
}

// ChildSettings is the per-child switches.
type ChildSettings struct {
	RemindersOn   bool     `json:"reminders_on"`
	PublicCheckOn bool     `json:"public_check_on"`
	HiddenEvents  []string `json:"hidden_events"`
}

// ChildSettingsInput is the body of PUT /children/:childId/momen/settings.
type ChildSettingsInput struct {
	RemindersOn   *bool    `json:"reminders_on"`
	PublicCheckOn *bool    `json:"public_check_on"`
	HiddenEvents  []string `json:"hidden_events"`
}

func (s *MomenSettingsService) ownedChild(userID, childID uuid.UUID) error {
	var n int64
	if err := s.db.Model(&models.Children{}).
		Where("id = ? AND parent_id = ? AND is_deleted = false", childID, userID).Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrChildNotFound
	}
	return nil
}

func (s *MomenSettingsService) settings(childID uuid.UUID) (ChildSettings, error) {
	out := ChildSettings{RemindersOn: true, PublicCheckOn: true, HiddenEvents: []string{}}
	var row models.MomenChildSettings
	err := s.db.Where("child_id = ?", childID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.RemindersOn, out.PublicCheckOn = row.RemindersOn, row.PublicCheckOn
	out.HiddenEvents = append([]string{}, row.HiddenEvents...)
	return out, nil
}

// ChildSettings returns the settings, defaults when none are stored.
func (s *MomenSettingsService) ChildSettings(userID, childID uuid.UUID) (*ChildSettings, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	out, err := s.settings(childID)
	return &out, err
}

// PutChildSettings changes the given fields and keeps the rest.
func (s *MomenSettingsService) PutChildSettings(userID, childID uuid.UUID, in ChildSettingsInput) (*ChildSettings, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	if len(in.HiddenEvents) > 30 {
		return nil, momenInvalid("hidden_events", "at most 30 keys")
	}
	for _, k := range in.HiddenEvents {
		if !momenKeyPattern.MatchString(k) {
			return nil, momenInvalid("hidden_events", "keys are 2 to 40 characters a-z, 0-9, _")
		}
	}
	cur, err := s.settings(childID)
	if err != nil {
		return nil, err
	}
	if in.RemindersOn != nil {
		cur.RemindersOn = *in.RemindersOn
	}
	if in.PublicCheckOn != nil {
		cur.PublicCheckOn = *in.PublicCheckOn
	}
	if in.HiddenEvents != nil {
		cur.HiddenEvents = in.HiddenEvents
	}
	row := models.MomenChildSettings{
		ChildID: childID, UserID: userID, RemindersOn: cur.RemindersOn, PublicCheckOn: cur.PublicCheckOn,
		HiddenEvents: models.TextArray(cur.HiddenEvents), UpdatedAt: s.now(),
	}
	if err := s.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
		return nil, err
	}
	return &cur, nil
}
