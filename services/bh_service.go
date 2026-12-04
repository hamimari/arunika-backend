package services

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Berburu Huruf errors, mapped to HTTP by handlers/bh_handler.go.
var (
	ErrBhPremium        = errors.New("akses premium required")
	ErrBhHuntNotFound   = errors.New("hunt not found")
	ErrBhCheckNotFound  = errors.New("check not found")
	ErrBhWordNotFound   = errors.New("word not found")
	ErrBhInvalidToken   = errors.New("invalid quota token")
	ErrBhRateLimited    = errors.New("too many server checks")
	ErrBhInvalidImage   = errors.New("image must be a JPEG of at most 300 KB and 1024 px")
	ErrBhInvalidRequest = errors.New("invalid request")
)

// BhQuotaError is the free daily hunt being used up (402 reason "quota").
type BhQuotaError struct{ ResetsAt time.Time }

func (e *BhQuotaError) Error() string { return "daily free hunt used" }

const (
	bhFreeHuntsPerDay   = 1
	bhDeviceThreshold   = 0.80
	bhMaxCandidates     = 20
	bhServerPerMinute   = 3
	bhServerPerDay      = 30
	bhMaxImageBytes     = 300 * 1024
	bhMaxImageDimension = 1024
	bhMasteryWindowDays = 14
	bhOfflineCheckDays  = 7
)

// bhJakarta is the quota's local day (WIB, no DST).
var bhJakarta = time.FixedZone("WIB", 7*3600)

// bhDay is t's Asia/Jakarta calendar date at 00:00 UTC (a DATE value).
func bhDay(t time.Time) time.Time {
	l := t.In(bhJakarta)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// bhNextMidnight is the next Asia/Jakarta midnight after t.
func bhNextMidnight(t time.Time) time.Time {
	l := t.In(bhJakarta)
	return time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, bhJakarta)
}

// BhService is the app side of Berburu Huruf.
type BhService struct {
	db          *gorm.DB
	redis       *redis.Client
	assets      *AssetService
	entitlement *EntitlementService
	vision      VisionClassifier
	now         func() time.Time
}

func NewBhService(db *gorm.DB, rdb *redis.Client, assets *AssetService, entitlement *EntitlementService, vision VisionClassifier) *BhService {
	if vision == nil {
		vision = noneClassifier{}
	}
	return &BhService{db: db, redis: rdb, assets: assets, entitlement: entitlement, vision: vision, now: time.Now}
}

func (s *BhService) ownedChild(userID, childID uuid.UUID) error {
	var n int64
	if err := s.db.Model(&models.Children{}).
		Where("id = ? AND parent_id = ? AND is_deleted = false", childID, userID).
		Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrChildNotFound
	}
	return nil
}

func (s *BhService) premium(userID uuid.UUID) (bool, error) {
	return s.entitlement.HasActiveSubscription(userID)
}

// ─── pack ─────────────────────────────────────────────────────────────────────

// BhPackAudio holds resolved clip URLs.
type BhPackAudio struct {
	Word      string `json:"word,omitempty"`
	Syllables string `json:"syllables,omitempty"`
	En        string `json:"en,omitempty"`
}

// BhPackWord is one word as the device sees it.
type BhPackWord struct {
	ID          int64       `json:"id"`
	Letter      string      `json:"letter"`
	Word        string      `json:"word"`
	Syllables   []string    `json:"syllables"`
	English     string      `json:"english"`
	Synonyms    []string    `json:"synonyms"`
	ModelLabels []string    `json:"model_labels"`
	MinAge      int         `json:"min_age"`
	RareLetter  bool        `json:"rare_letter"`
	Unsafe      bool        `json:"unsafe"`
	ImageURL    string      `json:"image_url"`
	Audio       BhPackAudio `json:"audio"`
}

// BhPack is the device word bank.
type BhPack struct {
	Version         int          `json:"version"`
	DeviceThreshold float64      `json:"device_threshold"`
	Bilingual       bool         `json:"bilingual"`
	Words           []BhPackWord `json:"words"`
}

func (s *BhService) packVersion() (int, error) {
	var v int
	err := s.db.Raw("SELECT version FROM bh_pack_meta WHERE id = 1").Scan(&v).Error
	return v, err
}

// PackETag is the pack's ETag for this user's tier, without building it.
func (s *BhService) PackETag(userID uuid.UUID) (string, error) {
	v, err := s.packVersion()
	if err != nil {
		return "", err
	}
	premium, err := s.premium(userID)
	if err != nil {
		return "", err
	}
	tier := "f"
	if premium {
		tier = "p"
	}
	return fmt.Sprintf(`"bh-%d-%s"`, v, tier), nil
}

func parseBhAudio(raw models.JSONB) models.BhAudio {
	var a models.BhAudio
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &a)
	}
	return a
}

func bhWordAssetIDs(words []models.BhWord) []uuid.UUID {
	var ids []uuid.UUID
	for _, w := range words {
		if w.ImageAssetID != nil {
			ids = append(ids, *w.ImageAssetID)
		}
		a := parseBhAudio(w.Audio)
		for _, m := range []models.BhMedia{a.Word, a.Syllables, a.En} {
			if m.AssetID != nil {
				ids = append(ids, *m.AssetID)
			}
		}
	}
	return ids
}

func bhMediaURL(assets map[uuid.UUID]AssetView, m models.BhMedia) string {
	return mediaURL(assets, m.AssetID, m.URL)
}

