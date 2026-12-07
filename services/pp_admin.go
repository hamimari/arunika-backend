package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"arunika_backend/models"
	"arunika_backend/petualangan"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Audit actions of the Peta Petualangan back office.
const (
	AuditPpCreate     = "pp.create"
	AuditPpUpdate     = "pp.update"
	AuditPpHoldView   = "pp.hold.view"
	AuditPpHoldDecide = "pp.hold.decide"
)

const ppUsageCacheTTL = 10 * time.Minute

var (
	ppGroups = map[string]string{ // group -> default app tab
		"hiasan": "stiker", "alam": "gambar", "bangunan": "gambar", "bermain": "gambar", "jalur": "jalur",
		"perabot": "perabot", "mainan": "mainan", "ruang": "ruangan", "penanda": "penanda",
	}
	ppTabs            = []string{"stiker", "gambar", "jalur", "penanda", "perabot", "mainan", "ruangan"}
	ppComponentLayers = []string{petualangan.LayerDalam, petualangan.LayerLuar, "keduanya"}
	ppStatuses        = []string{models.PpStatusDraft, models.PpStatusLive, models.PpStatusHidden}
	ppFeatureRoles    = []string{models.AdminFeatureRoleContent, models.AdminFeatureRoleModerator}
)

// PpAdminService serves /admin/pp.
type PpAdminService struct {
	ppCore

	usageMu    sync.Mutex
	usage      map[string]int
	usageUntil time.Time
}

func NewPpAdminService(d PpDeps) *PpAdminService { return &PpAdminService{ppCore: newPpCore(d)} }

// SetClock replaces the clock in tests.
func (s *PpAdminService) SetClock(now func() time.Time) { s.now = now }

// ── Components and bases ─────────────────────────────────────────────────────

type PpAdminComponent struct {
	models.PpComponent
	SvgURL           *string `json:"svg_url"`
	UsedInMaps       int     `json:"used_in_maps"`
	InPack           *int    `json:"in_pack"`
	ChangedSincePack bool    `json:"changed_since_pack"`
}

type PpSvg struct {
	URL    string `json:"svg_url"`
	Bytes  int    `json:"svg_bytes"`
	Sha256 string `json:"svg_sha256"`
}

func (s *PpAdminService) svgURL(key *string) *string {
	if key == nil {
		return nil
	}
	url := s.Public.URL(*key)
	return &url
}

// componentIDs lists the components a document places.
func componentIDs(doc *petualangan.MapDoc) map[string]bool {
	out := map[string]bool{}
	for _, l := range doc.Layers {
		for _, it := range l.Items {
			out[it.C] = true
		}
		for _, p := range l.Paths {
			out[p.C] = true
		}
	}
	return out
}

// usedInMaps counts, per component, the live maps that place it.
func usedInMaps(tx *gorm.DB) (map[string]int, error) {
	var rows []models.PpMap
	out := map[string]int{}
	err := tx.Select("id", "doc").Where("deleted_at IS NULL").FindInBatches(&rows, 200, func(*gorm.DB, int) error {
		for _, m := range rows {
			doc, err := mapDocOf(&m)
			if err != nil {
				return err
			}
			for id := range componentIDs(doc) {
				out[id]++
			}
		}
		return nil
	}).Error
	return out, err
}

func (s *PpAdminService) cachedUsage() (map[string]int, error) {
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	if s.usage != nil && s.now().Before(s.usageUntil) {
		return s.usage, nil
	}
	usage, err := usedInMaps(s.db)
	if err != nil {
		return nil, err
	}
	s.usage, s.usageUntil = usage, s.now().Add(ppUsageCacheTTL)
	return usage, nil
}

func (s *PpAdminService) componentViews(rows []models.PpComponent) ([]PpAdminComponent, error) {
	usage, err := s.cachedUsage()
	if err != nil {
		return nil, err
	}
	pack, manifest, err := latestPack(s.db)
	if err != nil {
		return nil, err
	}
	packed := map[string]PpManifestComponent{}
	if manifest != nil {
		for _, c := range manifest.Components {
			packed[c.ID] = c
		}
	}
	out := make([]PpAdminComponent, 0, len(rows))
	for _, c := range rows {
		view := PpAdminComponent{PpComponent: c, SvgURL: s.svgURL(c.SvgKey), UsedInMaps: usage[c.ID]}
		if p, ok := packed[c.ID]; ok {
			version := pack.Version
			view.InPack = &version
			view.ChangedSincePack = p.PpComponentFields != c.Fields() || c.SvgSha256 == nil || *c.SvgSha256 != p.Sha256
		}
		out = append(out, view)
	}
	return out, nil
}

func (s *PpAdminService) Components(grp string) ([]PpAdminComponent, error) {
	q := s.db.Order("sort, id")
	if grp != "" {
		q = q.Where("grp = ?", grp)
	}
	var rows []models.PpComponent
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return s.componentViews(rows)
}

