package services

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"arunika_backend/models"
	"arunika_backend/petualangan"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type PpPlayStart struct {
	ID        uuid.UUID
	ChildID   *uuid.UUID
	StartedAt time.Time
}

type PpPlayView struct {
	ID        uuid.UUID `json:"id"`
	ClueCount int       `json:"clue_count"`
	Found     int       `json:"found"`
}

type PpTrophy struct {
	PlayID     uuid.UUID `json:"play_id"`
	Title      string    `json:"title"`
	FinishedAt time.Time `json:"finished_at"`
	Number     int       `json:"number"`
}

type PpTrophyItem struct {
	PlayID     uuid.UUID  `json:"play_id"`
	Title      string     `json:"title"`
	FinishedAt time.Time  `json:"finished_at"`
	ChildID    *uuid.UUID `json:"child_id"`
}

// existingPlay answers a replayed start: the player's own play wins.
func (s *PpService) existingPlay(userID, playID uuid.UUID) (*PpPlayView, error) {
	var p models.PpPlay
	err := s.db.Where("id = ?", playID).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if p.PlayerAccount != userID {
		return nil, ppConflict("ID_CONFLICT")
	}
	return &PpPlayView{ID: p.ID, ClueCount: p.ClueCount, Found: p.Found}, nil
}

func (s *PpService) createPlay(userID uuid.UUID, in PpPlayStart, p models.PpPlay) (*PpPlayView, bool, error) {
	if err := ownChild(s.db, userID, in.ChildID); err != nil {
		return nil, false, err
	}
	now := s.now()
	started := in.StartedAt.UTC()
	// A phone clock may be wrong, or the play may sync a day later.
	if earliest := now.Add(-36 * time.Hour); started.Before(earliest) {
		started = earliest
	}
	if latest := now.Add(5 * time.Minute); started.After(latest) {
		started = latest
	}
	p.ID, p.PlayerAccount, p.ChildID, p.StartedAt = in.ID, userID, in.ChildID, started
	res := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&p)
	if res.Error != nil {
		return nil, false, res.Error
	}
	if res.RowsAffected == 0 {
		view, err := s.existingPlay(userID, in.ID)
		return view, false, err
	}
	return &PpPlayView{ID: p.ID, ClueCount: p.ClueCount}, true, nil
}

func (s *PpService) beforePlay(userID uuid.UUID, in PpPlayStart) (*PpPlayView, error) {
	if !isUUIDv4(in.ID) {
		return nil, ppFail(http.StatusBadRequest, "BAD_REQUEST", "id must be a UUID v4")
	}
	if in.StartedAt.IsZero() {
		return nil, ppInvalid("started_at", "required")
	}
	return s.existingPlay(userID, in.ID)
}

// StartPlay records the owner playing a ready hunt.
func (s *PpService) StartPlay(userID, huntID uuid.UUID, in PpPlayStart) (*PpPlayView, bool, error) {
	h, err := ownHunt(s.db, userID, huntID, false)
	if err != nil {
		return nil, false, err
	}
	if view, err := s.beforePlay(userID, in); view != nil || err != nil {
		return view, false, err
	}
	if h.Status != models.PpHuntReady {
		return nil, false, ppConflict("HUNT_NOT_READY")
	}
	clues, err := huntClues(s.db, h.ID)
	if err != nil {
		return nil, false, err
	}
	return s.createPlay(userID, in, models.PpPlay{HuntID: &h.ID, TitleSnapshot: h.Title, ClueCount: len(clues)})
}

// StartSharePlay records an approved guest playing a shared hunt.
func (s *PpService) StartSharePlay(userID, shareID uuid.UUID, in PpPlayStart) (*PpPlayView, bool, error) {
	share, _, err := guestShare(s.db, userID, shareID, s.now())
	if err != nil {
		return nil, false, err
	}
	if view, err := s.beforePlay(userID, in); view != nil || err != nil {
		return view, false, err
	}
	var snap petualangan.Snapshot
	if err := json.Unmarshal(share.Snapshot, &snap); err != nil {
		return nil, false, err
	}
	return s.createPlay(userID, in, models.PpPlay{ShareID: &share.ID, TitleSnapshot: shortened(snap.Title, 40), ClueCount: snap.ClueCount})
}

