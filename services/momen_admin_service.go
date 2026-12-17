package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const momenUsageCacheTTL = 10 * time.Minute

// MomenAdminService serves the backoffice: content CRUD, usage counts and the
// per-account support view. It reads counts and statuses only.
type MomenAdminService struct {
	db       *gorm.DB
	redis    *redis.Client
	audit    *AuditService
	notifier summarySender
	now      func() time.Time
}

func NewMomenAdminService(db *gorm.DB, rdb *redis.Client, audit *AuditService, notifier summarySender) *MomenAdminService {
	return &MomenAdminService{db: db, redis: rdb, audit: audit, notifier: notifier, now: time.Now}
}

// SetClock replaces the clock (tests).
func (s *MomenAdminService) SetClock(f func() time.Time) { s.now = momenNowOrDefault(f) }

// MomenContentItem is an item as the backoffice sees it.
type MomenContentItem struct {
	ID            int64           `json:"id"`
	Type          string          `json:"type"`
	Payload       json.RawMessage `json:"payload"`
	Status        string          `json:"status"`
	Sort          int             `json:"sort"`
	UpdatedAt     time.Time       `json:"updated_at"`
	PublishedAt   *time.Time      `json:"published_at"`
	UpdatedByName *string         `json:"updated_by_name"`
}

// MomenContentList is the response of ListContent.
type MomenContentList struct {
	Items  []MomenContentItem `json:"items"`
	Counts map[string]int     `json:"counts"`
}

func (s *MomenAdminService) items(rows []models.MomenContent) ([]MomenContentItem, error) {
	ids := []uuid.UUID{}
	for _, r := range rows {
		if r.UpdatedBy != nil {
			ids = append(ids, *r.UpdatedBy)
		}
	}
	names := map[uuid.UUID]string{}
	if len(ids) > 0 {
		var admins []models.AdminUser
		if err := s.db.Where("id IN ?", ids).Find(&admins).Error; err != nil {
			return nil, err
		}
		for _, a := range admins {
			names[a.ID] = a.Email
		}
	}
	out := make([]MomenContentItem, 0, len(rows))
	for _, r := range rows {
		it := MomenContentItem{ID: r.ID, Type: r.Type, Payload: json.RawMessage(r.Payload), Status: r.Status,
			Sort: r.Sort, UpdatedAt: r.UpdatedAt, PublishedAt: r.PublishedAt}
		if r.UpdatedBy != nil {
			if n, ok := names[*r.UpdatedBy]; ok {
				it.UpdatedByName = &n
			}
		}
		out = append(out, it)
	}
	return out, nil
}

// ListContent lists items by type and status, filtered by q on text or name.
func (s *MomenAdminService) ListContent(typ, status, q string) (*MomenContentList, error) {
	if typ != "" && !inList(typ, momenContentTypes) {
		return nil, ErrMomenRequest
	}
	if status != "" && status != models.MomenStatusDraft && status != models.MomenStatusLive && status != models.MomenStatusInactive {
		return nil, ErrMomenRequest
	}
	qb := s.db.Model(&models.MomenContent{}).Order("type, sort, id")
	if typ != "" {
		qb = qb.Where("type = ?", typ)
	}
	if status != "" {
		qb = qb.Where("status = ?", status)
	}
	if q = strings.TrimSpace(q); q != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
		qb = qb.Where(`payload->>'text' ILIKE ? OR payload->>'name' ILIKE ?`, like, like)
	}
	var rows []models.MomenContent
	if err := qb.Find(&rows).Error; err != nil {
		return nil, err
	}
	items, err := s.items(rows)
	if err != nil {
		return nil, err
	}
	out := &MomenContentList{Items: items, Counts: map[string]int{"idea": 0, "event": 0, "reminder": 0, "theme": 0, "map_theme": 0}}
	var counts []struct {
		Type string
		N    int
	}
	if err := s.db.Model(&models.MomenContent{}).Select("type, COUNT(*) AS n").Group("type").Scan(&counts).Error; err != nil {
		return nil, err
	}
	for _, c := range counts {
		out.Counts[c.Type] = c.N
	}
	return out, nil
}

// ContentInput is the body of create and update.
type ContentInput struct {
	Type    string                 `json:"type"`
	Payload map[string]interface{} `json:"payload"`
	Sort    int                    `json:"sort"`
}

func contentFail(errs []FieldError) error { return &ValidationFailedError{Fields: errs} }