func toPackWord(w models.BhWord, assets map[uuid.UUID]AssetView, bilingual bool) BhPackWord {
	pw := BhPackWord{
		ID: w.ID, Letter: w.Letter, Word: w.Word, Syllables: w.Syllables,
		English: deref(w.English), Synonyms: w.Synonyms, ModelLabels: w.ModelLabels,
		MinAge: w.MinAge, RareLetter: w.RareLetter, Unsafe: w.Unsafe,
		ImageURL: mediaURL(assets, w.ImageAssetID, deref(w.ImageURL)),
	}
	if pw.Syllables == nil {
		pw.Syllables = []string{}
	}
	if pw.Synonyms == nil {
		pw.Synonyms = []string{}
	}
	if pw.ModelLabels == nil {
		pw.ModelLabels = []string{}
	}
	if !w.Unsafe {
		a := parseBhAudio(w.Audio)
		pw.Audio = BhPackAudio{Word: bhMediaURL(assets, a.Word), Syllables: bhMediaURL(assets, a.Syllables)}
		if bilingual {
			pw.Audio.En = bhMediaURL(assets, a.En)
		}
	}
	return pw
}

// Pack returns the live word bank and its ETag. Free users get no English
// audio (bilingual is a Premium feature).
func (s *BhService) Pack(userID uuid.UUID) (*BhPack, string, error) {
	etag, err := s.PackETag(userID)
	if err != nil {
		return nil, "", err
	}
	v, err := s.packVersion()
	if err != nil {
		return nil, "", err
	}
	premium, err := s.premium(userID)
	if err != nil {
		return nil, "", err
	}
	var words []models.BhWord
	if err := s.db.Where("status = ?", models.BhStatusLive).Order("letter, word").Find(&words).Error; err != nil {
		return nil, "", err
	}
	assets, err := s.assets.Find(s.db, bhWordAssetIDs(words))
	if err != nil {
		return nil, "", err
	}
	p := &BhPack{Version: v, DeviceThreshold: bhDeviceThreshold, Bilingual: premium, Words: make([]BhPackWord, len(words))}
	for i, w := range words {
		p.Words[i] = toPackWord(w, assets, premium)
	}
	return p, etag, nil
}

// ─── quota and offline token ──────────────────────────────────────────────────

func bhTokenKey() []byte {
	sum := sha256.Sum256([]byte("bh-quota-token:" + os.Getenv("JWT_SECRET")))
	return sum[:]
}

// BhOfflineToken signs childID and day so one free hunt can run offline.
func BhOfflineToken(childID uuid.UUID, day time.Time) string {
	payload := childID.String() + "|" + day.Format("2006-01-02") + "|free"
	mac := hmac.New(sha256.New, bhTokenKey())
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// ParseBhOfflineToken checks a token's signature and child, returning its day.
func ParseBhOfflineToken(token string, childID uuid.UUID) (time.Time, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return time.Time{}, ErrBhInvalidToken
	}
	payload, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	sig, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	if err1 != nil || err2 != nil {
		return time.Time{}, ErrBhInvalidToken
	}
	mac := hmac.New(sha256.New, bhTokenKey())
	mac.Write(payload)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return time.Time{}, ErrBhInvalidToken
	}
	f := strings.Split(string(payload), "|")
	if len(f) != 3 || f[0] != childID.String() || f[2] != "free" {
		return time.Time{}, ErrBhInvalidToken
	}
	day, err := time.Parse("2006-01-02", f[1])
	if err != nil {
		return time.Time{}, ErrBhInvalidToken
	}
	return day, nil
}

// BhQuota is the child's tier and today's free hunts.
type BhQuota struct {
	Premium          bool      `json:"premium"`
	FreeHuntsPerDay  int       `json:"free_hunts_per_day"`
	Remaining        int       `json:"remaining"`
	ResetsAt         time.Time `json:"resets_at"`
	OfflineToken     string    `json:"offline_token,omitempty"`
	OfflineTokenDay  string    `json:"offline_token_day,omitempty"`
	Features         BhFeature `json:"features"`
	UsedTodayHuntID  *string   `json:"used_today_hunt_id"`
	PackVersion      int       `json:"pack_version"`
	DeviceThreshold  float64   `json:"device_threshold"`
	ServerChecksLeft int       `json:"server_checks_left"`
}

// BhFeature lists what the tier unlocks.
type BhFeature struct {
	Levels     []int `json:"levels"`
	Bilingual  bool  `json:"bilingual"`
	KamusPDF   bool  `json:"kamus_pdf"`
	FullReport bool  `json:"full_report"`
}

func bhFeatures(premium bool) BhFeature {
	if premium {
		return BhFeature{Levels: []int{1, 2, 3}, Bilingual: true, KamusPDF: true, FullReport: true}
	}
	return BhFeature{Levels: []int{1}}
}

func (s *BhService) usedHunt(tx *gorm.DB, childID uuid.UUID, day time.Time) (*uuid.UUID, error) {
	var q models.BhHuntQuota
	err := tx.Where("child_id = ? AND day = ?", childID, day).First(&q).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &q.HuntID, nil
}

