package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"arunika_backend/models"
	"arunika_backend/nature"
	"arunika_backend/storage"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Errors the Tanya Alam handlers map to HTTP statuses.
var (
	ErrNaturePaused           = errors.New("tanya alam is paused")
	ErrNatureDailyLimit       = errors.New("daily photo limit reached")
	ErrNatureRateLimited      = errors.New("too many identify calls today")
	ErrNaturePhotoMissing     = errors.New("photo was not uploaded")
	ErrNaturePhotoKey         = errors.New("photo key does not belong to this child")
	ErrIdentificationNotFound = errors.New("identification not found")
	ErrNaturePickInvalid      = errors.New("picked species was not offered")
)

const (
	natureTmpPrefix    = "nature/tmp/"
	natureUploadTTL    = 10 * time.Minute
	natureCapWindow    = 26 * time.Hour
	natureMaxPhotoSize = 4 << 20 // a 1024 px JPEG is ~300 KB; this is a sanity bound
)

// NatureService is the Tanya Alam app API: access, uploads, identify, pick,
// refusals. The journal, missions and badges live in nature_journal_service.go.
type NatureService struct {
	db       *gorm.DB
	access   *TanyaAlamAccess
	store    storage.ObjectStore
	library  *nature.DBStore
	engine   *nature.Engine
	faces    nature.FaceDetector
	badges   *BadgeService
	arAccess *EntitlementService
	counters NatureCounters
	now      func() time.Time
}

func NewNatureService(db *gorm.DB, access *TanyaAlamAccess, entitlements *EntitlementService,
	store storage.ObjectStore, badges *BadgeService, counters NatureCounters, providers map[string]nature.Provider) *NatureService {
	lib := &nature.DBStore{DB: db}
	return &NatureService{
		db: db, access: access, store: store, library: lib, badges: badges, arAccess: entitlements, counters: counters,
		engine: &nature.Engine{Router: &nature.Router{Providers: providers}, Library: lib, Content: lib},
		now:    time.Now,
	}
}

// WithFaceDetector turns on the optional server-side face check.
func (s *NatureService) WithFaceDetector(f nature.FaceDetector) *NatureService {
	s.faces = f
	return s
}

// SetProvider registers (or replaces) a provider. It is how tests and
// development inject fakes; production wiring is in the registry.
func (s *NatureService) SetProvider(p nature.Provider) {
	s.engine.Router.Providers[p.Name()] = p
}

// DayCounter returns the counter the Pl@ntNet adapter should use.
func (s *NatureService) DayCounter() nature.DayCounter { return dayCounterAdapter{s.counters} }

func (s *NatureService) day() string { return s.now().In(growthTZ).Format("2006-01-02") }

func (s *NatureService) ownedChild(userID, childID uuid.UUID) (*models.Children, error) {
	var child models.Children
	err := s.db.Where("id = ? AND parent_id = ? AND is_deleted = false", childID, userID).First(&child).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrChildNotFound
	}
	if err != nil {
		return nil, err
	}
	return &child, nil
}

func ageYears(dob, now time.Time) int {
	if dob.IsZero() {
		return 0
	}
	y := now.Year() - dob.Year()
	if now.YearDay() < dob.YearDay() {
		y--
	}
	if y < 0 {
		return 0
	}
	return y
}

// ── Config and consent ──────────────────────────────────────────────────────

// NatureConfig is GET /children/:childId/nature/config. It is readable by any
// parent (no 402/403), so the app can show a locked preview or the terms.
type NatureConfig struct {
	Enabled         bool               `json:"enabled"`
	Purchased       bool               `json:"purchased"`
	ConsentAccepted bool               `json:"consent_accepted"`
	TermsVersion    string             `json:"terms_version"`
	DailyLimit      int                `json:"daily_limit"`
	RemainingToday  int                `json:"remaining_today"`
	LevelThresholds []int              `json:"level_thresholds"`
	Device          NatureDeviceConfig `json:"device"`
}

// NatureDeviceConfig are the on-device check thresholds. The app tunes the
// blur and label values against real photos; the face area is fixed by the plan.
type NatureDeviceConfig struct {
	FaceAreaMin     float64 `json:"face_area_min"`
	BlurVarianceMin float64 `json:"blur_variance_min"`
	BrightnessMin   float64 `json:"brightness_min"`
	LabelConfidence float64 `json:"label_confidence"`
}

