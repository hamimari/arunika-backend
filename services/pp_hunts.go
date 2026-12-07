package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"arunika_backend/models"
	"arunika_backend/petualangan"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ppMaxClueRows = petualangan.PremiumMaxClues + 1

type PpClueIn struct {
	ID         uuid.UUID
	Position   int
	IsTreasure bool
	Kind       string
	Layer      string
	X          int
	Y          int
	RiddleID   *uuid.UUID
	Text       *string
}

type PpHuntSave struct {
	Title     string
	MapRev    int
	Checklist petualangan.Checklist
	Clues     []PpClueIn
}

type PpClueOut struct {
	ID             uuid.UUID  `json:"id"`
	Position       int        `json:"position"`
	IsTreasure     bool       `json:"is_treasure"`
	Kind           string     `json:"kind"`
	Layer          string     `json:"layer"`
	X              int        `json:"x"`
	Y              int        `json:"y"`
	RiddleID       *uuid.UUID `json:"riddle_id"`
	Text           *string    `json:"text"`
	AnchorItem     *string    `json:"anchor_item"`
	RoomID         *string    `json:"room_id"`
	CrossesDoor    *string    `json:"crosses_door"`
	NeedsMove      bool       `json:"needs_move"`
	HasVoice       bool       `json:"has_voice"`
	VoiceMs        *int       `json:"voice_ms"`
	VoiceVersion   int        `json:"voice_version"`
	RiddleText     *string    `json:"riddle_text"`
	RiddleAudioURL *string    `json:"riddle_audio_url"`
}

type PpHuntHead struct {
	ID        uuid.UUID             `json:"id"`
	MapID     uuid.UUID             `json:"map_id"`
	Title     string                `json:"title"`
	CreatedBy string                `json:"created_by"`
	Status    string                `json:"status"`
	Checklist petualangan.Checklist `json:"checklist"`
	MapRev    int                   `json:"map_rev"`
	Rev       int                   `json:"rev"`
	ReadyAt   *time.Time            `json:"ready_at"`
	UpdatedAt time.Time             `json:"updated_at"`
}

type PpHuntView struct {
	PpHuntHead
	Clues []PpClueOut `json:"clues"`
}

type PpHuntSummary struct {
	PpHuntHead
	ClueCount  int      `json:"clue_count"`
	LayersUsed []string `json:"layers_used"`
}

type PpHuntSaved struct {
	Hunt     *PpHuntView           `json:"hunt"`
	Problems []petualangan.Problem `json:"problems"`
	Warnings []petualangan.Warning `json:"warnings"`
}

func checklistOf(raw models.JSONB) petualangan.Checklist {
	var c petualangan.Checklist
	_ = json.Unmarshal(raw, &c)
	return c
}

func huntHead(h models.PpHunt) PpHuntHead {
	head := PpHuntHead{
		ID: h.ID, MapID: h.MapID, Title: h.Title, CreatedBy: h.CreatedBy, Status: h.Status,
		Checklist: checklistOf(h.Checklist), MapRev: h.MapRev, Rev: h.Rev, UpdatedAt: h.UpdatedAt.UTC(),
	}
	if h.ReadyAt != nil {
		t := h.ReadyAt.UTC()
		head.ReadyAt = &t
	}
	return head
}

func huntClues(tx *gorm.DB, huntID uuid.UUID) ([]models.PpClue, error) {
	var rows []models.PpClue
	err := tx.Where("hunt_id = ?", huntID).Order("position").Find(&rows).Error
	return rows, err
}

func riddlesOf(tx *gorm.DB, clues []models.PpClue) (map[uuid.UUID]models.PpRiddle, []models.PpRiddle, error) {
	var ids []uuid.UUID
	for _, c := range clues {
		if c.RiddleID != nil {
			ids = append(ids, *c.RiddleID)
		}
	}
	byID := map[uuid.UUID]models.PpRiddle{}
	var rows []models.PpRiddle
	if len(ids) == 0 {
		return byID, rows, nil
	}
	if err := tx.Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	for _, r := range rows {
		byID[r.ID] = r
	}
	return byID, rows, nil
}