// uniqueness checks what the payload schema cannot: keys and triggers that
// must not repeat.
func (s *MomenAdminService) uniqueness(tx *gorm.DB, typ string, p map[string]interface{}, selfID int64, live bool) []FieldError {
	var q *gorm.DB
	var field string
	switch typ {
	case models.MomenContentEvent:
		field = "key"
		q = tx.Model(&models.MomenContent{}).Where("type = ? AND status <> ? AND payload->>'key' = ?", typ, models.MomenStatusInactive, p["key"])
	case models.MomenContentTheme:
		field = "key"
		q = tx.Model(&models.MomenContent{}).Where("type = ? AND payload->>'key' = ?", typ, p["key"])
	case models.MomenContentReminder:
		if !live {
			return nil
		}
		field = "trigger"
		q = tx.Model(&models.MomenContent{}).Where("type = ? AND status = ? AND payload->>'trigger' = ?", typ, models.MomenStatusLive, p["trigger"])
	case models.MomenContentMapTheme:
		if !live {
			return nil
		}
		field = "year"
		q = tx.Model(&models.MomenContent{}).Where("type = ? AND status = ? AND payload->>'year' = ?", typ, models.MomenStatusLive, fmt.Sprint(p["year"]))
	default:
		return nil
	}
	var n int64
	if err := q.Where("id <> ?", selfID).Count(&n).Error; err != nil || n == 0 {
		return nil
	}
	return []FieldError{{Path: "payload." + field, Code: "already used by another item"}}
}

// assetExists checks an event's illustration is an existing image asset.
func (s *MomenAdminService) assetErrors(tx *gorm.DB, typ string, p map[string]interface{}) []FieldError {
	if typ != models.MomenContentEvent {
		return nil
	}
	id, ok := p["illustration_asset_id"].(string)
	if !ok || id == "" {
		return nil
	}
	var n int64
	tx.Model(&models.ContentAsset{}).Where("id = ? AND kind = ?", id, models.AssetKindImage).Count(&n)
	if n == 0 {
		return []FieldError{{Path: "payload.illustration_asset_id", Code: "must be an existing image asset"}}
	}
	return nil
}

func (s *MomenAdminService) invalidate() { InvalidateMomenContentCache(s.redis) }

func (s *MomenAdminService) validateAll(tx *gorm.DB, typ string, p map[string]interface{}, selfID int64, live bool) error {
	errs := ValidateContentPayload(typ, p)
	if len(errs) == 0 {
		errs = append(errs, s.assetErrors(tx, typ, p)...)
		errs = append(errs, s.uniqueness(tx, typ, p, selfID, live)...)
	}
	if len(errs) > 0 {
		sort.SliceStable(errs, func(i, j int) bool { return errs[i].Path < errs[j].Path })
		return contentFail(errs)
	}
	return nil
}

func (s *MomenAdminService) payloadJSON(p map[string]interface{}) models.JSONB {
	b, _ := json.Marshal(p)
	return b
}

// CreateContent adds a draft.
func (s *MomenAdminService) CreateContent(adminID uuid.UUID, in ContentInput) (*MomenContentItem, error) {
	if !inList(in.Type, momenContentTypes) {
		return nil, contentFail([]FieldError{{Path: "type", Code: "must be idea, event, reminder, theme or map_theme"}})
	}
	if in.Payload == nil {
		in.Payload = map[string]interface{}{}
	}
	var row models.MomenContent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.validateAll(tx, in.Type, in.Payload, 0, false); err != nil {
			return err
		}
		row = models.MomenContent{Type: in.Type, Payload: s.payloadJSON(in.Payload), Status: models.MomenStatusDraft, Sort: in.Sort, UpdatedBy: &adminID}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, "momen_content.create", "momen_content", strconv.FormatInt(row.ID, 10), nil, row)
	})
	if err != nil {
		return nil, err
	}
	s.invalidate()
	return s.one(row)
}

func (s *MomenAdminService) one(row models.MomenContent) (*MomenContentItem, error) {
	v, err := s.items([]models.MomenContent{row})
	if err != nil {
		return nil, err
	}
	return &v[0], nil
}

func (s *MomenAdminService) find(tx *gorm.DB, id int64) (*models.MomenContent, error) {
	var row models.MomenContent
	if err := tx.First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMomenContentNotFound
		}
		return nil, err
	}
	return &row, nil
}