func (s *NatureService) Config(userID, childID uuid.UUID) (*NatureConfig, error) {
	if _, err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	ctx := context.Background()
	set, err := s.library.LoadSettings(ctx)
	if err != nil {
		return nil, err
	}
	purchased, err := s.access.entitlements.HasActiveSubscription(userID)
	if err != nil {
		return nil, err
	}
	consent, err := s.access.HasConsent(userID)
	if err != nil {
		return nil, err
	}
	used, err := s.used(s.db, childID)
	if err != nil {
		return nil, err
	}
	remaining := set.DailyLimit - used
	if remaining < 0 {
		remaining = 0
	}
	return &NatureConfig{
		Enabled: set.Enabled, Purchased: purchased, ConsentAccepted: consent,
		TermsVersion: TanyaAlamTermsVersion, DailyLimit: set.DailyLimit, RemainingToday: remaining,
		LevelThresholds: set.LevelThresholds,
		Device:          NatureDeviceConfig{FaceAreaMin: 0.04, BlurVarianceMin: 100, BrightnessMin: 40, LabelConfidence: 0.5},
	}, nil
}

// AcceptTerms records the parent's consent to the terms version the app showed.
func (s *NatureService) AcceptTerms(userID, childID uuid.UUID, version, ip, userAgent string) error {
	if _, err := s.ownedChild(userID, childID); err != nil {
		return err
	}
	return s.access.Accept(userID, version, ip, userAgent)
}

// ── Quota ───────────────────────────────────────────────────────────────────

func (s *NatureService) used(tx *gorm.DB, childID uuid.UUID) (int, error) {
	var used []int
	err := tx.Raw("SELECT used FROM nature_quota WHERE child_id = ? AND day = ?", childID, s.day()).Scan(&used).Error
	if err != nil || len(used) == 0 {
		return 0, err
	}
	return used[0], nil
}

// reserve takes one photo from the child's day. The conditional UPDATE locks
// the row, so of N parallel calls at limit-1 exactly one wins. It commits
// before the provider is called, so parallel calls see the reservation.
func (s *NatureService) reserve(childID uuid.UUID, limit int) (bool, error) {
	day := s.day()
	if err := s.db.Exec(`INSERT INTO nature_quota (child_id, day, used) VALUES (?, ?, 0)
		ON CONFLICT (child_id, day) DO NOTHING`, childID, day).Error; err != nil {
		return false, err
	}
	res := s.db.Exec(`UPDATE nature_quota SET used = used + 1 WHERE child_id = ? AND day = ? AND used < ?`, childID, day, limit)
	return res.RowsAffected == 1, res.Error
}

func (s *NatureService) refund(childID uuid.UUID, day string) {
	if err := s.db.Exec(`UPDATE nature_quota SET used = GREATEST(used - 1, 0) WHERE child_id = ? AND day = ?`, childID, day).Error; err != nil {
		slog.Error("nature quota refund failed", "child_id", childID, "error", err)
	}
}

// ── Uploads ─────────────────────────────────────────────────────────────────

// NatureUpload tells the app where to PUT the photo. When the storage driver
// cannot presign (local disk), UploadURL is empty and the app sends the bytes
// to POST …/nature/uploads/:key instead.
type NatureUpload struct {
	PhotoKey  string `json:"photo_key"`
	UploadURL string `json:"upload_url,omitempty"`
	ExpiresIn int    `json:"expires_in"`
}

func (s *NatureService) NewUpload(ctx context.Context, userID, childID uuid.UUID) (*NatureUpload, error) {
	if _, err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	if err := s.access.Check(userID); err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%s%s/%s.jpg", natureTmpPrefix, childID, uuid.New())
	if err := s.db.Exec(`INSERT INTO nature_uploads (photo_key, child_id, created_at) VALUES (?, ?, ?)`, key, childID, s.now()).Error; err != nil {
		return nil, err
	}
	out := &NatureUpload{PhotoKey: key, ExpiresIn: int(natureUploadTTL.Seconds())}
	url, err := s.store.PresignPut(ctx, key, "image/jpeg", natureUploadTTL)
	switch {
	case err == nil:
		out.UploadURL = url
	case errors.Is(err, storage.ErrPresignUnsupported):
	default:
		return nil, err
	}
	return out, nil
}