func (s *PpAdminService) component(tx *gorm.DB, id string) (*models.PpComponent, error) {
	var c models.PpComponent
	err := tx.Where("id = ?", id).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ppNotFound("COMPONENT_NOT_FOUND")
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *PpAdminService) Component(id string) (*PpAdminComponent, error) {
	c, err := s.component(s.db, id)
	if err != nil {
		return nil, err
	}
	views, err := s.componentViews([]models.PpComponent{*c})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

func checkComponent(f *models.PpComponentFields) error {
	if f.AppTab == "" {
		f.AppTab = ppGroups[f.Grp]
	}
	switch {
	case !petualangan.ValidText(f.Name, 40):
		return ppInvalid("name", "invalid")
	case ppGroups[f.Grp] == "":
		return ppInvalid("grp", "invalid")
	case !slices.Contains(ppTabs, f.AppTab):
		return ppInvalid("app_tab", "invalid")
	case !slices.Contains(ppComponentLayers, f.Layer):
		return ppInvalid("layer", "invalid")
	case f.W < 1 || f.W > 4:
		return ppInvalid("w", "out_of_range")
	case f.H < 1 || f.H > 4:
		return ppInvalid("h", "out_of_range")
	case f.IsPath && (f.W != 1 || f.H != 1):
		return ppInvalid("is_path", "path_must_be_1x1")
	case f.Sort < 0 || f.Sort > 32767:
		return ppInvalid("sort", "out_of_range")
	}
	return nil
}

// idTaken: components and bases share the svg/ namespace inside a pack.
func idTaken(tx *gorm.DB, id string) (bool, error) {
	var n int64
	err := tx.Raw("SELECT (SELECT count(*) FROM pp_components WHERE id = ?) + (SELECT count(*) FROM pp_bases WHERE id = ?)",
		id, id).Scan(&n).Error
	return n > 0, err
}

func (s *PpAdminService) CreateComponent(adminID uuid.UUID, f models.PpComponentFields) (*PpAdminComponent, error) {
	if !petualangan.ValidComponentID(f.ID) {
		return nil, ppInvalid("id", "invalid")
	}
	if err := checkComponent(&f); err != nil {
		return nil, err
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		taken, err := idTaken(tx, f.ID)
		if err != nil {
			return err
		}
		if taken {
			return ppConflict("COMPONENT_EXISTS")
		}
		row := models.PpComponent{PpComponentFields: f, UpdatedBy: &adminID}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		return s.Audit.Record(tx, adminID, AuditPpCreate, "pp_component", f.ID, nil, f)
	})
	if err != nil {
		return nil, err
	}
	return s.Component(f.ID)
}

func (s *PpAdminService) UpdateComponent(adminID uuid.UUID, id string, f models.PpComponentFields) (*PpAdminComponent, error) {
	f.ID = id
	if err := checkComponent(&f); err != nil {
		return nil, err
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		c, err := s.component(tx, id)
		if err != nil {
			return err
		}
		before := c.Fields()
		c.PpComponentFields, c.UpdatedBy = f, &adminID
		if err := tx.Save(c).Error; err != nil {
			return err
		}
		return s.Audit.Record(tx, adminID, AuditPpUpdate, "pp_component", id, before, f)
	})
	if err != nil {
		return nil, err
	}
	return s.Component(id)
}

// storeSVG checks artwork against the allow-list and stores it by content.
func (s *PpAdminService) storeSVG(ctx context.Context, data []byte, maxBytes int) (*PpSvg, string, error) {
	if err := petualangan.CheckSVG(data, maxBytes); err != nil {
		var se *petualangan.SVGError
		if !errors.As(err, &se) {
			return nil, "", err
		}
		return nil, "", ppFail(http.StatusUnprocessableEntity, "SVG_INVALID", "the SVG is not allowed", "reason", se.Reason)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	key := "pp/svg/" + hash + ".svg"
	if err := s.Public.Put(ctx, key, "image/svg+xml", data); err != nil {
		return nil, "", err
	}
	return &PpSvg{URL: s.Public.URL(key), Bytes: len(data), Sha256: hash}, key, nil
}

func (s *PpAdminService) ComponentSVG(ctx context.Context, adminID uuid.UUID, id string, data []byte) (*PpSvg, error) {
	if _, err := s.component(s.db, id); err != nil {
		return nil, err
	}
	svg, key, err := s.storeSVG(ctx, data, petualangan.MaxComponentSVGBytes)
	if err != nil {
		return nil, err
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		err := tx.Model(&models.PpComponent{}).Where("id = ?", id).Updates(map[string]interface{}{
			"svg_key": key, "svg_sha256": svg.Sha256, "svg_bytes": svg.Bytes, "updated_by": adminID, "updated_at": s.now(),
		}).Error
		if err != nil {
			return err
		}
		return s.Audit.Record(tx, adminID, AuditUpload, "pp_component", id, nil, map[string]string{"sha256": svg.Sha256})
	})
	return svg, err
}

