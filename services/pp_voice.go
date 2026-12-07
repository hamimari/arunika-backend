package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"arunika_backend/models"
	"arunika_backend/petualangan"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	purposePpMedia      = "pp_media"
	purposePpAdminMedia = "pp_admin_media"

	ppMediaTTL = 10 * time.Minute

	ppVoicePrefix = "pp/voice/"
	ppSharePrefix = "pp/share/"

	ppMaxVoiceMs = 30500
	ppMinVoiceMs = 300

	// PpMaxVoiceRequest caps the whole multipart upload.
	PpMaxVoiceRequest = 200 << 10
)

// PpMediaLink is a short-lived address of a private file.
type PpMediaLink struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// mediaLink signs a URL for key, valid until the earlier of ten minutes and
// notAfter.
func (c *ppCore) mediaLink(purpose, path string, owner uuid.UUID, key string, notAfter *time.Time) (*PpMediaLink, error) {
	now := c.now()
	ttl := ppMediaTTL
	if notAfter != nil && notAfter.Sub(now) < ttl {
		ttl = notAfter.Sub(now)
	}
	token, err := signPurposeTokenAt(purpose, purposeClaims{UserID: owner.String(), Key: key}, ttl, now)
	if err != nil {
		return nil, err
	}
	return &PpMediaLink{URL: c.BaseURL + path + token, ExpiresAt: now.Add(ttl).UTC().Truncate(time.Second)}, nil
}

func mediaNotFound() *PpError { return ppNotFound("MEDIA_NOT_FOUND") }

func ppVoiceInvalid(reason string) *PpError {
	return ppFail(http.StatusUnprocessableEntity, "VOICE_INVALID", "the recording cannot be used", "reason", reason)
}

// ownClue loads a clue of a hunt of the caller, with the hunt row locked when
// lock is set.
func ownClue(tx *gorm.DB, userID, clueID uuid.UUID, lock bool) (*models.PpClue, *models.PpHunt, error) {
	var clueRow models.PpClue
	err := tx.Joins("JOIN pp_hunts h ON h.id = pp_clues.hunt_id AND h.account_id = ?", userID).
		Where("pp_clues.id = ?", clueID).First(&clueRow).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ppNotFound("CLUE_NOT_FOUND")
	}
	if err != nil {
		return nil, nil, err
	}
	hunt, err := ownHunt(tx, userID, clueRow.HuntID, lock)
	if err != nil {
		return nil, nil, ppNotFound("CLUE_NOT_FOUND")
	}
	if lock {
		// Re-read under the lock: a save may have replaced the row.
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND hunt_id = ?", clueID, hunt.ID).First(&clueRow).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ppNotFound("CLUE_NOT_FOUND")
		}
		if err != nil {
			return nil, nil, err
		}
	}
	return &clueRow, hunt, nil
}

// CheckClueOwner is called before an upload body is read.
func (s *PpService) CheckClueOwner(userID, clueID uuid.UUID) error {
	_, _, err := ownClue(s.db, userID, clueID, false)
	return err
}

type PpVoiceSaved struct {
	ClueID       uuid.UUID `json:"clue_id"`
	VoiceMs      int       `json:"voice_ms"`
	VoiceVersion int       `json:"voice_version"`
}

// touchVoiceHunt takes a ready hunt back to draft when a recording changes.
func (s *PpService) touchVoiceHunt(tx *gorm.DB, h *models.PpHunt) error {
	updates := map[string]interface{}{"updated_at": s.now()}
	if h.Status == models.PpHuntReady {
		updates["status"], updates["ready_at"] = models.PpStatusDraft, nil
	}
	return tx.Model(&models.PpHunt{}).Where("id = ?", h.ID).Updates(updates).Error
}

