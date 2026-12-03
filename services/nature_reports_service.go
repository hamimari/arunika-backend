package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"arunika_backend/models"
	"arunika_backend/nature"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ── Quality and cost ────────────────────────────────────────────────────────

// QualityReport is what the backoffice shows under "Mutu dan biaya" for a
// window of days.
type QualityReport struct {
	Days        int                `json:"days"`
	Photos      int                `json:"photos"`
	Children    int                `json:"children"`
	Bands       map[string]int     `json:"bands"`
	Sources     map[string]int     `json:"sources"`
	Safety      map[string]int     `json:"safety"`
	WrongFlags  int                `json:"wrong_flags"`
	PickedNone  int                `json:"picked_none"`
	Refused     int                `json:"refused"`
	Errors      int                `json:"errors"`
	CostEUR     float64            `json:"cost_eur"`
	Providers   []ProviderStat     `json:"providers"`
	Groups      []GroupStat        `json:"groups"`
	Daily       []DayStat          `json:"daily"`
	TopWrong    []WrongSpeciesStat `json:"top_wrong"`
	StaleClips  int                `json:"stale_clips"`
	LibraryLive int                `json:"library_live"`
}

type ProviderStat struct {
	Provider     string  `json:"provider"`
	Photos       int     `json:"photos"`
	FallbackUsed int     `json:"fallback_used"`
	Errors       int     `json:"errors"`
	WrongFlags   int     `json:"wrong_flags"`
	P50LatencyMS int     `json:"p50_latency_ms"`
	P90LatencyMS int     `json:"p90_latency_ms"`
	CostEUR      float64 `json:"cost_eur"`
}

type GroupStat struct {
	RouteGroup  string  `json:"route_group"`
	Photos      int     `json:"photos"`
	HighBand    int     `json:"high_band"`
	TemplateUse int     `json:"template_use"`
	WrongRate   float64 `json:"wrong_rate"`
}

type DayStat struct {
	Day     string  `json:"day"`
	Photos  int     `json:"photos"`
	CostEUR float64 `json:"cost_eur"`
}

type WrongSpeciesStat struct {
	SpeciesID      *uuid.UUID `json:"species_id"`
	ScientificName string     `json:"scientific_name"`
	ChildName      string     `json:"child_name"`
	WrongFlags     int        `json:"wrong_flags"`
	Photos         int        `json:"photos"`
}