func (s *PpService) huntView(tx *gorm.DB, h models.PpHunt) (*PpHuntView, error) {
	clues, err := huntClues(tx, h.ID)
	if err != nil {
		return nil, err
	}
	riddles, rows, err := riddlesOf(tx, clues)
	if err != nil {
		return nil, err
	}
	audio, err := s.riddleAudio(tx, rows)
	if err != nil {
		return nil, err
	}
	view := &PpHuntView{PpHuntHead: huntHead(h), Clues: make([]PpClueOut, 0, len(clues))}
	for _, c := range clues {
		out := PpClueOut{
			ID: c.ID, Position: c.Position, IsTreasure: c.IsTreasure, Kind: c.Kind, Layer: c.Layer,
			X: c.X, Y: c.Y, RiddleID: c.RiddleID, Text: c.Text, AnchorItem: c.AnchorItem, RoomID: c.RoomID,
			CrossesDoor: c.CrossesDoor, NeedsMove: c.NeedsMove, HasVoice: c.VoiceKey != nil,
			VoiceMs: c.VoiceMs, VoiceVersion: c.VoiceVersion,
		}
		if c.RiddleID != nil {
			if r, ok := riddles[*c.RiddleID]; ok {
				text := r.Text
				out.RiddleText = &text
				if url, ok := audio[r.ID]; ok {
					out.RiddleAudioURL = &url
				}
			}
		}
		view.Clues = append(view.Clues, out)
	}
	return view, nil
}

// ownHunt loads a hunt of the caller. lock takes a row lock.
func ownHunt(tx *gorm.DB, userID, huntID uuid.UUID, lock bool) (*models.PpHunt, error) {
	if lock {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var h models.PpHunt
	err := tx.Where("id = ? AND account_id = ?", huntID, userID).First(&h).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ppNotFound("HUNT_NOT_FOUND")
	}
	if err != nil {
		return nil, err
	}
	return &h, nil
}

func (s *PpService) ListHunts(userID, mapID uuid.UUID) ([]PpHuntSummary, error) {
	if _, err := ownMap(s.db, userID, mapID, false); err != nil {
		return nil, err
	}
	var hunts []models.PpHunt
	err := s.db.Where("map_id = ? AND account_id = ?", mapID, userID).Order("updated_at DESC, id").Find(&hunts).Error
	if err != nil {
		return nil, err
	}
	out := make([]PpHuntSummary, 0, len(hunts))
	for _, h := range hunts {
		clues, err := huntClues(s.db, h.ID)
		if err != nil {
			return nil, err
		}
		layers := []string{}
		for _, id := range []string{petualangan.LayerDalam, petualangan.LayerLuar} {
			for _, c := range clues {
				if c.Layer == id {
					layers = append(layers, id)
					break
				}
			}
		}
		out = append(out, PpHuntSummary{PpHuntHead: huntHead(h), ClueCount: len(clues), LayersUsed: layers})
	}
	return out, nil
}

func (s *PpService) GetHunt(userID, huntID uuid.UUID) (*PpHuntView, error) {
	h, err := ownHunt(s.db, userID, huntID, false)
	if err != nil {
		return nil, err
	}
	return s.huntView(s.db, *h)
}

func (s *PpService) existingHunt(userID, mapID, huntID uuid.UUID) (*PpHuntView, error) {
	var h models.PpHunt
	err := s.db.Where("id = ?", huntID).First(&h).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if h.AccountID != userID || h.MapID != mapID {
		return nil, ppConflict("ID_CONFLICT")
	}
	return s.huntView(s.db, h)
}

