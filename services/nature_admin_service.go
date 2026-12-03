package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"arunika_backend/models"
	"arunika_backend/nature"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Errors of the Tanya Alam backoffice API.
var (
	ErrSpeciesNotFound   = errors.New("species not found")
	ErrSpeciesNameTaken  = errors.New("a species with this scientific name and rank exists")
	ErrSpeciesConflict   = errors.New("species was changed by someone else")
	ErrSafetyTooLow      = errors.New("safety level is below the minimum for this group")
	ErrNeedsApprover     = errors.New("this change to a live species needs the approver role")
	ErrNotSubmitted      = errors.New("species has nothing submitted for review")
	ErrTemplateNotFound  = errors.New("group template not found")
	ErrARCardNotFound    = errors.New("ar card not found")
	ErrQueueRowNotFound  = errors.New("queue row not found")
	ErrInvalidNatureData = errors.New("invalid data")
)

// NatureFieldError is a validation failure with the field that caused it.
type NatureFieldError struct {
	Code   string   `json:"code"`
	Fields []string `json:"fields,omitempty"`
}

func (e *NatureFieldError) Error() string { return e.Code + ": " + strings.Join(e.Fields, ", ") }

func fieldErr(code string, fields ...string) error {
	return &NatureFieldError{Code: code, Fields: fields}
}

// Audit entity types and actions of Tanya Alam.
const (
	AuditEntityNatureSpecies  = "nature_species"
	AuditEntityNatureTemplate = "nature_template"
	AuditEntityNatureSettings = "nature_settings"
	AuditEntityNatureBadge    = "nature_badge"
	AuditEntityNatureMission  = "nature_mission"
	AuditEntityNatureEval     = "nature_evaluation"

	AuditSpeciesCreate   = "species.create"
	AuditSpeciesSubmit   = "species.submit"
	AuditSpeciesApprove  = "species.approve"
	AuditSpeciesReturn   = "species.return"
	AuditLookalikes      = "species.lookalikes"
	AuditTemplateSave    = "template.save"
	AuditSettingsSave    = "settings.save"
	AuditCalibrationSave = "calibration.save"
)

// groupFloor is the lowest safety level the library may give a group, set in
// code like the never-safe taxon rules: it cannot be edited into something
// weaker from the backoffice.
var groupFloor = map[string]string{
	"mushroom": models.SafetyPoisonEat,
	"reptile":  models.SafetyNoTouch,
	"spider":   models.SafetyNoTouch,
}

var (
	validGroups = map[string]bool{"flower": true, "tree": true, "plant": true, "insect": true, "bird": true, "mammal": true,
		"reptile": true, "amphibian": true, "fish": true, "spider": true, "mushroom": true, "pet": true, "farm": true, "other": true}
	validRanks  = map[string]bool{"species": true, "genus": true, "family": true}
	validLevels = map[string]bool{models.SafetyOK: true, models.SafetyCare: true, models.SafetyNoTouch: true, models.SafetyPoisonEat: true}
)

const (
	maxFactChars = 90
	factsPerSet  = 3
)

// NatureAdminService is the backoffice side of Tanya Alam: species library
// and review, group templates, the writing queue, reports, settings, badges,
// missions and evaluations. Every write is audited in its own transaction.
type NatureAdminService struct {
	db    *gorm.DB
	audit *AuditService
	audio AudioChecker
	store *nature.DBStore
	// providers returns the recognition providers an evaluation run may use.
	// It comes from the app-side service, so both sides always have the same
	// adapters wired.
	providers func() map[string]nature.Provider
	// fetchImage downloads an evaluation photo; tests replace it with a local
	// source, since the real one only accepts public https URLs.
	fetchImage func(ctx context.Context, url string) (nature.Image, error)
	now        func() time.Time
}

func NewNatureAdminService(db *gorm.DB, audit *AuditService, audio AudioChecker, ns *NatureService) *NatureAdminService {
	s := &NatureAdminService{db: db, audit: audit, audio: audio, store: &nature.DBStore{DB: db}, now: time.Now}
	if ns != nil {
		s.providers = ns.Providers
	}
	s.fetchImage = s.fetchImageHTTP
	return s
}

// ── Clips ───────────────────────────────────────────────────────────────────

// ClipInput is a line of text with an optional recording URL.
type ClipInput struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// ClipView is a clip as the editor shows it, with its state.
type ClipView struct {
	Text    string `json:"text"`
	URL     string `json:"url"`
	Stale   bool   `json:"stale"`   // the text changed after the recording was attached
	Missing bool   `json:"missing"` // there is text but no recording
}

func viewOf(c nature.Clip) ClipView {
	return ClipView{Text: c.Text, URL: c.URL, Stale: c.Stale(), Missing: c.Missing()}
}

func viewsOf(cs []nature.Clip) []ClipView {
	out := make([]ClipView, 0, len(cs))
	for _, c := range cs {
		out = append(out, viewOf(c))
	}
	return out
}

func clipsFromJSON(raw []byte) []nature.Clip {
	var c []nature.Clip
	_ = json.Unmarshal(raw, &c)
	return c
}

func clipFromJSON(raw []byte) nature.Clip {
	var c nature.Clip
	_ = json.Unmarshal(raw, &c)
	return c
}