// PutUpload stores a photo sent through the API (drivers that cannot presign).
func (s *NatureService) PutUpload(ctx context.Context, userID, childID uuid.UUID, key string, data []byte) error {
	if _, err := s.ownedChild(userID, childID); err != nil {
		return err
	}
	if err := s.access.Check(userID); err != nil {
		return err
	}
	if !ownsPhotoKey(childID, key) {
		return ErrNaturePhotoKey
	}
	if len(data) == 0 || len(data) > natureMaxPhotoSize {
		return storage.ErrObjectTooLarge
	}
	return s.store.Put(ctx, key, "image/jpeg", data)
}

func ownsPhotoKey(childID uuid.UUID, key string) bool {
	return strings.HasPrefix(key, natureTmpPrefix+childID.String()+"/") && strings.HasSuffix(key, ".jpg") && !strings.Contains(key, "..")
}

// ── Identify ────────────────────────────────────────────────────────────────

// NatureIdentifyInput is the body of POST …/nature/identify.
type NatureIdentifyInput struct {
	PhotoKey   string   `json:"photo_key"`
	GroupHint  string   `json:"group_hint"`
	HintLabels []string `json:"hint_labels"`
	DeviceID   string   `json:"-"` // X-Device-Id header
}

// NatureIdentifyResult is what the app receives.
type NatureIdentifyResult struct {
	IdentificationID uuid.UUID     `json:"identification_id"`
	Answer           nature.Answer `json:"answer"`
	RemainingToday   int           `json:"remaining_today"`
	// Retry is true when every provider failed: the photo is kept for a few
	// minutes, the quota was not used, and the same call may be repeated.
	Retry bool `json:"retry,omitempty"`
}

func (s *NatureService) Identify(ctx context.Context, userID, childID uuid.UUID, in NatureIdentifyInput) (*NatureIdentifyResult, error) {
	child, err := s.ownedChild(userID, childID)
	if err != nil {
		return nil, err
	}
	if err := s.access.Check(userID); err != nil {
		return nil, err
	}
	set, err := s.library.LoadSettings(ctx)
	if err != nil {
		return nil, err
	}
	if !set.Enabled {
		return nil, ErrNaturePaused
	}
	if !ownsPhotoKey(childID, in.PhotoKey) {
		return nil, ErrNaturePhotoKey
	}

	// Abuse caps: per account and per device, per Asia/Jakarta day.
	day := s.day()
	if set.DeviceCap > 0 {
		ids := []struct{ scope, id string }{{"acct", userID.String()}}
		if d := strings.TrimSpace(in.DeviceID); d != "" && len(d) <= 64 {
			ids = append(ids, struct{ scope, id string }{"dev", d})
		}
		for _, c := range ids {
			n, err := s.counters.Hit(ctx, capKey(c.scope, c.id, day), natureCapWindow)
			if err != nil {
				slog.Warn("nature cap counter unavailable", "error", err) // fail open, like the other limiters
				continue
			}
			if n > int64(set.DeviceCap) {
				return nil, ErrNatureRateLimited
			}
		}
	}

	data, err := s.store.Get(ctx, in.PhotoKey)
	if err != nil || len(data) == 0 {
		return nil, ErrNaturePhotoMissing
	}
	img := nature.Image{Bytes: data, ContentType: "image/jpeg"}

	if set.RequireServerFaceCheck {
		if s.faces == nil {
			slog.Error("require_server_face_check is on but no detector is configured")
			return nil, ErrNaturePaused
		}
		face, err := s.faces.HasFace(ctx, img)
		if err != nil {
			return nil, err
		}
		if face {
			_ = s.store.Delete(ctx, in.PhotoKey)
			s.RecordRefusal(childID, "server_face")
			return nil, ErrNatureFaceRefused
		}
	}

	ok, err := s.reserve(childID, set.DailyLimit)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNatureDailyLimit
	}

	started := s.now()
	eng := *s.engine
	if cal, err := s.library.LoadCalibrations(ctx); err == nil {
		eng.Calibrations = cal
	}
	res, err := eng.Identify(ctx, set, nature.Request{
		Image: img, GroupHint: strings.ToLower(strings.TrimSpace(in.GroupHint)),
		HintLabels: in.HintLabels, AgeYears: ageYears(child.DateOfBirth, s.now()),
	})
	if err != nil {
		s.refund(childID, day)
		return nil, err
	}
	if res.ProviderFailed {
		s.refund(childID, day)
	}

	row := models.NatureIdentification{
		ChildID: childID, UserID: userID, GroupHint: truncate(in.GroupHint, 40), RouteGroup: res.RouteGroup,
		Provider: res.Provider, FallbackUsed: res.FallbackUsed, Band: res.Band,
		SafetyLevel: res.Answer.Safety.Level, SpeciesID: res.SpeciesID, ContentSource: res.Answer.ContentSource,
		LatencyMS: int(s.now().Sub(started) / time.Millisecond), CostEUR: set.Prices[res.Provider],
	}
	if res.ProviderFailed {
		row.Error = "provider_failed"
		key := in.PhotoKey
		row.PhotoKey = &key // kept for a retry; the worker removes it within 24 h
	}
	row.Candidates = candidatesLog(res)
	if err := s.db.Create(&row).Error; err != nil {
		if res.ProviderFailed {
			return nil, err
		}
		s.refund(childID, day)
		return nil, err
	}
	if !res.ProviderFailed {
		// Best effort: if either step fails the purge job still removes the
		// object, because nature_uploads keeps the key.
		if err := s.store.Delete(ctx, in.PhotoKey); err != nil {
			slog.Warn("nature photo delete failed, the purge job will retry", "error", err)
		} else {
			s.db.Exec(`DELETE FROM nature_uploads WHERE photo_key = ?`, in.PhotoKey)
		}
	}
	s.countTemplate(res)

	used, _ := s.used(s.db, childID)
	remaining := set.DailyLimit - used
	if remaining < 0 {
		remaining = 0
	}
	return &NatureIdentifyResult{IdentificationID: row.ID, Answer: res.Answer, RemainingToday: remaining, Retry: res.ProviderFailed}, nil
}