// CreateHunt is idempotent on the client's id.
func (s *PpService) CreateHunt(userID, mapID, huntID uuid.UUID, title, createdBy string) (*PpHuntView, bool, error) {
	if !isUUIDv4(huntID) {
		return nil, false, ppFail(http.StatusBadRequest, "BAD_REQUEST", "id must be a UUID v4")
	}
	if err := ppText("title", title, 40); err != nil {
		return nil, false, err
	}
	if createdBy != "parent" && createdBy != "child" {
		return nil, false, ppInvalid("created_by", "invalid")
	}
	m, err := ownMap(s.db, userID, mapID, false)
	if err != nil {
		return nil, false, err
	}
	if view, err := s.existingHunt(userID, mapID, huntID); view != nil || err != nil {
		return view, false, err
	}
	now := s.now()
	h := models.PpHunt{
		ID: huntID, MapID: mapID, AccountID: userID, Title: title, CreatedBy: createdBy,
		Status: models.PpStatusDraft, Checklist: models.ToJSONB(petualangan.Checklist{}),
		MapRev: m.Rev, Rev: 1, CreatedAt: now, UpdatedAt: now,
	}
	res := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&h)
	if res.Error != nil {
		return nil, false, res.Error
	}
	if res.RowsAffected == 0 {
		view, err := s.existingHunt(userID, mapID, huntID)
		return view, false, err
	}
	view, err := s.huntView(s.db, h)
	return view, true, err
}

// checkClues applies the rules a save is refused for. It trims clue texts.
func checkClues(clues []PpClueIn) error {
	bad := func(msg string) error { return ppFail(http.StatusBadRequest, "BAD_REQUEST", msg) }
	if len(clues) > ppMaxClueRows {
		return bad("too many clues")
	}
	ids, positions := map[uuid.UUID]bool{}, map[int]bool{}
	for _, c := range clues {
		switch {
		case !isUUIDv4(c.ID) || ids[c.ID]:
			return bad("clue ids must be distinct UUID v4")
		case c.Position < 1 || c.Position > ppMaxClueRows || positions[c.Position]:
			return bad("clue positions must be distinct, 1 to 11")
		case c.X < 0 || c.X > 31 || c.Y < 0 || c.Y > 31:
			return bad("clue cell out of range")
		case c.Layer != petualangan.LayerDalam && c.Layer != petualangan.LayerLuar:
			return bad("unknown clue layer")
		}
		ids[c.ID], positions[c.Position] = true, true
	}
	for i := range clues {
		c := &clues[i]
		if c.Kind != petualangan.KindRiddle {
			position := c.Position
			err := ppInvalid(fmt.Sprintf("clues[%d].kind", i), petualangan.ProblemKindNotAvailable)
			err.Extra["problems"] = []petualangan.Problem{{Code: petualangan.ProblemKindNotAvailable, Position: &position}}
			return err
		}
		if c.Text == nil {
			continue
		}
		text := strings.TrimSpace(*c.Text)
		switch {
		case text == "":
			c.Text = nil
		case utf8.RuneCountInString(text) > 200:
			return ppInvalid(fmt.Sprintf("clues[%d].text", i), "too_long")
		case petualangan.HasControl(text):
			return ppInvalid(fmt.Sprintf("clues[%d].text", i), "invalid")
		default:
			c.Text = &text
		}
	}
	return nil
}

func clueInputs(clues []models.PpClue) []petualangan.ClueInput {
	out := make([]petualangan.ClueInput, len(clues))
	for i, c := range clues {
		in := petualangan.ClueInput{
			ID: c.ID.String(), Position: c.Position, IsTreasure: c.IsTreasure, Kind: c.Kind, Layer: c.Layer,
			X: c.X, Y: c.Y, Text: c.Text, HasVoice: c.VoiceKey != nil, NeedsMove: c.NeedsMove,
		}
		if c.RiddleID != nil {
			id := c.RiddleID.String()
			in.RiddleID = &id
		}
		if c.VoiceTranscript != nil {
			in.Transcript = *c.VoiceTranscript
		}
		out[i] = in
	}
	return out
}

// pinProblems are the problems that mean the pin itself has to move.
var pinProblems = map[string]bool{
	petualangan.ProblemUnknownLayer: true, petualangan.ProblemOutOfBounds: true,
	petualangan.ProblemBlockedCell: true, petualangan.ProblemUnsafeNear: true,
	petualangan.ProblemUnsafeRoom: true,
}

func failingPins(problems []petualangan.Problem) map[int]bool {
	out := map[int]bool{}
	for _, p := range problems {
		if p.Position != nil && pinProblems[p.Code] {
			out[*p.Position] = true
		}
	}
	return out
}