// carryHash decides the text hash a saved clip keeps. A recording is trusted
// for exactly the text it was attached to: a new URL attaches to the new text;
// the same URL with edited text keeps the old hash, so the clip turns stale
// and cannot be approved or played until a new recording is attached.
func carryHash(in ClipInput, prev nature.Clip) nature.Clip {
	text := strings.TrimSpace(in.Text)
	url := strings.TrimSpace(in.URL)
	out := nature.Clip{Text: text, URL: url}
	switch {
	case url == "":
	case url != prev.URL || prev.TextHash == "":
		out.TextHash = nature.TextHash(text)
	default:
		out.TextHash = prev.TextHash
	}
	return out
}

// ── Species content ─────────────────────────────────────────────────────────

// SpeciesContentInput is the child-facing content of one version.
type SpeciesContentInput struct {
	ChildName     string      `json:"child_name"`
	OtherNames    []string    `json:"other_names"`
	NameClip      ClipInput   `json:"name_clip"`
	SafetyMessage string      `json:"safety_message"`
	SafetyClip    ClipInput   `json:"safety_clip"`
	FirstAidNote  string      `json:"first_aid_note"`
	TalkPrompt    string      `json:"talk_prompt"`
	FactsYoung    []ClipInput `json:"facts_young"`
	FactsOlder    []ClipInput `json:"facts_older"`
}

// SpeciesSaveInput is a full save of a species: its fields and its content.
// BaseVersion is the version number the editor loaded; a save from a stale
// editor is refused so two writers never overwrite each other.
type SpeciesSaveInput struct {
	ScientificName string              `json:"scientific_name"`
	Rank           string              `json:"rank"`
	GroupCode      string              `json:"group_code"`
	GbifKey        *int64              `json:"gbif_key"`
	SafetyLevel    string              `json:"safety_level"`
	NeverSafe      bool                `json:"never_safe"`
	ARCardID       *uuid.UUID          `json:"ar_card_id"`
	BaseVersion    int                 `json:"base_version"`
	Content        SpeciesContentInput `json:"content"`
}

type SpeciesContentView struct {
	Version       int        `json:"version"`
	ChildName     string     `json:"child_name"`
	OtherNames    []string   `json:"other_names"`
	NameClip      ClipView   `json:"name_clip"`
	SafetyMessage string     `json:"safety_message"`
	SafetyClip    ClipView   `json:"safety_clip"`
	FirstAidNote  string     `json:"first_aid_note"`
	TalkPrompt    string     `json:"talk_prompt"`
	FactsYoung    []ClipView `json:"facts_young"`
	FactsOlder    []ClipView `json:"facts_older"`
}