// SaveVoice stores a recording under a server-chosen key.
func (s *PpService) SaveVoice(ctx context.Context, userID, clueID uuid.UUID, data []byte) (*PpVoiceSaved, error) {
	ms, err := petualangan.InspectADTS(data, ppMaxVoiceMs)
	switch {
	case errors.Is(err, petualangan.ErrAudioTooLong):
		return nil, ppVoiceInvalid("too_long")
	case err != nil:
		return nil, ppVoiceInvalid("not_aac")
	case ms < ppMinVoiceMs:
		return nil, ppVoiceInvalid("too_short")
	}
	_, hunt, err := ownClue(s.db, userID, clueID, false)
	if err != nil {
		return nil, err
	}
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%s%s/%s/%s/%s.aac", ppVoicePrefix, userID, hunt.ID, clueID, hex.EncodeToString(random))
	if err := s.Private.Put(ctx, key, "audio/aac", data); err != nil {
		return nil, err
	}
	out := &PpVoiceSaved{ClueID: clueID, VoiceMs: ms}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		c, h, err := ownClue(tx, userID, clueID, true)
		if err != nil {
			return err
		}
		if c.VoiceKey != nil {
			if err := queueBlob(tx, *c.VoiceKey); err != nil {
				return err
			}
		}
		out.VoiceVersion = c.VoiceVersion + 1
		err = tx.Model(&models.PpClue{}).Where("id = ?", c.ID).Updates(map[string]interface{}{
			"voice_key": key, "voice_ms": ms, "voice_version": out.VoiceVersion, "voice_transcript": nil,
		}).Error
		if err != nil {
			return err
		}
		return s.touchVoiceHunt(tx, h)
	})
	if err != nil {
		if delErr := s.Private.Delete(context.WithoutCancel(ctx), key); delErr != nil {
			slog.Error("pp: orphaned recording", "clue_id", clueID, "error", delErr)
		}
		return nil, err
	}
	return out, nil
}

func (s *PpService) DeleteVoice(userID, clueID uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		c, h, err := ownClue(tx, userID, clueID, true)
		if err != nil {
			return err
		}
		if c.VoiceKey == nil {
			return nil
		}
		if err := queueBlob(tx, *c.VoiceKey); err != nil {
			return err
		}
		err = tx.Model(&models.PpClue{}).Where("id = ?", c.ID).Updates(map[string]interface{}{
			"voice_key": nil, "voice_ms": nil, "voice_version": c.VoiceVersion + 1, "voice_transcript": nil,
		}).Error
		if err != nil {
			return err
		}
		return s.touchVoiceHunt(tx, h)
	})
}

func (s *PpService) VoiceLink(userID, clueID uuid.UUID) (*PpMediaLink, error) {
	c, _, err := ownClue(s.db, userID, clueID, false)
	if err != nil {
		return nil, err
	}
	if c.VoiceKey == nil {
		return nil, mediaNotFound()
	}
	return s.mediaLink(purposePpMedia, "/pp/media/", userID, *c.VoiceKey, nil)
}

// Media returns the bytes a media token stands for. The token is the
// credential, and the object must still be visible to whoever it was made for.
// Every failure is the same 404.
func (s *PpService) Media(ctx context.Context, token string) ([]byte, error) {
	c, err := parsePurposeTokenAt(purposePpMedia, token, s.now)
	if err != nil {
		return nil, mediaNotFound()
	}
	var n int64
	switch {
	case strings.HasPrefix(c.Key, ppVoicePrefix):
		err = s.db.Raw(`SELECT count(*) FROM pp_clues c JOIN pp_hunts h ON h.id = c.hunt_id
			WHERE c.voice_key = ? AND h.account_id = ?`, c.Key, c.UserID).Scan(&n).Error
	case strings.HasPrefix(c.Key, ppSharePrefix):
		err = s.db.Raw(`SELECT count(*) FROM pp_share_voices v
			JOIN pp_shares s ON s.id = v.share_id AND s.status = 'active' AND s.access_until > ?
			JOIN pp_share_members m ON m.share_id = s.id AND m.status = 'approved' AND m.guest_account = ?
			WHERE v.voice_key = ?`, s.now(), c.UserID, c.Key).Scan(&n).Error
	}
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, mediaNotFound()
	}
	if strings.HasPrefix(c.Key, ppSharePrefix) {
		var share models.PpShare
		err := s.db.Where("id = (SELECT share_id FROM pp_share_voices WHERE voice_key = ? LIMIT 1)", c.Key).
			First(&share).Error
		if err != nil {
			return nil, err
		}
		paused, err := sharePaused(s.db, share, s.now())
		if err != nil {
			return nil, err
		}
		if paused {
			return nil, mediaNotFound()
		}
	}
	data, err := s.Private.Get(ctx, c.Key)
	if err != nil {
		return nil, mediaNotFound()
	}
	return data, nil
}