// applyNormalised copies the server-computed fields onto the clues.
func applyNormalised(clues []models.PpClue, normalised []petualangan.NormalizedClue) {
	byPosition := map[int]petualangan.NormalizedClue{}
	for _, n := range normalised {
		byPosition[n.Position] = n
	}
	for i := range clues {
		n := byPosition[clues[i].Position]
		clues[i].AnchorItem, clues[i].RoomID, clues[i].CrossesDoor = n.AnchorItem, n.RoomID, n.CrossesDoor
	}
}

func saveClueState(tx *gorm.DB, c models.PpClue) error {
	return tx.Model(&models.PpClue{}).Where("id = ?", c.ID).Updates(map[string]interface{}{
		"anchor_item": c.AnchorItem, "room_id": c.RoomID, "crosses_door": c.CrossesDoor, "needs_move": c.NeedsMove,
	}).Error
}

func mapDocOf(m *models.PpMap) (*petualangan.MapDoc, error) {
	var doc petualangan.MapDoc
	if err := json.Unmarshal(m.Doc, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func (s *PpService) maxClues(userID uuid.UUID) (int, error) {
	premium, err := s.isPremium(userID)
	if premium {
		return petualangan.PremiumMaxClues, err
	}
	return petualangan.FreeMaxClues, err
}

func (s *PpService) revConflict(tx *gorm.DB, h models.PpHunt) error {
	view, err := s.huntView(tx, h)
	if err != nil {
		return err
	}
	return ppConflict("REV_CONFLICT", "server", view)
}

func sameClue(a models.PpClue, b PpClueIn) bool {
	text := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	riddle := func(p *uuid.UUID) uuid.UUID {
		if p == nil {
			return uuid.Nil
		}
		return *p
	}
	return a.Position == b.Position && a.IsTreasure == b.IsTreasure && a.Layer == b.Layer &&
		a.X == b.X && a.Y == b.Y && riddle(a.RiddleID) == riddle(b.RiddleID) && text(a.Text) == text(b.Text)
}

// SaveHunt replaces the hunt's clue list. Validator problems are reported but
// do not block saving; recordings stay with surviving clue ids.
func (s *PpService) SaveHunt(userID, huntID uuid.UUID, ifMatch int, in PpHuntSave) (*PpHuntSaved, error) {
	if err := checkClues(in.Clues); err != nil {
		return nil, err
	}
	if err := ppText("title", in.Title, 40); err != nil {
		return nil, err
	}
	maxClues, err := s.maxClues(userID)
	if err != nil {
		return nil, err
	}
	out := &PpHuntSaved{}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		h, err := ownHunt(tx, userID, huntID, true)
		if err != nil {
			return err
		}
		if h.Rev != ifMatch {
			return s.revConflict(tx, *h)
		}
		m, err := ownMap(tx, userID, h.MapID, false)
		if err != nil {
			return err
		}
		if m.Rev != in.MapRev {
			return ppConflict("MAP_REV_STALE", "map_rev", m.Rev)
		}
		old, err := huntClues(tx, h.ID)
		if err != nil {
			return err
		}
		oldByID := map[uuid.UUID]models.PpClue{}
		for _, c := range old {
			oldByID[c.ID] = c
		}

		var newIDs, newRiddles []uuid.UUID
		for _, c := range in.Clues {
			previous, known := oldByID[c.ID]
			if !known {
				newIDs = append(newIDs, c.ID)
			}
			if c.RiddleID != nil && (!known || previous.RiddleID == nil || *previous.RiddleID != *c.RiddleID) {
				newRiddles = append(newRiddles, *c.RiddleID)
			}
		}
		if len(newIDs) > 0 {
			var n int64
			if err := tx.Model(&models.PpClue{}).Where("id IN ?", newIDs).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return ppConflict("ID_CONFLICT")
			}
		}
		for _, id := range newRiddles {
			var n int64
			err := tx.Model(&models.PpRiddle{}).Where("id = ? AND status = ?", id, models.PpStatusLive).Count(&n).Error
			if err != nil {
				return err
			}
			if n == 0 {
				return ppNotFound("RIDDLE_NOT_FOUND")
			}
		}

		changed := h.MapRev != in.MapRev || len(old) != len(in.Clues)
		rows := make([]models.PpClue, 0, len(in.Clues))
		kept := map[uuid.UUID]bool{}
		for _, c := range in.Clues {
			previous, known := oldByID[c.ID]
			row := previous // keeps the recording and needs_move
			if !known || !sameClue(previous, c) {
				changed = true
			}
			kept[c.ID] = true
			row.ID, row.HuntID, row.Position, row.IsTreasure = c.ID, h.ID, c.Position, c.IsTreasure
			row.Kind, row.Layer, row.X, row.Y, row.RiddleID, row.Text = c.Kind, c.Layer, c.X, c.Y, c.RiddleID, c.Text
			rows = append(rows, row)
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Position < rows[j].Position })
		for _, c := range old {
			if !kept[c.ID] && c.VoiceKey != nil {
				if err := queueBlob(tx, *c.VoiceKey); err != nil {
					return err
				}
			}
		}

		doc, err := mapDocOf(m)
		if err != nil {
			return err
		}
		meta, _, _, err := currentLibrary(tx)
		if err != nil {
			return err
		}
		res := petualangan.Validate(doc, petualangan.HuntInput{Clues: clueInputs(rows), Checklist: in.Checklist},
			meta, petualangan.Limits{MaxClues: maxClues}, petualangan.ModeSave)
		applyNormalised(rows, res.Clues)
		failing := failingPins(res.Problems)
		for i := range rows {
			rows[i].NeedsMove = rows[i].NeedsMove && failing[rows[i].Position]
		}
		out.Problems, out.Warnings = res.Problems, []petualangan.Warning{}
		for _, w := range res.Warnings {
			if w.Code != petualangan.WarningPinNeedsMove || failing[w.Position] {
				out.Warnings = append(out.Warnings, w)
			}
		}

		if err := tx.Where("hunt_id = ?", h.ID).Delete(&models.PpClue{}).Error; err != nil {
			return err
		}
		if len(rows) > 0 {
			if err := tx.Create(&rows).Error; err != nil {
				return err
			}
		}
		if changed || (h.Status == models.PpHuntReady && !in.Checklist.Complete()) {
			h.Status, h.ReadyAt = models.PpStatusDraft, nil
		}
		h.Title, h.MapRev, h.Checklist = in.Title, in.MapRev, models.ToJSONB(in.Checklist)
		h.Rev++
		h.UpdatedAt = s.now()
		if err := tx.Save(h).Error; err != nil {
			return err
		}
		out.Hunt, err = s.huntView(tx, *h)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ReadyHunt runs the validator in ready mode and marks the hunt playable.
func (s *PpService) ReadyHunt(userID, huntID uuid.UUID, rev, mapRev int) (*PpHuntView, error) {
	maxClues, err := s.maxClues(userID)
	if err != nil {
		return nil, err
	}
	var view *PpHuntView
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// A pack publish or map save in flight would not see this hunt among
		// the ready ones to re-check, so wait for it. Map before hunt, the
		// order SaveMap locks in.
		if err := tx.Exec("SELECT pg_advisory_xact_lock_shared(?)", ppPackLock).Error; err != nil {
			return err
		}
		found, err := ownHunt(tx, userID, huntID, false)
		if err != nil {
			return err
		}
		m, mapErr := ownMap(tx, userID, found.MapID, true)
		h, err := ownHunt(tx, userID, huntID, true)
		if err != nil {
			return err
		}
		if h.Rev != rev {
			return s.revConflict(tx, *h)
		}
		if mapErr != nil {
			return mapErr
		}
		if m.Rev != mapRev {
			return ppConflict("MAP_REV_STALE", "map_rev", m.Rev)
		}
		clues, err := huntClues(tx, h.ID)
		if err != nil {
			return err
		}
		doc, err := mapDocOf(m)
		if err != nil {
			return err
		}
		meta, _, _, err := currentLibrary(tx)
		if err != nil {
			return err
		}
		res := petualangan.Validate(doc, petualangan.HuntInput{Clues: clueInputs(clues), Checklist: checklistOf(h.Checklist)},
			meta, petualangan.Limits{MaxClues: maxClues}, petualangan.ModeReady)
		if len(res.Problems) > 0 {
			return ppFail(http.StatusUnprocessableEntity, "HUNT_INVALID", "the hunt is not ready", "problems", res.Problems)
		}
		applyNormalised(clues, res.Clues)
		for _, c := range clues {
			c.NeedsMove = false
			if err := saveClueState(tx, c); err != nil {
				return err
			}
		}
		now := s.now()
		h.Status, h.ReadyAt, h.MapRev, h.UpdatedAt = models.PpHuntReady, &now, m.Rev, now
		if err := tx.Save(h).Error; err != nil {
			return err
		}
		view, err = s.huntView(tx, *h)
		return err
	})
	if err != nil {
		return nil, err
	}
	return view, nil
}