// ErrNatureFaceRefused is the server-side face refusal: no quota used.
var ErrNatureFaceRefused = errors.New("photo of a person refused")

// candidatesLog is the JSON stored in nature_identifications.candidates: the
// calibrated candidates (never shown to the app) and the species the pick
// screen offered, so a later pick can be checked against them.
func candidatesLog(res *nature.Result) models.JSONB {
	type cand struct {
		Provider   string  `json:"provider"`
		Name       string  `json:"name"`
		GbifKey    int64   `json:"gbif_key,omitempty"`
		Score      float64 `json:"score"`
		Calibrated float64 `json:"calibrated"`
	}
	out := struct {
		Candidates []cand      `json:"candidates"`
		Offered    []uuid.UUID `json:"offered"`
	}{Candidates: []cand{}, Offered: []uuid.UUID{}}
	for i, c := range res.Candidates {
		if i >= 5 {
			break
		}
		out.Candidates = append(out.Candidates, cand{c.Provider, c.ScientificName, c.GbifKey, c.Score, c.Calibrated})
	}
	if res.SpeciesID != nil {
		out.Offered = append(out.Offered, *res.SpeciesID)
	}
	for _, o := range res.Answer.Options {
		out.Offered = append(out.Offered, o.SpeciesID)
	}
	b, _ := json.Marshal(out)
	return models.JSONB(b)
}

// countTemplate feeds the backoffice writing queue: every provider taxon that
// fell to a template answer, never-safe groups first when listed.
func (s *NatureService) countTemplate(res *nature.Result) {
	t := res.TemplateTaxon
	if t == nil {
		return
	}
	key := t.TaxonKey()
	if t.GbifKey == 0 && strings.TrimSpace(t.ScientificName) == "" {
		return
	}
	_, _, never := nature.NeverSafe(t.Lineage)
	err := s.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "provider"}, {Name: "taxon_key"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"count": gorm.Expr("nature_template_counts.count + 1"), "last_seen_at": gorm.Expr("NOW()"),
			"never_safe": gorm.Expr("nature_template_counts.never_safe OR EXCLUDED.never_safe"),
		}),
	}).Table("nature_template_counts").Create(map[string]interface{}{
		"provider": t.Provider, "taxon_key": key, "taxon_name": truncate(t.ScientificName, 200),
		"group_code": res.Answer.Group, "never_safe": never, "count": 1,
	}).Error
	if err != nil {
		slog.Warn("nature template count failed", "error", err)
	}
}

