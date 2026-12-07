package services

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"time"

	"arunika_backend/models"
	"arunika_backend/petualangan"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	purposePpLookup = "pp_lookup"

	ppShareDuration = 7 * 24 * time.Hour
	// ppPendingDuration is how long a share may wait for a moderator. After
	// it the share ends and its recording copies are deleted.
	ppPendingDuration = 7 * 24 * time.Hour
	ppCodeDuration    = 24 * time.Hour
	ppLookupTTL       = 5 * time.Minute
	ppMaxShares       = 3
	ppMaxFamilies     = 5
	ppMaxOpenRequests = 20
	ppRejoinQuiet     = time.Hour
	ppEndedVisible    = 24 * time.Hour
	ppEndedShareList  = 10

	ppCodeFailLimit  = 10
	ppCodeFailWindow = time.Hour
	ppCodeLockTTL    = time.Hour
	// ppCodeGlobalLimit caps wrong codes per hour over all accounts. One
	// account gets 10 and one address 30 requests, so reaching it takes 300
	// accounts on 100 addresses, far above honest mistyping; at it, a guesser
	// facing 100 live codes expects 0.3 hits an hour (3000 x 100 / 1e6).
	ppCodeGlobalLimit = 3000
	ppCodeGlobalKey   = "pp:lookupfail:global"

	reasonVoiceUnreviewed = "VOICE_UNREVIEWED"
)

type PpMemberView struct {
	ID          uuid.UUID `json:"id"`
	Label       string    `json:"label"`
	Status      string    `json:"status"`
	Plays       int       `json:"plays"`
	RequestedAt time.Time `json:"requested_at"`
}

type PpShareOwner struct {
	ID            uuid.UUID      `json:"id"`
	HuntID        uuid.UUID      `json:"hunt_id"`
	Status        string         `json:"status"`
	Paused        bool           `json:"paused"`
	ShowNickname  bool           `json:"show_nickname"`
	Nickname      *string        `json:"nickname"`
	Code          *string        `json:"code"`
	CodeExpiresAt *time.Time     `json:"code_expires_at"`
	AccessUntil   *time.Time     `json:"access_until"`
	OpenHolds     int            `json:"open_holds"`
	Members       []PpMemberView `json:"members"`
	CreatedAt     time.Time      `json:"created_at"`
}

type PpPreview struct {
	Title     string   `json:"title"`
	From      string   `json:"from"`
	ClueCount int      `json:"clue_count"`
	MapName   string   `json:"map_name"`
	Layers    []string `json:"layers"`
}

type PpShareGuest struct {
	ShareID     uuid.UUID  `json:"share_id"`
	MemberID    uuid.UUID  `json:"member_id"`
	Status      string     `json:"status"`
	Paused      bool       `json:"paused"`
	Preview     PpPreview  `json:"preview"`
	AccessUntil *time.Time `json:"access_until"`
}

type PpCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"code_expires_at"`
}

type PpMemberStatus struct {
	MemberID uuid.UUID `json:"member_id"`
	Status   string    `json:"status"`
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Second)
	return &u
}

func shareNotFound() *PpError { return ppNotFound("SHARE_NOT_FOUND") }

// effectiveStatus treats a share past its access or review time as ended even
// before the job has run.
func effectiveStatus(s models.PpShare, now time.Time) string {
	if s.Status == models.PpShareActive && s.AccessUntil != nil && !s.AccessUntil.After(now) {
		return models.PpShareEnded
	}
	if s.Status == models.PpSharePendingReview && !s.CreatedAt.Add(ppPendingDuration).After(now) {
		return models.PpShareEnded
	}
	return s.Status
}

func previewOf(raw models.JSONB) PpPreview {
	var snap petualangan.Snapshot
	_ = json.Unmarshal(raw, &snap)
	p := PpPreview{Title: snap.Title, From: snap.From, ClueCount: snap.ClueCount, MapName: snap.Map.Name, Layers: []string{}}
	for _, l := range snap.Map.Layers {
		p.Layers = append(p.Layers, l.ID)
	}
	return p
}

func sharePausedError() *PpError {
	return ppFail(http.StatusGone, "SHARE_PAUSED", "the hunt is being changed")
}

// sharePaused reports whether an active share must not be played: the owner's
// hunt is not ready, or a pin of the shared copy fails against the owner's map
// and the library as they are now. It is worked out on every read, so nothing
// has to remember to pause or resume. The second test matters because the copy
// is frozen: moving a pin and readying the hunt does not move the copy's pin.
func sharePaused(tx *gorm.DB, share models.PpShare, now time.Time) (bool, error) {
	if effectiveStatus(share, now) != models.PpShareActive {
		return false, nil
	}
	var hunt models.PpHunt
	err := tx.Where("id = ?", share.HuntID).First(&hunt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	if err != nil || hunt.Status != models.PpHuntReady {
		return true, err
	}
	m, err := ownMap(tx, share.OwnerAccount, hunt.MapID, false)
	if err != nil {
		return true, err
	}
	doc, err := mapDocOf(m)
	if err != nil {
		return true, err
	}
	meta, _, _, err := currentLibrary(tx)
	if err != nil {
		return true, err
	}
	var snap petualangan.Snapshot
	if err := json.Unmarshal(share.Snapshot, &snap); err != nil {
		return true, err
	}
	clues := make([]petualangan.ClueInput, len(snap.Clues))
	for i, c := range snap.Clues {
		clues[i] = petualangan.ClueInput{
			ID: c.ID, Position: c.Position, IsTreasure: c.IsTreasure, Kind: petualangan.KindRiddle,
			Layer: c.Layer, X: c.X, Y: c.Y,
		}
	}
	res := petualangan.Validate(doc, petualangan.HuntInput{Clues: clues}, meta,
		petualangan.Limits{MaxClues: petualangan.PremiumMaxClues}, petualangan.ModeSave)
	// Fewer judged clues than shared ones means the pins were not checked.
	return len(res.Clues) != len(snap.Clues) || len(failingPins(res.Problems)) > 0, nil
}

// endShare closes a share: no code, no recordings, and nothing of the hunt but
// its title is kept. Closing a closed share does nothing.
func endShare(tx *gorm.DB, share *models.PpShare, status string, now time.Time) error {
	if share.Status == models.PpShareEnded || share.Status == models.PpShareRevoked {
		return nil
	}
	err := tx.Exec(`INSERT INTO pp_blob_deletions (store, key)
		SELECT 'private', voice_key FROM pp_share_voices WHERE share_id = ?`, share.ID).Error
	if err != nil {
		return err
	}
	if err := tx.Where("share_id = ?", share.ID).Delete(&models.PpShareVoice{}).Error; err != nil {
		return err
	}
	var snap petualangan.Snapshot
	_ = json.Unmarshal(share.Snapshot, &snap)
	scrubbed := models.ToJSONB(map[string]interface{}{"schema": 1, "title": snap.Title})
	updates := map[string]interface{}{"status": status, "code_hash": nil, "code_expires_at": nil, "snapshot": scrubbed}
	if status == models.PpShareRevoked {
		updates["revoked_at"], share.RevokedAt = now, &now
	} else {
		updates["ended_at"], share.EndedAt = now, &now
	}
	share.Status, share.CodeHash, share.CodeExpiresAt, share.Snapshot = status, nil, nil, scrubbed
	return tx.Model(&models.PpShare{}).Where("id = ?", share.ID).Updates(updates).Error
}

func codeHash(code string) (string, error) { return ppHMAC("arunika/pp-share-code", code) }

// issueCode gives an active share a new code; the old one stops at once. Only
// the hash is stored.
func issueCode(tx *gorm.DB, share *models.PpShare, now time.Time) (*PpCode, error) {
	expires := now.Add(ppCodeDuration)
	if share.AccessUntil != nil && share.AccessUntil.Before(expires) {
		expires = *share.AccessUntil
	}
	for try := 0; try < 5; try++ {
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return nil, err
		}
		code := fmt.Sprintf("%06d", n.Int64())
		hash, err := codeHash(code)
		if err != nil {
			return nil, err
		}
		var taken int64
		if err := tx.Model(&models.PpShare{}).Where("code_hash = ?", hash).Count(&taken).Error; err != nil {
			return nil, err
		}
		if taken > 0 {
			continue
		}
		// A savepoint, so losing a race for the code does not abort tx.
		err = tx.Transaction(func(sp *gorm.DB) error {
			return sp.Model(&models.PpShare{}).Where("id = ?", share.ID).
				Updates(map[string]interface{}{"code_hash": hash, "code_expires_at": expires}).Error
		})
		if err != nil {
			continue
		}
		share.CodeHash, share.CodeExpiresAt = &hash, &expires
		return &PpCode{Code: code, ExpiresAt: expires.UTC().Truncate(time.Second)}, nil
	}
	return nil, errors.New("pp: could not issue a share code")
}

// activateShare starts the seven days of access.
func activateShare(tx *gorm.DB, share *models.PpShare, now time.Time) error {
	until := now.Add(ppShareDuration)
	share.Status, share.ActivatedAt, share.AccessUntil = models.PpShareActive, &now, &until
	return tx.Model(&models.PpShare{}).Where("id = ?", share.ID).Updates(map[string]interface{}{
		"status": share.Status, "activated_at": now, "access_until": until,
	}).Error
}

func (s *PpService) ownerView(tx *gorm.DB, share models.PpShare) (*PpShareOwner, error) {
	now := s.now()
	view := &PpShareOwner{
		ID: share.ID, HuntID: share.HuntID, Status: effectiveStatus(share, now), ShowNickname: share.ShowNickname,
		Nickname: share.Nickname, AccessUntil: utcPtr(share.AccessUntil), CreatedAt: share.CreatedAt.UTC(),
		Members: []PpMemberView{},
	}
	if share.CodeHash != nil && share.CodeExpiresAt != nil && share.CodeExpiresAt.After(now) {
		view.CodeExpiresAt = utcPtr(share.CodeExpiresAt)
	}
	var open int64
	if view.Status == models.PpSharePendingReview {
		err := tx.Model(&models.PpClueHold{}).Where("share_id = ? AND status = ?", share.ID, models.PpHoldOpen).Count(&open).Error
		if err != nil {
			return nil, err
		}
	}
	view.OpenHolds = int(open)
	paused, err := sharePaused(tx, share, now)
	if err != nil {
		return nil, err
	}
	view.Paused = paused
	var members []models.PpShareMember
	if err := tx.Where("share_id = ?", share.ID).Order("requested_at, id").Find(&members).Error; err != nil {
		return nil, err
	}
	for _, m := range members {
		var plays int64
		err := tx.Model(&models.PpPlay{}).Where("share_id = ? AND player_account = ?", share.ID, m.GuestAccount).Count(&plays).Error
		if err != nil {
			return nil, err
		}
		view.Members = append(view.Members, PpMemberView{
			ID: m.ID, Label: m.GuestLabel, Status: m.Status, Plays: int(plays), RequestedAt: m.RequestedAt.UTC(),
		})
	}
	return view, nil
}

func ownShare(tx *gorm.DB, userID, shareID uuid.UUID, lock bool) (*models.PpShare, error) {
	if lock {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var share models.PpShare
	err := tx.Where("id = ? AND owner_account = ?", shareID, userID).First(&share).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, shareNotFound()
	}
	if err != nil {
		return nil, err
	}
	return &share, nil
}

type PpShareCreate struct {
	ShowNickname bool
	Nickname     *string
}

// CreateShare makes a sanitised snapshot of a ready hunt. Anything the filter
// or a missing transcriber cannot clear waits for a moderator; the share has
// no code until then.
func (s *PpService) CreateShare(ctx context.Context, userID, huntID uuid.UUID, in PpShareCreate) (*PpShareOwner, error) {
	if _, err := ownHunt(s.db, userID, huntID, false); err != nil {
		return nil, err
	}
	var children []models.Children
	if err := s.db.Where("parent_id = ?", userID).Order("created_at, id").Find(&children).Error; err != nil {
		return nil, err
	}
	var names []string
	for _, c := range children {
		names = append(names, c.Name)
	}
	nickname := ""
	if in.Nickname != nil {
		if err := ppName("nickname", *in.Nickname, 20); err != nil {
			return nil, err
		}
		nickname = *in.Nickname
	} else {
		for _, c := range children {
			if c.IsDeleted {
				continue
			}
			if fields := strings.Fields(c.Name); len(fields) > 0 {
				nickname = shortened(fields[0], 20)
				break
			}
		}
	}
	if in.ShowNickname && len(petualangan.Filter(nickname)) > 0 {
		return nil, ppLabelFlagged()
	}

	shareID := uuid.New()
	var copied []string
	var view *PpShareOwner
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// The hunt lock makes the three-share limit hold under parallel calls.
		h, err := ownHunt(tx, userID, huntID, true)
		if err != nil {
			return err
		}
		if h.Status != models.PpHuntReady {
			return ppConflict("HUNT_NOT_READY")
		}
		var running int64
		err = tx.Model(&models.PpShare{}).
			Where("hunt_id = ? AND ((status = ? AND created_at > ?) OR (status = ? AND access_until > ?))",
				h.ID, models.PpSharePendingReview, s.now().Add(-ppPendingDuration),
				models.PpShareActive, s.now()).Count(&running).Error
		if err != nil {
			return err
		}
		if running >= ppMaxShares {
			return ppConflict("SHARE_LIMIT")
		}
		m, err := ownMap(tx, userID, h.MapID, false)
		if err != nil {
			return err
		}
		doc, err := mapDocOf(m)
		if err != nil {
			return err
		}
		clues, err := huntClues(tx, h.ID)
		if err != nil {
			return err
		}
		riddles, rows, err := riddlesOf(tx, clues)
		if err != nil {
			return err
		}
		audio, err := s.riddleAudio(tx, rows)
		if err != nil {
			return err
		}
		voices := map[string][]byte{}
		transcripts := map[string]string{}
		input := petualangan.SnapshotInput{
			Title: h.Title, Doc: doc, ChildNames: names, ShowNickname: in.ShowNickname, Nickname: nickname,
		}
		for _, c := range clues {
			sc := petualangan.SnapshotClueInput{
				SourceID: c.ID.String(), Position: c.Position, IsTreasure: c.IsTreasure, Layer: c.Layer,
				X: c.X, Y: c.Y, AnchorItem: c.AnchorItem, RoomID: c.RoomID, Text: c.Text, CrossesDoor: c.CrossesDoor,
			}
			if c.RiddleID != nil {
				if r, ok := riddles[*c.RiddleID]; ok {
					text := r.Text
					sc.RiddleText = &text
					if url, ok := audio[r.ID]; ok {
						sc.RiddleAudioURL = &url
					}
				}
			}
			if c.VoiceKey != nil && c.VoiceMs != nil {
				data, err := s.Private.Get(ctx, *c.VoiceKey)
				if err != nil {
					return fmt.Errorf("pp: read recording of clue %s: %w", c.ID, err)
				}
				voices[c.ID.String()] = data
				sc.HasVoice, sc.VoiceMs = true, c.VoiceMs
			}
			input.Clues = append(input.Clues, sc)
		}
		snap, holds := petualangan.BuildSnapshot(input, uuid.NewString)

		var shareVoices []models.PpShareVoice
		for _, c := range snap.Clues {
			data, ok := voices[c.SourceID]
			if !ok {
				continue
			}
			key := fmt.Sprintf("%s%s/%s.aac", ppSharePrefix, shareID, c.ID)
			if err := s.Private.Put(ctx, key, "audio/aac", data); err != nil {
				return err
			}
			copied = append(copied, key)
			clueID, err := uuid.Parse(c.ID)
			if err != nil {
				return err
			}
			shareVoices = append(shareVoices, models.PpShareVoice{ShareID: shareID, ClueID: clueID, VoiceKey: key, VoiceMs: *c.VoiceMs})

			// Anything not positively cleared is heard by a person.
			text, err := s.Transcriber.Transcribe(ctx, data)
			var reasons []string
			if err != nil {
				reasons = []string{reasonVoiceUnreviewed}
			} else {
				transcripts[c.SourceID] = shortened(text, 1000)
				if hits := petualangan.Filter(text); len(hits) > 0 {
					reasons = append(hits, reasonVoiceUnreviewed)
				}
			}
			if reasons != nil {
				id := c.ID
				holds = append(holds, petualangan.HoldCandidate{ClueID: &id, Field: petualangan.HoldVoice, Reasons: reasons})
			}
		}

		share := models.PpShare{
			ID: shareID, HuntID: h.ID, OwnerAccount: userID, Status: models.PpSharePendingReview,
			MaxFamilies: ppMaxFamilies, ShowNickname: in.ShowNickname, Snapshot: models.ToJSONB(snap), CreatedAt: s.now(),
		}
		if nickname != "" {
			share.Nickname = &nickname
		}
		if err := tx.Create(&share).Error; err != nil {
			return err
		}
		if len(shareVoices) > 0 {
			if err := tx.Create(&shareVoices).Error; err != nil {
				return err
			}
		}
		for _, hold := range holds {
			row := models.PpClueHold{
				ShareID: share.ID, Field: hold.Field, Reasons: hold.Reasons, Status: models.PpHoldOpen, CreatedAt: s.now(),
			}
			if hold.ClueID != nil {
				id, err := uuid.Parse(*hold.ClueID)
				if err != nil {
					return err
				}
				row.ClueID = &id
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		for source, text := range transcripts {
			if err := tx.Model(&models.PpClue{}).Where("id = ?", source).Update("voice_transcript", text).Error; err != nil {
				return err
			}
		}
		var code *PpCode
		if len(holds) == 0 {
			if err := activateShare(tx, &share, s.now()); err != nil {
				return err
			}
			if code, err = issueCode(tx, &share, s.now()); err != nil {
				return err
			}
		}
		view, err = s.ownerView(tx, share)
		if err == nil && code != nil {
			view.Code = &code.Code
		}
		return err
	})
	if err != nil {
		// The client may have hung up; the copies must go anyway.
		cleanup := context.WithoutCancel(ctx)
		for _, key := range copied {
			if delErr := s.Private.Delete(cleanup, key); delErr != nil {
				slog.Error("pp: orphaned shared recording", "share_id", shareID, "error", delErr)
			}
		}
		return nil, err
	}
	slog.Info("pp: share created", "share_id", view.ID, "status", view.Status, "open_holds", view.OpenHolds)
	return view, nil
}

// ListShares returns running shares first, then the last ten closed ones.
func (s *PpService) ListShares(userID uuid.UUID) ([]PpShareOwner, error) {
	var shares []models.PpShare
	if err := s.db.Where("owner_account = ?", userID).Order("created_at DESC, id").Find(&shares).Error; err != nil {
		return nil, err
	}
	now := s.now()
	var open, closed []models.PpShare
	for _, share := range shares {
		switch effectiveStatus(share, now) {
		case models.PpShareEnded, models.PpShareRevoked:
			if len(closed) < ppEndedShareList {
				closed = append(closed, share)
			}
		default:
			open = append(open, share)
		}
	}
	out := []PpShareOwner{}
	for _, share := range append(open, closed...) {
		view, err := s.ownerView(s.db, share)
		if err != nil {
			return nil, err
		}
		out = append(out, *view)
	}
	return out, nil
}

func (s *PpService) GetShare(userID, shareID uuid.UUID) (*PpShareOwner, error) {
	share, err := ownShare(s.db, userID, shareID, false)
	if err != nil {
		return nil, err
	}
	return s.ownerView(s.db, *share)
}

// NewCode refuses a share that is not active, held ones included.
func (s *PpService) NewCode(userID, shareID uuid.UUID) (*PpCode, error) {
	var code *PpCode
	err := s.db.Transaction(func(tx *gorm.DB) error {
		share, err := ownShare(tx, userID, shareID, true)
		if err != nil {
			return err
		}
		if effectiveStatus(*share, s.now()) != models.PpShareActive {
			return ppConflict("SHARE_NOT_ACTIVE")
		}
		code, err = issueCode(tx, share, s.now())
		return err
	})
	return code, err
}

func (s *PpService) RevokeShare(userID, shareID uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		share, err := ownShare(tx, userID, shareID, true)
		if err != nil {
			return err
		}
		return endShare(tx, share, models.PpShareRevoked, s.now())
	})
}

func memberCount(tx *gorm.DB, shareID uuid.UUID, status string) (int, error) {
	var n int64
	err := tx.Model(&models.PpShareMember{}).Where("share_id = ? AND status = ?", shareID, status).Count(&n).Error
	return int(n), err
}

func memberOf(tx *gorm.DB, shareID, guest uuid.UUID) (*models.PpShareMember, error) {
	var m models.PpShareMember
	err := tx.Where("share_id = ? AND guest_account = ?", shareID, guest).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// Invite sends a share straight to a family the owner already played with.
func (s *PpService) Invite(userID, shareID, linkID uuid.UUID) (*PpMemberStatus, error) {
	var out *PpMemberStatus
	var guest uuid.UUID
	err := s.db.Transaction(func(tx *gorm.DB) error {
		share, err := ownShare(tx, userID, shareID, true)
		if err != nil {
			return err
		}
		var link models.PpFamilyLink
		err = tx.Where("id = ? AND account_id = ?", linkID, userID).First(&link).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ppNotFound("LINK_NOT_FOUND")
		}
		if err != nil {
			return err
		}
		if effectiveStatus(*share, s.now()) != models.PpShareActive {
			return ppConflict("SHARE_NOT_ACTIVE")
		}
		approved, err := memberCount(tx, share.ID, models.PpMemberApproved)
		if err != nil {
			return err
		}
		if approved >= share.MaxFamilies {
			return ppConflict("SHARE_FULL")
		}
		member, err := memberOf(tx, share.ID, link.PeerAccountID)
		if err != nil {
			return err
		}
		if member == nil {
			member = &models.PpShareMember{ShareID: share.ID, GuestAccount: link.PeerAccountID}
		} else if member.Status != models.PpMemberDeclined && member.Status != models.PpMemberLeft {
			return ppConflict("ALREADY_MEMBER")
		}
		member.GuestLabel, member.Status = link.PeerLabel, models.PpMemberInvited
		member.RequestedAt, member.DecidedAt = s.now(), nil
		if err := tx.Save(member).Error; err != nil {
			return err
		}
		guest = link.PeerAccountID
		out = &PpMemberStatus{MemberID: member.ID, Status: member.Status}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.notifyInvite(guest, shareID)
	return out, nil
}

// linkFamilies remembers both sides of an approved playdate.
func (s *PpService) linkFamilies(tx *gorm.DB, share models.PpShare, guest uuid.UUID, guestLabel string) error {
	ownerLabel := "Teman arunika"
	if share.ShowNickname && share.Nickname != nil {
		ownerLabel = shortened("Keluarga "+*share.Nickname, 30)
	}
	links := []models.PpFamilyLink{
		{AccountID: share.OwnerAccount, PeerAccountID: guest, PeerLabel: guestLabel, CreatedAt: s.now()},
		{AccountID: guest, PeerAccountID: share.OwnerAccount, PeerLabel: ownerLabel, CreatedAt: s.now()},
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&links).Error
}

// DecideMember approves or declines a family that asked to join.
func (s *PpService) DecideMember(userID, shareID, memberID uuid.UUID, approve bool) (*PpMemberStatus, error) {
	var out *PpMemberStatus
	var guest uuid.UUID
	err := s.db.Transaction(func(tx *gorm.DB) error {
		share, err := ownShare(tx, userID, shareID, true)
		if err != nil {
			return err
		}
		var member models.PpShareMember
		err = tx.Where("id = ? AND share_id = ?", memberID, share.ID).First(&member).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ppNotFound("MEMBER_NOT_FOUND")
		}
		if err != nil {
			return err
		}
		if member.Status != models.PpMemberRequested {
			return ppConflict("MEMBER_NOT_PENDING")
		}
		status := models.PpMemberDeclined
		if approve {
			if effectiveStatus(*share, s.now()) != models.PpShareActive {
				return ppConflict("SHARE_NOT_ACTIVE")
			}
			approved, err := memberCount(tx, share.ID, models.PpMemberApproved)
			if err != nil {
				return err
			}
			if approved >= share.MaxFamilies {
				return ppConflict("SHARE_FULL")
			}
			status = models.PpMemberApproved
			if err := s.linkFamilies(tx, *share, member.GuestAccount, member.GuestLabel); err != nil {
				return err
			}
		}
		guest = member.GuestAccount
		out = &PpMemberStatus{MemberID: member.ID, Status: status}
		return tx.Model(&models.PpShareMember{}).Where("id = ?", member.ID).
			Updates(map[string]interface{}{"status": status, "decided_at": s.now()}).Error
	})
	if err != nil {
		return nil, err
	}
	s.notifyJoinDecided(guest, shareID, approve)
	return out, nil
}

// ── Guest side ───────────────────────────────────────────────────────────────

func codeInvalid() *PpError { return ppNotFound("CODE_INVALID") }

func limiterDown() *PpError {
	return ppFail(http.StatusServiceUnavailable, "LIMITER_UNAVAILABLE", "try again later")
}

// guarded runs one code guess. The failure is reserved before the work and
// given back on success, so parallel guesses cannot pass the limit. Ten
// failures in an hour lock the account for an hour. Without Redis it refuses.
func (s *PpService) guarded(ctx context.Context, userID uuid.UUID, isGuess bool, work func() error) error {
	if s.Redis == nil {
		return limiterDown()
	}
	lockKey, failKey := "pp:lookuplock:"+userID.String(), "pp:lookupfail:"+userID.String()
	ttl, err := s.Redis.TTL(ctx, lockKey).Result()
	if err != nil {
		return limiterDown()
	}
	if ttl > 0 {
		return ppTooMany("CODE_LOCKED", ttl)
	}
	n, err := bump(ctx, s.Redis, failKey, ppCodeFailWindow)
	if err != nil {
		return limiterDown()
	}
	lock := func() error { return s.Redis.Set(ctx, lockKey, 1, ppCodeLockTTL).Err() }
	if n > ppCodeFailLimit {
		if err := lock(); err != nil {
			return limiterDown()
		}
		return ppTooMany("CODE_LOCKED", ppCodeLockTTL)
	}
	// Only a typed code is a guess; a join carries a signed token.
	var total int64
	if isGuess {
		if total, err = bump(ctx, s.Redis, ppCodeGlobalKey, ppCodeFailWindow); err != nil {
			return limiterDown()
		}
		if total > ppCodeGlobalLimit {
			wait := s.Redis.TTL(ctx, ppCodeGlobalKey).Val()
			s.Redis.Decr(ctx, ppCodeGlobalKey)
			s.Redis.Decr(ctx, failKey)
			return ppTooMany("CODE_LOCKED", wait)
		}
	}
	err = work()
	var refused *PpError
	if errors.As(err, &refused) && refused.Code == "CODE_INVALID" {
		if total == ppCodeGlobalLimit {
			slog.Warn("pp: global share-code limit reached", "limit", ppCodeGlobalLimit)
		}
		if n >= ppCodeFailLimit {
			if lockErr := lock(); lockErr != nil {
				return limiterDown()
			}
		}
		return err
	}
	s.Redis.Decr(ctx, failKey)
	if isGuess {
		s.Redis.Decr(ctx, ppCodeGlobalKey)
	}
	return err
}

// joinable reports whether guest may still ask to join share.
func joinable(tx *gorm.DB, share models.PpShare, guest uuid.UUID, now time.Time) (*models.PpShareMember, error) {
	if effectiveStatus(share, now) != models.PpShareActive || share.CodeHash == nil ||
		share.CodeExpiresAt == nil || !share.CodeExpiresAt.After(now) || share.OwnerAccount == guest {
		return nil, codeInvalid()
	}
	member, err := memberOf(tx, share.ID, guest)
	if err != nil {
		return nil, err
	}
	if member != nil && member.Status != models.PpMemberLeft {
		if member.Status == models.PpMemberDeclined {
			return nil, codeInvalid()
		}
		return member, nil
	}
	approved, err := memberCount(tx, share.ID, models.PpMemberApproved)
	if err != nil {
		return nil, err
	}
	requested, err := memberCount(tx, share.ID, models.PpMemberRequested)
	if err != nil {
		return nil, err
	}
	if approved >= share.MaxFamilies || requested >= ppMaxOpenRequests {
		return nil, codeInvalid()
	}
	return member, nil
}

type PpLookup struct {
	LookupToken string    `json:"lookup_token"`
	Preview     PpPreview `json:"preview"`
}

// Lookup turns a code into a preview. Every reason for "no" looks the same.
func (s *PpService) Lookup(ctx context.Context, userID uuid.UUID, code string) (*PpLookup, error) {
	if len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		return nil, ppInvalid("code", "invalid")
	}
	hash, err := codeHash(code)
	if err != nil {
		return nil, err
	}
	var out *PpLookup
	err = s.guarded(ctx, userID, true, func() error {
		var shares []models.PpShare
		if err := s.db.Where("code_hash = ?", hash).Limit(1).Find(&shares).Error; err != nil {
			return err
		}
		if len(shares) == 0 {
			return codeInvalid()
		}
		share := shares[0]
		if _, err := joinable(s.db, share, userID, s.now()); err != nil {
			return err
		}
		token, err := signPurposeTokenAt(purposePpLookup,
			purposeClaims{UserID: userID.String(), ShareID: share.ID.String(), Digest: hash[:16]}, ppLookupTTL, s.now())
		if err != nil {
			return err
		}
		out = &PpLookup{LookupToken: token, Preview: previewOf(share.Snapshot)}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PpService) guestView(tx *gorm.DB, share models.PpShare, member models.PpShareMember) (PpShareGuest, error) {
	view := PpShareGuest{
		ShareID: share.ID, MemberID: member.ID, Status: member.Status,
		Preview: previewOf(share.Snapshot), AccessUntil: utcPtr(share.AccessUntil),
	}
	if status := effectiveStatus(share, s.now()); status == models.PpShareEnded || status == models.PpShareRevoked {
		view.Status = status
		view.Preview = PpPreview{Title: view.Preview.Title, Layers: []string{}}
		return view, nil
	}
	paused, err := sharePaused(tx, share, s.now())
	view.Paused = paused
	return view, err
}

func familyLabel(label string) error {
	if err := ppName("family_label", label, 30); err != nil {
		return err
	}
	if len(petualangan.Filter(label)) > 0 {
		return ppLabelFlagged()
	}
	return nil
}

// Join asks the owner to let this family in. Repeating it changes nothing.
func (s *PpService) Join(ctx context.Context, userID uuid.UUID, lookupToken, label string) (*PpShareGuest, error) {
	if err := familyLabel(label); err != nil {
		return nil, err
	}
	var out *PpShareGuest
	var owner uuid.UUID
	var title string
	err := s.guarded(ctx, userID, false, func() error {
		c, err := parsePurposeTokenAt(purposePpLookup, lookupToken, s.now)
		if err != nil || c.UserID != userID.String() {
			return codeInvalid()
		}
		return s.db.Transaction(func(tx *gorm.DB) error {
			var share models.PpShare
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", c.ShareID).First(&share).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return codeInvalid()
			}
			if err != nil {
				return err
			}
			// A replaced code takes its lookup tokens with it.
			if share.CodeHash == nil || !strings.HasPrefix(*share.CodeHash, c.Digest) || len(c.Digest) != 16 {
				return codeInvalid()
			}
			member, err := joinable(tx, share, userID, s.now())
			if err != nil {
				return err
			}
			if member == nil {
				member = &models.PpShareMember{ShareID: share.ID, GuestAccount: userID, Status: models.PpMemberLeft}
			}
			if member.Status == models.PpMemberLeft {
				// Leaving and asking again must not ring the owner each time.
				announce := member.ID == uuid.Nil || s.now().Sub(member.RequestedAt) >= ppRejoinQuiet
				member.Status, member.GuestLabel = models.PpMemberRequested, label
				member.RequestedAt, member.DecidedAt = s.now(), nil
				if err := tx.Save(member).Error; err != nil {
					return err
				}
				if announce {
					owner = share.OwnerAccount
				}
			}
			view, err := s.guestView(tx, share, *member)
			if err != nil {
				return err
			}
			out, title = &view, view.Preview.Title
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	if owner != uuid.Nil {
		s.notifyJoinRequest(owner, out.ShareID, label, title)
	}
	return out, nil
}

// Received lists shares sent to or asked for by the caller. A closed one stays
// for a day, with its title only.
func (s *PpService) Received(userID uuid.UUID) ([]PpShareGuest, error) {
	var members []models.PpShareMember
	err := s.db.Where("guest_account = ? AND status IN ?", userID,
		[]string{models.PpMemberRequested, models.PpMemberInvited, models.PpMemberApproved}).
		Order("requested_at DESC, id").Find(&members).Error
	if err != nil {
		return nil, err
	}
	out := []PpShareGuest{}
	now := s.now()
	for _, m := range members {
		var share models.PpShare
		if err := s.db.Where("id = ?", m.ShareID).First(&share).Error; err != nil {
			return nil, err
		}
		var closedAt *time.Time
		switch effectiveStatus(share, now) {
		case models.PpShareRevoked:
			closedAt = share.RevokedAt
		case models.PpShareEnded:
			closedAt = share.EndedAt
			if closedAt == nil {
				closedAt = share.AccessUntil
			}
		}
		if closedAt != nil && now.Sub(*closedAt) > ppEndedVisible {
			continue
		}
		view, err := s.guestView(s.db, share, m)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

// guestShare is the access rule for guest content: an approved member of an
// active share inside its access time. Anyone else gets 404. A paused share
// answers 410 like an ended one, so a client drops its offline copy.
func guestShare(tx *gorm.DB, userID, shareID uuid.UUID, now time.Time) (*models.PpShare, *models.PpShareMember, error) {
	member, err := memberOf(tx, shareID, userID)
	if err != nil {
		return nil, nil, err
	}
	if member == nil || member.Status != models.PpMemberApproved {
		return nil, nil, shareNotFound()
	}
	var share models.PpShare
	err = tx.Where("id = ?", shareID).First(&share).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, shareNotFound()
	}
	if err != nil {
		return nil, nil, err
	}
	if effectiveStatus(share, now) != models.PpShareActive {
		return nil, nil, ppEnded()
	}
	paused, err := sharePaused(tx, share, now)
	if err != nil {
		return nil, nil, err
	}
	if paused {
		return nil, nil, sharePausedError()
	}
	return &share, member, nil
}

// Accept answers a direct invitation.
func (s *PpService) Accept(userID, shareID uuid.UUID, label string) (*PpShareGuest, error) {
	if err := familyLabel(label); err != nil {
		return nil, err
	}
	var out *PpShareGuest
	err := s.db.Transaction(func(tx *gorm.DB) error {
		mine, err := memberOf(tx, shareID, userID)
		if err != nil {
			return err
		}
		if mine == nil {
			return shareNotFound()
		}
		var share models.PpShare
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", shareID).First(&share).Error; err != nil {
			return err
		}
		if mine, err = memberOf(tx, shareID, userID); err != nil {
			return err
		}
		if mine.Status != models.PpMemberInvited {
			return ppConflict("MEMBER_NOT_PENDING")
		}
		if effectiveStatus(share, s.now()) != models.PpShareActive {
			return ppEnded()
		}
		approved, err := memberCount(tx, share.ID, models.PpMemberApproved)
		if err != nil {
			return err
		}
		if approved >= share.MaxFamilies {
			return ppConflict("SHARE_FULL")
		}
		now := s.now()
		mine.Status, mine.GuestLabel, mine.DecidedAt = models.PpMemberApproved, label, &now
		if err := tx.Save(mine).Error; err != nil {
			return err
		}
		if err := s.linkFamilies(tx, share, userID, label); err != nil {
			return err
		}
		view, err := s.guestView(tx, share, *mine)
		if err != nil {
			return err
		}
		out = &view
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Leave removes the caller. A declined family stays declined.
func (s *PpService) Leave(userID, shareID uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		mine, err := memberOf(tx, shareID, userID)
		if err != nil {
			return err
		}
		if mine == nil {
			return shareNotFound()
		}
		// Approve, Accept and Join decide under the share lock; so does this.
		var locked string
		if err := tx.Raw("SELECT id FROM pp_shares WHERE id = ? FOR UPDATE", shareID).Scan(&locked).Error; err != nil {
			return err
		}
		return tx.Model(&models.PpShareMember{}).Where("id = ? AND status <> ?", mine.ID, models.PpMemberDeclined).
			Updates(map[string]interface{}{"status": models.PpMemberLeft, "decided_at": s.now()}).Error
	})
}

type PpSnapshotClue struct {
	petualangan.SnapshotClue
	VoiceURL       *string    `json:"voice_url,omitempty"`
	VoiceExpiresAt *time.Time `json:"voice_expires_at,omitempty"`
}

type PpSnapshotBody struct {
	Schema    int                     `json:"schema"`
	Title     string                  `json:"title"`
	From      string                  `json:"from"`
	Map       petualangan.SnapshotMap `json:"map"`
	Clues     []PpSnapshotClue        `json:"clues"`
	ClueCount int                     `json:"clue_count"`
}

type PpSnapshotView struct {
	ShareID     uuid.UUID      `json:"share_id"`
	AccessUntil time.Time      `json:"access_until"`
	Snapshot    PpSnapshotBody `json:"snapshot"`
}

// SharedSnapshot is what an approved guest plays from.
func (s *PpService) SharedSnapshot(userID, shareID uuid.UUID) (*PpSnapshotView, error) {
	share, _, err := guestShare(s.db, userID, shareID, s.now())
	if err != nil {
		return nil, err
	}
	var snap petualangan.Snapshot
	if err := json.Unmarshal(share.Snapshot, &snap); err != nil {
		return nil, err
	}
	var voices []models.PpShareVoice
	if err := s.db.Where("share_id = ?", share.ID).Find(&voices).Error; err != nil {
		return nil, err
	}
	keys := map[string]string{}
	for _, v := range voices {
		keys[v.ClueID.String()] = v.VoiceKey
	}
	view := &PpSnapshotView{
		ShareID: share.ID, AccessUntil: share.AccessUntil.UTC().Truncate(time.Second),
		Snapshot: PpSnapshotBody{
			Schema: snap.Schema, Title: snap.Title, From: snap.From, Map: snap.Map, ClueCount: snap.ClueCount,
			Clues: []PpSnapshotClue{},
		},
	}
	sort.Slice(snap.Clues, func(i, j int) bool { return snap.Clues[i].Position < snap.Clues[j].Position })
	for _, c := range snap.Clues {
		out := PpSnapshotClue{SnapshotClue: c}
		if key, ok := keys[c.ID]; ok && c.HasVoice {
			link, err := s.mediaLink(purposePpMedia, "/pp/media/", userID, key, share.AccessUntil)
			if err != nil {
				return nil, err
			}
			out.VoiceURL, out.VoiceExpiresAt = &link.URL, &link.ExpiresAt
		}
		view.Snapshot.Clues = append(view.Snapshot.Clues, out)
	}
	return view, nil
}

type PpLink struct {
	ID        uuid.UUID `json:"id"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *PpService) Links(userID uuid.UUID) ([]PpLink, error) {
	var rows []models.PpFamilyLink
	if err := s.db.Where("account_id = ?", userID).Order("created_at, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]PpLink, 0, len(rows))
	for _, l := range rows {
		out = append(out, PpLink{ID: l.ID, Label: l.PeerLabel, CreatedAt: l.CreatedAt.UTC()})
	}
	return out, nil
}

// DeleteLink removes both directions and cuts each family off from the other's
// shares. Where the caller is the owner the other family is declined, so a code
// they still know does not let them ask again; where the caller is the guest
// they simply leave.
func (s *PpService) DeleteLink(userID, linkID uuid.UUID) error {
	var link models.PpFamilyLink
	err := s.db.Where("id = ? AND account_id = ?", linkID, userID).First(&link).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ppNotFound("LINK_NOT_FOUND")
	}
	if err != nil {
		return err
	}
	peer := link.PeerAccountID
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Waits for an approve or accept in flight.
		var locked []uuid.UUID
		err := tx.Raw(`SELECT s.id FROM pp_shares s WHERE EXISTS (SELECT 1 FROM pp_share_members m
			WHERE m.share_id = s.id AND ((s.owner_account = ? AND m.guest_account = ?)
			OR (s.owner_account = ? AND m.guest_account = ?))) ORDER BY s.id FOR UPDATE`,
			userID, peer, peer, userID).Scan(&locked).Error
		if err != nil {
			return err
		}
		for _, cut := range []struct {
			owner, guest uuid.UUID
			status       string
		}{{userID, peer, models.PpMemberDeclined}, {peer, userID, models.PpMemberLeft}} {
			err := tx.Exec(`UPDATE pp_share_members m SET status = ?, decided_at = ?
				FROM pp_shares s WHERE s.id = m.share_id AND s.owner_account = ? AND m.guest_account = ?
				AND m.status IN ?`, cut.status, s.now(), cut.owner, cut.guest,
				[]string{models.PpMemberRequested, models.PpMemberInvited, models.PpMemberApproved}).Error
			if err != nil {
				return err
			}
		}
		return tx.Where("(account_id = ? AND peer_account_id = ?) OR (account_id = ? AND peer_account_id = ?)",
			userID, peer, peer, userID).Delete(&models.PpFamilyLink{}).Error
	})
}