// Quota returns the child's tier, today's free hunt and an offline token.
func (s *BhService) Quota(userID, childID uuid.UUID) (*BhQuota, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	premium, err := s.premium(userID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	day := bhDay(now)
	used, err := s.usedHunt(s.db, childID, day)
	if err != nil {
		return nil, err
	}
	v, err := s.packVersion()
	if err != nil {
		return nil, err
	}
	q := &BhQuota{
		Premium: premium, FreeHuntsPerDay: bhFreeHuntsPerDay, Remaining: bhFreeHuntsPerDay,
		ResetsAt: bhNextMidnight(now), Features: bhFeatures(premium),
		PackVersion: v, DeviceThreshold: bhDeviceThreshold,
		ServerChecksLeft: s.serverChecksLeft(childID, now),
	}
	if used != nil {
		id := used.String()
		q.UsedTodayHuntID = &id
		q.Remaining = 0
	}
	if premium {
		q.Remaining = -1 // unlimited
	} else {
		q.OfflineToken = BhOfflineToken(childID, day)
		q.OfflineTokenDay = day.Format("2006-01-02")
	}
	return q, nil
}

// ─── hunts ────────────────────────────────────────────────────────────────────

// StartHuntRequest is POST /children/:childId/bh/hunts.
type StartHuntRequest struct {
	Letter       string     `json:"letter"`
	Level        int        `json:"level"`
	ID           *uuid.UUID `json:"id"`
	OfflineToken string     `json:"offline_token"`
	StartedAt    *time.Time `json:"started_at"`
}

// BhHint is an example object shown on the mission screen.
type BhHint struct {
	WordID   int64  `json:"word_id"`
	Word     string `json:"word"`
	ImageURL string `json:"image_url"`
}

// BhHuntView is a started hunt.
type BhHuntView struct {
	ID       uuid.UUID `json:"id"`
	Letter   string    `json:"letter"`
	Level    int       `json:"level"`
	Syllable *string   `json:"syllable"`
	Hints    []BhHint  `json:"hints"`
	Premium  bool      `json:"premium"`
}

func validLetter(l string) bool { return len(l) == 1 && l[0] >= 'A' && l[0] <= 'Z' }

// liveSafeWords are live, safe words of letter, alphabetical.
func (s *BhService) liveSafeWords(letter string) ([]models.BhWord, error) {
	var ws []models.BhWord
	err := s.db.Where("status = ? AND unsafe = false AND letter = ?", models.BhStatusLive, letter).
		Order("word").Find(&ws).Error
	return ws, err
}

// missionLetter rotates daily through letters that have words and are not
// yet lancar for the child (all letters with words once everything is).
func (s *BhService) missionLetter(childID uuid.UUID, day time.Time) (string, error) {
	var letters []string
	if err := s.db.Model(&models.BhWord{}).
		Where("status = ? AND unsafe = false", models.BhStatusLive).
		Distinct("letter").Order("letter").Pluck("letter", &letters).Error; err != nil {
		return "", err
	}
	if len(letters) == 0 {
		return "A", nil
	}
	var lancar []string
	if err := s.db.Model(&models.BhLetterStats{}).
		Where("child_id = ? AND mastery = ?", childID, models.BhMasteryLancar).
		Pluck("letter", &lancar).Error; err != nil {
		return "", err
	}
	done := map[string]bool{}
	for _, l := range lancar {
		done[l] = true
	}
	var open []string
	for _, l := range letters {
		if !done[l] {
			open = append(open, l)
		}
	}
	if len(open) == 0 {
		open = letters
	}
	return open[int(day.Unix()/86400)%len(open)], nil
}

// missionSyllable rotates daily through the first syllables of a letter's words.
func missionSyllable(words []models.BhWord, day time.Time) *string {
	seen := map[string]bool{}
	var syl []string
	for _, w := range words {
		if len(w.Syllables) == 0 {
			continue
		}
		f := strings.ToLower(w.Syllables[0])
		if !seen[f] {
			seen[f] = true
			syl = append(syl, f)
		}
	}
	if len(syl) == 0 {
		return nil
	}
	sort.Strings(syl)
	v := syl[int(day.Unix()/86400)%len(syl)]
	return &v
}

func (s *BhService) hints(words []models.BhWord, syllable *string) ([]BhHint, error) {
	var picked []models.BhWord
	for _, w := range words {
		if syllable != nil && (len(w.Syllables) == 0 || strings.ToLower(w.Syllables[0]) != *syllable) {
			continue
		}
		picked = append(picked, w)
		if len(picked) == 3 {
			break
		}
	}
	assets, err := s.assets.Find(s.db, bhWordAssetIDs(picked))
	if err != nil {
		return nil, err
	}
	out := make([]BhHint, 0, len(picked))
	for _, w := range picked {
		out = append(out, BhHint{WordID: w.ID, Word: w.Word, ImageURL: mediaURL(assets, w.ImageAssetID, deref(w.ImageURL))})
	}
	return out, nil
}

func (s *BhService) huntView(h models.BhHunt, premium bool) (*BhHuntView, error) {
	words, err := s.liveSafeWords(h.Letter)
	if err != nil {
		return nil, err
	}
	hints, err := s.hints(words, h.Syllable)
	if err != nil {
		return nil, err
	}
	return &BhHuntView{ID: h.ID, Letter: h.Letter, Level: h.Level, Syllable: h.Syllable, Hints: hints, Premium: premium}, nil
}

// StartHunt starts (or, given a known client id, returns) a hunt. Free
// children may start a hunt only while today's free hunt is unused or is
// this same hunt; levels 2–3 need Akses Premium.
func (s *BhService) StartHunt(userID, childID uuid.UUID, req StartHuntRequest) (*BhHuntView, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	premium, err := s.premium(userID)
	if err != nil {
		return nil, err
	}
	if req.ID != nil {
		var existing models.BhHunt
		err := s.db.Where("id = ? AND child_id = ?", *req.ID, childID).First(&existing).Error
		if err == nil {
			return s.huntView(existing, premium)
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	if req.Level == 0 {
		req.Level = 1
	}
	if req.Level < 1 || req.Level > 3 {
		return nil, ErrBhInvalidRequest
	}
	if req.Level > 1 && !premium {
		return nil, ErrBhPremium
	}
	now := s.now()
	day := bhDay(now)
	createdAt := now
	offline := false
	if req.OfflineToken != "" {
		tokenDay, err := ParseBhOfflineToken(req.OfflineToken, childID)
		if err != nil {
			return nil, err
		}
		if now.Sub(tokenDay) > bhOfflineCheckDays*24*time.Hour {
			return nil, ErrBhInvalidToken
		}
		day, offline = tokenDay, true
		createdAt = time.Date(tokenDay.Year(), tokenDay.Month(), tokenDay.Day(), 12, 0, 0, 0, bhJakarta)
		if req.StartedAt != nil && bhDay(*req.StartedAt).Equal(tokenDay) {
			createdAt = *req.StartedAt
		}
	}
	if !premium {
		used, err := s.usedHunt(s.db, childID, day)
		if err != nil {
			return nil, err
		}
		if used != nil && (req.ID == nil || *used != *req.ID) {
			return nil, &BhQuotaError{ResetsAt: bhNextMidnight(now)}
		}
	}
	letter := strings.ToUpper(strings.TrimSpace(req.Letter))
	if letter == "" {
		if letter, err = s.missionLetter(childID, day); err != nil {
			return nil, err
		}
	} else if !validLetter(letter) {
		return nil, ErrBhInvalidRequest
	}
	h := models.BhHunt{ChildID: childID, Letter: letter, Level: req.Level, Offline: offline, CreatedAt: createdAt}
	if req.ID != nil {
		h.ID = *req.ID
	}
	if req.Level == 2 {
		words, err := s.liveSafeWords(letter)
		if err != nil {
			return nil, err
		}
		h.Syllable = missionSyllable(words, day)
	}
	if err := s.db.Create(&h).Error; err != nil {
		return nil, err
	}
	return s.huntView(h, premium)
}

func (s *BhService) hunt(childID, huntID uuid.UUID) (*models.BhHunt, error) {
	var h models.BhHunt
	err := s.db.Where("id = ? AND child_id = ?", huntID, childID).First(&h).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrBhHuntNotFound
	}
	return &h, err
}

// ─── checks ───────────────────────────────────────────────────────────────────

// RecordCheckRequest is POST /children/:childId/bh/checks.
type RecordCheckRequest struct {
	ID              *uuid.UUID `json:"id"`
	HuntID          uuid.UUID  `json:"hunt_id"`
	Source          string     `json:"source"`
	WordID          *int64     `json:"word_id"`
	Confidence      *float32   `json:"confidence"`
	Built           bool       `json:"built"`
	SaveToKamus     bool       `json:"save_to_kamus"`
	UnmatchedLabels []string   `json:"unmatched_labels"`
	LatencyMs       int        `json:"latency_ms"`
	CreatedAt       *time.Time `json:"created_at"`
}

// BhCheckView is a recorded check.
type BhCheckView struct {
	ID         uuid.UUID `json:"id"`
	Outcome    string    `json:"outcome"`
	WordID     *int64    `json:"word_id"`
	Word       string    `json:"word,omitempty"`
	WordLetter string    `json:"word_letter,omitempty"`
	KamusCount int       `json:"kamus_count"`
	Mastery    string    `json:"mastery"`
}

// bhOutcome decides the outcome on the server, so a client cannot claim a
// star for a word of another letter or an unsafe object.
func bhOutcome(huntLetter string, w *models.BhWord) string {
	switch {
	case w == nil:
		return models.BhOutcomeFailed
	case w.Unsafe:
		return models.BhOutcomeUnsafe
	case w.Letter == huntLetter:
		return models.BhOutcomeRight
	default:
		return models.BhOutcomeOtherLetter
	}
}

func validSource(s string) bool {
	return s == models.BhSourceDevice || s == models.BhSourceServer || s == models.BhSourcePicker
}

// RecordCheck stores a finished check, counts the free hunt, saves to the
// Kamus when asked, notes unmatched labels and recomputes mastery.
func (s *BhService) RecordCheck(userID, childID uuid.UUID, req RecordCheckRequest) (*BhCheckView, error) {
	if !validSource(req.Source) {
		return nil, ErrBhInvalidRequest
	}
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	h, err := s.hunt(childID, req.HuntID)
	if err != nil {
		return nil, err
	}
	premium, err := s.premium(userID)
	if err != nil {
		return nil, err
	}
	var word *models.BhWord
	if req.WordID != nil {
		var w models.BhWord
		if err := s.db.First(&w, *req.WordID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrBhWordNotFound
			}
			return nil, err
		}
		word = &w
	}
	now := s.now()
	createdAt := now
	if req.CreatedAt != nil && req.CreatedAt.Before(now) && now.Sub(*req.CreatedAt) < bhOfflineCheckDays*24*time.Hour {
		createdAt = *req.CreatedAt
	}
	outcome := bhOutcome(h.Letter, word)
	day := bhDay(h.CreatedAt)

	view := &BhCheckView{Outcome: outcome, WordID: req.WordID}
	if word != nil && !word.Unsafe {
		view.Word, view.WordLetter = word.Word, word.Letter
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if req.ID != nil {
			var existing models.BhCheck
			if err := tx.Where("id = ? AND child_id = ?", *req.ID, childID).First(&existing).Error; err == nil {
				view.ID, view.Outcome = existing.ID, existing.Outcome
				// Susun finishes after the check was recorded: replaying the
				// same check with built=true marks the word as built.
				if req.Built && !existing.Built && existing.Outcome == models.BhOutcomeRight {
					return tx.Model(&existing).Update("built", true).Error
				}
				return nil
			}
		}
		if !premium {
			// The hunt counts when its first check is recorded.
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
				Create(&models.BhHuntQuota{ChildID: childID, Day: day, HuntID: h.ID}).Error; err != nil {
				return err
			}
			used, err := s.usedHunt(tx, childID, day)
			if err != nil {
				return err
			}
			if used != nil && *used != h.ID {
				return &BhQuotaError{ResetsAt: bhNextMidnight(now)}
			}
		}
		c := models.BhCheck{
			ChildID: childID, HuntID: &h.ID, Letter: h.Letter, Level: h.Level,
			Source: req.Source, WordID: req.WordID, Outcome: outcome, Confidence: req.Confidence,
			Built: req.Built && outcome == models.BhOutcomeRight, CreatedAt: createdAt,
		}
		if req.ID != nil {
			c.ID = *req.ID
		}
		if err := tx.Create(&c).Error; err != nil {
			return err
		}
		view.ID = c.ID
		if req.SaveToKamus && word != nil && !word.Unsafe {
			if err := upsertKamus(tx, childID, word.ID, createdAt, 1); err != nil {
				return err
			}
		}
		for _, l := range req.UnmatchedLabels {
			l = strings.ToLower(strings.TrimSpace(l))
			if l == "" || len(l) > 60 {
				continue
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
				Create(&models.BhMissingLabel{Label: l, ChildID: childID, Day: bhDay(createdAt)}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slog.Info("bh_check", "source", req.Source, "outcome", view.Outcome, "latency_ms", req.LatencyMs)
	if word != nil {
		var k models.BhKamus
		if err := s.db.Where("child_id = ? AND word_id = ?", childID, word.ID).First(&k).Error; err == nil {
			view.KamusCount = k.Count
		}
	}
	st, err := s.RecomputeLetter(childID, h.Letter)
	if err != nil {
		return nil, err
	}
	view.Mastery = st.Mastery
	return view, nil
}

func upsertKamus(tx *gorm.DB, childID uuid.UUID, wordID int64, at time.Time, count int) error {
	return tx.Exec(`
		INSERT INTO bh_kamus (child_id, word_id, first_at, count) VALUES (?, ?, ?, ?)
		ON CONFLICT (child_id, word_id) DO UPDATE SET
			first_at = LEAST(bh_kamus.first_at, EXCLUDED.first_at),
			count    = bh_kamus.count + EXCLUDED.count`,
		childID, wordID, at, count).Error
}

// ReportCheck marks a check "bukan itu", optionally with what it really was.
func (s *BhService) ReportCheck(userID, childID, checkID uuid.UUID, actualWordID *int64) error {
	if err := s.ownedChild(userID, childID); err != nil {
		return err
	}
	var c models.BhCheck
	if err := s.db.Where("id = ? AND child_id = ?", checkID, childID).First(&c).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrBhCheckNotFound
		}
		return err
	}
	if actualWordID != nil {
		var n int64
		if err := s.db.Model(&models.BhWord{}).Where("id = ?", *actualWordID).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return ErrBhWordNotFound
		}
	}
	if err := s.db.Model(&c).Updates(map[string]interface{}{"reported": true, "actual_word_id": actualWordID}).Error; err != nil {
		return err
	}
	_, err := s.RecomputeLetter(childID, c.Letter)
	return err
}

// ─── server check ─────────────────────────────────────────────────────────────

// ServerCheckView is the constrained model answer.
type ServerCheckView struct {
	WordID     *int64  `json:"word_id"`
	Confidence float64 `json:"confidence"`
	Candidates []int64 `json:"candidates"`
}

func validBhJPEG(img []byte) bool {
	if len(img) == 0 || len(img) > bhMaxImageBytes || len(img) < 3 ||
		img[0] != 0xFF || img[1] != 0xD8 || img[2] != 0xFF {
		return false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(img))
	return err == nil && cfg.Width <= bhMaxImageDimension && cfg.Height <= bhMaxImageDimension
}

func (s *BhService) serverChecksLeft(childID uuid.UUID, now time.Time) int {
	if s.redis == nil {
		return bhServerPerDay
	}
	n, err := s.redis.Get(context.Background(), bhDayKey(childID, now)).Int()
	if err != nil {
		return bhServerPerDay
	}
	if n >= bhServerPerDay {
		return 0
	}
	return bhServerPerDay - n
}

func bhDayKey(childID uuid.UUID, now time.Time) string {
	return "bh:srv:day:" + childID.String() + ":" + bhDay(now).Format("20060102")
}

// allowServerCheck enforces 3/minute and 30/day per child. Redis errors
// fail open, like RateLimitMiddleware.
func (s *BhService) allowServerCheck(ctx context.Context, childID uuid.UUID, now time.Time) bool {
	if s.redis == nil {
		return true
	}
	minKey := fmt.Sprintf("bh:srv:min:%s:%d", childID, now.Unix()/60)
	dayKey := bhDayKey(childID, now)
	pipe := s.redis.TxPipeline()
	minN := pipe.Incr(ctx, minKey)
	pipe.Expire(ctx, minKey, 2*time.Minute)
	dayN := pipe.Incr(ctx, dayKey)
	pipe.Expire(ctx, dayKey, 26*time.Hour)
	if _, err := pipe.Exec(ctx); err != nil {
		return true
	}
	return minN.Val() <= bhServerPerMinute && dayN.Val() <= bhServerPerDay
}

// candidates builds the closed answer set: the device's top candidates, the
// target letter's words and the letters this child confuses, capped at 20.
func (s *BhService) candidates(childID uuid.UUID, letter string, fromDevice []int64) ([]models.BhWord, error) {
	seen := map[int64]bool{}
	var out []models.BhWord
	add := func(ws []models.BhWord) {
		for _, w := range ws {
			if len(out) >= bhMaxCandidates {
				return
			}
			if !seen[w.ID] {
				seen[w.ID] = true
				out = append(out, w)
			}
		}
	}
	if len(fromDevice) > 10 {
		fromDevice = fromDevice[:10]
	}
	if len(fromDevice) > 0 {
		var ws []models.BhWord
		if err := s.db.Where("status = ? AND id IN ?", models.BhStatusLive, fromDevice).Find(&ws).Error; err != nil {
			return nil, err
		}
		add(ws)
	}
	var target []models.BhWord
	if err := s.db.Where("status = ? AND letter = ?", models.BhStatusLive, letter).Order("word").Find(&target).Error; err != nil {
		return nil, err
	}
	add(target)
	var st models.BhLetterStats
	if err := s.db.Where("child_id = ? AND letter = ?", childID, letter).First(&st).Error; err == nil {
		conf := map[string]int{}
		_ = json.Unmarshal(st.Confusions, &conf)
		letters := make([]string, 0, len(conf))
		for l := range conf {
			letters = append(letters, l)
		}
		sort.Slice(letters, func(i, j int) bool { return conf[letters[i]] > conf[letters[j]] })
		for _, l := range letters {
			var ws []models.BhWord
			if err := s.db.Where("status = ? AND letter = ?", models.BhStatusLive, l).Order("word").Limit(5).Find(&ws).Error; err != nil {
				return nil, err
			}
			add(ws)
		}
	}
	return out, nil
}

// ServerCheck classifies a face-blurred photo among the hunt's candidates.
// The image lives only in memory for this call: it is never stored or logged.
func (s *BhService) ServerCheck(ctx context.Context, userID, childID, huntID uuid.UUID, img []byte, fromDevice []int64) (*ServerCheckView, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	h, err := s.hunt(childID, huntID)
	if err != nil {
		return nil, err
	}
	if !validBhJPEG(img) {
		return nil, ErrBhInvalidImage
	}
	if !s.allowServerCheck(ctx, childID, s.now()) {
		return nil, ErrBhRateLimited
	}
	words, err := s.candidates(childID, h.Letter, fromDevice)
	if err != nil {
		return nil, err
	}
	view := &ServerCheckView{Candidates: make([]int64, len(words))}
	cands := make([]VisionCandidate, len(words))
	allowed := map[int64]bool{}
	for i, w := range words {
		view.Candidates[i] = w.ID
		cands[i] = VisionCandidate{ID: w.ID, Word: w.Word, English: deref(w.English)}
		allowed[w.ID] = true
	}
	if len(cands) == 0 {
		return view, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	start := time.Now()
	res, err := s.vision.Classify(cctx, img, cands)
	if err != nil {
		// Never fatal: the app falls back to the picker.
		slog.Warn("bh vision failed", "error", err)
		return view, nil
	}
	slog.Info("bh_server_check", "latency_ms", time.Since(start).Milliseconds(), "answered", res.WordID != nil)
	if res.WordID != nil && allowed[*res.WordID] {
		view.WordID, view.Confidence = res.WordID, res.Confidence
	}
	return view, nil
}

// ─── kamus ────────────────────────────────────────────────────────────────────

// BhKamusEntry is one Kamus word with what the app needs to show it.
type BhKamusEntry struct {
	WordID    int64     `json:"word_id"`
	Word      string    `json:"word"`
	Letter    string    `json:"letter"`
	Syllables []string  `json:"syllables"`
	English   string    `json:"english"`
	FirstAt   time.Time `json:"first_at"`
	Count     int       `json:"count"`
}

// Kamus lists a child's Kamus metadata (never photos).
func (s *BhService) Kamus(userID, childID uuid.UUID) ([]BhKamusEntry, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	type row struct {
		models.BhKamus
		Word      string
		Letter    string
		Syllables models.TextArray `gorm:"type:text[]"`
		English   *string
	}
	var rows []row
	if err := s.db.Table("bh_kamus AS k").
		Select("k.*, w.word, w.letter, w.syllables, w.english").
		Joins("JOIN bh_words w ON w.id = k.word_id").
		Where("k.child_id = ?", childID).Order("w.letter, k.first_at").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]BhKamusEntry, len(rows))
	for i, r := range rows {
		syl := []string(r.Syllables)
		if syl == nil {
			syl = []string{}
		}
		out[i] = BhKamusEntry{WordID: r.WordID, Word: r.Word, Letter: r.Letter, Syllables: syl,
			English: deref(r.English), FirstAt: r.FirstAt, Count: r.Count}
	}
	return out, nil
}

// KamusSyncEntry is one entry saved on the device.
type KamusSyncEntry struct {
	WordID  int64     `json:"word_id"`
	FirstAt time.Time `json:"first_at"`
	Count   int       `json:"count"`
}

// SyncKamus merges device entries: earliest first_at and the higher count win.
func (s *BhService) SyncKamus(userID, childID uuid.UUID, entries []KamusSyncEntry) ([]BhKamusEntry, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	if len(entries) > 1000 {
		return nil, ErrBhInvalidRequest
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		for _, e := range entries {
			if e.Count < 1 {
				e.Count = 1
			}
			var w models.BhWord
			if err := tx.Select("id, unsafe").First(&w, e.WordID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					continue
				}
				return err
			}
			if w.Unsafe {
				continue
			}
			if err := tx.Exec(`
				INSERT INTO bh_kamus (child_id, word_id, first_at, count) VALUES (?, ?, ?, ?)
				ON CONFLICT (child_id, word_id) DO UPDATE SET
					first_at = LEAST(bh_kamus.first_at, EXCLUDED.first_at),
					count    = GREATEST(bh_kamus.count, EXCLUDED.count)`,
				childID, e.WordID, e.FirstAt, e.Count).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Kamus(userID, childID)
}

// AuthorizeKamusExport is the server-side gate for the Kamus PDF.
func (s *BhService) AuthorizeKamusExport(userID, childID uuid.UUID) error {
	if err := s.ownedChild(userID, childID); err != nil {
		return err
	}
	premium, err := s.premium(userID)
	if err != nil {
		return err
	}
	if !premium {
		return ErrBhPremium
	}
	return nil
}

// ─── mastery ──────────────────────────────────────────────────────────────────

// bhMastery: lancar = ≥ 3 right checks and ≥ 1 built word with no confusion;
// belajar = at least one right check.
func bhMastery(found, built int, confusions map[string]int) string {
	conf := 0
	for _, n := range confusions {
		conf += n
	}
	switch {
	case found >= 3 && built >= 1 && conf == 0:
		return models.BhMasteryLancar
	case found >= 1:
		return models.BhMasteryBelajar
	default:
		return models.BhMasteryBelum
	}
}

// RecomputeLetter rebuilds one child's stats for one letter over 14 days.
func (s *BhService) RecomputeLetter(childID uuid.UUID, letter string) (*models.BhLetterStats, error) {
	since := s.now().Add(-bhMasteryWindowDays * 24 * time.Hour)
	var agg struct {
		Found int
		Built int
	}
	if err := s.db.Model(&models.BhCheck{}).
		Select("COUNT(*) FILTER (WHERE outcome = 'right') AS found, COUNT(*) FILTER (WHERE outcome = 'right' AND built) AS built").
		Where("child_id = ? AND letter = ? AND created_at >= ?", childID, letter, since).
		Scan(&agg).Error; err != nil {
		return nil, err
	}
	// Confusions: another letter's word photographed for this letter, or a
	// "bukan itu" report whose real word starts with another letter.
	var conf []struct {
		Letter string
		N      int
	}
	if err := s.db.Raw(`
		SELECT w.letter AS letter, COUNT(*) AS n
		FROM bh_checks c
		JOIN bh_words w ON w.id = CASE WHEN c.reported AND c.actual_word_id IS NOT NULL THEN c.actual_word_id ELSE c.word_id END
		WHERE c.child_id = ? AND c.letter = ? AND c.created_at >= ?
		  AND (c.outcome = 'other_letter' OR c.reported)
		  AND w.letter <> c.letter
		GROUP BY w.letter`, childID, letter, since).Scan(&conf).Error; err != nil {
		return nil, err
	}
	confusions := map[string]int{}
	for _, c := range conf {
		confusions[c.Letter] = c.N
	}
	raw, _ := json.Marshal(confusions)
	st := models.BhLetterStats{
		ChildID: childID, Letter: letter, Found: agg.Found, Built: agg.Built,
		Confusions: raw, Mastery: bhMastery(agg.Found, agg.Built, confusions), UpdatedAt: s.now(),
	}
	err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "child_id"}, {Name: "letter"}},
		DoUpdates: clause.AssignmentColumns([]string{"found", "built", "confusions", "mastery", "updated_at"}),
	}).Create(&st).Error
	return &st, err
}