// RecordRefusal logs a photo the app (or server) refused to send, without the
// photo: only the reason (for example "face").
func (s *NatureService) RecordRefusal(childID uuid.UUID, reason string) {
	if err := s.db.Exec(`INSERT INTO nature_capture_refusals (child_id, reason) VALUES (?, ?)`, childID, truncate(reason, 40)).Error; err != nil {
		slog.Warn("nature refusal not recorded", "error", err)
	}
}

// RefusedCapture handles POST …/nature/refused: the on-device check dropped a
// photo. It needs no subscription, because nothing was uploaded.
func (s *NatureService) RefusedCapture(userID, childID uuid.UUID, reason string) error {
	if _, err := s.ownedChild(userID, childID); err != nil {
		return err
	}
	switch reason {
	case "face", "blur", "dark", "not_nature":
	default:
		reason = "other"
	}
	s.RecordRefusal(childID, reason)
	return nil
}

// ── Pick and wrong ──────────────────────────────────────────────────────────

func (s *NatureService) identification(userID, childID, id uuid.UUID) (*models.NatureIdentification, error) {
	var row models.NatureIdentification
	err := s.db.Where("id = ? AND child_id = ? AND user_id = ?", id, childID, userID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrIdentificationNotFound
	}
	return &row, err
}

// Pick stores the child's choice from the look-alike screen (speciesID nil =
// "none of these") and returns the full answer for the chosen species. The
// species must be one the screen offered, and its safety never drops below the
// level of the answer the child saw first.
func (s *NatureService) Pick(ctx context.Context, userID, childID, identID uuid.UUID, speciesID *uuid.UUID) (*nature.Answer, error) {
	child, err := s.ownedChild(userID, childID)
	if err != nil {
		return nil, err
	}
	if err := s.access.Check(userID); err != nil {
		return nil, err
	}
	row, err := s.identification(userID, childID, identID)
	if err != nil {
		return nil, err
	}
	if speciesID == nil {
		if err := s.db.Model(row).Updates(map[string]interface{}{"child_picked_none": true, "child_pick_id": nil}).Error; err != nil {
			return nil, err
		}
		return nil, nil
	}
	var logged struct {
		Offered []uuid.UUID `json:"offered"`
	}
	_ = json.Unmarshal(row.Candidates, &logged)
	offered := false
	for _, o := range logged.Offered {
		offered = offered || o == *speciesID
	}
	if !offered {
		return nil, ErrNaturePickInvalid
	}
	ans, err := s.engine.AnswerFor(ctx, *speciesID, ageYears(child.DateOfBirth, s.now()))
	if err != nil {
		if errors.Is(err, nature.ErrSpeciesNotLive) {
			return nil, ErrNaturePickInvalid
		}
		return nil, err
	}
	if nature.SafetyRank(row.SafetyLevel) > nature.SafetyRank(ans.Safety.Level) {
		ans.Safety = nature.Safety{Level: row.SafetyLevel, Message: nature.GenericSafetyMessage(row.SafetyLevel)}
	}
	if err := s.db.Model(row).Updates(map[string]interface{}{"child_pick_id": *speciesID, "child_picked_none": false}).Error; err != nil {
		return nil, err
	}
	return ans, nil
}

// MarkWrong handles "Bukan ini?" being flagged for review.
func (s *NatureService) MarkWrong(userID, childID, identID uuid.UUID) error {
	if _, err := s.ownedChild(userID, childID); err != nil {
		return err
	}
	row, err := s.identification(userID, childID, identID)
	if err != nil {
		return err
	}
	return s.db.Model(row).Update("wrong_flag", true).Error
}

// Providers returns the recognition providers in use, for the backoffice
// evaluation runs.
func (s *NatureService) Providers() map[string]nature.Provider {
	out := map[string]nature.Provider{}
	for k, v := range s.engine.Router.Providers {
		out[k] = v
	}
	return out
}