// UpdateContent edits an item. A live item edited by a non-publisher goes
// back to draft; a publisher's edit keeps its status.
func (s *MomenAdminService) UpdateContent(adminID uuid.UUID, publisher bool, id int64, in ContentInput) (*MomenContentItem, error) {
	var row *models.MomenContent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		if row, err = s.find(tx, id); err != nil {
			return err
		}
		before := *row
		if in.Payload == nil {
			in.Payload = map[string]interface{}{}
		}
		status := row.Status
		if status == models.MomenStatusLive && !publisher {
			status = models.MomenStatusDraft
		}
		if err := s.validateAll(tx, row.Type, in.Payload, id, status == models.MomenStatusLive); err != nil {
			return err
		}
		row.Payload, row.Sort, row.Status, row.UpdatedBy = s.payloadJSON(in.Payload), in.Sort, status, &adminID
		if err := tx.Save(row).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, "momen_content.update", "momen_content", strconv.FormatInt(id, 10), before, *row)
	})
	if err != nil {
		return nil, err
	}
	s.invalidate()
	return s.one(*row)
}

// PublishContent makes an item live. Publisher only; the caller checks.
func (s *MomenAdminService) PublishContent(adminID uuid.UUID, id int64) (*MomenContentItem, error) {
	var row *models.MomenContent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		if row, err = s.find(tx, id); err != nil {
			return err
		}
		before := *row
		var p map[string]interface{}
		_ = json.Unmarshal(row.Payload, &p)
		if err := s.validateAll(tx, row.Type, p, id, true); err != nil {
			return err
		}
		now := s.now()
		row.Status, row.PublishedBy, row.PublishedAt, row.UpdatedBy = models.MomenStatusLive, &adminID, &now, &adminID
		if err := tx.Save(row).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, "momen_content.publish", "momen_content", strconv.FormatInt(id, 10), before, *row)
	})
	if err != nil {
		return nil, err
	}
	s.invalidate()
	return s.one(*row)
}

// DeactivateContent takes an item out of the app. Publisher only.
func (s *MomenAdminService) DeactivateContent(adminID uuid.UUID, id int64) (*MomenContentItem, error) {
	var row *models.MomenContent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		if row, err = s.find(tx, id); err != nil {
			return err
		}
		before := *row
		row.Status, row.UpdatedBy = models.MomenStatusInactive, &adminID
		if err := tx.Save(row).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, "momen_content.deactivate", "momen_content", strconv.FormatInt(id, 10), before, *row)
	})
	if err != nil {
		return nil, err
	}
	s.invalidate()
	return s.one(*row)
}

// --- usage ---

// MomenSourceCount is one bar of "Dari mana momen dibuat".
type MomenSourceCount struct {
	Source string `json:"source"`
	Count  int    `json:"count"`
	Pct    int    `json:"pct"`
}

// MomenUsage is counts only.
type MomenUsage struct {
	Days                   int                `json:"days"`
	From                   string             `json:"from"`
	To                     string             `json:"to"`
	ActiveAccounts         int                `json:"active_accounts"`
	MomentsPerAccountMonth float64            `json:"moments_per_account_month"`
	MonthlyOnTimePct       *int               `json:"monthly_on_time_pct"`
	DriveConnected         int                `json:"drive_connected"`
	CardsShared            int                `json:"cards_shared"`
	Sources                []MomenSourceCount `json:"sources"`
	KabariSaya             int                `json:"kabari_saya"`
}

var momenMomentSources = []string{"manual", "gallery", "monthly", "measurement", "milestone", "mpasi", "tradisi"}