func shortened(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func ownPlay(tx *gorm.DB, userID, playID uuid.UUID) (*models.PpPlay, error) {
	var p models.PpPlay
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND player_account = ?", playID, userID).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ppNotFound("PLAY_NOT_FOUND")
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// PlayProgress never moves backwards.
func (s *PpService) PlayProgress(userID, playID uuid.UUID, found int) (int, error) {
	out := 0
	err := s.db.Transaction(func(tx *gorm.DB) error {
		p, err := ownPlay(tx, userID, playID)
		if err != nil {
			return err
		}
		if found < 0 || found > p.ClueCount {
			return ppInvalid("found", "out_of_range")
		}
		out = max(found, p.Found)
		return tx.Model(&models.PpPlay{}).Where("id = ?", p.ID).
			Updates(map[string]interface{}{"found": out, "last_progress_at": s.now()}).Error
	})
	return out, err
}

type PpPlayFinish struct {
	Found         int
	FinishedAt    time.Time
	DurationS     int
	CrossedLayers bool
}

// FinishPlay is idempotent: the first finish wins.
func (s *PpService) FinishPlay(userID, playID uuid.UUID, in PpPlayFinish) (*PpTrophy, error) {
	var trophy *PpTrophy
	err := s.db.Transaction(func(tx *gorm.DB) error {
		p, err := ownPlay(tx, userID, playID)
		if err != nil {
			return err
		}
		if in.Found != p.ClueCount {
			return ppInvalid("found", "not_all_found")
		}
		if in.DurationS < 0 || in.DurationS > 86400 {
			return ppInvalid("duration_s", "out_of_range")
		}
		if in.FinishedAt.IsZero() {
			return ppInvalid("finished_at", "required")
		}
		if p.FinishedAt == nil {
			finished := in.FinishedAt.UTC().Truncate(time.Second)
			if latest := s.now().Add(5 * time.Minute); finished.After(latest) {
				finished = latest.Truncate(time.Second)
			}
			if finished.Before(p.StartedAt) {
				finished = p.StartedAt.UTC()
			}
			p.FinishedAt = &finished
			err := tx.Model(&models.PpPlay{}).Where("id = ?", p.ID).Updates(map[string]interface{}{
				"found": p.ClueCount, "finished_at": finished, "duration_s": in.DurationS,
				"crossed_layers": in.CrossedLayers, "last_progress_at": s.now(),
			}).Error
			if err != nil {
				return err
			}
		}
		var number int64
		err = tx.Model(&models.PpPlay{}).
			Where("player_account = ? AND finished_at IS NOT NULL AND (finished_at, id) <= (?, ?)", userID, *p.FinishedAt, p.ID).
			Count(&number).Error
		trophy = &PpTrophy{PlayID: p.ID, Title: p.TitleSnapshot, FinishedAt: p.FinishedAt.UTC(), Number: int(number)}
		return err
	})
	return trophy, err
}

func (s *PpService) Trophies(userID uuid.UUID) ([]PpTrophyItem, error) {
	var plays []models.PpPlay
	err := s.db.Where("player_account = ? AND finished_at IS NOT NULL", userID).
		Order("finished_at DESC, id DESC").Limit(100).Find(&plays).Error
	if err != nil {
		return nil, err
	}
	out := make([]PpTrophyItem, 0, len(plays))
	for _, p := range plays {
		out = append(out, PpTrophyItem{PlayID: p.ID, Title: p.TitleSnapshot, FinishedAt: p.FinishedAt.UTC(), ChildID: p.ChildID})
	}
	return out, nil
}
