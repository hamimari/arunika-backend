package services

import (
	"encoding/json"
	"errors"
	"time"

	"arunika_backend/models"
	"arunika_backend/petualangan"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PpPackID names the one component pack.
const PpPackID = "komponen"

// PpManifest is manifest.json of a component pack (design.md D-PACK).
type PpManifest struct {
	Pack        string                `json:"pack"`
	Version     int                   `json:"version"`
	PublishedAt time.Time             `json:"published_at"`
	Components  []PpManifestComponent `json:"components"`
	Bases       []PpManifestBase      `json:"bases"`
	Templates   []PpManifestTemplate  `json:"templates"`
}

type PpManifestComponent struct {
	models.PpComponentFields
	Svg    string `json:"svg"`
	Sha256 string `json:"sha256"`
}

type PpManifestBase struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Svg    string `json:"svg"`
	Sha256 string `json:"sha256"`
}

type PpManifestTemplate struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Layers  []string        `json:"layers"`
	Premium bool            `json:"premium"`
	Doc     json.RawMessage `json:"doc"`
}

func componentMeta(f models.PpComponentFields) petualangan.ComponentMeta {
	return petualangan.ComponentMeta{
		Layer: f.Layer, W: f.W, H: f.H, IsPath: f.IsPath, Unsafe: f.Unsafe,
		Blocking: f.Blocking, Rotatable: f.Rotatable, LinksLayer: f.LinksLayer,
	}
}

func (m *PpManifest) meta() petualangan.PackMeta {
	out := petualangan.PackMeta{}
	for _, c := range m.Components {
		out[c.ID] = componentMeta(c.PpComponentFields)
	}
	return out
}

// latestPack returns the newest published pack and its manifest, or nils.
func latestPack(tx *gorm.DB) (*models.PpPack, *PpManifest, error) {
	var pack models.PpPack
	err := tx.Order("version DESC").First(&pack).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var m PpManifest
	if err := json.Unmarshal(pack.Manifest, &m); err != nil {
		return nil, nil, err
	}
	return &pack, &m, nil
}

// tableMeta is the library as the component table has it, hidden ones included.
func tableMeta(tx *gorm.DB) (petualangan.PackMeta, error) {
	var rows []models.PpComponent
	if err := tx.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := petualangan.PackMeta{}
	for _, c := range rows {
		out[c.ID] = componentMeta(c.Fields())
	}
	return out, nil
}

// currentLibrary is what maps and hunts are checked against: the published
// pack, or the component table before the first publish.
func currentLibrary(tx *gorm.DB) (petualangan.PackMeta, int, *PpManifest, error) {
	pack, manifest, err := latestPack(tx)
	if err != nil {
		return nil, 0, nil, err
	}
	if manifest != nil {
		return manifest.meta(), pack.Version, manifest, nil
	}
	meta, err := tableMeta(tx)
	return meta, 0, nil, err
}

type PpPackInfo struct {
	Version     int       `json:"version"`
	URL         string    `json:"url"`
	Sha256      string    `json:"sha256"`
	SizeBytes   int       `json:"size_bytes"`
	PublishedAt time.Time `json:"published_at"`
}

// LatestPack returns nil before the first publish.
func (s *PpService) LatestPack() (*PpPackInfo, error) {
	pack, _, err := latestPack(s.db)
	if err != nil || pack == nil {
		return nil, err
	}
	return &PpPackInfo{
		Version: pack.Version, URL: s.Public.URL(pack.ZipKey), Sha256: pack.Sha256,
		SizeBytes: pack.SizeBytes, PublishedAt: pack.PublishedAt.UTC(),
	}, nil
}

type PpTemplateInfo struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Layers      models.TextArray `json:"layers"`
	Premium     bool             `json:"premium"`
	Locked      bool             `json:"locked"`
	AgeMin      *int             `json:"age_min"`
	AgeMax      *int             `json:"age_max"`
}

func (s *PpService) Templates(userID uuid.UUID) ([]PpTemplateInfo, error) {
	premium, err := s.isPremium(userID)
	if err != nil {
		return nil, err
	}
	var rows []models.PpTemplate
	if err := s.db.Where("status = ?", models.PpStatusLive).Order("sort, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]PpTemplateInfo, 0, len(rows))
	for _, t := range rows {
		out = append(out, PpTemplateInfo{
			ID: t.ID, Name: t.Name, Description: t.Description, Layers: t.Layers,
			Premium: t.Premium, Locked: t.Premium && !premium, AgeMin: t.AgeMin, AgeMax: t.AgeMax,
		})
	}
	return out, nil
}

type PpIdeaInfo struct {
	ID      uuid.UUID    `json:"id"`
	Name    string       `json:"name"`
	Steps   models.JSONB `json:"steps"`
	AgeMin  int          `json:"age_min"`
	AgeMax  int          `json:"age_max"`
	Premium bool         `json:"premium"`
	Locked  bool         `json:"locked"`
}

func (s *PpService) Ideas(userID uuid.UUID) ([]PpIdeaInfo, error) {
	premium, err := s.isPremium(userID)
	if err != nil {
		return nil, err
	}
	var rows []models.PpHuntIdea
	if err := s.db.Where("status = ?", models.PpStatusLive).Order("premium, name, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]PpIdeaInfo, 0, len(rows))
	for _, i := range rows {
		out = append(out, PpIdeaInfo{
			ID: i.ID, Name: i.Name, Steps: i.Steps, AgeMin: i.AgeMin, AgeMax: i.AgeMax,
			Premium: i.Premium, Locked: i.Premium && !premium,
		})
	}
	return out, nil
}

type PpRiddleInfo struct {
	ID          uuid.UUID `json:"id"`
	ComponentID string    `json:"component_id"`
	Text        string    `json:"text"`
	AgeMin      int       `json:"age_min"`
	AgeMax      int       `json:"age_max"`
	AudioURL    *string   `json:"audio_url"`
}

// riddleAudio maps each riddle's voice asset to its public URL.
func (c *ppCore) riddleAudio(tx *gorm.DB, riddles []models.PpRiddle) (map[uuid.UUID]string, error) {
	var ids []uuid.UUID
	for _, r := range riddles {
		if r.VoiceAssetID != nil {
			ids = append(ids, *r.VoiceAssetID)
		}
	}
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out, nil
	}
	assets, err := c.Assets.Find(tx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range riddles {
		if r.VoiceAssetID == nil {
			continue
		}
		if a, ok := assets[*r.VoiceAssetID]; ok {
			out[r.ID] = a.URL
		}
	}
	return out, nil
}

// Riddles returns up to three live riddles of a component, optionally for one age.
func (s *PpService) Riddles(componentID string, age *int) ([]PpRiddleInfo, error) {
	q := s.db.Where("component_id = ? AND status = ?", componentID, models.PpStatusLive)
	if age != nil {
		q = q.Where("age_min <= ? AND age_max >= ?", *age, *age)
	}
	var rows []models.PpRiddle
	if err := q.Order("id").Limit(3).Find(&rows).Error; err != nil {
		return nil, err
	}
	audio, err := s.riddleAudio(s.db, rows)
	if err != nil {
		return nil, err
	}
	out := make([]PpRiddleInfo, 0, len(rows))
	for _, r := range rows {
		info := PpRiddleInfo{ID: r.ID, ComponentID: r.ComponentID, Text: r.Text, AgeMin: r.AgeMin, AgeMax: r.AgeMax}
		if url, ok := audio[r.ID]; ok {
			info.AudioURL = &url
		}
		out = append(out, info)
	}
	return out, nil
}