// Usage counts the last 7 or 30 WIB days.
func (s *MomenAdminService) Usage(days int) (*MomenUsage, error) {
	if days != 7 && days != 30 {
		return nil, ErrMomenRequest
	}
	today := bhDay(s.now())
	first := today.AddDate(0, 0, -(days - 1))
	since := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, bhJakarta)
	key := "momen:usage:" + strconv.Itoa(days) + ":" + today.Format("2006-01-02")
	ctx := context.Background()
	if s.redis != nil {
		if raw, err := s.redis.Get(ctx, key).Bytes(); err == nil {
			var cached MomenUsage
			if json.Unmarshal(raw, &cached) == nil {
				return &cached, nil
			}
		}
	}
	u := &MomenUsage{Days: days, From: first.Format("2006-01-02"), To: today.Format("2006-01-02"), Sources: []MomenSourceCount{}}

	var active int64
	if err := s.db.Raw(`SELECT COUNT(DISTINCT user_id) FROM momen_records WHERE created_at >= ?`, since).Scan(&active).Error; err != nil {
		return nil, err
	}
	u.ActiveAccounts = int(active)

	var bySource []struct {
		Source string
		N      int
	}
	if err := s.db.Raw(`SELECT source, COUNT(*) AS n FROM momen_records WHERE kind = 'moment' AND created_at >= ? GROUP BY source`, since).Scan(&bySource).Error; err != nil {
		return nil, err
	}
	counts := map[string]int{}
	total := 0
	for _, r := range bySource {
		counts[r.Source] = r.N
		total += r.N
	}
	if active > 0 {
		u.MomentsPerAccountMonth = math.Round(float64(total)/float64(active)/(float64(days)/30)*10) / 10
	}
	for _, src := range momenMomentSources {
		pct := 0
		if total > 0 {
			pct = int(math.Round(float64(counts[src]) * 100 / float64(total)))
		}
		u.Sources = append(u.Sources, MomenSourceCount{Source: src, Count: counts[src], Pct: pct})
	}

	var photo struct{ All, OnTime int }
	if err := s.db.Raw(`SELECT COUNT(*) AS "all", COUNT(*) FILTER (WHERE props->>'on_time' = 'true') AS on_time
		FROM momen_events WHERE event = 'monthly_photo' AND at >= ?`, since).Scan(&photo).Error; err != nil {
		return nil, err
	}
	if photo.All > 0 {
		p := int(math.Round(float64(photo.OnTime) * 100 / float64(photo.All)))
		u.MonthlyOnTimePct = &p
	}
	var drive, cards, kabari int64
	if err := s.db.Raw(`SELECT COUNT(*) FROM momen_drive_links WHERE status = 'connected'`).Scan(&drive).Error; err != nil {
		return nil, err
	}
	if err := s.db.Raw(`SELECT COUNT(*) FROM momen_events WHERE event = 'card_shared' AND at >= ? AND props->>'dest' <> 'gallery'`, since).Scan(&cards).Error; err != nil {
		return nil, err
	}
	if err := s.db.Raw(`SELECT COUNT(DISTINCT user_id) FROM momen_events WHERE event = 'kabari_saya'`).Scan(&kabari).Error; err != nil {
		return nil, err
	}
	u.DriveConnected, u.CardsShared, u.KabariSaya = int(drive), int(cards), int(kabari)

	if s.redis != nil {
		if raw, err := json.Marshal(u); err == nil {
			s.redis.Set(ctx, key, raw, momenUsageCacheTTL)
		}
	}
	return u, nil
}

// --- support view ---

// MomenChildState is a numbered, unnamed child.
type MomenChildState struct {
	Index   int `json:"index"`
	Moments int `json:"moments"`
}

// MomenDriveState is the Drive link status.
type MomenDriveState struct {
	Status       string     `json:"status"`
	OwnerLabel   *string    `json:"owner_label"`
	LastBackupAt *time.Time `json:"last_backup_at"`
}

// MomenDeviceState is a device's health.
type MomenDeviceState struct {
	ID              uuid.UUID  `json:"id"`
	AuthorLabel     string     `json:"author_label"`
	DeviceKind      string     `json:"device_kind"`
	Status          string     `json:"status"`
	LastSyncAt      *time.Time `json:"last_sync_at"`
	SyncFailures    int        `json:"sync_failures"`
	LastError       *string    `json:"last_error"`
	PendingUploads  int        `json:"pending_uploads"`
	ResyncRequested bool       `json:"resync_requested"`
}

// MomenState is the support view of one account: counts and statuses only.
type MomenState struct {
	UsesMomen     bool               `json:"uses_momen"`
	Children      []MomenChildState  `json:"children"`
	LettersSealed int                `json:"letters_sealed"`
	Drive         MomenDriveState    `json:"drive"`
	Devices       []MomenDeviceState `json:"devices"`
	LastSyncAt    *time.Time         `json:"last_sync_at"`
}