type SpeciesVersionRow struct {
	ID        uuid.UUID `json:"id"`
	Version   int       `json:"version"`
	ChildName string    `json:"child_name"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	Current   bool      `json:"current"`
	Submitted bool      `json:"submitted"`
}

type SpeciesDetail struct {
	models.NatureSpecies
	ARCardTitle   string              `json:"ar_card_title,omitempty"`
	PendingReview bool                `json:"pending_review"`
	Content       SpeciesContentView  `json:"content"`
	Versions      []SpeciesVersionRow `json:"versions"`
	Lookalikes    []LookalikeRow      `json:"lookalikes"`
	Template      *TemplatePreview    `json:"template_preview,omitempty"`
}

type LookalikeRow struct {
	ID             uuid.UUID `json:"id"`
	ScientificName string    `json:"scientific_name"`
	ChildName      string    `json:"child_name"`
	SafetyLevel    string    `json:"safety_level"`
}

// TemplatePreview is what a child hears for this group while the species has
// no live entry, shown beside the editor.
type TemplatePreview struct {
	ChildName     string   `json:"child_name"`
	SafetyLevel   string   `json:"safety_level"`
	SafetyMessage string   `json:"safety_message"`
	Facts         []string `json:"facts"`
}

func (s *NatureAdminService) adminRole(id uuid.UUID) string {
	var role string
	s.db.Model(&models.AdminUser{}).Where("id = ? AND is_deleted = false", id).Pluck("role", &role)
	return role
}

func canApprove(role string) bool {
	return role == models.AdminRoleApprover || role == models.AdminRoleAdmin
}

func validateSpeciesFields(in *SpeciesSaveInput) error {
	in.ScientificName = strings.TrimSpace(in.ScientificName)
	if in.Rank == "" {
		in.Rank = "species"
	}
	var bad []string
	if in.ScientificName == "" || utf8.RuneCountInString(in.ScientificName) > 200 {
		bad = append(bad, "scientific_name")
	}
	if !validRanks[in.Rank] {
		bad = append(bad, "rank")
	}
	if !validGroups[in.GroupCode] {
		bad = append(bad, "group_code")
	}
	if !validLevels[in.SafetyLevel] {
		bad = append(bad, "safety_level")
	}
	if len(bad) > 0 {
		return fieldErr("INVALID_FIELDS", bad...)
	}
	if floor, ok := groupFloor[in.GroupCode]; ok {
		in.NeverSafe = true
		if nature.SafetyRank(in.SafetyLevel) < nature.SafetyRank(floor) {
			return ErrSafetyTooLow
		}
	}
	return nil
}

func validateSpeciesContent(c *SpeciesContentInput) error {
	var bad []string
	c.ChildName = strings.TrimSpace(c.ChildName)
	if utf8.RuneCountInString(c.ChildName) > 60 {
		bad = append(bad, "child_name")
	}
	if utf8.RuneCountInString(c.SafetyMessage) > 200 {
		bad = append(bad, "safety_message")
	}
	if utf8.RuneCountInString(c.TalkPrompt) > 120 {
		bad = append(bad, "talk_prompt")
	}
	if len(c.OtherNames) > 10 {
		bad = append(bad, "other_names")
	}
	for name, facts := range map[string][]ClipInput{"facts_young": c.FactsYoung, "facts_older": c.FactsOlder} {
		if len(facts) > factsPerSet {
			bad = append(bad, name)
		}
		for i, f := range facts {
			if utf8.RuneCountInString(strings.TrimSpace(f.Text)) > maxFactChars {
				bad = append(bad, fmt.Sprintf("%s[%d]", name, i))
			}
		}
	}
	if len(bad) > 0 {
		return fieldErr("INVALID_FIELDS", bad...)
	}
	return nil
}

// completeness lists what is missing before a version may be submitted.
func completeness(v models.NatureSpeciesVersion) []string {
	var missing []string
	if strings.TrimSpace(v.ChildName) == "" {
		missing = append(missing, "child_name")
	}
	if strings.TrimSpace(v.SafetyMessage) == "" {
		missing = append(missing, "safety_message")
	}
	for name, raw := range map[string]models.JSONB{"facts_young": v.FactsYoung, "facts_older": v.FactsOlder} {
		facts := clipsFromJSON(raw)
		n := 0
		for _, f := range facts {
			if strings.TrimSpace(f.Text) != "" {
				n++
			}
		}
		if n < factsPerSet {
			missing = append(missing, name)
		}
	}
	return missing
}

// badClips lists the clips of a version that may not be approved: text with no
// recording, or a recording of text that has since changed.
func badClips(v models.NatureSpeciesVersion) []string {
	var bad []string
	check := func(name string, c nature.Clip) {
		if c.Stale() {
			bad = append(bad, name+":stale")
		} else if c.Missing() {
			bad = append(bad, name+":missing")
		}
	}
	nc := clipFromJSON(v.NameClip)
	if nc.Text == "" {
		nc.Text = v.ChildName // the name is spoken from the child name
	}
	check("name_clip", nc)
	sc := clipFromJSON(v.SafetyClip)
	if sc.Text == "" {
		sc.Text = v.SafetyMessage
	}
	check("safety_clip", sc)
	for i, c := range clipsFromJSON(v.FactsYoung) {
		check(fmt.Sprintf("facts_young[%d]", i), c)
	}
	for i, c := range clipsFromJSON(v.FactsOlder) {
		check(fmt.Sprintf("facts_older[%d]", i), c)
	}
	return bad
}

func (s *NatureAdminService) latestVersion(tx *gorm.DB, speciesID uuid.UUID) (*models.NatureSpeciesVersion, error) {
	var v models.NatureSpeciesVersion
	err := tx.Where("species_id = ?", speciesID).Order("version DESC").First(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &v, err
}

func (s *NatureAdminService) species(tx *gorm.DB, id uuid.UUID) (*models.NatureSpecies, error) {
	var sp models.NatureSpecies
	err := tx.Where("id = ?", id).First(&sp).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSpeciesNotFound
	}
	return &sp, err
}

func (s *NatureAdminService) checkAudio(ctx context.Context, urls []string) error {
	var bad []string
	for _, u := range urls {
		if err := s.audio.Check(ctx, u); err != nil {
			bad = append(bad, u)
		}
	}
	if len(bad) > 0 {
		return fieldErr("AUDIO_UNREACHABLE", bad...)
	}
	return nil
}

// ── Create, save, read ──────────────────────────────────────────────────────

// CreateSpecies adds an empty draft (version 1).
func (s *NatureAdminService) CreateSpecies(adminID uuid.UUID, in SpeciesSaveInput) (*SpeciesDetail, error) {
	if err := validateSpeciesFields(&in); err != nil {
		return nil, err
	}
	var id uuid.UUID
	err := s.db.Transaction(func(tx *gorm.DB) error {
		sp := models.NatureSpecies{ScientificName: in.ScientificName, Rank: in.Rank, GroupCode: in.GroupCode,
			GbifKey: in.GbifKey, SafetyLevel: in.SafetyLevel, NeverSafe: in.NeverSafe, Status: models.SpeciesDraft}
		if in.ARCardID != nil {
			if err := s.checkCard(tx, *in.ARCardID); err != nil {
				return err
			}
			sp.ARCardID = in.ARCardID
		}
		if err := tx.Create(&sp).Error; err != nil {
			if isUniqueViolation(err) {
				return ErrSpeciesNameTaken
			}
			return err
		}
		id = sp.ID
		v := models.NatureSpeciesVersion{SpeciesID: sp.ID, Version: 1, CreatedBy: &adminID,
			NameClip: models.JSONB("{}"), SafetyClip: models.JSONB("{}"), FactsYoung: models.JSONB("[]"), FactsOlder: models.JSONB("[]")}
		if err := tx.Create(&v).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditSpeciesCreate, AuditEntityNatureSpecies, sp.ID.String(), nil, in)
	})
	if err != nil {
		return nil, err
	}
	return s.GetSpecies(id)
}

func isUniqueViolation(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "23505") || strings.Contains(err.Error(), "duplicate key"))
}

func (s *NatureAdminService) checkCard(tx *gorm.DB, id uuid.UUID) error {
	var n int64
	if err := tx.Table("ar_cards").Where("id = ?", id).Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrARCardNotFound
	}
	return nil
}

// SaveSpecies saves the species fields and content as a new version. The
// served version does not change until an approver approves it, with one
// exception that must not wait: changes that make a live species safer apply
// at once; changes that make it less safe need an approver.
func (s *NatureAdminService) SaveSpecies(ctx context.Context, adminID, id uuid.UUID, in SpeciesSaveInput) (*SpeciesDetail, error) {
	if err := validateSpeciesFields(&in); err != nil {
		return nil, err
	}
	if err := validateSpeciesContent(&in.Content); err != nil {
		return nil, err
	}
	role := s.adminRole(adminID)

	sp, err := s.species(s.db, id)
	if err != nil {
		return nil, err
	}
	prev, err := s.latestVersion(s.db, id)
	if err != nil {
		return nil, err
	}
	if prev == nil || prev.Version != in.BaseVersion {
		return nil, ErrSpeciesConflict
	}

	// Anything that can make a live species less safe is reviewed.
	if sp.Status == models.SpeciesLive && !canApprove(role) {
		lower := nature.SafetyRank(in.SafetyLevel) < nature.SafetyRank(sp.SafetyLevel)
		unflag := sp.NeverSafe && !in.NeverSafe
		regroup := sp.GroupCode != in.GroupCode
		if lower || unflag || regroup {
			return nil, ErrNeedsApprover
		}
	}

	// Build the clips, carrying text hashes from the previous version.
	prevFactsY, prevFactsO := clipsFromJSON(prev.FactsYoung), clipsFromJSON(prev.FactsOlder)
	nameClip := carryHash(in.Content.NameClip, clipFromJSON(prev.NameClip))
	safetyClip := carryHash(in.Content.SafetyClip, clipFromJSON(prev.SafetyClip))
	mk := func(in []ClipInput, prev []nature.Clip) []nature.Clip {
		out := make([]nature.Clip, 0, len(in))
		for i, c := range in {
			var p nature.Clip
			if i < len(prev) {
				p = prev[i]
			}
			out = append(out, carryHash(c, p))
		}
		return out
	}
	factsY, factsO := mk(in.Content.FactsYoung, prevFactsY), mk(in.Content.FactsOlder, prevFactsO)

	// Only recordings that changed are fetched.
	var newURLs []string
	changed := func(c, p nature.Clip) {
		if c.URL != "" && c.URL != p.URL {
			newURLs = append(newURLs, c.URL)
		}
	}
	changed(nameClip, clipFromJSON(prev.NameClip))
	changed(safetyClip, clipFromJSON(prev.SafetyClip))
	for i, c := range factsY {
		var p nature.Clip
		if i < len(prevFactsY) {
			p = prevFactsY[i]
		}
		changed(c, p)
	}
	for i, c := range factsO {
		var p nature.Clip
		if i < len(prevFactsO) {
			p = prevFactsO[i]
		}
		changed(c, p)
	}
	if err := s.checkAudio(ctx, newURLs); err != nil {
		return nil, err
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		var locked models.NatureSpecies
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, "id = ?", id).Error; err != nil {
			return err
		}
		cur, err := s.latestVersion(tx, id)
		if err != nil {
			return err
		}
		if cur.Version != in.BaseVersion {
			return ErrSpeciesConflict
		}
		upd := map[string]interface{}{
			"scientific_name": in.ScientificName, "rank": in.Rank, "group_code": in.GroupCode, "gbif_key": in.GbifKey,
			"safety_level": in.SafetyLevel, "never_safe": in.NeverSafe, "updated_at": s.now(),
		}
		if in.ARCardID != nil {
			if err := s.checkCard(tx, *in.ARCardID); err != nil {
				return err
			}
		}
		upd["ar_card_id"] = in.ARCardID
		if err := tx.Model(&models.NatureSpecies{}).Where("id = ?", id).Updates(upd).Error; err != nil {
			if isUniqueViolation(err) {
				return ErrSpeciesNameTaken
			}
			return err
		}
		v := models.NatureSpeciesVersion{
			SpeciesID: id, Version: cur.Version + 1, ChildName: in.Content.ChildName,
			OtherNames: models.StringList(in.Content.OtherNames), NameClip: jsonOf(nameClip),
			SafetyMessage: strings.TrimSpace(in.Content.SafetyMessage), SafetyClip: jsonOf(safetyClip),
			FirstAidNote: strings.TrimSpace(in.Content.FirstAidNote), TalkPrompt: strings.TrimSpace(in.Content.TalkPrompt),
			FactsYoung: jsonOf(factsY), FactsOlder: jsonOf(factsO), CreatedBy: &adminID,
		}
		if err := tx.Create(&v).Error; err != nil {
			return err
		}
		// An edit after submission is not what was submitted.
		if locked.SubmittedVersionID != nil {
			if err := tx.Model(&models.NatureSpecies{}).Where("id = ?", id).
				Updates(map[string]interface{}{"submitted_version_id": nil, "submitted_by": nil, "submitted_at": nil}).Error; err != nil {
				return err
			}
			if locked.Status == models.SpeciesInReview {
				if err := tx.Model(&models.NatureSpecies{}).Where("id = ?", id).Update("status", models.SpeciesDraft).Error; err != nil {
					return err
				}
			}
		}
		return s.audit.Record(tx, adminID, AuditDraftSave, AuditEntityNatureSpecies, id.String(), nil, map[string]interface{}{
			"version": v.Version, "group_code": in.GroupCode, "safety_level": in.SafetyLevel,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.GetSpecies(id)
}

func jsonOf(v interface{}) models.JSONB {
	b, _ := json.Marshal(v)
	return models.JSONB(b)
}

// GetSpecies returns the species with its latest content.
func (s *NatureAdminService) GetSpecies(id uuid.UUID) (*SpeciesDetail, error) {
	sp, err := s.species(s.db, id)
	if err != nil {
		return nil, err
	}
	v, err := s.latestVersion(s.db, id)
	if err != nil {
		return nil, err
	}
	d := &SpeciesDetail{NatureSpecies: *sp, PendingReview: sp.SubmittedVersionID != nil, Versions: []SpeciesVersionRow{}, Lookalikes: []LookalikeRow{}}
	if v != nil {
		d.Content = SpeciesContentView{
			Version: v.Version, ChildName: v.ChildName, OtherNames: []string(v.OtherNames),
			NameClip: viewOf(clipFromJSON(v.NameClip)), SafetyMessage: v.SafetyMessage, SafetyClip: viewOf(clipFromJSON(v.SafetyClip)),
			FirstAidNote: v.FirstAidNote, TalkPrompt: v.TalkPrompt,
			FactsYoung: viewsOf(clipsFromJSON(v.FactsYoung)), FactsOlder: viewsOf(clipsFromJSON(v.FactsOlder)),
		}
		if d.Content.OtherNames == nil {
			d.Content.OtherNames = []string{}
		}
	}
	var vrows []struct {
		ID        uuid.UUID
		Version   int
		ChildName string
		Email     *string
		CreatedAt time.Time
	}
	if err := s.db.Raw(`SELECT v.id, v.version, v.child_name, a.email, v.created_at FROM nature_species_versions v
		LEFT JOIN admin_users a ON a.id = v.created_by WHERE v.species_id = ? ORDER BY v.version DESC`, id).Scan(&vrows).Error; err != nil {
		return nil, err
	}
	for _, r := range vrows {
		row := SpeciesVersionRow{ID: r.ID, Version: r.Version, ChildName: r.ChildName, CreatedAt: r.CreatedAt,
			Current:   sp.CurrentVersionID != nil && *sp.CurrentVersionID == r.ID,
			Submitted: sp.SubmittedVersionID != nil && *sp.SubmittedVersionID == r.ID}
		if r.Email != nil {
			row.CreatedBy = *r.Email
		}
		d.Versions = append(d.Versions, row)
	}
	if err := s.db.Raw(`
		SELECT sp.id, sp.scientific_name, COALESCE(v.child_name, '') AS child_name, sp.safety_level
		FROM (SELECT lookalike_id AS oid FROM nature_species_lookalikes WHERE species_id = ?
		      UNION SELECT species_id FROM nature_species_lookalikes WHERE lookalike_id = ?) o
		JOIN nature_species sp ON sp.id = o.oid
		LEFT JOIN LATERAL (SELECT child_name FROM nature_species_versions WHERE species_id = sp.id ORDER BY version DESC LIMIT 1) v ON TRUE
		ORDER BY sp.scientific_name`, id, id).Scan(&d.Lookalikes).Error; err != nil {
		return nil, err
	}
	if sp.ARCardID != nil {
		s.db.Table("ar_cards").Where("id = ?", *sp.ARCardID).Pluck("title", &d.ARCardTitle)
	}
	if t, err := s.store.Template(context.Background(), sp.GroupCode); err == nil && t != nil {
		p := &TemplatePreview{ChildName: t.ChildName, SafetyLevel: t.Safety, SafetyMessage: t.SafetyMessage, Facts: []string{}}
		for _, f := range t.Facts {
			p.Facts = append(p.Facts, f.Text)
		}
		d.Template = p
	}
	return d, nil
}

// ── List ────────────────────────────────────────────────────────────────────

type SpeciesListFilter struct {
	Status  string
	Group   string
	Query   string
	Pending bool
	Page    int
	PerPage int
}

type SpeciesRow struct {
	ID             uuid.UUID  `json:"id"`
	ScientificName string     `json:"scientific_name"`
	Rank           string     `json:"rank"`
	ChildName      string     `json:"child_name"`
	GroupCode      string     `json:"group_code"`
	SafetyLevel    string     `json:"safety_level"`
	NeverSafe      bool       `json:"never_safe"`
	ARCardID       *uuid.UUID `json:"ar_card_id"`
	ARCardTitle    string     `json:"ar_card_title"`
	Status         string     `json:"status"`
	PendingReview  bool       `json:"pending_review"`
	Photos7d       int        `json:"photos_7d"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (s *NatureAdminService) ListSpecies(f SpeciesListFilter) ([]SpeciesRow, int64, error) {
	if f.PerPage < 1 || f.PerPage > 200 {
		f.PerPage = 50
	}
	if f.Page < 1 {
		f.Page = 1
	}
	where := []string{"TRUE"}
	var args []interface{}
	// "in_review" means waiting for an approver, which includes a live species
	// whose new version was submitted.
	switch f.Status {
	case "":
	case models.SpeciesInReview:
		where = append(where, "(sp.status = 'in_review' OR sp.submitted_version_id IS NOT NULL)")
	case models.SpeciesDraft, models.SpeciesLive:
		where = append(where, "sp.status = ?")
		args = append(args, f.Status)
	default:
		return nil, 0, fieldErr("INVALID_FIELDS", "status")
	}
	if f.Pending {
		where = append(where, "sp.submitted_version_id IS NOT NULL")
	}
	if f.Group != "" {
		where = append(where, "sp.group_code = ?")
		args = append(args, f.Group)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, "(sp.scientific_name ILIKE ? OR lv.child_name ILIKE ?)")
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
		args = append(args, like, like)
	}
	base := ` FROM nature_species sp
		LEFT JOIN LATERAL (SELECT child_name FROM nature_species_versions WHERE species_id = sp.id ORDER BY version DESC LIMIT 1) lv ON TRUE
		LEFT JOIN ar_cards c ON c.id = sp.ar_card_id
		WHERE ` + strings.Join(where, " AND ")
	var total int64
	if err := s.db.Raw("SELECT COUNT(*)"+base, args...).Scan(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := []SpeciesRow{}
	q := `SELECT sp.id, sp.scientific_name, sp.rank, COALESCE(lv.child_name, '') AS child_name, sp.group_code, sp.safety_level,
		sp.never_safe, sp.ar_card_id, COALESCE(c.title, '') AS ar_card_title, sp.status,
		(sp.submitted_version_id IS NOT NULL) AS pending_review,
		(SELECT COUNT(*) FROM nature_identifications i WHERE i.species_id = sp.id AND i.created_at > ?) AS photos7d,
		sp.updated_at` + base + ` ORDER BY (sp.submitted_version_id IS NOT NULL) DESC, sp.updated_at DESC LIMIT ? OFFSET ?`
	all := append([]interface{}{s.now().Add(-7 * 24 * time.Hour)}, args...)
	all = append(all, f.PerPage, (f.Page-1)*f.PerPage)
	if err := s.db.Raw(q, all...).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ── Review ──────────────────────────────────────────────────────────────────

// SubmitSpecies sends the latest version to the approvers. A complete version
// is required: a name, a safety message and three facts for each age set.
func (s *NatureAdminService) SubmitSpecies(adminID, id uuid.UUID) (*SpeciesDetail, error) {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var sp models.NatureSpecies
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&sp, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSpeciesNotFound
			}
			return err
		}
		v, err := s.latestVersion(tx, id)
		if err != nil || v == nil {
			return fmt.Errorf("no version: %w", err)
		}
		if sp.CurrentVersionID != nil && *sp.CurrentVersionID == v.ID {
			return fieldErr("NOTHING_TO_SUBMIT")
		}
		if missing := completeness(*v); len(missing) > 0 {
			return fieldErr("INCOMPLETE", missing...)
		}
		upd := map[string]interface{}{"submitted_version_id": v.ID, "submitted_by": adminID, "submitted_at": s.now()}
		if sp.Status == models.SpeciesDraft {
			upd["status"] = models.SpeciesInReview
		}
		if err := tx.Model(&models.NatureSpecies{}).Where("id = ?", id).Updates(upd).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditSpeciesSubmit, AuditEntityNatureSpecies, id.String(), nil, map[string]interface{}{"version": v.Version})
	})
	if err != nil {
		return nil, err
	}
	return s.GetSpecies(id)
}