// RecomputeAll is the nightly job: every child/letter with checks in the
// last 15 days, so mastery decays as checks leave the 14-day window.
func (s *BhService) RecomputeAll() (int, error) {
	var pairs []struct {
		ChildID uuid.UUID
		Letter  string
	}
	since := s.now().Add(-(bhMasteryWindowDays + 1) * 24 * time.Hour)
	if err := s.db.Raw(`
		SELECT DISTINCT child_id, letter FROM bh_checks WHERE created_at >= ?
		UNION SELECT child_id, letter FROM bh_letter_stats WHERE mastery <> 'belum'`, since).Scan(&pairs).Error; err != nil {
		return 0, err
	}
	for _, p := range pairs {
		if _, err := s.RecomputeLetter(p.ChildID, p.Letter); err != nil {
			return 0, err
		}
	}
	return len(pairs), nil
}

// ─── parent report ────────────────────────────────────────────────────────────

// BhReport is the weekly parent report.
type BhReport struct {
	Week         string           `json:"week"`
	From         string           `json:"from"`
	To           string           `json:"to"`
	Full         bool             `json:"full"`
	Found        int              `json:"found"`
	LettersKnown int              `json:"letters_known"`
	Built        int              `json:"built"`
	Letters      []BhReportLetter `json:"letters"`
	Goals        []BhReportGoal   `json:"goals"`
	Suggestion   *BhSuggestion    `json:"suggestion"`
}