// recheckHunts re-validates the ready and needs_review hunts of a map after the
// map or the library changed. It returns the hunts that turned needs_review.
// The premium clue limit is not re-applied: a downgrade costs nothing here.
func recheckHunts(tx *gorm.DB, mapID uuid.UUID, doc *petualangan.MapDoc, meta petualangan.PackMeta, mapRev int) ([]models.PpHunt, error) {
	var hunts []models.PpHunt
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("map_id = ? AND status IN ?", mapID, []string{models.PpHuntReady, models.PpHuntNeedsReview}).
		Order("id").Find(&hunts).Error
	if err != nil {
		return nil, err
	}
	var turned []models.PpHunt
	for _, h := range hunts {
		clues, err := huntClues(tx, h.ID)
		if err != nil {
			return nil, err
		}
		res := petualangan.Validate(doc, petualangan.HuntInput{Clues: clueInputs(clues), Checklist: checklistOf(h.Checklist)},
			meta, petualangan.Limits{MaxClues: petualangan.PremiumMaxClues}, petualangan.ModeSave)
		failing := failingPins(res.Problems)
		passing := len(res.Problems) == 0
		if passing {
			applyNormalised(clues, res.Clues)
		}
		for _, c := range clues {
			c.NeedsMove = failing[c.Position]
			if err := saveClueState(tx, c); err != nil {
				return nil, err
			}
		}
		updates := map[string]interface{}{}
		switch {
		case h.Status != models.PpHuntReady:
		case passing:
			updates["map_rev"] = mapRev
		default:
			updates["status"] = models.PpHuntNeedsReview
			turned = append(turned, h)
		}
		if len(updates) > 0 {
			if err := tx.Model(&models.PpHunt{}).Where("id = ?", h.ID).Updates(updates).Error; err != nil {
				return nil, err
			}
		}
	}
	return turned, nil
}