// ApproveSpecies makes the submitted version the served one. It is refused
// while the submitted version has a clip whose recording is missing or whose
// text changed after it was recorded: a child must never hear words the
// reviewer did not read.
func (s *NatureAdminService) ApproveSpecies(adminID, id uuid.UUID) (*SpeciesDetail, error) {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var sp models.NatureSpecies
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&sp, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSpeciesNotFound
			}
			return err
		}
		if sp.SubmittedVersionID == nil {
			return ErrNotSubmitted
		}
		var v models.NatureSpeciesVersion
		if err := tx.First(&v, "id = ?", *sp.SubmittedVersionID).Error; err != nil {
			return err
		}
		if missing := completeness(v); len(missing) > 0 {
			return fieldErr("INCOMPLETE", missing...)
		}
		if bad := badClips(v); len(bad) > 0 {
			return fieldErr("CLIPS_INVALID", bad...)
		}
		now := s.now()
		if err := tx.Model(&models.NatureSpecies{}).Where("id = ?", id).Updates(map[string]interface{}{
			"status": models.SpeciesLive, "current_version_id": v.ID, "reviewed_by": adminID, "reviewed_at": now,
			"submitted_version_id": nil, "submitted_by": nil, "submitted_at": nil, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditSpeciesApprove, AuditEntityNatureSpecies, id.String(), nil, map[string]interface{}{"version": v.Version})
	})
	if err != nil {
		return nil, err
	}
	return s.GetSpecies(id)
}