// BhReportLetter is one letter's mastery and detail.
type BhReportLetter struct {
	Letter     string         `json:"letter"`
	Mastery    string         `json:"mastery"`
	Found      int            `json:"found"`
	Built      int            `json:"built"`
	Words      []string       `json:"words"`
	Confusions map[string]int `json:"confusions"`
}

// BhReportGoal is a PAUD learning goal: done, progress (0–100) or not started.
type BhReportGoal struct {
	Key      string `json:"key"`
	Status   string `json:"status"` // done | progress | not_started
	Progress int    `json:"progress"`
}

// BhSuggestion is next week's focus: a letter and the one it is confused with.
type BhSuggestion struct {
	Letter       string   `json:"letter"`
	ConfusedWith string   `json:"confused_with"`
	Words        []string `json:"words"`
}

// parseISOWeek turns "2026-W47" into its Monday (Asia/Jakarta); empty is
// the current week.
func parseISOWeek(week string, now time.Time) (time.Time, string, error) {
	if week == "" {
		y, w := now.In(bhJakarta).ISOWeek()
		week = fmt.Sprintf("%d-W%02d", y, w)
	}
	var y, w int
	if _, err := fmt.Sscanf(week, "%d-W%d", &y, &w); err != nil || w < 1 || w > 53 {
		return time.Time{}, "", ErrBhInvalidRequest
	}
	// Jan 4th is always in ISO week 1.
	jan4 := time.Date(y, 1, 4, 0, 0, 0, 0, bhJakarta)
	monday := jan4.AddDate(0, 0, -((int(jan4.Weekday())+6)%7)+(w-1)*7)
	return monday, fmt.Sprintf("%d-W%02d", y, w), nil
}

