package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	momenContentCacheKey = "momen:content:v2"
	momenContentCacheTTL = 5 * time.Minute
	// momenMaxMapYear is the last year of age that can have its own map.
	momenMaxMapYear = 8
)

var (
	momenThemeColor   = regexp.MustCompile(`^#[0-9A-F]{6}$`)
	momenThemeKey     = regexp.MustCompile(`^[a-z_]{2,30}$`)
	momenPlaceholder  = regexp.MustCompile(`\{[^{}]*\}`)
	momenMapImages    = []string{"scenery_url", "cloud_url", "butterfly_url", "balloons_url", "landmark_url"}
	momenStickerSets  = []string{"angka", "bulan_bintang", "daun", "acara", "kue", "polos"}
	momenContentTypes = []string{models.MomenContentIdea, models.MomenContentEvent, models.MomenContentReminder, models.MomenContentTheme, models.MomenContentMapTheme}
	momenTriggers     = []string{models.MomenTriggerMonthly, models.MomenTriggerBirthday, models.MomenTriggerLetterOpen, models.MomenTriggerInactive}
)

// MomenContentService serves the live Momen content to the app.
type MomenContentService struct {
	db     *gorm.DB
	redis  *redis.Client
	assets *AssetService
}

func NewMomenContentService(db *gorm.DB, rdb *redis.Client, assets *AssetService) *MomenContentService {
	return &MomenContentService{db: db, redis: rdb, assets: assets}
}

// MomenPublicContent is the body of GET /momen/content.
type MomenPublicContent struct {
	Ideas     []map[string]interface{} `json:"ideas"`
	Events    []map[string]interface{} `json:"events"`
	Reminders []map[string]interface{} `json:"reminders"`
	Themes    []map[string]interface{} `json:"themes"`
	MapThemes []map[string]interface{} `json:"map_themes"`
	ETag      string                   `json:"etag"`
}