// ReturnSpecies sends a submitted version back to the writer. A species that
// was never live goes back to draft; a live one keeps serving its current
// version.
func (s *NatureAdminService) ReturnSpecies(adminID, id uuid.UUID, reason string) (*SpeciesDetail, error) {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var sp models.NatureSpecies
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&sp, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSpeciesNotFound
			}
			return err
		}
		if sp.SubmittedVersionID == nil {
			return ErrNotSubmitted
		}
		upd := map[string]interface{}{"submitted_version_id": nil, "submitted_by": nil, "submitted_at": nil}
		if sp.Status == models.SpeciesInReview {
			upd["status"] = models.SpeciesDraft
		}
		if err := tx.Model(&models.NatureSpecies{}).Where("id = ?", id).Updates(upd).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditSpeciesReturn, AuditEntityNatureSpecies, id.String(), nil, map[string]interface{}{"reason": truncate(reason, 300)})
	})
	if err != nil {
		return nil, err
	}
	return s.GetSpecies(id)
}

// SetLookalikes replaces the look-alike set of a species. A look-alike can
// only make an answer safer, so adding is open to writers; removing one from a
// live species can make it less safe and needs an approver.
func (s *NatureAdminService) SetLookalikes(adminID, id uuid.UUID, ids []uuid.UUID) (*SpeciesDetail, error) {
	sp, err := s.species(s.db, id)
	if err != nil {
		return nil, err
	}
	if len(ids) > 10 {
		return nil, fieldErr("INVALID_FIELDS", "lookalikes")
	}
	want := map[uuid.UUID]bool{}
	for _, o := range ids {
		if o == id {
			return nil, fieldErr("INVALID_FIELDS", "lookalikes")
		}
		want[o] = true
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		for o := range want {
			if _, err := s.species(tx, o); err != nil {
				return fieldErr("INVALID_FIELDS", "lookalikes")
			}
		}
		var have []uuid.UUID
		if err := tx.Raw(`SELECT lookalike_id FROM nature_species_lookalikes WHERE species_id = ?
			UNION SELECT species_id FROM nature_species_lookalikes WHERE lookalike_id = ?`, id, id).Scan(&have).Error; err != nil {
			return err
		}
		removing := false
		for _, h := range have {
			if !want[h] {
				removing = true
			}
		}
		if removing && sp.Status == models.SpeciesLive && !canApprove(s.adminRole(adminID)) {
			return ErrNeedsApprover
		}
		if err := tx.Exec(`DELETE FROM nature_species_lookalikes WHERE species_id = ? OR lookalike_id = ?`, id, id).Error; err != nil {
			return err
		}
		for o := range want {
			if err := tx.Exec(`INSERT INTO nature_species_lookalikes (species_id, lookalike_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, id, o).Error; err != nil {
				return err
			}
		}
		return s.audit.Record(tx, adminID, AuditLookalikes, AuditEntityNatureSpecies, id.String(), have, ids)
	})
	if err != nil {
		return nil, err
	}
	return s.GetSpecies(id)
}

// ── Group templates ─────────────────────────────────────────────────────────

type TemplateView struct {
	GroupCode     string     `json:"group_code"`
	ChildName     string     `json:"child_name"`
	SafetyLevel   string     `json:"safety_level"`
	NeverSafe     bool       `json:"never_safe"`
	SafetyMessage string     `json:"safety_message"`
	SafetyClip    ClipView   `json:"safety_clip"`
	Facts         []ClipView `json:"facts"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type TemplateInput struct {
	ChildName     string      `json:"child_name"`
	SafetyLevel   string      `json:"safety_level"`
	SafetyMessage string      `json:"safety_message"`
	SafetyClip    ClipInput   `json:"safety_clip"`
	Facts         []ClipInput `json:"facts"`
}

func (s *NatureAdminService) ListTemplates() ([]TemplateView, error) {
	var rows []models.NatureGroupTemplate
	if err := s.db.Order("group_code").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]TemplateView, 0, len(rows))
	for _, r := range rows {
		out = append(out, templateView(r))
	}
	return out, nil
}

func templateView(r models.NatureGroupTemplate) TemplateView {
	return TemplateView{GroupCode: r.GroupCode, ChildName: r.ChildName, SafetyLevel: r.SafetyLevel, NeverSafe: r.NeverSafe,
		SafetyMessage: r.SafetyMessage, SafetyClip: viewOf(clipFromJSON(r.SafetyClip)), Facts: viewsOf(clipsFromJSON(r.Facts)), UpdatedAt: r.UpdatedAt}
}

// SaveTemplate edits the answer used for a group with no live species. It is
// live at once, so it is an approver action; the level of a never-safe group
// cannot go below its floor.
func (s *NatureAdminService) SaveTemplate(ctx context.Context, adminID uuid.UUID, group string, in TemplateInput) (*TemplateView, error) {
	var cur models.NatureGroupTemplate
	if err := s.db.First(&cur, "group_code = ?", group).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTemplateNotFound
		}
		return nil, err
	}
	in.ChildName = strings.TrimSpace(in.ChildName)
	in.SafetyMessage = strings.TrimSpace(in.SafetyMessage)
	var bad []string
	if in.ChildName == "" || utf8.RuneCountInString(in.ChildName) > 60 {
		bad = append(bad, "child_name")
	}
	if in.SafetyMessage == "" || utf8.RuneCountInString(in.SafetyMessage) > 200 {
		bad = append(bad, "safety_message")
	}
	if !validLevels[in.SafetyLevel] {
		bad = append(bad, "safety_level")
	}
	if len(in.Facts) > 3 {
		bad = append(bad, "facts")
	}
	for i, f := range in.Facts {
		if utf8.RuneCountInString(strings.TrimSpace(f.Text)) > maxFactChars {
			bad = append(bad, fmt.Sprintf("facts[%d]", i))
		}
	}
	if len(bad) > 0 {
		return nil, fieldErr("INVALID_FIELDS", bad...)
	}
	if floor, ok := groupFloor[group]; ok && nature.SafetyRank(in.SafetyLevel) < nature.SafetyRank(floor) {
		return nil, ErrSafetyTooLow
	}
	prevFacts := clipsFromJSON(cur.Facts)
	safety := carryHash(in.SafetyClip, clipFromJSON(cur.SafetyClip))
	facts := make([]nature.Clip, 0, len(in.Facts))
	var urls []string
	if safety.URL != "" && safety.URL != clipFromJSON(cur.SafetyClip).URL {
		urls = append(urls, safety.URL)
	}
	for i, f := range in.Facts {
		var p nature.Clip
		if i < len(prevFacts) {
			p = prevFacts[i]
		}
		c := carryHash(f, p)
		if c.URL != "" && c.URL != p.URL {
			urls = append(urls, c.URL)
		}
		facts = append(facts, c)
	}
	if err := s.checkAudio(ctx, urls); err != nil {
		return nil, err
	}
	var out models.NatureGroupTemplate
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.NatureGroupTemplate{}).Where("group_code = ?", group).Updates(map[string]interface{}{
			"child_name": in.ChildName, "safety_level": in.SafetyLevel, "safety_message": in.SafetyMessage,
			"safety_clip": jsonOf(safety), "facts": jsonOf(facts), "updated_by": adminID, "updated_at": s.now(),
		}).Error; err != nil {
			return err
		}
		if err := tx.First(&out, "group_code = ?", group).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditTemplateSave, AuditEntityNatureTemplate, group, templateView(cur), templateView(out))
	})
	if err != nil {
		return nil, err
	}
	v := templateView(out)
	return &v, nil
}