// Report builds the weekly parent report. Free parents get totals only.
func (s *BhService) Report(userID, childID uuid.UUID, week string) (*BhReport, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	premium, err := s.premium(userID)
	if err != nil {
		return nil, err
	}
	from, week, err := parseISOWeek(week, s.now())
	if err != nil {
		return nil, err
	}
	to := from.AddDate(0, 0, 7)
	r := &BhReport{Week: week, From: from.Format("2006-01-02"), To: to.AddDate(0, 0, -1).Format("2006-01-02"), Full: premium,
		Letters: []BhReportLetter{}, Goals: []BhReportGoal{}}
	var tot struct {
		Found        int
		LettersKnown int
		Built        int
	}
	if err := s.db.Model(&models.BhCheck{}).
		Select(`COUNT(DISTINCT word_id) FILTER (WHERE outcome IN ('right','other_letter')) AS found,
			COUNT(DISTINCT letter) FILTER (WHERE outcome = 'right') AS letters_known,
			COUNT(*) FILTER (WHERE outcome = 'right' AND built) AS built`).
		Where("child_id = ? AND created_at >= ? AND created_at < ?", childID, from, to).
		Scan(&tot).Error; err != nil {
		return nil, err
	}
	r.Found, r.LettersKnown, r.Built = tot.Found, tot.LettersKnown, tot.Built
	if !premium {
		return r, nil
	}

	var stats []models.BhLetterStats
	if err := s.db.Where("child_id = ?", childID).Order("letter").Find(&stats).Error; err != nil {
		return nil, err
	}
	var wordRows []struct {
		Letter string
		Word   string
	}
	if err := s.db.Raw(`
		SELECT DISTINCT c.letter, w.word FROM bh_checks c JOIN bh_words w ON w.id = c.word_id
		WHERE c.child_id = ? AND c.outcome = 'right' AND c.created_at >= ?
		ORDER BY c.letter, w.word`, childID, s.now().Add(-bhMasteryWindowDays*24*time.Hour)).Scan(&wordRows).Error; err != nil {
		return nil, err
	}
	words := map[string][]string{}
	for _, w := range wordRows {
		words[w.Letter] = append(words[w.Letter], w.Word)
	}
	var best *BhSuggestion
	bestN := 0
	for _, st := range stats {
		conf := map[string]int{}
		_ = json.Unmarshal(st.Confusions, &conf)
		ws := words[st.Letter]
		if ws == nil {
			ws = []string{}
		}
		r.Letters = append(r.Letters, BhReportLetter{Letter: st.Letter, Mastery: st.Mastery, Found: st.Found,
			Built: st.Built, Words: ws, Confusions: conf})
		for other, n := range conf {
			if n > bestN || (n == bestN && best != nil && other < best.ConfusedWith) {
				bestN, best = n, &BhSuggestion{Letter: st.Letter, ConfusedWith: other}
			}
		}
	}
	if best != nil {
		ws, err := s.liveSafeWords(best.ConfusedWith)
		if err != nil {
			return nil, err
		}
		best.Words = []string{}
		for i := 0; i < len(ws) && i < 2; i++ {
			best.Words = append(best.Words, ws[i].Word)
		}
		r.Suggestion = best
	}

	var lv []struct {
		Level  int
		Total  int
		Right  int
		Builts int
	}
	if err := s.db.Model(&models.BhCheck{}).
		Select("level, COUNT(*) AS total, COUNT(*) FILTER (WHERE outcome = 'right') AS right, COUNT(*) FILTER (WHERE built) AS builts").
		Where("child_id = ?", childID).Group("level").Scan(&lv).Error; err != nil {
		return nil, err
	}
	byLevel := map[int]struct{ total, right, built int }{}
	for _, l := range lv {
		byLevel[l.Level] = struct{ total, right, built int }{l.Total, l.Right, l.Builts}
	}
	goal := func(key string, total, right int) BhReportGoal {
		switch {
		case right > 0 && total > 0 && right*100/total >= 80:
			return BhReportGoal{Key: key, Status: "done", Progress: 100}
		case right > 0:
			return BhReportGoal{Key: key, Status: "progress", Progress: right * 100 / total}
		default:
			return BhReportGoal{Key: key, Status: "not_started"}
		}
	}
	l1, l2, l3 := byLevel[1], byLevel[2], byLevel[3]
	r.Goals = []BhReportGoal{
		goal("bentuk_nama_huruf", l1.total+l2.total+l3.total, l1.right+l2.right+l3.right),
		goal("bunyi_awal", l1.total, l1.right),
		goal("suku_kata", l2.total, l2.right),
		goal("susun_huruf", l3.total, l3.built),
	}
	return r, nil
}
