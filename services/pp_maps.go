package services

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"arunika_backend/models"
	"arunika_backend/petualangan"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PpFreeMapLimit is how many maps an account without Premium may keep.
const PpFreeMapLimit = 2

// ppDeletedWindow is how long a deleted map is listed (and kept) so other
// phones can remove their copy.
const ppDeletedWindow = 30 * 24 * time.Hour

type PpMapSummary struct {
	ID          uuid.UUID        `json:"id"`
	Name        string           `json:"name"`
	Template    string           `json:"template"`
	Layers      models.TextArray `json:"layers"`
	Rev         int              `json:"rev"`
	PackVersion int              `json:"pack_version"`
	Counts      map[string]int   `json:"counts"`
	DrawnBy     map[string]int   `json:"drawn_by"`
	Hunts       map[string]int   `json:"hunts"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

type PpMapView struct {
	PpMapSummary
	Doc     models.JSONB `json:"doc"`
	ChildID *uuid.UUID   `json:"child_id"`
}

func summarise(m models.PpMap, hunts map[string]int) PpMapSummary {
	s := PpMapSummary{
		ID: m.ID, Name: m.Name, Template: m.Template, Layers: m.Layers, Rev: m.Rev,
		PackVersion: m.PackVersion, UpdatedAt: m.UpdatedAt.UTC(),
		Counts:  map[string]int{petualangan.LayerDalam: 0, petualangan.LayerLuar: 0},
		DrawnBy: map[string]int{"child": 0, "parent": 0},
		Hunts:   map[string]int{"draft": 0, "ready": 0, "needs_review": 0},
	}
	for status, n := range hunts {
		if _, ok := s.Hunts[status]; ok {
			s.Hunts[status] = n
		}
	}
	var doc petualangan.MapDoc
	if json.Unmarshal(m.Doc, &doc) != nil {
		return s
	}
	drew := func(by string) {
		if _, ok := s.DrawnBy[by]; ok {
			s.DrawnBy[by]++
		}
	}
	for _, l := range doc.Layers {
		s.Counts[l.ID] = len(l.Items)
		for _, e := range l.Items {
			drew(e.By)
		}
		for _, e := range l.Paths {
			drew(e.By)
		}
		for _, e := range l.Labels {
			drew(e.By)
		}
		for _, e := range l.Strokes {
			drew(e.By)
		}
	}
	return s
}

func huntCounts(tx *gorm.DB, mapIDs []uuid.UUID) (map[uuid.UUID]map[string]int, error) {
	out := map[uuid.UUID]map[string]int{}
	if len(mapIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		MapID  uuid.UUID
		Status string
		N      int
	}
	err := tx.Model(&models.PpHunt{}).Select("map_id, status, count(*) AS n").
		Where("map_id IN ?", mapIDs).Group("map_id, status").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if out[r.MapID] == nil {
			out[r.MapID] = map[string]int{}
		}
		out[r.MapID][r.Status] = r.N
	}
	return out, nil
}

func (s *PpService) mapView(tx *gorm.DB, m models.PpMap) (*PpMapView, error) {
	counts, err := huntCounts(tx, []uuid.UUID{m.ID})
	if err != nil {
		return nil, err
	}
	return &PpMapView{PpMapSummary: summarise(m, counts[m.ID]), Doc: m.Doc, ChildID: m.ChildID}, nil
}

// ownMap loads a live map of the caller. lock takes a row lock.
func ownMap(tx *gorm.DB, userID, mapID uuid.UUID, lock bool) (*models.PpMap, error) {
	if lock {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var m models.PpMap
	err := tx.Where("id = ? AND account_id = ? AND deleted_at IS NULL", mapID, userID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ppNotFound("MAP_NOT_FOUND")
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// ListMaps returns the caller's maps, newest first, and recently deleted ids.
func (s *PpService) ListMaps(userID uuid.UUID) ([]PpMapSummary, []uuid.UUID, error) {
	var rows []models.PpMap
	err := s.db.Where("account_id = ? AND deleted_at IS NULL", userID).Order("updated_at DESC, id").Find(&rows).Error
	if err != nil {
		return nil, nil, err
	}
	ids := make([]uuid.UUID, len(rows))
	for i, m := range rows {
		ids[i] = m.ID
	}
	counts, err := huntCounts(s.db, ids)
	if err != nil {
		return nil, nil, err
	}
	out := make([]PpMapSummary, 0, len(rows))
	for _, m := range rows {
		out = append(out, summarise(m, counts[m.ID]))
	}
	deleted := []uuid.UUID{}
	err = s.db.Model(&models.PpMap{}).
		Where("account_id = ? AND deleted_at > ?", userID, s.now().Add(-ppDeletedWindow)).
		Order("deleted_at DESC").Pluck("id", &deleted).Error
	return out, deleted, err
}

func (s *PpService) GetMap(userID, mapID uuid.UUID) (*PpMapView, error) {
	m, err := ownMap(s.db, userID, mapID, false)
	if err != nil {
		return nil, err
	}
	return s.mapView(s.db, *m)
}

type PpMapCreate struct {
	ID         uuid.UUID
	TemplateID string
	Name       string
	ChildID    *uuid.UUID
	Doc        json.RawMessage
}

func docInvalid(problems []petualangan.DocProblem) *PpError {
	for _, p := range problems {
		if p.Code == petualangan.DocTooLarge {
			return ppFail(http.StatusRequestEntityTooLarge, "DOC_TOO_LARGE", "the map is too large")
		}
	}
	return ppFail(http.StatusUnprocessableEntity, "DOC_INVALID", "the map document is not valid", "problems", problems)
}

// storedDoc is the canonical form kept in the database.
func storedDoc(doc *petualangan.MapDoc) (models.JSONB, error) {
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	// Never keep a document the app could not send back.
	if len(raw) > petualangan.MaxDocBytes {
		return nil, docInvalid([]petualangan.DocProblem{{Code: petualangan.DocTooLarge}})
	}
	return raw, nil
}

// existingMap answers a repeated create: the caller's own live map, or a
// conflict when the id belongs to someone else or to a deleted map.
func (s *PpService) existingMap(userID, mapID uuid.UUID) (*PpMapView, error) {
	var m models.PpMap
	err := s.db.Where("id = ?", mapID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if m.AccountID != userID || m.DeletedAt != nil {
		return nil, ppConflict("ID_CONFLICT")
	}
	return s.mapView(s.db, m)
}

// CreateMap is idempotent on the client's id. created is false for a repeat.
func (s *PpService) CreateMap(userID uuid.UUID, in PpMapCreate) (view *PpMapView, created bool, err error) {
	if !isUUIDv4(in.ID) {
		return nil, false, ppFail(http.StatusBadRequest, "BAD_REQUEST", "id must be a UUID v4")
	}
	if err := ppText("name", in.Name, 40); err != nil {
		return nil, false, err
	}
	if view, err = s.existingMap(userID, in.ID); view != nil || err != nil {
		return view, false, err
	}

	var template models.PpTemplate
	err = s.db.Where("id = ? AND status = ?", in.TemplateID, models.PpStatusLive).First(&template).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, ppNotFound("TEMPLATE_NOT_FOUND")
	}
	if err != nil {
		return nil, false, err
	}
	premium, err := s.isPremium(userID)
	if err != nil {
		return nil, false, err
	}
	meta, version, manifest, err := currentLibrary(s.db)
	if err != nil {
		return nil, false, err
	}
	templatePremium, templateDoc := template.Premium, []byte(template.Doc)
	if manifest != nil {
		for _, t := range manifest.Templates {
			if t.ID == template.ID {
				templatePremium, templateDoc = t.Premium || template.Premium, t.Doc
			}
		}
	}
	if templatePremium && !premium {
		return nil, false, ppPremium("template")
	}
	if err := ownChild(s.db, userID, in.ChildID); err != nil {
		return nil, false, err
	}

	var doc *petualangan.MapDoc
	if len(in.Doc) > 0 && string(in.Doc) != "null" {
		var problems []petualangan.DocProblem
		doc, problems = petualangan.CheckDoc(in.Doc, in.ID.String(), meta)
		if len(problems) == 0 && doc.Template != in.TemplateID {
			problems = []petualangan.DocProblem{{Path: "template", Code: petualangan.DocBadValue}}
		}
		if len(problems) > 0 {
			return nil, false, docInvalid(problems)
		}
	} else {
		doc, err = petualangan.ParseTemplateDoc(templateDoc)
		if err != nil {
			return nil, false, err
		}
		doc.Pack = petualangan.PackRef{ID: PpPackID, Version: version}
	}
	doc.MapID, doc.Name, doc.Rev = in.ID.String(), in.Name, 1
	raw, err := storedDoc(doc)
	if err != nil {
		return nil, false, err
	}

	now := s.now()
	m := models.PpMap{
		ID: in.ID, AccountID: userID, ChildID: in.ChildID, Name: in.Name, Template: in.TemplateID,
		Layers: doc.LayerIDs(), Doc: raw, Rev: 1, PackVersion: doc.Pack.Version, CreatedAt: now, UpdatedAt: now,
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// Serialises concurrent creates, so the free limit holds.
		var parent uuid.UUID
		if err := tx.Raw("SELECT id FROM parents WHERE id = ? FOR UPDATE", userID).Scan(&parent).Error; err != nil {
			return err
		}
		if !premium {
			var n int64
			if err := tx.Model(&models.PpMap{}).Where("account_id = ? AND deleted_at IS NULL", userID).Count(&n).Error; err != nil {
				return err
			}
			if n >= PpFreeMapLimit {
				return ppPremium("maps")
			}
		}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&m)
		if res.Error == nil && res.RowsAffected == 0 {
			return ppConflict("ID_CONFLICT")
		}
		return res.Error
	})
	if err != nil {
		// A parallel request may have created the very same map.
		if again, lookupErr := s.existingMap(userID, in.ID); lookupErr == nil && again != nil {
			return again, false, nil
		}
		return nil, false, err
	}
	view, err = s.mapView(s.db, m)
	return view, true, err
}

type PpMapSaved struct {
	Rev              int         `json:"rev"`
	UpdatedAt        time.Time   `json:"updated_at"`
	NeedsReviewHunts []uuid.UUID `json:"needs_review_hunts"`
}

// SaveMap replaces the document when ifMatch is still the current revision,
// then re-checks the map's ready hunts against it.
func (s *PpService) SaveMap(userID, mapID uuid.UUID, ifMatch int, raw json.RawMessage) (*PpMapSaved, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, ppInvalid("doc", "required")
	}
	if _, err := ownMap(s.db, userID, mapID, false); err != nil {
		return nil, err
	}
	meta, _, _, err := currentLibrary(s.db)
	if err != nil {
		return nil, err
	}
	doc, problems := petualangan.CheckDoc(raw, mapID.String(), meta)
	if len(problems) > 0 {
		return nil, docInvalid(problems)
	}

	out := &PpMapSaved{NeedsReviewHunts: []uuid.UUID{}}
	var turned []models.PpHunt
	err = s.db.Transaction(func(tx *gorm.DB) error {
		m, err := ownMap(tx, userID, mapID, true)
		if err != nil {
			return err
		}
		if m.Rev != ifMatch {
			return ppConflict("REV_CONFLICT", "server", map[string]interface{}{"rev": m.Rev, "doc": m.Doc})
		}
		doc.Rev = m.Rev + 1
		stored, err := storedDoc(doc)
		if err != nil {
			return err
		}
		out.Rev, out.UpdatedAt = doc.Rev, s.now().Truncate(time.Microsecond)
		err = tx.Model(&models.PpMap{}).Where("id = ?", m.ID).Updates(map[string]interface{}{
			"name": doc.Name, "layers": models.TextArray(doc.LayerIDs()), "doc": stored, "rev": doc.Rev,
			"pack_version": doc.Pack.Version, "updated_at": out.UpdatedAt,
		}).Error
		if err != nil {
			return err
		}
		turned, err = recheckHunts(tx, m.ID, doc, meta, doc.Rev)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, h := range turned {
		out.NeedsReviewHunts = append(out.NeedsReviewHunts, h.ID)
	}
	s.notifyNeedsReview(turned)
	return out, nil
}

// DeleteMap soft-deletes the map and removes its hunts, clues, shares and
// recordings.
func (s *PpService) DeleteMap(userID, mapID uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		m, err := ownMap(tx, userID, mapID, true)
		if err != nil {
			return err
		}
		var huntIDs []uuid.UUID
		if err := tx.Model(&models.PpHunt{}).Where("map_id = ?", m.ID).Pluck("id", &huntIDs).Error; err != nil {
			return err
		}
		if err := s.removeHunts(tx, huntIDs); err != nil {
			return err
		}
		now := s.now()
		return tx.Model(&models.PpMap{}).Where("id = ?", m.ID).
			Updates(map[string]interface{}{"deleted_at": now, "updated_at": now}).Error
	})
}