// ── Writing queue ───────────────────────────────────────────────────────────

type QueueRow struct {
	Provider  string    `json:"provider"`
	TaxonKey  string    `json:"taxon_key"`
	TaxonName string    `json:"taxon_name"`
	GroupCode string    `json:"group_code"`
	NeverSafe bool      `json:"never_safe"`
	Count     int       `json:"count"`
	LastSeen  time.Time `json:"last_seen_at"`
}

// Queue lists taxa that were answered with a template, danger groups first and
// then by how often children asked, leaving out taxa that already have a
// species entry.
func (s *NatureAdminService) Queue(limit int) ([]QueueRow, error) {
	if limit < 1 || limit > 200 {
		limit = 100
	}
	rows := []QueueRow{}
	err := s.db.Raw(`
		SELECT q.provider, q.taxon_key, q.taxon_name, q.group_code, q.never_safe, q.count, q.last_seen_at
		FROM nature_template_counts q
		WHERE NOT EXISTS (
			SELECT 1 FROM nature_species sp
			WHERE (q.taxon_key LIKE 'gbif:%' AND sp.gbif_key::text = substr(q.taxon_key, 6))
			   OR lower(sp.scientific_name) = lower(q.taxon_name))
		ORDER BY q.never_safe DESC, q.count DESC, q.last_seen_at DESC LIMIT ?`, limit).Scan(&rows).Error
	return rows, err
}

