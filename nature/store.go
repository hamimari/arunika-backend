package nature

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// DBStore reads the library, content, settings and calibration from Postgres.
// It implements Library and ContentStore.
type DBStore struct{ DB *gorm.DB }

var (
	_ Library      = (*DBStore)(nil)
	_ ContentStore = (*DBStore)(nil)
)

type speciesRow struct {
	ID             uuid.UUID
	ScientificName string
	Rank           string
	ParentID       *uuid.UUID
	GroupCode      string
	SafetyLevel    string
	NeverSafe      bool
	Status         string
	ARCardID       *uuid.UUID
}

func (r speciesRow) ref() SpeciesRef {
	return SpeciesRef{
		ID: r.ID, ScientificName: r.ScientificName, Rank: r.Rank, ParentID: r.ParentID,
		Group: r.GroupCode, Safety: r.SafetyLevel, NeverSafe: r.NeverSafe,
		Live: r.Status == "live", ARCardID: r.ARCardID,
	}
}

const speciesCols = "id, scientific_name, rank, parent_id, group_code, safety_level, never_safe, status, ar_card_id"

func (s *DBStore) one(ctx context.Context, where string, args ...interface{}) (*SpeciesRef, error) {
	var rows []speciesRow
	err := s.DB.WithContext(ctx).Raw("SELECT "+speciesCols+" FROM nature_species WHERE "+where+" LIMIT 1", args...).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	ref := rows[0].ref()
	return &ref, nil
}

func (s *DBStore) ByID(ctx context.Context, id uuid.UUID) (*SpeciesRef, error) {
	return s.one(ctx, "id = ?", id)
}

// ByGBIF prefers a live entry when several share a key.
func (s *DBStore) ByGBIF(ctx context.Context, key int64) (*SpeciesRef, error) {
	return s.one(ctx, "gbif_key = ? ORDER BY (status = 'live') DESC, created_at", key)
}

func (s *DBStore) ByName(ctx context.Context, scientific, rank string) (*SpeciesRef, error) {
	return s.one(ctx, "lower(scientific_name) = lower(?) AND rank = ?", scientific, rank)
}

func (s *DBStore) Lookalikes(ctx context.Context, id uuid.UUID) ([]SpeciesRef, error) {
	var rows []speciesRow
	err := s.DB.WithContext(ctx).Raw(`
		SELECT sp.id, sp.scientific_name, sp.rank, sp.parent_id, sp.group_code, sp.safety_level,
		       sp.never_safe, sp.status, sp.ar_card_id
		FROM nature_species_lookalikes l JOIN nature_species sp ON sp.id = l.lookalike_id
		WHERE l.species_id = ?
		UNION
		SELECT sp.id, sp.scientific_name, sp.rank, sp.parent_id, sp.group_code, sp.safety_level,
		       sp.never_safe, sp.status, sp.ar_card_id
		FROM nature_species_lookalikes l JOIN nature_species sp ON sp.id = l.species_id
		WHERE l.lookalike_id = ?`, id, id).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]SpeciesRef, len(rows))
	for i, r := range rows {
		out[i] = r.ref()
	}
	return out, nil
}

type versionRow struct {
	ChildName     string
	NameClip      []byte
	SafetyMessage string
	SafetyClip    []byte
	FirstAidNote  string
	TalkPrompt    string
	FactsYoung    []byte
	FactsOlder    []byte
}

func clipOf(raw []byte) Clip {
	var c Clip
	_ = json.Unmarshal(raw, &c)
	return c
}

func clipsOf(raw []byte) []Clip {
	var c []Clip
	_ = json.Unmarshal(raw, &c)
	return c
}