// Quality aggregates the identify log over the last days (1–90, default 7).
// Everything is read from nature_identifications, which keeps no photo and no
// provider wording.
func (s *NatureAdminService) Quality(days int) (*QualityReport, error) {
	if days < 1 || days > 90 {
		days = 7
	}
	since := s.now().In(jakarta()).AddDate(0, 0, -(days - 1)).Truncate(24 * time.Hour)
	rep := &QualityReport{Days: days, Bands: map[string]int{}, Sources: map[string]int{}, Safety: map[string]int{},
		Providers: []ProviderStat{}, Groups: []GroupStat{}, Daily: []DayStat{}, TopWrong: []WrongSpeciesStat{}}

	var head struct {
		Photos     int
		Children   int
		WrongFlags int
		PickedNone int
		Refused    int
		Errors     int
		CostEUR    float64
	}
	if err := s.db.Raw(`SELECT COUNT(*) AS photos, COUNT(DISTINCT child_id) AS children,
		COUNT(*) FILTER (WHERE wrong_flag) AS wrong_flags,
		COUNT(*) FILTER (WHERE child_picked_none) AS picked_none,
		COUNT(*) FILTER (WHERE band = 'refused') AS refused,
		COUNT(*) FILTER (WHERE error <> '') AS errors,
		COALESCE(SUM(cost_eur), 0) AS cost_eur
		FROM nature_identifications WHERE created_at >= ?`, since).Scan(&head).Error; err != nil {
		return nil, err
	}
	rep.Photos, rep.Children = head.Photos, head.Children
	rep.WrongFlags, rep.PickedNone, rep.Refused, rep.Errors, rep.CostEUR = head.WrongFlags, head.PickedNone, head.Refused, head.Errors, head.CostEUR

	for _, q := range []struct {
		col string
		out map[string]int
	}{{"band", rep.Bands}, {"content_source", rep.Sources}, {"safety_level", rep.Safety}} {
		var rows []struct {
			K string
			N int
		}
		if err := s.db.Raw(fmt.Sprintf(`SELECT %s AS k, COUNT(*) AS n FROM nature_identifications
			WHERE created_at >= ? GROUP BY 1`, q.col), since).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			q.out[r.K] = r.N
		}
	}

	if err := s.db.Raw(`SELECT provider, COUNT(*) AS photos,
		COUNT(*) FILTER (WHERE fallback_used) AS fallback_used,
		COUNT(*) FILTER (WHERE error <> '') AS errors,
		COUNT(*) FILTER (WHERE wrong_flag) AS wrong_flags,
		COALESCE(PERCENTILE_DISC(0.5) WITHIN GROUP (ORDER BY latency_ms), 0) AS p50_latency_ms,
		COALESCE(PERCENTILE_DISC(0.9) WITHIN GROUP (ORDER BY latency_ms), 0) AS p90_latency_ms,
		COALESCE(SUM(cost_eur), 0) AS cost_eur
		FROM nature_identifications WHERE created_at >= ? GROUP BY provider ORDER BY photos DESC`, since).
		Scan(&rep.Providers).Error; err != nil {
		return nil, err
	}
	if err := s.db.Raw(`SELECT route_group, COUNT(*) AS photos,
		COUNT(*) FILTER (WHERE band = 'high') AS high_band,
		COUNT(*) FILTER (WHERE content_source = 'template') AS template_use,
		CASE WHEN COUNT(*) = 0 THEN 0 ELSE COUNT(*) FILTER (WHERE wrong_flag)::float / COUNT(*) END AS wrong_rate
		FROM nature_identifications WHERE created_at >= ? GROUP BY route_group ORDER BY photos DESC`, since).
		Scan(&rep.Groups).Error; err != nil {
		return nil, err
	}
	if err := s.db.Raw(`SELECT to_char(created_at AT TIME ZONE 'Asia/Jakarta', 'YYYY-MM-DD') AS day,
		COUNT(*) AS photos, COALESCE(SUM(cost_eur), 0) AS cost_eur
		FROM nature_identifications WHERE created_at >= ? GROUP BY 1 ORDER BY 1`, since).Scan(&rep.Daily).Error; err != nil {
		return nil, err
	}
	// Species children keep correcting: the writing team looks at these first.
	if err := s.db.Raw(`SELECT i.species_id, sp.scientific_name, COALESCE(v.child_name, '') AS child_name,
		COUNT(*) FILTER (WHERE i.wrong_flag) AS wrong_flags, COUNT(*) AS photos
		FROM nature_identifications i
		JOIN nature_species sp ON sp.id = i.species_id
		LEFT JOIN nature_species_versions v ON v.id = sp.current_version_id
		WHERE i.created_at >= ? AND i.species_id IS NOT NULL
		GROUP BY i.species_id, sp.scientific_name, v.child_name
		HAVING COUNT(*) FILTER (WHERE i.wrong_flag) > 0
		ORDER BY wrong_flags DESC LIMIT 20`, since).Scan(&rep.TopWrong).Error; err != nil {
		return nil, err
	}
	var live int64
	if err := s.db.Model(&models.NatureSpecies{}).Where("status = 'live'").Count(&live).Error; err != nil {
		return nil, err
	}
	rep.LibraryLive = int(live)
	stale, err := s.StaleClips(1000)
	if err != nil {
		return nil, err
	}
	rep.StaleClips = len(stale)
	return rep, nil
}