// Curate creates a draft species from a queue row, starting from the group's
// template safety so the draft is never weaker than what children get today.
// Repeating it returns the draft that already exists.
func (s *NatureAdminService) Curate(adminID uuid.UUID, provider, taxonKey string) (*SpeciesDetail, error) {
	var row QueueRow
	if err := s.db.Raw(`SELECT provider, taxon_key, taxon_name, group_code, never_safe, count, last_seen_at
		FROM nature_template_counts WHERE provider = ? AND taxon_key = ?`, provider, taxonKey).Scan(&row).Error; err != nil {
		return nil, err
	}
	if row.TaxonKey == "" {
		return nil, ErrQueueRowNotFound
	}
	var existing []uuid.UUID
	if strings.HasPrefix(row.TaxonKey, "gbif:") {
		if k, err := strconv.ParseInt(strings.TrimPrefix(row.TaxonKey, "gbif:"), 10, 64); err == nil {
			s.db.Model(&models.NatureSpecies{}).Where("gbif_key = ?", k).Pluck("id", &existing)
		}
	}
	if len(existing) == 0 && row.TaxonName != "" {
		s.db.Model(&models.NatureSpecies{}).Where("lower(scientific_name) = lower(?) AND rank = 'species'", row.TaxonName).Pluck("id", &existing)
	}
	if len(existing) > 0 {
		return s.GetSpecies(existing[0])
	}
	group := row.GroupCode
	if !validGroups[group] {
		group = "other"
	}
	level := models.SafetyCare
	var tl string
	if err := s.db.Model(&models.NatureGroupTemplate{}).Where("group_code = ?", group).Pluck("safety_level", &tl).Error; err == nil && validLevels[tl] {
		level = tl
	}
	var gbif *int64
	if strings.HasPrefix(row.TaxonKey, "gbif:") {
		if k, err := strconv.ParseInt(strings.TrimPrefix(row.TaxonKey, "gbif:"), 10, 64); err == nil {
			gbif = &k
		}
	}
	name := row.TaxonName
	if name == "" {
		return nil, fieldErr("INVALID_FIELDS", "scientific_name")
	}
	return s.CreateSpecies(adminID, SpeciesSaveInput{ScientificName: name, Rank: "species", GroupCode: group,
		GbifKey: gbif, SafetyLevel: level, NeverSafe: row.NeverSafe})
}

// SetAudioChecker replaces the recording checker (tests use a fake).
func (s *NatureAdminService) SetAudioChecker(a AudioChecker) { s.audio = a }

// SetProviders replaces the provider set an evaluation run uses (tests).
func (s *NatureAdminService) SetProviders(f func() map[string]nature.Provider) { s.providers = f }

// SetImageFetcher replaces the evaluation photo downloader (tests).
func (s *NatureAdminService) SetImageFetcher(f func(ctx context.Context, url string) (nature.Image, error)) {
	s.fetchImage = f
}
