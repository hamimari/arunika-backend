package services

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"arunika_backend/models"
)

// AuthEventRetention is how long sign-in history is kept (PRD B5).
const AuthEventRetention = 90 * 24 * time.Hour

// AuthEventInput describes one server-side sign-in attempt. When UserID is
// nil and Email is set, the account is looked up so failed password logins
// still appear in that user's history.
type AuthEventInput struct {
	UserID    *uuid.UUID
	Email     string
	Provider  string
	Result    string
	Reason    string
	IP        string
	UserAgent string
}

// AuthEventRecorder writes sign-in history. Recording is best-effort and
// never fails the sign-in it describes.
type AuthEventRecorder interface {
	Record(in AuthEventInput)
}

type AuthEventService struct {
	db *gorm.DB
}

func NewAuthEventService(db *gorm.DB) *AuthEventService {
	return &AuthEventService{db: db}
}

// Record appends an auth_events row and, on success, stamps the matching
// identity's last_used_at (backoffice "terakhir dipakai").
func (s *AuthEventService) Record(in AuthEventInput) {
	userID := in.UserID
	if userID == nil && in.Email != "" {
		var parent models.Parent
		err := s.db.Select("id").
			Where("email_address = ? AND is_deleted = false", strings.TrimSpace(in.Email)).
			First(&parent).Error
		if err == nil {
			userID = &parent.ID
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			slog.Warn("auth event: user lookup failed", "error", err)
		}
	}
	event := models.AuthEvent{
		UserID:   userID,
		Provider: in.Provider,
		Result:   in.Result,
		Reason:   truncateRunes(in.Reason, 100),
		Device:   truncateRunes(in.UserAgent, 128),
		IPHash:   hashIP(in.IP),
	}
	if err := s.db.Create(&event).Error; err != nil {
		slog.Warn("auth event: insert failed", "error", err)
		return
	}
	if in.Result == models.AuthResultSuccess && userID != nil {
		if err := s.db.Model(&models.UserIdentity{}).
			Where("user_id = ? AND provider = ?", *userID, in.Provider).
			Update("last_used_at", time.Now()).Error; err != nil {
			slog.Warn("auth event: identity touch failed", "error", err)
		}
	}
}

// ListForUser returns the user's most recent sign-in attempts, newest first.
func (s *AuthEventService) ListForUser(userID uuid.UUID, limit int) ([]models.AuthEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var events []models.AuthEvent
	err := s.db.Where("user_id = ?", userID).Order("created_at DESC").Limit(limit).Find(&events).Error
	return events, err
}

// Prune deletes events older than the retention window.
func (s *AuthEventService) Prune() (int64, error) {
	res := s.db.Where("created_at < ?", time.Now().Add(-AuthEventRetention)).Delete(&models.AuthEvent{})
	return res.RowsAffected, res.Error
}

// hashIP salts with JWT_SECRET so the stored value cannot be reversed by
// hashing the IPv4 space.
func hashIP(ip string) string {
	if ip == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(os.Getenv("JWT_SECRET") + "|" + ip))
	return hex.EncodeToString(sum[:])
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}
