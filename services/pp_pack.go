package services

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sort"
	"time"

	"arunika_backend/models"
	"arunika_backend/petualangan"
	"arunika_backend/storage"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	ppMaxPackBytes   = 3 << 20
	ppMaxPackEntries = 200
	// An arbitrary constant naming the publish lock.
	ppPackLock = 7_925_079
)

type PpPackError struct {
	ComponentID string `json:"component_id"`
	Reason      string `json:"reason"`
}

type PpUnsafeChange struct {
	ComponentID string `json:"component_id"`
	Hunts       int    `json:"hunts"`
}

type PpPackCheck struct {
	OK             bool             `json:"ok"`
	Errors         []PpPackError    `json:"errors"`
	SizeBytes      int              `json:"size_bytes"`
	UnsafeTurnedOn []PpUnsafeChange `json:"unsafe_turned_on"`
}

type PpPackPublished struct {
	Version                int    `json:"version"`
	URL                    string `json:"url"`
	Sha256                 string `json:"sha256"`
	SizeBytes              int    `json:"size_bytes"`
	HuntsMarkedNeedsReview int    `json:"hunts_marked_needs_review"`
}

type PpPackItem struct {
	Version          int       `json:"version"`
	SizeBytes        int       `json:"size_bytes"`
	Sha256           string    `json:"sha256"`
	PublishedAt      time.Time `json:"published_at"`
	PublishedByEmail string    `json:"published_by_email"`
}