// PublicContent returns the live items, cached for 5 minutes.
func (s *MomenContentService) PublicContent() (*MomenPublicContent, error) {
	ctx := context.Background()
	if s.redis != nil {
		if raw, err := s.redis.Get(ctx, momenContentCacheKey).Bytes(); err == nil {
			var out MomenPublicContent
			if json.Unmarshal(raw, &out) == nil {
				return &out, nil
			}
		}
	}
	var rows []models.MomenContent
	if err := s.db.Where("status = ?", models.MomenStatusLive).Order("sort, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var assetIDs []uuid.UUID
	for _, r := range rows {
		if r.Type == models.MomenContentEvent {
			var p map[string]interface{}
			if json.Unmarshal(r.Payload, &p) == nil {
				if id, ok := p["illustration_asset_id"].(string); ok {
					if u, err := uuid.Parse(id); err == nil {
						assetIDs = append(assetIDs, u)
					}
				}
			}
		}
	}
	assets := map[uuid.UUID]AssetView{}
	if len(assetIDs) > 0 && s.assets != nil {
		var err error
		if assets, err = s.assets.Find(s.db, assetIDs); err != nil {
			return nil, err
		}
	}
	out := &MomenPublicContent{Ideas: []map[string]interface{}{}, Events: []map[string]interface{}{},
		Reminders: []map[string]interface{}{}, Themes: []map[string]interface{}{},
		MapThemes: []map[string]interface{}{}}
	h := sha256.New()
	for _, r := range rows {
		_, _ = fmt.Fprintf(h, "%d:%d;", r.ID, r.UpdatedAt.UnixNano())
		item := map[string]interface{}{}
		if err := json.Unmarshal(r.Payload, &item); err != nil {
			continue
		}
		item["id"] = r.ID
		switch r.Type {
		case models.MomenContentIdea:
			out.Ideas = append(out.Ideas, item)
		case models.MomenContentEvent:
			item["illustration_url"] = nil
			if id, ok := item["illustration_asset_id"].(string); ok {
				if u, err := uuid.Parse(id); err == nil {
					if a, ok := assets[u]; ok {
						item["illustration_url"] = a.URL
					}
				}
			}
			out.Events = append(out.Events, item)
		case models.MomenContentReminder:
			out.Reminders = append(out.Reminders, item)
		case models.MomenContentTheme:
			out.Themes = append(out.Themes, item)
		case models.MomenContentMapTheme:
			out.MapThemes = append(out.MapThemes, item)
		}
	}
	out.ETag = hex.EncodeToString(h.Sum(nil))
	if s.redis != nil {
		if raw, err := json.Marshal(out); err == nil {
			s.redis.Set(ctx, momenContentCacheKey, raw, momenContentCacheTTL)
		}
	}
	return out, nil
}

// InvalidateContentCache drops the cached public content.
func InvalidateMomenContentCache(rdb *redis.Client) {
	if rdb != nil {
		rdb.Del(context.Background(), momenContentCacheKey)
	}
}

// LiveReminderTexts returns the live reminder copy by trigger; a missing
// trigger falls back to the built-in text.
func (s *MomenContentService) LiveReminderTexts() map[string]string {
	out := map[string]string{
		models.MomenTriggerMonthly:    "{nama} genap {n} bulan hari ini!",
		models.MomenTriggerBirthday:   "Selamat ulang tahun ke-{n}, {nama}!",
		models.MomenTriggerLetterOpen: "Surat untuk {nama} siap dibuka",
		models.MomenTriggerInactive:   "Ada cerita baru dari {nama} minggu ini?",
	}
	if s == nil {
		return out
	}
	var rows []models.MomenContent
	if err := s.db.Where("type = ? AND status = ?", models.MomenContentReminder, models.MomenStatusLive).
		Order("sort, id").Find(&rows).Error; err != nil {
		return out
	}
	seen := map[string]bool{}
	for _, r := range rows {
		var p struct {
			Trigger string `json:"trigger"`
			Text    string `json:"text"`
		}
		if json.Unmarshal(r.Payload, &p) == nil && p.Text != "" && !seen[p.Trigger] {
			seen[p.Trigger] = true
			out[p.Trigger] = p.Text
		}
	}
	return out
}

// momenCap returns the live inactive-nudge cap and the content's days.
func (s *MomenContentService) InactiveCapDays() int {
	cap := 21
	if s == nil {
		return cap
	}
	var rows []models.MomenContent
	if err := s.db.Where("type = ? AND status = ?", models.MomenContentReminder, models.MomenStatusLive).Find(&rows).Error; err != nil {
		return cap
	}
	for _, r := range rows {
		var p struct {
			Trigger string   `json:"trigger"`
			CapDays *float64 `json:"cap_days"`
		}
		if json.Unmarshal(r.Payload, &p) == nil && p.Trigger == models.MomenTriggerInactive && p.CapDays != nil {
			return int(*p.CapDays)
		}
	}
	return cap
}

// --- payload validation, shared with the admin API ---

func momenInt(m map[string]interface{}, key string) (int, bool) {
	f, ok := m[key].(float64)
	if !ok || f != math.Trunc(f) {
		return 0, false
	}
	return int(f), true
}

func momenStr(m map[string]interface{}, key string) (string, bool) {
	s, ok := m[key].(string)
	return strings.TrimSpace(s), ok
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// ValidateContentPayload checks one item payload and returns the field errors
// (paths "payload.<key>"). Uniqueness against other rows is checked by the
// admin service.
func ValidateContentPayload(typ string, p map[string]interface{}) []FieldError {
	var errs []FieldError
	fail := func(key, msg string) { errs = append(errs, FieldError{Path: "payload." + key, Code: msg}) }
	months := func(key string, lo, hi int) (int, bool) {
		v, ok := momenInt(p, key)
		if !ok || v < lo || v > hi {
			fail(key, fmt.Sprintf("must be a whole number %d to %d", lo, hi))
			return 0, false
		}
		return v, true
	}
	rangeOK := func(maxMonths int) {
		lo, ok1 := months("min_months", 0, maxMonths)
		hi, ok2 := months("max_months", 0, maxMonths)
		if ok1 && ok2 && lo > hi {
			fail("max_months", "must not be below min_months")
		}
	}
	switch typ {
	case models.MomenContentIdea:
		rangeOK(96)
		if t, _ := momenStr(p, "text"); runeLen(t) < 3 || runeLen(t) > 80 {
			fail("text", "must be 3 to 80 characters")
		}
		if v, present := p["milestone_label"]; present && v != nil {
			if l, ok := v.(string); !ok || runeLen(strings.TrimSpace(l)) < 3 || runeLen(strings.TrimSpace(l)) > 80 {
				fail("milestone_label", "must be empty or 3 to 80 characters")
			}
		}
		if tag, _ := p["tag"].(string); !inList(tag, models.MomenTags) {
			fail("tag", "must be a known tag")
		}
	case models.MomenContentEvent:
		if k, _ := p["key"].(string); !momenKeyPattern.MatchString(k) {
			fail("key", "must be 2 to 40 characters a-z, 0-9, _")
		}
		if n, _ := momenStr(p, "name"); runeLen(n) < 2 || runeLen(n) > 60 {
			fail("name", "must be 2 to 60 characters")
		}
		if w, _ := momenStr(p, "when_label"); runeLen(w) < 1 || runeLen(w) > 40 {
			fail("when_label", "must be 1 to 40 characters")
		}
		if n, ok := p["note"].(string); ok && runeLen(n) > 120 {
			fail("note", "must be at most 120 characters")
		}
		if v, present := p["illustration_asset_id"]; present && v != nil {
			if s, ok := v.(string); !ok {
				fail("illustration_asset_id", "must be an asset id or empty")
			} else if _, err := uuid.Parse(s); err != nil {
				fail("illustration_asset_id", "must be an asset id or empty")
			}
		}
		if v, present := p["month"]; present && v != nil {
			months("month", 0, 96)
		}
	case models.MomenContentReminder:
		trig, _ := p["trigger"].(string)
		if !inList(trig, momenTriggers) {
			fail("trigger", "must be a known trigger")
		}
		text, _ := momenStr(p, "text")
		if n := runeLen(text); n < 5 || n > 120 {
			fail("text", "must be 5 to 120 characters")
		} else {
			var bad []string
			for _, ph := range momenPlaceholder.FindAllString(text, -1) {
				allowed := ph == "{nama}" || (ph == "{n}" && trig != models.MomenTriggerLetterOpen && trig != models.MomenTriggerInactive)
				if !allowed {
					bad = append(bad, ph)
				}
			}
			if len(bad) > 0 {
				fail("text", "unknown placeholder "+strings.Join(bad, ", "))
			}
		}
		rangeOK(240)
		months("cap_days", 0, 365)
		if h, ok := momenInt(p, "send_hour"); !ok || h != 9 {
			fail("send_hour", "jam kirim tetap 09.00")
		}
	case models.MomenContentTheme:
		if k, _ := p["key"].(string); !momenThemeKey.MatchString(k) {
			fail("key", "must be 2 to 30 characters a-z, _")
		}
		if n, _ := momenStr(p, "name"); runeLen(n) < 2 || runeLen(n) > 30 {
			fail("name", "must be 2 to 30 characters")
		}
		for _, c := range []string{"bg", "ink", "accent"} {
			if v, _ := p[c].(string); !momenThemeColor.MatchString(v) {
				fail(c, "must be a colour like #FFF8F1")
			}
		}
		if v, _ := p["sticker_set"].(string); !inList(v, momenStickerSets) {
			fail("sticker_set", "must be a known sticker set")
		}
		if v, _ := p["tier"].(string); v != "free" && v != "premium" {
			fail("tier", "must be free or premium")
		}
	case models.MomenContentMapTheme:
		months("year", 1, momenMaxMapYear)
		if n, _ := momenStr(p, "name"); runeLen(n) < 2 || runeLen(n) > 30 {
			fail("name", "must be 2 to 30 characters")
		}
		if l, _ := momenStr(p, "landmark_label"); runeLen(l) < 2 || runeLen(l) > 40 {
			fail("landmark_label", "must be 2 to 40 characters")
		}
		for _, c := range []string{"sky", "path", "path_edge", "path_done", "ink", "chip"} {
			if v, _ := p[c].(string); !momenThemeColor.MatchString(v) {
				fail(c, "must be a colour like #FFF8F1")
			}
		}
		months("label_y", 100, 400)
		for _, k := range momenMapImages {
			v, _ := p[k].(string)
			if u, err := url.Parse(v); err != nil || u.Scheme != "https" || u.Host == "" || len(v) > 500 {
				fail(k, "must be an https address")
			}
		}
	default:
		errs = append(errs, FieldError{Path: "type", Code: "must be idea, event, reminder, theme or map_theme"})
	}
	return errs
}