// UserState builds the support view.
func (s *MomenAdminService) UserState(userID uuid.UUID) (*MomenState, error) {
	var n int64
	if err := s.db.Model(&models.Parent{}).Where("id = ?", userID).Count(&n).Error; err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrMomenUserMissing
	}
	out := &MomenState{Children: []MomenChildState{}, Devices: []MomenDeviceState{}, Drive: MomenDriveState{Status: "none"}}

	var devices []models.MomenDevice
	cut := s.now().Add(-30 * 24 * time.Hour)
	if err := s.db.Where("user_id = ? AND (status <> ? OR updated_at >= ?)", userID, models.MomenDeviceRevoked, cut).
		Order("created_at, id").Find(&devices).Error; err != nil {
		return nil, err
	}
	labels := map[uuid.UUID]string{}
	for _, d := range devices {
		labels[d.ID] = d.AuthorLabel
		out.Devices = append(out.Devices, MomenDeviceState{
			ID: d.ID, AuthorLabel: d.AuthorLabel, DeviceKind: d.DeviceKind, Status: d.Status, LastSyncAt: d.LastSyncAt,
			SyncFailures: d.SyncFailures, LastError: d.LastError, PendingUploads: d.PendingUploads,
			ResyncRequested: d.ResyncRequestedAt != nil,
		})
		if d.LastSyncAt != nil && (out.LastSyncAt == nil || d.LastSyncAt.After(*out.LastSyncAt)) {
			t := *d.LastSyncAt
			out.LastSyncAt = &t
		}
	}
	var anyDevice int64
	if err := s.db.Model(&models.MomenDevice{}).Where("user_id = ?", userID).Count(&anyDevice).Error; err != nil {
		return nil, err
	}
	out.UsesMomen = anyDevice > 0

	var kids []struct {
		ID uuid.UUID
		N  int
	}
	if err := s.db.Raw(`SELECT c.id, (SELECT COUNT(*) FROM momen_records r WHERE r.child_id = c.id AND r.kind = 'moment' AND r.deleted_at IS NULL) AS n
		FROM children c WHERE c.parent_id = ? AND c.is_deleted = false ORDER BY c.created_at, c.id`, userID).Scan(&kids).Error; err != nil {
		return nil, err
	}
	for i, k := range kids {
		out.Children = append(out.Children, MomenChildState{Index: i + 1, Moments: k.N})
	}
	var sealed int64
	if err := s.db.Raw(`SELECT COUNT(*) FROM momen_letter_locks l JOIN momen_records r ON r.id = l.record_id
		WHERE l.user_id = ? AND l.released_at IS NULL AND r.deleted_at IS NULL`, userID).Scan(&sealed).Error; err != nil {
		return nil, err
	}
	out.LettersSealed = int(sealed)

	var link models.MomenDriveLink
	switch err := s.db.Where("user_id = ?", userID).First(&link).Error; {
	case err == nil:
		out.Drive.Status, out.Drive.LastBackupAt = link.Status, link.LastBackupAt
		if link.OwnerDeviceID != nil {
			l := labels[*link.OwnerDeviceID]
			if l == "" {
				var d models.MomenDevice
				if s.db.Select("author_label").Where("id = ?", *link.OwnerDeviceID).First(&d).Error == nil {
					l = d.AuthorLabel
				}
			}
			if l != "" {
				out.Drive.OwnerLabel = &l
			}
		}
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return nil, err
	}
	return out, nil
}

// RequestResync flags one device of the account for a full re-sync.
func (s *MomenAdminService) RequestResync(adminID, userID, deviceID uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&models.MomenDevice{}).Where("id = ? AND user_id = ? AND status <> ?", deviceID, userID, models.MomenDeviceRevoked).
			Update("resync_requested_at", s.now())
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrMomenDeviceNotFound
		}
		return s.audit.Record(tx, adminID, "momen.resync", "momen_device", deviceID.String(), nil, map[string]string{"user_id": userID.String()})
	})
}

// SendDriveGuide pushes the Drive setup guide, at most once per 24 hours.
func (s *MomenAdminService) SendDriveGuide(adminID, userID uuid.UUID) error {
	var n int64
	if err := s.db.Model(&models.Parent{}).Where("id = ? AND is_deleted = false", userID).Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrMomenUserMissing
	}
	if err := s.db.Model(&models.Notification{}).
		Where("user_id = ? AND type = ? AND created_at > ?", userID, "momen_drive_guide", s.now().Add(-24*time.Hour)).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrMomenAlreadySent
	}
	if _, _, err := s.notifier.SendToUser(userID, "momen_drive_guide", PushMessage{
		Title: "Momen Tumbuh", Body: "Sambungkan Google Drive supaya foto Momen aman saat ganti HP.",
		Data: map[string]string{"link_type": "momen", "link_id": "storage", "target": "storage"},
	}); err != nil {
		return err
	}
	return s.audit.Record(nil, adminID, "momen.drive_guide", "user", userID.String(), nil, nil)
}