func (s *PpAdminService) Packs(page, size int) ([]PpPackItem, int64, error) {
	var total int64
	if err := s.db.Model(&models.PpPack{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	out := []PpPackItem{}
	err := s.db.Table("pp_packs AS p").
		Select("p.version, p.size_bytes, p.sha256, p.published_at, COALESCE(a.email, '') AS published_by_email").
		Joins("LEFT JOIN admin_users a ON a.id = p.published_by").
		Order("p.version DESC").Limit(size).Offset((page - 1) * size).Scan(&out).Error
	return out, total, err
}

type packBuild struct {
	manifest PpManifest
	previous *PpManifest
	zip      []byte
	errors   []PpPackError
	unsafeOn []PpUnsafeChange
}

// readSVG fetches stored artwork and checks it again before it ships.
func (s *PpAdminService) readSVG(ctx context.Context, key, sha string, maxBytes int) ([]byte, string) {
	reader, ok := s.Public.(storage.Reader)
	if !ok {
		return nil, "unreadable_store"
	}
	data, err := reader.Get(ctx, key)
	if err != nil {
		return nil, "unreadable"
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sha {
		return nil, "hash_mismatch"
	}
	var se *petualangan.SVGError
	if err := petualangan.CheckSVG(data, maxBytes); errors.As(err, &se) {
		return nil, se.Reason
	}
	return data, ""
}

// buildPack assembles the next pack from the tables and lists what is wrong.
func (s *PpAdminService) buildPack(ctx context.Context, tx *gorm.DB) (*packBuild, error) {
	latest, previous, err := latestPack(tx)
	if err != nil {
		return nil, err
	}
	b := &packBuild{previous: previous, errors: []PpPackError{}, unsafeOn: []PpUnsafeChange{}}
	b.manifest = PpManifest{
		Pack: PpPackID, Version: 1, PublishedAt: s.now().Truncate(time.Second),
		Components: []PpManifestComponent{}, Bases: []PpManifestBase{}, Templates: []PpManifestTemplate{},
	}
	if latest != nil {
		b.manifest.Version = latest.Version + 1
	}
	var components []models.PpComponent
	if err := tx.Order("sort, id").Find(&components).Error; err != nil {
		return nil, err
	}
	var bases []models.PpBase
	if err := tx.Order("id").Find(&bases).Error; err != nil {
		return nil, err
	}
	var templates []models.PpTemplate
	if err := tx.Where("status = ?", models.PpStatusLive).Order("sort, id").Find(&templates).Error; err != nil {
		return nil, err
	}
	used, err := usedInMaps(tx)
	if err != nil {
		return nil, err
	}
	templateDocs := map[string]*petualangan.MapDoc{}
	for _, t := range templates {
		doc, err := petualangan.ParseTemplateDoc(t.Doc)
		if err != nil {
			b.errors = append(b.errors, PpPackError{ComponentID: t.ID, Reason: "template:" + petualangan.DocBadJSON})
			continue
		}
		templateDocs[t.ID] = doc
		for id := range componentIDs(doc) {
			used[id]++
		}
	}
	before := petualangan.PackMeta{}
	if previous != nil {
		before = previous.meta()
	}

	files := map[string][]byte{}
	for _, c := range components {
		_, packedBefore := before[c.ID]
		if c.SvgKey == nil || c.SvgSha256 == nil {
			// A component nobody has seen yet may wait for its artwork.
			if c.Visible || used[c.ID] > 0 || packedBefore {
				b.errors = append(b.errors, PpPackError{ComponentID: c.ID, Reason: "missing_svg"})
			}
			continue
		}
		data, reason := s.readSVG(ctx, *c.SvgKey, *c.SvgSha256, petualangan.MaxComponentSVGBytes)
		if reason != "" {
			b.errors = append(b.errors, PpPackError{ComponentID: c.ID, Reason: reason})
			continue
		}
		name := "svg/" + c.ID + ".svg"
		files[name] = data
		b.manifest.Components = append(b.manifest.Components,
			PpManifestComponent{PpComponentFields: c.Fields(), Svg: name, Sha256: *c.SvgSha256})
	}
	for _, base := range bases {
		if base.SvgKey == nil || base.SvgSha256 == nil {
			b.errors = append(b.errors, PpPackError{ComponentID: base.ID, Reason: "missing_svg"})
			continue
		}
		data, reason := s.readSVG(ctx, *base.SvgKey, *base.SvgSha256, petualangan.MaxBaseSVGBytes)
		if reason != "" {
			b.errors = append(b.errors, PpPackError{ComponentID: base.ID, Reason: reason})
			continue
		}
		name := "svg/" + base.ID + ".svg"
		files[name] = data
		b.manifest.Bases = append(b.manifest.Bases, PpManifestBase{ID: base.ID, Kind: base.Kind, Svg: name, Sha256: *base.SvgSha256})
	}

	// Checked against every component, so one missing artwork is not also
	// reported as a broken template.
	all := petualangan.PackMeta{}
	for _, c := range components {
		all[c.ID] = componentMeta(c.Fields())
	}
	for _, t := range templates {
		doc, ok := templateDocs[t.ID]
		if !ok {
			continue
		}
		if problems := petualangan.ValidateDoc(doc, all); len(problems) > 0 {
			b.errors = append(b.errors, PpPackError{ComponentID: t.ID, Reason: "template:" + problems[0].Code})
			continue
		}
		b.manifest.Templates = append(b.manifest.Templates,
			PpManifestTemplate{ID: t.ID, Name: t.Name, Layers: t.Layers, Premium: t.Premium, Doc: json.RawMessage(t.Doc)})
	}

	for _, c := range components {
		if !c.Unsafe || before[c.ID].Unsafe {
			continue
		}
		hunts, _, err := unsafeImpact(tx, c.ID, componentMeta(c.Fields()))
		if err != nil {
			return nil, err
		}
		// The first pack has nothing to compare with: only real impact counts.
		if previous != nil || hunts > 0 {
			b.unsafeOn = append(b.unsafeOn, PpUnsafeChange{ComponentID: c.ID, Hunts: hunts})
		}
	}

	if b.zip, err = zipPack(b.manifest, files); err != nil {
		return nil, err
	}
	if len(b.zip) > ppMaxPackBytes {
		b.errors = append(b.errors, PpPackError{Reason: "pack_too_large"})
	}
	if len(files)+1 > ppMaxPackEntries {
		b.errors = append(b.errors, PpPackError{Reason: "too_many_entries"})
	}
	return b, nil
}

// zipPack writes manifest.json and svg/{id}.svg, nothing else.
func zipPack(m PpManifest, files map[string][]byte) ([]byte, error) {
	manifest, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	add := func(name string, data []byte) error {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: m.PublishedAt})
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	}
	if err := add("manifest.json", manifest); err != nil {
		return nil, err
	}
	for _, name := range names {
		if err := add(name, files[name]); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// sameContent compares two manifests ignoring version and time.
func sameContent(a, b PpManifest) (bool, error) {
	plain := func(m PpManifest) (interface{}, error) {
		m.Version, m.PublishedAt = 0, time.Time{}
		raw, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		var out interface{}
		return out, json.Unmarshal(raw, &out)
	}
	x, err := plain(a)
	if err != nil {
		return false, err
	}
	y, err := plain(b)
	return reflect.DeepEqual(x, y), err
}

// ValidatePack is the dry run of a publish.
func (s *PpAdminService) ValidatePack(ctx context.Context) (*PpPackCheck, error) {
	b, err := s.buildPack(ctx, s.db)
	if err != nil {
		return nil, err
	}
	return &PpPackCheck{OK: len(b.errors) == 0, Errors: b.errors, SizeBytes: len(b.zip), UnsafeTurnedOn: b.unsafeOn}, nil
}

// recheckAll re-validates every playable hunt against a new library.
func recheckAll(tx *gorm.DB, meta petualangan.PackMeta) ([]models.PpHunt, error) {
	hunts, err := playableHunts(tx)
	if err != nil {
		return nil, err
	}
	var turned []models.PpHunt
	done := map[uuid.UUID]bool{}
	for _, h := range hunts {
		if done[h.MapID] {
			continue
		}
		done[h.MapID] = true
		var m models.PpMap
		if err := tx.Where("id = ?", h.MapID).First(&m).Error; err != nil {
			return nil, err
		}
		doc, err := mapDocOf(&m)
		if err != nil {
			return nil, err
		}
		some, err := recheckHunts(tx, m.ID, doc, meta, m.Rev)
		if err != nil {
			return nil, err
		}
		turned = append(turned, some...)
	}
	return turned, nil
}

// PublishPack stores the next immutable pack and re-checks hunts it affects.
func (s *PpAdminService) PublishPack(ctx context.Context, adminID uuid.UUID, confirmUnsafe bool) (*PpPackPublished, error) {
	var out *PpPackPublished
	var turned []models.PpHunt
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", ppPackLock).Error; err != nil {
			return err
		}
		previousMeta, _, _, err := currentLibrary(tx)
		if err != nil {
			return err
		}
		b, err := s.buildPack(ctx, tx)
		if err != nil {
			return err
		}
		if len(b.errors) > 0 {
			return ppFail(http.StatusUnprocessableEntity, "PACK_INVALID", "the pack cannot be published", "errors", b.errors)
		}
		if b.previous != nil {
			same, err := sameContent(*b.previous, b.manifest)
			if err != nil {
				return err
			}
			if same {
				return ppConflict("PACK_UNCHANGED")
			}
		}
		if len(b.unsafeOn) > 0 && !confirmUnsafe {
			return ppFail(http.StatusUnprocessableEntity, "CONFIRM_REQUIRED", "confirm the new unsafe flags",
				"unsafe_turned_on", b.unsafeOn)
		}
		sum := sha256.Sum256(b.zip)
		pack := models.PpPack{
			Version: b.manifest.Version, Manifest: models.ToJSONB(b.manifest),
			ZipKey: fmt.Sprintf("packs/%s/v%d.zip", PpPackID, b.manifest.Version),
			Sha256: hex.EncodeToString(sum[:]), SizeBytes: len(b.zip), PublishedBy: &adminID,
			PublishedAt: b.manifest.PublishedAt,
		}
		if err := s.Public.Put(ctx, pack.ZipKey, "application/zip", b.zip); err != nil {
			return err
		}
		if err := tx.Create(&pack).Error; err != nil {
			return err
		}
		meta := b.manifest.meta()
		// Before the first pack, edits to the table never re-checked hunts.
		if b.previous == nil || !reflect.DeepEqual(previousMeta, meta) {
			if turned, err = recheckAll(tx, meta); err != nil {
				return err
			}
		}
		out = &PpPackPublished{
			Version: pack.Version, URL: s.Public.URL(pack.ZipKey), Sha256: pack.Sha256,
			SizeBytes: pack.SizeBytes, HuntsMarkedNeedsReview: len(turned),
		}
		return s.Audit.Record(tx, adminID, AuditPublish, "pp_pack", fmt.Sprint(pack.Version), nil,
			map[string]interface{}{"sha256": pack.Sha256, "size_bytes": pack.SizeBytes, "hunts_marked_needs_review": len(turned)})
	})
	if err != nil {
		return nil, err
	}
	s.notifyNeedsReview(turned)
	if s.Notify != nil {
		err := s.Notify.SendDataToTopic(ppPackTopic, map[string]string{
			"link_type": "pp", "target": "pack", "version": fmt.Sprint(out.Version),
		})
		if err != nil {
			slog.Warn("pp: pack push not sent", "version", out.Version, "error", err)
		}
	}
	return out, nil
}