// UnsafeImpact counts the playable hunts with a pin next to this component.
func (s *PpAdminService) UnsafeImpact(componentID string) (hunts, maps int, err error) {
	c, err := s.component(s.db, componentID)
	if err != nil {
		return 0, 0, err
	}
	return unsafeImpact(s.db, componentID, componentMeta(c.Fields()))
}

// nearComponent reports whether a pin is within one cell of any placement.
func nearComponent(doc *petualangan.MapDoc, componentID string, meta petualangan.ComponentMeta, clue models.PpClue) bool {
	layer := doc.Layer(clue.Layer)
	if layer == nil {
		return false
	}
	for _, it := range layer.Items {
		if it.C == componentID && petualangan.Footprint(it, meta).Distance(clue.X, clue.Y) <= 1 {
			return true
		}
	}
	for _, p := range layer.Paths {
		if p.C != componentID {
			continue
		}
		for _, cell := range petualangan.PathCells(p.Pts) {
			if petualangan.Chebyshev(cell, petualangan.Point{clue.X, clue.Y}) <= 1 {
				return true
			}
		}
	}
	return false
}

func playableHunts(tx *gorm.DB) ([]models.PpHunt, error) {
	var hunts []models.PpHunt
	err := tx.Where("status IN ?", []string{models.PpHuntReady, models.PpHuntNeedsReview}).Order("map_id, id").Find(&hunts).Error
	return hunts, err
}

func unsafeImpact(tx *gorm.DB, componentID string, meta petualangan.ComponentMeta) (int, int, error) {
	hunts, err := playableHunts(tx)
	if err != nil {
		return 0, 0, err
	}
	docs := map[uuid.UUID]*petualangan.MapDoc{}
	hit, hitMaps := 0, map[uuid.UUID]bool{}
	for _, h := range hunts {
		doc, ok := docs[h.MapID]
		if !ok {
			var m models.PpMap
			if err := tx.Where("id = ?", h.MapID).First(&m).Error; err != nil {
				return 0, 0, err
			}
			if doc, err = mapDocOf(&m); err != nil {
				return 0, 0, err
			}
			docs[h.MapID] = doc
		}
		clues, err := huntClues(tx, h.ID)
		if err != nil {
			return 0, 0, err
		}
		for _, c := range clues {
			if nearComponent(doc, componentID, meta, c) {
				hit++
				hitMaps[h.MapID] = true
				break
			}
		}
	}
	return hit, len(hitMaps), nil
}

type PpAdminBase struct {
	models.PpBase
	SvgURL *string `json:"svg_url"`
}

func (s *PpAdminService) Bases() ([]PpAdminBase, error) {
	var rows []models.PpBase
	if err := s.db.Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]PpAdminBase, 0, len(rows))
	for _, b := range rows {
		out = append(out, PpAdminBase{PpBase: b, SvgURL: s.svgURL(b.SvgKey)})
	}
	return out, nil
}

func (s *PpAdminService) CreateBase(adminID uuid.UUID, id, name, kind string) (*PpAdminBase, error) {
	switch {
	case !petualangan.ValidComponentID(id):
		return nil, ppInvalid("id", "invalid")
	case !petualangan.ValidText(name, 40):
		return nil, ppInvalid("name", "invalid")
	case kind != "inside" && kind != "outside":
		return nil, ppInvalid("kind", "invalid")
	}
	base := models.PpBase{ID: id, Name: name, Kind: kind, UpdatedBy: &adminID, UpdatedAt: s.now()}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		taken, err := idTaken(tx, id)
		if err != nil {
			return err
		}
		if taken {
			return ppConflict("COMPONENT_EXISTS")
		}
		if err := tx.Create(&base).Error; err != nil {
			return err
		}
		return s.Audit.Record(tx, adminID, AuditPpCreate, "pp_base", id, nil, base)
	})
	if err != nil {
		return nil, err
	}
	return &PpAdminBase{PpBase: base}, nil
}

func (s *PpAdminService) BaseSVG(ctx context.Context, adminID uuid.UUID, id string, data []byte) (*PpSvg, error) {
	var n int64
	if err := s.db.Model(&models.PpBase{}).Where("id = ?", id).Count(&n).Error; err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ppNotFound("COMPONENT_NOT_FOUND")
	}
	svg, key, err := s.storeSVG(ctx, data, petualangan.MaxBaseSVGBytes)
	if err != nil {
		return nil, err
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		err := tx.Model(&models.PpBase{}).Where("id = ?", id).Updates(map[string]interface{}{
			"svg_key": key, "svg_sha256": svg.Sha256, "svg_bytes": svg.Bytes, "updated_by": adminID, "updated_at": s.now(),
		}).Error
		if err != nil {
			return err
		}
		return s.Audit.Record(tx, adminID, AuditUpload, "pp_base", id, nil, map[string]string{"sha256": svg.Sha256})
	})
	return svg, err
}

// ── Riddles, templates, ideas ────────────────────────────────────────────────

type PpAdminRiddle struct {
	models.PpRiddle
	ComponentName string  `json:"component_name"`
	VoiceURL      *string `json:"voice_url"`
	UsedInHunts   int     `json:"used_in_hunts"`
}