func jakarta() *time.Location {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*60*60)
	}
	return loc
}

// StaleClipRow is one recording that may not be played: its text changed after
// it was recorded, or there is text with no recording at all.
type StaleClipRow struct {
	SpeciesID      uuid.UUID `json:"species_id"`
	ScientificName string    `json:"scientific_name"`
	ChildName      string    `json:"child_name"`
	Status         string    `json:"status"`
	Live           bool      `json:"live"`
	Field          string    `json:"field"`
	Problem        string    `json:"problem"` // stale | missing
	Text           string    `json:"text"`
}

// StaleClips lists the clips of every served or latest version that cannot be
// played, live species first: a child hears nothing there until a new
// recording is attached.
func (s *NatureAdminService) StaleClips(limit int) ([]StaleClipRow, error) {
	if limit < 1 || limit > 1000 {
		limit = 200
	}
	var rows []struct {
		SpeciesID      uuid.UUID
		ScientificName string
		Status         string
		Live           bool
		ChildName      string
		NameClip       []byte
		SafetyClip     []byte
		SafetyMessage  string
		FactsYoung     []byte
		FactsOlder     []byte
	}
	// The version that matters is the one children hear: the served version of
	// a live species, otherwise the latest draft.
	if err := s.db.Raw(`SELECT sp.id AS species_id, sp.scientific_name, sp.status,
		(sp.status = 'live') AS live, v.child_name, v.name_clip, v.safety_clip, v.safety_message, v.facts_young, v.facts_older
		FROM nature_species sp
		JOIN LATERAL (
			SELECT * FROM nature_species_versions w
			WHERE w.species_id = sp.id AND (sp.current_version_id IS NULL OR w.id = sp.current_version_id)
			ORDER BY w.version DESC LIMIT 1
		) v ON TRUE
		ORDER BY (sp.status = 'live') DESC, sp.scientific_name`).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := []StaleClipRow{}
	for _, r := range rows {
		base := StaleClipRow{SpeciesID: r.SpeciesID, ScientificName: r.ScientificName, ChildName: r.ChildName, Status: r.Status, Live: r.Live}
		add := func(field string, c nature.Clip, fallback string) {
			if c.Text == "" {
				c.Text = fallback
			}
			switch {
			case c.Stale():
				row := base
				row.Field, row.Problem, row.Text = field, "stale", c.Text
				out = append(out, row)
			case c.Missing():
				row := base
				row.Field, row.Problem, row.Text = field, "missing", c.Text
				out = append(out, row)
			}
		}
		add("name_clip", clipFromJSON(r.NameClip), r.ChildName)
		add("safety_clip", clipFromJSON(r.SafetyClip), r.SafetyMessage)
		for i, c := range clipsFromJSON(r.FactsYoung) {
			add(fmt.Sprintf("facts_young[%d]", i), c, "")
		}
		for i, c := range clipsFromJSON(r.FactsOlder) {
			add(fmt.Sprintf("facts_older[%d]", i), c, "")
		}
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// ── Settings ────────────────────────────────────────────────────────────────

// SettingsView is every Tanya Alam setting with the value in use, so the
// backoffice shows defaults for keys the table has not got.
type SettingsView struct {
	nature.Settings
	UpdatedAt map[string]time.Time `json:"updated_at"`
}

func (s *NatureAdminService) Settings(ctx context.Context) (*SettingsView, error) {
	set, err := s.store.LoadSettings(ctx)
	if err != nil {
		return nil, err
	}
	v := &SettingsView{Settings: set, UpdatedAt: map[string]time.Time{}}
	var rows []struct {
		Key       string
		UpdatedAt time.Time
	}
	if err := s.db.Raw("SELECT key, updated_at FROM nature_settings").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		v.UpdatedAt[r.Key] = r.UpdatedAt
	}
	return v, nil
}

// settingKeys are the keys that may be written, with a validator each. A key
// that is not here is refused rather than stored and silently ignored.
var settingKeys = map[string]func(raw json.RawMessage) error{
	"enabled":                   validBool,
	"require_server_face_check": validBool,
	"daily_limit":               validPositiveInt(1, 500),
	"device_cap":                validPositiveInt(1, 5000),
	"plantnet_guard":            validPositiveInt(1, 1000000),
	"cost_alert_eur":            validNonNegativeNumber,
	"plantnet_plan":             validPlantNetPlan,
	"routes":                    validRoutes,
	"thresholds":                validThresholds,
	"level_thresholds":          validLevelThresholds,
	"prices":                    validPrices,
}

func validBool(raw json.RawMessage) error {
	var v bool
	return json.Unmarshal(raw, &v)
}

func validPositiveInt(min, max int) func(json.RawMessage) error {
	return func(raw json.RawMessage) error {
		var v int
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		if v < min || v > max {
			return fmt.Errorf("must be between %d and %d", min, max)
		}
		return nil
	}
}

func validNonNegativeNumber(raw json.RawMessage) error {
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if v < 0 {
		return errors.New("must not be negative")
	}
	return nil
}

func validPlantNetPlan(raw json.RawMessage) error {
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if v != "free" && v != "pro" {
		return errors.New(`must be "free" or "pro"`)
	}
	return nil
}

func validRoutes(raw json.RawMessage) error {
	var v nature.Routes
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	known := map[string]bool{nature.ProviderPlantNet: true, nature.ProviderBioCLIP: true}
	for g, r := range v {
		if g == "" {
			return errors.New("empty route group")
		}
		for _, p := range []string{r.Primary, r.Fallback} {
			if p != "" && !known[p] {
				return fmt.Errorf("unknown provider %q", p)
			}
		}
	}
	return nil
}

func validThresholds(raw json.RawMessage) error {
	var v map[string]nature.Thresholds
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if _, ok := v["default"]; !ok {
		return errors.New(`a "default" entry is required`)
	}
	for k, t := range v {
		for name, f := range map[string]float64{"t_high": t.THigh, "t_low": t.TLow, "lead": t.Lead, "safety_candidate": t.SafetyCandidate} {
			if f < 0 || f > 1 {
				return fmt.Errorf("%s.%s must be between 0 and 1", k, name)
			}
		}
		if t.TLow > t.THigh {
			return fmt.Errorf("%s: t_low must not be above t_high", k)
		}
		// A high safety_candidate would drop look-alikes out of the strictest
		// safety rule, which is the one thing that must not get looser.
		if t.SafetyCandidate > t.TLow {
			return fmt.Errorf("%s: safety_candidate must not be above t_low", k)
		}
	}
	return nil
}

func validLevelThresholds(raw json.RawMessage) error {
	var v []int
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if len(v) == 0 {
		return errors.New("at least one level is required")
	}
	for i, n := range v {
		if n < 1 {
			return errors.New("levels start at 1")
		}
		if i > 0 && n <= v[i-1] {
			return errors.New("levels must increase")
		}
	}
	return nil
}

func validPrices(raw json.RawMessage) error {
	var v map[string]float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	for k, f := range v {
		if f < 0 {
			return fmt.Errorf("%s must not be negative", k)
		}
	}
	return nil
}

// SaveSettings writes the given keys, audited as one entry. Unknown keys and
// values that would make the pipeline unsafe are refused, and nothing is
// written when any key fails.
func (s *NatureAdminService) SaveSettings(ctx context.Context, adminID uuid.UUID, in map[string]json.RawMessage) (*SettingsView, error) {
	if len(in) == 0 {
		return nil, fieldErr("INVALID_FIELDS")
	}
	var bad []string
	for k, raw := range in {
		check, ok := settingKeys[k]
		if !ok {
			bad = append(bad, k)
			continue
		}
		if err := check(raw); err != nil {
			bad = append(bad, k+": "+err.Error())
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return nil, fieldErr("INVALID_FIELDS", bad...)
	}
	before, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		for k, raw := range in {
			if err := tx.Exec(`INSERT INTO nature_settings (key, value, updated_by, updated_at) VALUES (?, ?::jsonb, ?, ?)
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
				k, string(raw), adminID, s.now()).Error; err != nil {
				return err
			}
		}
		return s.audit.Record(tx, adminID, AuditSettingsSave, AuditEntityNatureSettings, "nature", before.Settings, in)
	})
	if err != nil {
		return nil, err
	}
	return s.Settings(ctx)
}

// ── Missions ────────────────────────────────────────────────────────────────

type MissionRow struct {
	models.NatureMission
	ActiveChildren int `json:"active_children"`
	Completed      int `json:"completed"`
}

// Missions lists the weekly mission definitions with this week's take-up.
func (s *NatureAdminService) Missions() ([]MissionRow, error) {
	rows := []MissionRow{}
	err := s.db.Raw(`SELECT m.*,
		(SELECT COUNT(*) FROM child_nature_missions c WHERE c.mission_id = m.id AND c.week_start = date_trunc('week', (now() AT TIME ZONE 'Asia/Jakarta'))::date) AS active_children,
		(SELECT COUNT(*) FROM child_nature_missions c WHERE c.mission_id = m.id AND c.completed_at IS NOT NULL) AS completed
		FROM nature_missions m ORDER BY m.code`).Scan(&rows).Error
	return rows, err
}

// SetMissionActive turns a mission on or off for the weeks to come.
func (s *NatureAdminService) SetMissionActive(adminID, id uuid.UUID, active bool) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&models.NatureMission{}).Where("id = ?", id).Update("active", active)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrMissionNotFound
		}
		return s.audit.Record(tx, adminID, AuditMissionSave, AuditEntityNatureMission, id.String(), nil, map[string]bool{"active": active})
	})
}

// ── Badges ──────────────────────────────────────────────────────────────────

var ErrBadgeNotFound = errors.New("badge not found")

const AuditMissionSave = "mission.save"
const (
	AuditBadgeCreate = "badge.create"
	AuditBadgeSave   = "badge.save"
	AuditBadgeActive = "badge.active"
)

type BadgeRow struct {
	models.Badge
	Earned int `json:"earned"`
}

type BadgeInput struct {
	Code        string          `json:"code"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	ImageURL    string          `json:"image_url"`
	Rule        json.RawMessage `json:"rule"`
	Sort        int             `json:"sort"`
}

func (s *NatureAdminService) ListBadges() ([]BadgeRow, error) {
	rows := []BadgeRow{}
	err := s.db.Raw(`SELECT b.*, (SELECT COUNT(*) FROM child_badges c WHERE c.badge_id = b.id) AS earned
		FROM badges b ORDER BY b.sort, b.code`).Scan(&rows).Error
	return rows, err
}

func validateBadge(in *BadgeInput, isNew bool) error {
	in.Code = strings.TrimSpace(in.Code)
	in.Title = strings.TrimSpace(in.Title)
	var bad []string
	if isNew && (in.Code == "" || utf8.RuneCountInString(in.Code) > 40) {
		bad = append(bad, "code")
	}
	if in.Title == "" || utf8.RuneCountInString(in.Title) > 60 {
		bad = append(bad, "title")
	}
	if utf8.RuneCountInString(in.Description) > 200 {
		bad = append(bad, "description")
	}
	if in.ImageURL != "" && !strings.HasPrefix(in.ImageURL, "https://") {
		bad = append(bad, "image_url")
	}
	if _, err := ParseBadgeRule(in.Rule); err != nil {
		bad = append(bad, "rule")
	}
	if len(bad) > 0 {
		return fieldErr("INVALID_FIELDS", bad...)
	}
	return nil
}

// CreateBadge adds a badge. It starts inactive: a rule that is wrong would
// hand out a sticker that cannot be taken back, so an approver turns it on.
func (s *NatureAdminService) CreateBadge(adminID uuid.UUID, in BadgeInput) (*BadgeRow, error) {
	if err := validateBadge(&in, true); err != nil {
		return nil, err
	}
	b := models.Badge{Code: in.Code, Feature: "nature", Title: in.Title, Description: in.Description,
		ImageURL: in.ImageURL, Rule: models.JSONB(in.Rule), Sort: in.Sort, Active: false}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&b).Error; err != nil {
			if isUniqueViolation(err) {
				return fieldErr("BADGE_EXISTS", "code")
			}
			return err
		}
		// The column defaults to true and GORM leaves a false bool to the
		// default, so the badge is switched off explicitly: a rule that is
		// wrong would hand out stickers that cannot be taken back.
		if err := tx.Model(&models.Badge{}).Where("id = ?", b.ID).Update("active", false).Error; err != nil {
			return err
		}
		b.Active = false
		return s.audit.Record(tx, adminID, AuditBadgeCreate, AuditEntityNatureBadge, b.ID.String(), nil, in)
	})
	if err != nil {
		return nil, err
	}
	return s.badge(b.ID)
}

func (s *NatureAdminService) badge(id uuid.UUID) (*BadgeRow, error) {
	var row BadgeRow
	err := s.db.Raw(`SELECT b.*, (SELECT COUNT(*) FROM child_badges c WHERE c.badge_id = b.id) AS earned
		FROM badges b WHERE b.id = ?`, id).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.ID == uuid.Nil {
		return nil, ErrBadgeNotFound
	}
	return &row, nil
}

// SaveBadge edits a badge. Editing the rule of an active badge is refused:
// children who earned it keep it, so the rule would no longer describe what
// they did. Deactivate it and make a new badge instead.
func (s *NatureAdminService) SaveBadge(adminID, id uuid.UUID, in BadgeInput) (*BadgeRow, error) {
	if err := validateBadge(&in, false); err != nil {
		return nil, err
	}
	cur, err := s.badge(id)
	if err != nil {
		return nil, err
	}
	if cur.Active && !sameBadgeRule(cur.Rule, in.Rule) {
		return nil, fieldErr("BADGE_ACTIVE", "rule")
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Badge{}).Where("id = ?", id).Updates(map[string]interface{}{
			"title": in.Title, "description": in.Description, "image_url": in.ImageURL,
			"rule": models.JSONB(in.Rule), "sort": in.Sort, "updated_at": s.now(),
		}).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditBadgeSave, AuditEntityNatureBadge, id.String(), cur.Badge, in)
	})
	if err != nil {
		return nil, err
	}
	return s.badge(id)
}

// sameBadgeRule compares two rules by what they mean, so re-sending the same
// rule with its keys in another order is not an edit.
func sameBadgeRule(a, b []byte) bool {
	ra, erra := ParseBadgeRule(a)
	rb, errb := ParseBadgeRule(b)
	if erra != nil || errb != nil {
		return false
	}
	return *ra == *rb
}

// SetBadgeActive turns a badge on or off (approver or admin).
func (s *NatureAdminService) SetBadgeActive(adminID, id uuid.UUID, active bool) (*BadgeRow, error) {
	cur, err := s.badge(id)
	if err != nil {
		return nil, err
	}
	if _, err := ParseBadgeRule(cur.Rule); err != nil && active {
		return nil, fieldErr("INVALID_FIELDS", "rule")
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Badge{}).Where("id = ?", id).
			Updates(map[string]interface{}{"active": active, "updated_at": s.now()}).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditBadgeActive, AuditEntityNatureBadge, id.String(), nil, map[string]bool{"active": active})
	})
	if err != nil {
		return nil, err
	}
	return s.badge(id)
}
