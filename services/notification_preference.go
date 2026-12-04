package services

import (
	"errors"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// NotificationPreferences is what a parent has opted in or out of.
type NotificationPreferences struct {
	WeeklySummary bool `json:"weekly_summary"`
}

// weeklySummaryOn is true unless the parent turned it off.
func weeklySummaryOn(db *gorm.DB, userID uuid.UUID) (bool, error) {
	var p models.NotificationPreference
	err := db.Where("user_id = ?", userID).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	return p.WeeklySummary, err
}

// Preferences reads the parent's notification preferences.
func (s *NotificationService) Preferences(userID uuid.UUID) (*NotificationPreferences, error) {
	on, err := weeklySummaryOn(s.db, userID)
	if err != nil {
		return nil, err
	}
	return &NotificationPreferences{WeeklySummary: on}, nil
}

// SetWeeklySummary stores the opt-in; the change time moves only when the
// value does.
func (s *NotificationService) SetWeeklySummary(userID uuid.UUID, on bool) (*NotificationPreferences, error) {
	current, err := weeklySummaryOn(s.db, userID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	row := models.NotificationPreference{UserID: userID, WeeklySummary: on, UpdatedAt: now}
	columns := []string{"weekly_summary", "updated_at"}
	if current != on {
		row.WeeklySummaryChangedAt = &now
		columns = append(columns, "weekly_summary_changed_at")
	}
	if err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns(columns),
	}).Create(&row).Error; err != nil {
		return nil, err
	}
	return &NotificationPreferences{WeeklySummary: on}, nil
}
