package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"arunika_backend/models"
	"arunika_backend/petualangan"
	"arunika_backend/storage"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Peta Petualangan. Nothing in these services logs a map document, label,
// room name, clue text, transcript, share code, token, nickname, family label
// or voice bytes (design.md D-LOG): only ids, counts and error codes.

// PpError is a refusal the API answers with: status, code and extra fields.
type PpError struct {
	Status  int
	Code    string
	Message string
	Extra   map[string]interface{}
}

func (e *PpError) Error() string { return e.Code }

// ppFail builds a PpError; extra is key, value pairs.
func ppFail(status int, code, message string, extra ...interface{}) *PpError {
	e := &PpError{Status: status, Code: code, Message: message}
	for i := 0; i+1 < len(extra); i += 2 {
		if e.Extra == nil {
			e.Extra = map[string]interface{}{}
		}
		e.Extra[fmt.Sprint(extra[i])] = extra[i+1]
	}
	return e
}

func ppNotFound(code string) *PpError { return ppFail(http.StatusNotFound, code, "not found") }

func ppConflict(code string, extra ...interface{}) *PpError {
	return ppFail(http.StatusConflict, code, "conflict", extra...)
}

func ppInvalid(field, reason string) *PpError {
	return ppFail(http.StatusUnprocessableEntity, "VALIDATION_FAILED", "validation failed", "field", field, "reason", reason)
}

func ppPremium(limit string) *PpError {
	return ppFail(http.StatusForbidden, "PREMIUM_REQUIRED", "premium required", "limit", limit)
}

func ppEnded() *PpError { return ppFail(http.StatusGone, "SHARE_ENDED", "this share has ended") }

func ppLabelFlagged() *PpError {
	return ppFail(http.StatusUnprocessableEntity, "LABEL_FLAGGED", "that name cannot be used")
}

// ppText checks a short free-text field.
func ppText(field, value string, max int) error {
	if !petualangan.ValidText(value, max) {
		return ppInvalid(field, "invalid")
	}
	return nil
}

// ppName is ppText for a name another family reads. Direction overrides would
// let it display as something else.
func ppName(field, value string, max int) error {
	if strings.ContainsFunc(value, func(r rune) bool { return unicode.Is(unicode.Bidi_Control, r) }) {
		return ppInvalid(field, "invalid")
	}
	return ppText(field, value, max)
}

// ppSQLLogger keeps query values (documents, clue text, labels) out of logs.
var ppSQLLogger = logger.New(
	log.New(slogWriter{}, "", 0),
	logger.Config{
		SlowThreshold:             time.Second,
		LogLevel:                  logger.Warn,
		IgnoreRecordNotFoundError: true,
		ParameterizedQueries:      true,
	},
)

type slogWriter struct{}

func (slogWriter) Write(p []byte) (int, error) {
	slog.Warn("pp sql", "detail", strings.TrimSpace(string(p)))
	return len(p), nil
}

// Transcriber turns a recorded clue into text for the share filter.
type Transcriber interface {
	Transcribe(ctx context.Context, aac []byte) (string, error)
}

// ErrTranscriberUnavailable means a person has to listen instead.
var ErrTranscriberUnavailable = errors.New("no transcriber is configured")

// NoTranscriber is used until a speech-to-text service is chosen: every shared
// voice then waits for a moderator.
type NoTranscriber struct{}

func (NoTranscriber) Transcribe(context.Context, []byte) (string, error) {
	return "", ErrTranscriberUnavailable
}

// PpNotifier is the part of NotificationService the feature uses.
type PpNotifier interface {
	SendToUser(userID uuid.UUID, notifType string, msg PushMessage) (int, int, error)
	SendDataToTopic(topic string, data map[string]string) error
}

// PpDeps is everything the Peta Petualangan services need.
type PpDeps struct {
	DB          *gorm.DB
	Redis       *redis.Client
	Private     storage.PrivateStore
	Public      storage.Store
	Entitlement *EntitlementService
	Assets      *AssetService
	Audit       *AuditService
	Notify      PpNotifier
	Transcriber Transcriber
	// BaseURL is the API's own address (APP_DOMAIN), for media links.
	BaseURL string
}

type ppCore struct {
	PpDeps
	db  *gorm.DB
	now func() time.Time
}

func newPpCore(d PpDeps) ppCore {
	d.BaseURL = strings.TrimRight(d.BaseURL, "/")
	// Push titles and bodies carry family text.
	if n, ok := d.Notify.(*NotificationService); ok && n.db != nil {
		d.Notify = n.withLogger(ppSQLLogger)
	}
	if d.Transcriber == nil {
		d.Transcriber = NoTranscriber{}
	}
	c := ppCore{PpDeps: d, now: func() time.Time { return time.Now().UTC() }}
	if d.DB != nil {
		c.db = d.DB.Session(&gorm.Session{Logger: ppSQLLogger})
	}
	return c
}

// PpService serves the family-facing routes.
type PpService struct{ ppCore }

func NewPpService(d PpDeps) *PpService { return &PpService{newPpCore(d)} }

// SetClock replaces the clock in tests.
func (s *PpService) SetClock(now func() time.Time) { s.now = now }

// SetTranscriber replaces the speech-to-text step.
func (s *PpService) SetTranscriber(t Transcriber) { s.Transcriber = t }

func (s *PpService) isPremium(userID uuid.UUID) (bool, error) {
	return s.Entitlement.HasActiveSubscription(userID)
}

// ownChild checks that childID is one of the caller's children.
func ownChild(tx *gorm.DB, userID uuid.UUID, childID *uuid.UUID) error {
	if childID == nil {
		return nil
	}
	var n int64
	err := tx.Model(&models.Children{}).
		Where("id = ? AND parent_id = ? AND is_deleted IS NOT TRUE", *childID, userID).Count(&n).Error
	if err != nil {
		return err
	}
	if n == 0 {
		return ppNotFound("CHILD_NOT_FOUND")
	}
	return nil
}

// queueBlob records a private object for the deletion job.
func queueBlob(tx *gorm.DB, key string) error {
	return tx.Exec("INSERT INTO pp_blob_deletions (store, key) VALUES ('private', ?)", key).Error
}

// queueHuntVoices queues the voice recordings of the hunts.
func queueHuntVoices(tx *gorm.DB, huntIDs []uuid.UUID) error {
	if len(huntIDs) == 0 {
		return nil
	}
	return tx.Exec(`INSERT INTO pp_blob_deletions (store, key)
		SELECT 'private', voice_key FROM pp_clues WHERE hunt_id IN ? AND voice_key IS NOT NULL`, huntIDs).Error
}

// isUUIDv4 is the form every client-minted id must have.
func isUUIDv4(id uuid.UUID) bool { return id.Version() == 4 && id.Variant() == uuid.RFC4122 }