// CurrentVersion returns the current version of a live species only.
func (s *DBStore) CurrentVersion(ctx context.Context, id uuid.UUID) (*Version, error) {
	var rows []versionRow
	err := s.DB.WithContext(ctx).Raw(`
		SELECT v.child_name, v.name_clip, v.safety_message, v.safety_clip, v.first_aid_note,
		       v.talk_prompt, v.facts_young, v.facts_older
		FROM nature_species sp JOIN nature_species_versions v ON v.id = sp.current_version_id
		WHERE sp.id = ? AND sp.status = 'live'`, id).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	r := rows[0]
	return &Version{
		ChildName: r.ChildName, NameClip: clipOf(r.NameClip),
		SafetyMessage: r.SafetyMessage, SafetyClip: clipOf(r.SafetyClip),
		FirstAidNote: r.FirstAidNote, TalkPrompt: r.TalkPrompt,
		FactsYoung: clipsOf(r.FactsYoung), FactsOlder: clipsOf(r.FactsOlder),
	}, nil
}

func (s *DBStore) Template(ctx context.Context, group string) (*GroupTemplate, error) {
	var rows []struct {
		GroupCode, ChildName, SafetyLevel, SafetyMessage string
		NeverSafe                                        bool
		SafetyClip, Facts                                []byte
	}
	err := s.DB.WithContext(ctx).Raw(`
		SELECT group_code, child_name, safety_level, never_safe, safety_message, safety_clip, facts
		FROM nature_group_templates WHERE group_code = ?`, group).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	r := rows[0]
	return &GroupTemplate{
		Group: r.GroupCode, ChildName: r.ChildName, Safety: r.SafetyLevel, NeverSafe: r.NeverSafe,
		SafetyMessage: r.SafetyMessage, SafetyClip: clipOf(r.SafetyClip), Facts: clipsOf(r.Facts),
	}, nil
}

// LoadSettings reads nature_settings over DefaultSettings. An unreadable value
// keeps its default rather than failing the request.
func (s *DBStore) LoadSettings(ctx context.Context) (Settings, error) {
	set := DefaultSettings()
	var rows []struct {
		Key   string
		Value []byte
	}
	if err := s.DB.WithContext(ctx).Raw("SELECT key, value FROM nature_settings").Scan(&rows).Error; err != nil {
		return set, err
	}
	for _, r := range rows {
		switch r.Key {
		case "enabled":
			_ = json.Unmarshal(r.Value, &set.Enabled)
		case "routes":
			var v Routes
			if json.Unmarshal(r.Value, &v) == nil && len(v) > 0 {
				set.Routes = v
			}
		case "thresholds":
			var v map[string]Thresholds
			if json.Unmarshal(r.Value, &v) == nil && len(v) > 0 {
				set.Thresholds = v
			}
		case "daily_limit":
			_ = json.Unmarshal(r.Value, &set.DailyLimit)
		case "device_cap":
			_ = json.Unmarshal(r.Value, &set.DeviceCap)
		case "plantnet_plan":
			_ = json.Unmarshal(r.Value, &set.PlantNetPlan)
		case "plantnet_guard":
			_ = json.Unmarshal(r.Value, &set.PlantNetGuard)
		case "level_thresholds":
			var v []int
			if json.Unmarshal(r.Value, &v) == nil && len(v) > 0 {
				set.LevelThresholds = v
			}
		case "require_server_face_check":
			_ = json.Unmarshal(r.Value, &set.RequireServerFaceCheck)
		case "prices":
			var v map[string]float64
			if json.Unmarshal(r.Value, &v) == nil {
				set.Prices = v
			}
		case "cost_alert_eur":
			_ = json.Unmarshal(r.Value, &set.CostAlertEUR)
		}
	}
	return set, nil
}

// LoadCalibrations returns a lookup of the fitted curve per provider (the
// group-wide '*' row). Providers without a row use the identity curve.
func (s *DBStore) LoadCalibrations(ctx context.Context) (func(provider string) Curve, error) {
	var rows []struct {
		Provider string
		Curve    []byte
	}
	err := s.DB.WithContext(ctx).Raw("SELECT provider, curve FROM provider_calibrations WHERE group_code = '*'").Scan(&rows).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	curves := map[string]Curve{}
	for _, r := range rows {
		if c, perr := ParseCurve(r.Curve); perr == nil {
			curves[r.Provider] = c
		}
	}
	return func(p string) Curve { return curves[p] }, nil
}