// removeHunts revokes the hunts' shares, queues their recordings and deletes
// the rows (clues and shares cascade; plays keep their title).
func (s *PpService) removeHunts(tx *gorm.DB, huntIDs []uuid.UUID) error {
	if len(huntIDs) == 0 {
		return nil
	}
	// SaveVoice and CreateShare hold the hunt row while they write. Waiting
	// for them here means no recording or copy is cascaded away unqueued.
	var locked []uuid.UUID
	err := tx.Raw("SELECT id FROM pp_hunts WHERE id IN ? ORDER BY id FOR UPDATE", huntIDs).Scan(&locked).Error
	if err != nil {
		return err
	}
	var shares []models.PpShare
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("hunt_id IN ?", huntIDs).Find(&shares).Error
	if err != nil {
		return err
	}
	for i := range shares {
		if err := endShare(tx, &shares[i], models.PpShareRevoked, s.now()); err != nil {
			return err
		}
	}
	if err := queueHuntVoices(tx, huntIDs); err != nil {
		return err
	}
	return tx.Where("id IN ?", huntIDs).Delete(&models.PpHunt{}).Error
}

func (s *PpService) DeleteHunt(userID, huntID uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		h, err := ownHunt(tx, userID, huntID, true)
		if err != nil {
			return err
		}
		return s.removeHunts(tx, []uuid.UUID{h.ID})
	})
}