type PpRiddleFilter struct {
	ComponentID string
	Status      string
	Age         *int
}

func (s *PpAdminService) riddleViews(rows []models.PpRiddle) ([]PpAdminRiddle, error) {
	audio, err := s.riddleAudio(s.db, rows)
	if err != nil {
		return nil, err
	}
	var components []models.PpComponent
	if err := s.db.Find(&components).Error; err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, c := range components {
		names[c.ID] = c.Name
	}
	out := make([]PpAdminRiddle, 0, len(rows))
	for _, r := range rows {
		var used int64
		if err := s.db.Model(&models.PpClue{}).Where("riddle_id = ?", r.ID).Distinct("hunt_id").Count(&used).Error; err != nil {
			return nil, err
		}
		view := PpAdminRiddle{PpRiddle: r, ComponentName: names[r.ComponentID], UsedInHunts: int(used)}
		if url, ok := audio[r.ID]; ok {
			view.VoiceURL = &url
		}
		out = append(out, view)
	}
	return out, nil
}

func (s *PpAdminService) Riddles(f PpRiddleFilter, page, size int) ([]PpAdminRiddle, int64, error) {
	q := s.db.Model(&models.PpRiddle{})
	if f.ComponentID != "" {
		q = q.Where("component_id = ?", f.ComponentID)
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Age != nil {
		q = q.Where("age_min <= ? AND age_max >= ?", *f.Age, *f.Age)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []models.PpRiddle
	if err := q.Order("component_id, id").Limit(size).Offset((page - 1) * size).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	views, err := s.riddleViews(rows)
	return views, total, err
}

type PpRiddleInput struct {
	ComponentID  string
	Text         string
	AgeMin       int
	AgeMax       int
	VoiceAssetID *uuid.UUID
	Status       string
}

func ageRange(min, max int) error {
	if min < 2 || min > 12 {
		return ppInvalid("age_min", "out_of_range")
	}
	if max < min || max > 12 {
		return ppInvalid("age_max", "out_of_range")
	}
	return nil
}

func (s *PpAdminService) checkRiddle(tx *gorm.DB, in PpRiddleInput) error {
	if _, err := s.component(tx, in.ComponentID); err != nil {
		return ppInvalid("component_id", "unknown")
	}
	if n := len([]rune(in.Text)); n < 5 || !petualangan.ValidText(in.Text, 200) {
		return ppInvalid("text", "invalid")
	}
	if err := ageRange(in.AgeMin, in.AgeMax); err != nil {
		return err
	}
	if !slices.Contains(ppStatuses, in.Status) {
		return ppInvalid("status", "invalid")
	}
	if reasons := petualangan.Filter(in.Text); len(reasons) > 0 {
		return ppFail(http.StatusUnprocessableEntity, "RIDDLE_TEXT_FLAGGED", "the riddle was flagged", "reasons", reasons)
	}
	if in.VoiceAssetID != nil {
		var n int64
		err := tx.Model(&models.ContentAsset{}).Where("id = ? AND kind = ?", *in.VoiceAssetID, models.AssetKindAudio).Count(&n).Error
		if err != nil {
			return err
		}
		if n == 0 {
			return ppInvalid("voice_asset_id", "not_an_audio_asset")
		}
	} else if in.Status == models.PpStatusLive {
		return ppFail(http.StatusUnprocessableEntity, "VOICE_REQUIRED", "a live riddle needs a recording")
	}
	return nil
}

// SaveRiddle creates (id nil) or replaces a riddle.
func (s *PpAdminService) SaveRiddle(adminID uuid.UUID, id *uuid.UUID, in PpRiddleInput) (*PpAdminRiddle, error) {
	var row models.PpRiddle
	err := s.db.Transaction(func(tx *gorm.DB) error {
		action := AuditPpCreate
		var before interface{}
		if id != nil {
			err := tx.Where("id = ?", *id).First(&row).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ppNotFound("RIDDLE_NOT_FOUND")
			}
			if err != nil {
				return err
			}
			action, before = AuditPpUpdate, row
		}
		if err := s.checkRiddle(tx, in); err != nil {
			return err
		}
		row.ComponentID, row.Text, row.AgeMin, row.AgeMax = in.ComponentID, in.Text, in.AgeMin, in.AgeMax
		row.VoiceAssetID, row.Status, row.UpdatedBy = in.VoiceAssetID, in.Status, &adminID
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		return s.Audit.Record(tx, adminID, action, "pp_riddle", row.ID.String(), before, row)
	})
	if err != nil {
		return nil, err
	}
	views, err := s.riddleViews([]models.PpRiddle{row})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

func (s *PpAdminService) Templates() ([]models.PpTemplate, error) {
	rows := []models.PpTemplate{}
	err := s.db.Order("sort, id").Find(&rows).Error
	return rows, err
}

// SaveTemplate creates or replaces a template; apps get it with the next pack.
func (s *PpAdminService) SaveTemplate(adminID uuid.UUID, create bool, t models.PpTemplate) (*models.PpTemplate, error) {
	switch {
	case !petualangan.ValidComponentID(t.ID):
		return nil, ppInvalid("id", "invalid")
	case !petualangan.ValidText(t.Name, 40):
		return nil, ppInvalid("name", "invalid")
	case len([]rune(t.Description)) > 200 || petualangan.HasControl(t.Description):
		return nil, ppInvalid("description", "invalid")
	case !slices.Contains(ppStatuses, t.Status):
		return nil, ppInvalid("status", "invalid")
	case t.Sort < 0 || t.Sort > 32767:
		return nil, ppInvalid("sort", "out_of_range")
	}
	for field, age := range map[string]*int{"age_min": t.AgeMin, "age_max": t.AgeMax} {
		if age != nil && (*age < 2 || *age > 12) {
			return nil, ppInvalid(field, "out_of_range")
		}
	}
	meta, err := tableMeta(s.db)
	if err != nil {
		return nil, err
	}
	doc, problems := petualangan.CheckTemplateDoc(t.Doc, meta)
	if len(problems) > 0 {
		return nil, docInvalid(problems)
	}
	if doc.Template != t.ID {
		return nil, docInvalid([]petualangan.DocProblem{{Path: "template", Code: petualangan.DocBadValue}})
	}
	have, want := slices.Clone([]string(t.Layers)), slices.Clone(doc.LayerIDs())
	sort.Strings(have)
	sort.Strings(want)
	if !slices.Equal(have, want) {
		return nil, ppInvalid("layers", "does_not_match_doc")
	}
	t.Layers = doc.LayerIDs()
	doc.MapID, doc.Rev = "", 0
	t.Doc = models.ToJSONB(doc)
	t.UpdatedBy, t.UpdatedAt = &adminID, s.now()

	err = s.db.Transaction(func(tx *gorm.DB) error {
		var existing []models.PpTemplate
		if err := tx.Where("id = ?", t.ID).Find(&existing).Error; err != nil {
			return err
		}
		if create {
			if len(existing) > 0 {
				return ppConflict("ID_CONFLICT")
			}
			if err := tx.Create(&t).Error; err != nil {
				return err
			}
			return s.Audit.Record(tx, adminID, AuditPpCreate, "pp_template", t.ID, nil, t)
		}
		if len(existing) == 0 {
			return ppNotFound("TEMPLATE_NOT_FOUND")
		}
		if err := tx.Save(&t).Error; err != nil {
			return err
		}
		return s.Audit.Record(tx, adminID, AuditPpUpdate, "pp_template", t.ID, existing[0], t)
	})
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *PpAdminService) Ideas() ([]models.PpHuntIdea, error) {
	rows := []models.PpHuntIdea{}
	err := s.db.Order("name, id").Find(&rows).Error
	return rows, err
}

type PpIdeaStep struct {
	ComponentID string `json:"component_id"`
	Layer       string `json:"layer"`
}

type PpIdeaInput struct {
	Name    string
	Steps   []PpIdeaStep
	AgeMin  int
	AgeMax  int
	Premium bool
	Status  string
}

// SaveIdea creates (id nil) or replaces a hunt idea. The last step is the
// treasure, so 3 to 11 steps.
func (s *PpAdminService) SaveIdea(adminID uuid.UUID, id *uuid.UUID, in PpIdeaInput) (*models.PpHuntIdea, error) {
	var row models.PpHuntIdea
	err := s.db.Transaction(func(tx *gorm.DB) error {
		action := AuditPpCreate
		var before interface{}
		if id != nil {
			err := tx.Where("id = ?", *id).First(&row).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ppNotFound("IDEA_NOT_FOUND")
			}
			if err != nil {
				return err
			}
			action, before = AuditPpUpdate, row
		}
		switch {
		case !petualangan.ValidText(in.Name, 40):
			return ppInvalid("name", "invalid")
		case len(in.Steps) < 3 || len(in.Steps) > 11:
			return ppInvalid("steps", "count")
		case !slices.Contains(ppStatuses, in.Status):
			return ppInvalid("status", "invalid")
		}
		if err := ageRange(in.AgeMin, in.AgeMax); err != nil {
			return err
		}
		meta, err := tableMeta(tx)
		if err != nil {
			return err
		}
		for _, step := range in.Steps {
			m, ok := meta[step.ComponentID]
			if !ok {
				return ppInvalid("steps", "unknown_component")
			}
			if (step.Layer != petualangan.LayerDalam && step.Layer != petualangan.LayerLuar) ||
				(m.Layer != "keduanya" && m.Layer != step.Layer) {
				return ppInvalid("steps", "layer_mismatch")
			}
		}
		row.Name, row.Steps, row.AgeMin, row.AgeMax = in.Name, models.ToJSONB(in.Steps), in.AgeMin, in.AgeMax
		row.Premium, row.Status, row.UpdatedBy, row.UpdatedAt = in.Premium, in.Status, &adminID, s.now()
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		return s.Audit.Record(tx, adminID, action, "pp_idea", row.ID.String(), before, row)
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ── Moderation ───────────────────────────────────────────────────────────────

type PpHoldItem struct {
	ID        uuid.UUID        `json:"id"`
	ShareID   uuid.UUID        `json:"share_id"`
	HuntTitle string           `json:"hunt_title"`
	Field     string           `json:"field"`
	Reasons   models.TextArray `json:"reasons"`
	CreatedAt time.Time        `json:"created_at"`
	Status    string           `json:"status"`
}

// visibleHolds are the holds of shares that are still running.
func (s *PpAdminService) visibleHolds() *gorm.DB {
	return s.db.Table("pp_clue_holds AS o").
		Joins("JOIN pp_shares s ON s.id = o.share_id AND ((s.status = ? AND s.created_at > ?) OR (s.status = ? AND s.access_until > ?))",
			models.PpSharePendingReview, s.now().Add(-ppPendingDuration), models.PpShareActive, s.now())
}

func (s *PpAdminService) Holds(status string, page, size int) ([]PpHoldItem, int64, error) {
	if status == "" {
		status = models.PpHoldOpen
	}
	if status != models.PpHoldOpen && status != models.PpHoldAllowed && status != models.PpHoldHidden {
		return nil, 0, ppInvalid("status", "invalid")
	}
	q := s.visibleHolds().Where("o.status = ?", status)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	out := []PpHoldItem{}
	// The title as it would be shared: the owner's own may hold a child's name.
	err := q.Select("o.id, o.share_id, s.snapshot->>'title' AS hunt_title, o.field, o.reasons, o.created_at, o.status").
		Order("o.created_at, o.id").Limit(size).Offset((page - 1) * size).Scan(&out).Error
	return out, total, err
}

func holdNotFound() *PpError { return ppNotFound("HOLD_NOT_FOUND") }

func (s *PpAdminService) hold(tx *gorm.DB, holdID uuid.UUID, lock bool) (*models.PpClueHold, *models.PpShare, error) {
	var hold models.PpClueHold
	err := tx.Where("id = ?", holdID).First(&hold).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, holdNotFound()
	}
	if err != nil {
		return nil, nil, err
	}
	q := tx
	if lock {
		q = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var share models.PpShare
	if err := q.Where("id = ?", hold.ShareID).First(&share).Error; err != nil {
		return nil, nil, err
	}
	switch effectiveStatus(share, s.now()) {
	case models.PpShareEnded, models.PpShareRevoked:
		return nil, nil, holdNotFound()
	}
	if lock {
		// Another moderator may have decided while we waited for the share.
		if err := tx.Where("id = ?", holdID).First(&hold).Error; err != nil {
			return nil, nil, err
		}
	}
	return &hold, &share, nil
}

type PpHoldContext struct {
	Position *int    `json:"position"`
	Layer    *string `json:"layer"`
	RoomName *string `json:"room_name"`
}

type PpHoldDetail struct {
	ID       uuid.UUID        `json:"id"`
	Field    string           `json:"field"`
	Reasons  models.TextArray `json:"reasons"`
	Text     *string          `json:"text"`
	VoiceURL *string          `json:"voice_url"`
	Context  PpHoldContext    `json:"context"`
}

// Hold shows the held content. Reading it is audited.
func (s *PpAdminService) Hold(adminID, holdID uuid.UUID) (*PpHoldDetail, error) {
	hold, share, err := s.hold(s.db, holdID, false)
	if err != nil {
		return nil, err
	}
	var snap petualangan.Snapshot
	if err := json.Unmarshal(share.Snapshot, &snap); err != nil {
		return nil, err
	}
	out := &PpHoldDetail{ID: hold.ID, Field: hold.Field, Reasons: hold.Reasons}
	if hold.ClueID != nil {
		for _, c := range snap.Clues {
			if c.ID != hold.ClueID.String() {
				continue
			}
			position, layer := c.Position, c.Layer
			out.Context = PpHoldContext{Position: &position, Layer: &layer, RoomName: c.RoomName}
			if hold.Field == petualangan.HoldText {
				text := c.Text
				out.Text = &text
			}
		}
	}
	switch hold.Field {
	case petualangan.HoldTitle:
		text := strings.Join(petualangan.FlaggedSharedText(snap), " | ")
		out.Text = &text
	case petualangan.HoldVoice:
		var voice models.PpShareVoice
		err := s.db.Where("share_id = ? AND clue_id = ?", share.ID, hold.ClueID).First(&voice).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if err == nil {
			link, err := s.mediaLink(purposePpAdminMedia, "/admin/pp/media/", adminID, voice.VoiceKey, nil)
			if err != nil {
				return nil, err
			}
			out.VoiceURL = &link.URL
		}
	}
	if err := s.Audit.Record(nil, adminID, AuditPpHoldView, "pp_hold", hold.ID.String(), nil, nil); err != nil {
		return nil, err
	}
	return out, nil
}

// Media serves a held recording to the admin the token was minted for.
func (s *PpAdminService) Media(ctx context.Context, adminID uuid.UUID, token string) ([]byte, error) {
	c, err := parsePurposeTokenAt(purposePpAdminMedia, token, s.now)
	if err != nil || c.UserID != adminID.String() || !strings.HasPrefix(c.Key, ppSharePrefix) {
		return nil, mediaNotFound()
	}
	var n int64
	if err := s.db.Model(&models.PpShareVoice{}).Where("voice_key = ?", c.Key).Count(&n).Error; err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, mediaNotFound()
	}
	data, err := s.Private.Get(ctx, c.Key)
	if err != nil {
		return nil, mediaNotFound()
	}
	return data, nil
}

type PpHoldDecision struct {
	ID          uuid.UUID `json:"id"`
	Status      string    `json:"status"`
	ShareStatus string    `json:"share_status"`
}

// hideContent removes the held part from the snapshot.
func hideContent(tx *gorm.DB, share *models.PpShare, hold models.PpClueHold) error {
	var snap petualangan.Snapshot
	if err := json.Unmarshal(share.Snapshot, &snap); err != nil {
		return err
	}
	if hold.Field == petualangan.HoldTitle {
		petualangan.HideSharedText(&snap)
	}
	for i := range snap.Clues {
		c := &snap.Clues[i]
		if hold.ClueID == nil || c.ID != hold.ClueID.String() {
			continue
		}
		switch hold.Field {
		case petualangan.HoldText:
			c.Text = ""
		case petualangan.HoldVoice:
			c.HasVoice, c.VoiceMs = false, nil
		}
	}
	if hold.Field == petualangan.HoldVoice {
		err := tx.Exec(`INSERT INTO pp_blob_deletions (store, key)
			SELECT 'private', voice_key FROM pp_share_voices WHERE share_id = ? AND clue_id = ?`, share.ID, hold.ClueID).Error
		if err != nil {
			return err
		}
		if err := tx.Where("share_id = ? AND clue_id = ?", share.ID, hold.ClueID).Delete(&models.PpShareVoice{}).Error; err != nil {
			return err
		}
	}
	share.Snapshot = models.ToJSONB(snap)
	return tx.Model(&models.PpShare{}).Where("id = ?", share.ID).Update("snapshot", share.Snapshot).Error
}

// DecideHold allows or hides held content. The share goes live only in the
// transaction that closes its last open hold; no code is issued here, because
// only the owner may see one.
func (s *PpAdminService) DecideHold(adminID, holdID uuid.UUID, decision string) (*PpHoldDecision, error) {
	status := models.PpHoldAllowed
	switch decision {
	case "allow":
	case "hide":
		status = models.PpHoldHidden
	default:
		return nil, ppInvalid("decision", "invalid")
	}
	out := &PpHoldDecision{ID: holdID, Status: status}
	var owner, shareID uuid.UUID
	activated := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		hold, share, err := s.hold(tx, holdID, true)
		if err != nil {
			return err
		}
		if hold.Status != models.PpHoldOpen {
			return ppConflict("HOLD_DECIDED")
		}
		err = tx.Model(&models.PpClueHold{}).Where("id = ?", hold.ID).Updates(map[string]interface{}{
			"status": status, "decided_by": adminID, "decided_at": s.now(),
		}).Error
		if err != nil {
			return err
		}
		if status == models.PpHoldHidden {
			if err := hideContent(tx, share, *hold); err != nil {
				return err
			}
		}
		var open int64
		err = tx.Model(&models.PpClueHold{}).Where("share_id = ? AND status = ?", share.ID, models.PpHoldOpen).Count(&open).Error
		if err != nil {
			return err
		}
		if open == 0 && share.Status == models.PpSharePendingReview {
			if err := activateShare(tx, share, s.now()); err != nil {
				return err
			}
			activated = true
		}
		out.ShareStatus, owner, shareID = share.Status, share.OwnerAccount, share.ID
		return s.Audit.Record(tx, adminID, AuditPpHoldDecide, "pp_hold", hold.ID.String(),
			map[string]string{"status": models.PpHoldOpen}, map[string]string{"status": status})
	})
	if err != nil {
		return nil, err
	}
	if status == models.PpHoldHidden {
		s.notifyHoldHidden(owner, shareID)
	}
	if activated {
		s.notifyShareReady(owner, shareID)
	}
	return out, nil
}

// ── Stats and feature roles ──────────────────────────────────────────────────

type PpStats struct {
	CodesCreated           int     `json:"codes_created"`
	FamiliesJoined         int     `json:"families_joined"`
	RequestsDeclinedPct    float64 `json:"requests_declined_pct"`
	HoldsAuto              int     `json:"holds_auto"`
	HoldsOpen              int     `json:"holds_open"`
	MapsStarted            int     `json:"maps_started"`
	MapsWithHunt           int     `json:"maps_with_hunt"`
	HuntsReady             int     `json:"hunts_ready"`
	HuntsBothLayersPct     float64 `json:"hunts_both_layers_pct"`
	PlaysStarted           int     `json:"plays_started"`
	PlaysFinished          int     `json:"plays_finished"`
	MedianPlayMinutes      float64 `json:"median_play_minutes"`
	PlaydateCodesPlayedPct float64 `json:"playdate_codes_played_pct"`
}

// Stats are counts only: no family, child or text appears.
func (s *PpAdminService) Stats(days int) (*PpStats, error) {
	if days < 1 || days > 90 {
		return nil, ppInvalid("days", "out_of_range")
	}
	since := s.now().Add(-time.Duration(days) * 24 * time.Hour)
	var out PpStats
	err := s.db.Raw(`
WITH ready AS (
  SELECT h.id, (SELECT count(DISTINCT layer) FROM pp_clues c WHERE c.hunt_id = h.id) AS layers
  FROM pp_hunts h WHERE h.status = 'ready' AND h.ready_at >= @since
), decided AS (
  SELECT status FROM pp_share_members WHERE decided_at >= @since AND status IN ('approved','declined')
), activated AS (
  SELECT id FROM pp_shares WHERE activated_at >= @since
)
SELECT
  (SELECT count(*) FROM activated) AS codes_created,
  (SELECT count(*) FROM decided WHERE status = 'approved') AS families_joined,
  (SELECT COALESCE(round(100.0 * count(*) FILTER (WHERE status = 'declined') / NULLIF(count(*), 0), 1), 0) FROM decided) AS requests_declined_pct,
  (SELECT count(*) FROM pp_clue_holds WHERE created_at >= @since) AS holds_auto,
  (SELECT count(*) FROM pp_clue_holds o JOIN pp_shares s ON s.id = o.share_id
     WHERE o.status = 'open' AND s.status IN ('pending_review','active')) AS holds_open,
  (SELECT count(*) FROM pp_maps WHERE created_at >= @since) AS maps_started,
  (SELECT count(*) FROM pp_maps m WHERE m.created_at >= @since
     AND EXISTS (SELECT 1 FROM pp_hunts h WHERE h.map_id = m.id)) AS maps_with_hunt,
  (SELECT count(*) FROM ready) AS hunts_ready,
  (SELECT COALESCE(round(100.0 * count(*) FILTER (WHERE layers > 1) / NULLIF(count(*), 0), 1), 0) FROM ready) AS hunts_both_layers_pct,
  (SELECT count(*) FROM pp_plays WHERE started_at >= @since) AS plays_started,
  (SELECT count(*) FROM pp_plays WHERE started_at >= @since AND finished_at IS NOT NULL) AS plays_finished,
  (SELECT COALESCE(round((percentile_cont(0.5) WITHIN GROUP (ORDER BY duration_s) / 60.0)::numeric, 1), 0)
     FROM pp_plays WHERE started_at >= @since AND finished_at IS NOT NULL) AS median_play_minutes,
  (SELECT COALESCE(round(100.0 * count(*) FILTER (WHERE EXISTS (SELECT 1 FROM pp_plays p WHERE p.share_id = a.id))
     / NULLIF(count(*), 0), 1), 0) FROM activated a) AS playdate_codes_played_pct
`, map[string]interface{}{"since": since}).Scan(&out).Error
	return &out, err
}

// FeatureRoles lists an admin's feature roles.
func (s *PpAdminService) FeatureRoles(adminID uuid.UUID) ([]string, error) {
	roles := []string{}
	err := s.db.Model(&models.AdminFeatureRole{}).Where("admin_id = ?", adminID).Order("role").Pluck("role", &roles).Error
	return roles, err
}

// SetFeatureRoles replaces another admin's feature roles.
func (s *PpAdminService) SetFeatureRoles(actor, target uuid.UUID, roles []string) ([]string, error) {
	wanted := []string{}
	for _, r := range roles {
		if !slices.Contains(ppFeatureRoles, r) {
			return nil, ppInvalid("roles", "unknown_role")
		}
		if !slices.Contains(wanted, r) {
			wanted = append(wanted, r)
		}
	}
	sort.Strings(wanted)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&models.AdminUser{}).Where("id = ? AND is_deleted = false", target).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return ppNotFound("ADMIN_NOT_FOUND")
		}
		var before []string
		if err := tx.Model(&models.AdminFeatureRole{}).Where("admin_id = ?", target).Order("role").Pluck("role", &before).Error; err != nil {
			return err
		}
		if reflect.DeepEqual(before, wanted) {
			return nil
		}
		if err := tx.Where("admin_id = ?", target).Delete(&models.AdminFeatureRole{}).Error; err != nil {
			return err
		}
		for _, r := range wanted {
			if err := tx.Create(&models.AdminFeatureRole{AdminID: target, Role: r, GrantedBy: &actor}).Error; err != nil {
				return err
			}
		}
		return s.Audit.Record(tx, actor, AuditRoleChange, "admin_feature_roles", target.String(),
			map[string]interface{}{"roles": before}, map[string]interface{}{"roles": wanted})
	})
	if err != nil {
		return nil, err
	}
	return wanted, nil
}
