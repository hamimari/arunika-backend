package services

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Audit actions of the Berburu Huruf word bank.
const (
	AuditBhWordCreate = "bh.word.create"
	AuditBhWordUpdate = "bh.word.update"
	AuditBhImport     = "bh.word.import"
)

var (
	ErrBhDuplicateWord = errors.New("word already exists")
	ErrBhPublisherOnly = errors.New("only a publisher can change a live word")
	ErrBhBadCSV        = errors.New("unreadable CSV")
)

const bhMaxImportRows = 2000

// BhAdminService manages the word bank and reads recognition quality.
type BhAdminService struct {
	db     *gorm.DB
	assets *AssetService
	audit  *AuditService
}

func NewBhAdminService(db *gorm.DB, assets *AssetService, audit *AuditService) *BhAdminService {
	return &BhAdminService{db: db, assets: assets, audit: audit}
}

// BhWordInput is the editable part of a word.
type BhWordInput struct {
	Letter       string         `json:"letter"`
	Word         string         `json:"word"`
	Syllables    []string       `json:"syllables"`
	English      string         `json:"english"`
	Synonyms     []string       `json:"synonyms"`
	ModelLabels  []string       `json:"model_labels"`
	MinAge       int            `json:"min_age"`
	RareLetter   bool           `json:"rare_letter"`
	Unsafe       bool           `json:"unsafe"`
	Status       string         `json:"status"`
	Audio        models.BhAudio `json:"audio"`
	ImageURL     string         `json:"image_url"`
	ImageAssetID *uuid.UUID     `json:"image_asset_id"`
}

// BhAdminWord is a word row with resolved media URLs.
type BhAdminWord struct {
	models.BhWord
	AudioURLs  BhPackAudio `json:"audio_urls"`
	ImageSrc   string      `json:"image_src"`
	NeedsAudio bool        `json:"needs_audio"`
}

// BhWordList is the bank page: words plus the bank-wide counts.
type BhWordList struct {
	Words   []BhAdminWord `json:"words"`
	Total   int64         `json:"total"`
	Letters int64         `json:"letters"`
}

func (s *BhAdminService) views(words []models.BhWord) ([]BhAdminWord, error) {
	assets, err := s.assets.Find(s.db, bhWordAssetIDs(words))
	if err != nil {
		return nil, err
	}
	out := make([]BhAdminWord, len(words))
	for i, w := range words {
		a := parseBhAudio(w.Audio)
		out[i] = BhAdminWord{
			BhWord: w,
			AudioURLs: BhPackAudio{
				Word: bhMediaURL(assets, a.Word), Syllables: bhMediaURL(assets, a.Syllables), En: bhMediaURL(assets, a.En),
			},
			ImageSrc:   mediaURL(assets, w.ImageAssetID, deref(w.ImageURL)),
			NeedsAudio: !w.Unsafe && a.Word.Empty(),
		}
	}
	return out, nil
}

// List returns the words of letter (all letters when empty), filtered by q.
func (s *BhAdminService) List(letter, q string) (*BhWordList, error) {
	query := s.db.Model(&models.BhWord{}).Order("letter, word")
	if letter != "" {
		query = query.Where("letter = ?", strings.ToUpper(letter))
	}
	if q != "" {
		query = query.Where("word ILIKE ?", "%"+strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q)+"%")
	}
	var words []models.BhWord
	if err := query.Find(&words).Error; err != nil {
		return nil, err
	}
	views, err := s.views(words)
	if err != nil {
		return nil, err
	}
	l := &BhWordList{Words: views}
	if err := s.db.Model(&models.BhWord{}).Count(&l.Total).Error; err != nil {
		return nil, err
	}
	if err := s.db.Model(&models.BhWord{}).Distinct("letter").Count(&l.Letters).Error; err != nil {
		return nil, err
	}
	return l, nil
}

var bhWordPattern = regexp.MustCompile(`^[a-z]+([ -][a-z]+)*$`)

func cleanList(in []string, lower bool) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if lower {
			s = strings.ToLower(s)
		}
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// cleanSyllables keeps order and repeats ("ku-ku").
func cleanSyllables(in []string) []string {
	out := []string{}
	for _, s := range in {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func normalizeBhInput(in *BhWordInput) {
	in.Word = strings.ToLower(strings.Join(strings.Fields(in.Word), " "))
	in.Letter = strings.ToUpper(strings.TrimSpace(in.Letter))
	if in.Letter == "" && in.Word != "" {
		in.Letter = strings.ToUpper(in.Word[:1])
	}
	in.Syllables = cleanSyllables(in.Syllables)
	in.Synonyms = cleanList(in.Synonyms, true)
	in.ModelLabels = cleanList(in.ModelLabels, true)
	in.English = strings.TrimSpace(in.English)
	in.ImageURL = strings.TrimSpace(in.ImageURL)
	if in.MinAge == 0 {
		in.MinAge = 3
	}
	if in.Status == "" {
		in.Status = models.BhStatusDraft
	}
	for _, m := range []*models.BhMedia{&in.Audio.Word, &in.Audio.Syllables, &in.Audio.En} {
		m.URL = strings.TrimSpace(m.URL)
	}
}

// validateBhInput checks a normalized word; a live safe word must have audio.
func validateBhInput(in BhWordInput) []FieldError {
	var errs []FieldError
	add := func(path, code string) { errs = append(errs, FieldError{Path: path, Code: code}) }
	if !bhWordPattern.MatchString(in.Word) || len(in.Word) > 30 {
		add("word", "INVALID")
	}
	if !validLetter(in.Letter) {
		add("letter", "INVALID")
	} else if !in.RareLetter && in.Word != "" && strings.ToUpper(in.Word[:1]) != in.Letter {
		add("letter", "MISMATCH")
	} else if in.RareLetter && !strings.Contains(strings.ToUpper(in.Word), in.Letter) {
		add("letter", "MISMATCH")
	}
	letters := func(s string) string { return strings.NewReplacer(" ", "", "-", "").Replace(s) }
	if len(in.Syllables) == 0 {
		add("syllables", "REQUIRED")
	} else if letters(strings.Join(in.Syllables, "")) != letters(in.Word) {
		add("syllables", "MISMATCH")
	}
	if len(in.ModelLabels) == 0 {
		add("model_labels", "REQUIRED")
	}
	if in.MinAge < 1 || in.MinAge > 12 {
		add("min_age", "INVALID")
	}
	switch in.Status {
	case models.BhStatusDraft, models.BhStatusReview, models.BhStatusLive:
	default:
		add("status", "INVALID")
	}
	for path, m := range map[string]models.BhMedia{"audio.word": in.Audio.Word, "audio.syllables": in.Audio.Syllables, "audio.en": in.Audio.En} {
		if m.URL != "" && !validMediaURL(m.URL) {
			add(path, "INVALID_URL")
		}
	}
	if in.ImageURL != "" && !validMediaURL(in.ImageURL) {
		add("image_url", "INVALID_URL")
	}
	if in.Status == models.BhStatusLive && !in.Unsafe && in.Audio.Word.Empty() {
		add("audio.word", "REQUIRED")
	}
	return errs
}

func (in BhWordInput) apply(w *models.BhWord) {
	audio, _ := json.Marshal(in.Audio)
	w.Letter, w.Word = in.Letter, in.Word
	w.Syllables, w.Synonyms, w.ModelLabels = in.Syllables, in.Synonyms, in.ModelLabels
	w.English, w.ImageURL = bhStrPtr(in.English), bhStrPtr(in.ImageURL)
	w.MinAge, w.RareLetter, w.Unsafe, w.Status = in.MinAge, in.RareLetter, in.Unsafe, in.Status
	w.Audio, w.ImageAssetID = audio, in.ImageAssetID
}

func bhStrPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// bumpPack increments the pack version inside tx and returns it.
func bumpPack(tx *gorm.DB) (int, error) {
	var v int
	err := tx.Raw("UPDATE bh_pack_meta SET version = version + 1 WHERE id = 1 RETURNING version").Scan(&v).Error
	return v, err
}

func (s *BhAdminService) checkAssets(tx *gorm.DB, in BhWordInput) error {
	slots := map[string]struct {
		id   *uuid.UUID
		kind string
	}{
		"audio.word":      {in.Audio.Word.AssetID, models.AssetKindAudio},
		"audio.syllables": {in.Audio.Syllables.AssetID, models.AssetKindAudio},
		"audio.en":        {in.Audio.En.AssetID, models.AssetKindAudio},
		"image_asset_id":  {in.ImageAssetID, models.AssetKindImage},
	}
	var ids []uuid.UUID
	for _, sl := range slots {
		if sl.id != nil {
			ids = append(ids, *sl.id)
		}
	}
	found, err := s.assets.Find(tx, ids)
	if err != nil {
		return err
	}
	var errs []FieldError
	for path, sl := range slots {
		if sl.id == nil {
			continue
		}
		if a, ok := found[*sl.id]; !ok || a.Kind != sl.kind {
			errs = append(errs, FieldError{Path: path, Code: "INVALID_ASSET"})
		}
	}
	if len(errs) > 0 {
		return &ValidationFailedError{Fields: errs}
	}
	return nil
}

// Save creates (id 0) or updates a word. Only publishers may put a word
// live or edit a live word.
func (s *BhAdminService) Save(adminID uuid.UUID, publisher bool, id int64, in BhWordInput) (*BhAdminWord, error) {
	normalizeBhInput(&in)
	if errs := validateBhInput(in); len(errs) > 0 {
		return nil, &ValidationFailedError{Fields: errs}
	}
	var w models.BhWord
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.checkAssets(tx, in); err != nil {
			return err
		}
		var before interface{}
		if id != 0 {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&w, id).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrBhWordNotFound
				}
				return err
			}
			before = w
		}
		wasLive := w.Status == models.BhStatusLive
		if !publisher && (wasLive || in.Status == models.BhStatusLive) {
			return ErrBhPublisherOnly
		}
		var dup int64
		if err := tx.Model(&models.BhWord{}).Where("word = ? AND id <> ?", in.Word, id).Count(&dup).Error; err != nil {
			return err
		}
		if dup > 0 {
			return ErrBhDuplicateWord
		}
		in.apply(&w)
		// Devices only see live words: bump when one appears, changes or goes.
		if wasLive || w.Status == models.BhStatusLive {
			v, err := bumpPack(tx)
			if err != nil {
				return err
			}
			w.PackVersion = v
		}
		w.UpdatedAt = time.Now()
		action := AuditBhWordUpdate
		if id == 0 {
			action = AuditBhWordCreate
			if err := tx.Create(&w).Error; err != nil {
				return err
			}
		} else if err := tx.Save(&w).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, action, "bh_word", strconv.FormatInt(w.ID, 10), before, w)
	})
	if err != nil {
		return nil, err
	}
	v, err := s.views([]models.BhWord{w})
	if err != nil {
		return nil, err
	}
	return &v[0], nil
}

// BhImportResult is the outcome of a CSV import.
type BhImportResult struct {
	Created  int                 `json:"created"`
	Updated  int                 `json:"updated"`
	Rejected []BhImportRejection `json:"rejected"`
}

// BhImportRejection is one skipped CSV line.
type BhImportRejection struct {
	Line   int    `json:"line"`
	Word   string `json:"word"`
	Reason string `json:"reason"`
}

func splitCell(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == '|' || r == ';' || r == ',' })
}

// parseBhCSV reads rows keyed by header name. List cells use "|", ";" or ","
// (syllables also "-").
func parseBhCSV(r io.Reader) ([]map[string]string, error) {
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	cr.FieldsPerRecord = -1
	header, err := cr.Read()
	if err != nil {
		return nil, ErrBhBadCSV
	}
	for i := range header {
		header[i] = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(header[i], "\ufeff")))
	}
	has := map[string]bool{}
	for _, h := range header {
		has[h] = true
	}
	if !has["word"] {
		return nil, ErrBhBadCSV
	}
	var rows []map[string]string
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			return rows, nil
		}
		if err != nil || len(rows) >= bhMaxImportRows {
			return nil, ErrBhBadCSV
		}
		row := map[string]string{}
		for i, v := range rec {
			if i < len(header) {
				row[header[i]] = strings.TrimSpace(v)
			}
		}
		rows = append(rows, row)
	}
}

func truthy(s string) bool {
	switch strings.ToLower(s) {
	case "1", "true", "ya", "yes":
		return true
	}
	return false
}

// mergeRow applies a CSV row over in; empty cells keep the current value.
func mergeRow(in *BhWordInput, row map[string]string) {
	set := func(key string, f func(string)) {
		if v := row[key]; v != "" {
			f(v)
		}
	}
	set("word", func(v string) { in.Word = v })
	set("letter", func(v string) { in.Letter = v })
	set("syllables", func(v string) {
		in.Syllables = strings.FieldsFunc(v, func(r rune) bool { return r == '-' || r == '|' || r == ';' || r == ',' })
	})
	set("english", func(v string) { in.English = v })
	set("synonyms", func(v string) { in.Synonyms = splitCell(v) })
	set("model_labels", func(v string) { in.ModelLabels = splitCell(v) })
	set("min_age", func(v string) {
		if n, err := strconv.Atoi(v); err == nil {
			in.MinAge = n
		}
	})
	set("rare_letter", func(v string) { in.RareLetter = truthy(v) })
	set("unsafe", func(v string) { in.Unsafe = truthy(v) })
}

func inputOf(w models.BhWord) BhWordInput {
	return BhWordInput{
		Letter: w.Letter, Word: w.Word, Syllables: w.Syllables, English: deref(w.English),
		Synonyms: w.Synonyms, ModelLabels: w.ModelLabels, MinAge: w.MinAge, RareLetter: w.RareLetter,
		Unsafe: w.Unsafe, Status: w.Status, Audio: parseBhAudio(w.Audio), ImageURL: deref(w.ImageURL),
		ImageAssetID: w.ImageAssetID,
	}
}

// Import creates new words as draft and updates existing ones by word.
// Rows that fail validation are reported and skipped.
func (s *BhAdminService) Import(adminID uuid.UUID, publisher bool, r io.Reader) (*BhImportResult, error) {
	rows, err := parseBhCSV(r)
	if err != nil {
		return nil, err
	}
	res := &BhImportResult{Rejected: []BhImportRejection{}}
	for i, row := range rows {
		word := strings.ToLower(strings.Join(strings.Fields(row["word"]), " "))
		var existing models.BhWord
		err := s.db.Where("word = ?", word).First(&existing).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		in := BhWordInput{}
		if existing.ID != 0 {
			in = inputOf(existing)
		}
		mergeRow(&in, row)
		_, err = s.Save(adminID, publisher, existing.ID, in)
		if err != nil {
			var vf *ValidationFailedError
			reason := ""
			switch {
			case errors.As(err, &vf):
				parts := make([]string, len(vf.Fields))
				for j, f := range vf.Fields {
					parts[j] = f.Path + " " + f.Code
				}
				reason = strings.Join(parts, ", ")
			case errors.Is(err, ErrBhPublisherOnly), errors.Is(err, ErrBhDuplicateWord):
				reason = err.Error()
			default:
				return nil, err
			}
			res.Rejected = append(res.Rejected, BhImportRejection{Line: i + 2, Word: word, Reason: reason})
			continue
		}
		if existing.ID == 0 {
			res.Created++
		} else {
			res.Updated++
		}
	}
	if err := s.audit.Record(s.db, adminID, AuditBhImport, "bh_word", "csv", nil,
		map[string]int{"created": res.Created, "updated": res.Updated, "rejected": len(res.Rejected)}); err != nil {
		return nil, err
	}
	return res, nil
}

// ─── quality ──────────────────────────────────────────────────────────────────

// BhConfusion is a pair of words often mistaken for each other.
type BhConfusion struct {
	ActualWordID     int64  `json:"actual_word_id"`
	Actual           string `json:"actual"`
	RecognisedWordID int64  `json:"recognised_word_id"`
	Recognised       string `json:"recognised"`
	Reports          int    `json:"reports"`
}

// BhMissing is a label children photograph that no word covers.
type BhMissing struct {
	Label    string `json:"label"`
	Children int    `json:"children"`
}

// BhQuality is the Mutu pengenalan page: counts only, no child data.
type BhQuality struct {
	Days         int           `json:"days"`
	Checks       int           `json:"checks"`
	DeviceShare  float64       `json:"device_share"`
	ReportRate   float64       `json:"report_rate"`
	ServerChecks int           `json:"server_checks"`
	Confusions   []BhConfusion `json:"confusions"`
	Missing      []BhMissing   `json:"missing"`
	MissingTotal int           `json:"missing_total"`
}

// Quality summarises recognition over the last days.
func (s *BhAdminService) Quality(days int) (*BhQuality, error) {
	if days != 7 && days != 30 && days != 90 {
		days = 7
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	q := &BhQuality{Days: days, Confusions: []BhConfusion{}, Missing: []BhMissing{}}
	var agg struct {
		Checks   int
		Device   int
		Server   int
		Reported int
	}
	if err := s.db.Model(&models.BhCheck{}).
		Select(`COUNT(*) AS checks, COUNT(*) FILTER (WHERE source = 'device') AS device,
			COUNT(*) FILTER (WHERE source = 'server') AS server, COUNT(*) FILTER (WHERE reported) AS reported`).
		Where("created_at >= ?", since).Scan(&agg).Error; err != nil {
		return nil, err
	}
	q.Checks, q.ServerChecks = agg.Checks, agg.Server
	if agg.Checks > 0 {
		q.DeviceShare = float64(agg.Device) / float64(agg.Checks)
		q.ReportRate = float64(agg.Reported) / float64(agg.Checks)
	}
	if err := s.db.Raw(`
		SELECT a.id AS actual_word_id, a.word AS actual, r.id AS recognised_word_id, r.word AS recognised, COUNT(*) AS reports
		FROM bh_checks c
		JOIN bh_words r ON r.id = c.word_id
		JOIN bh_words a ON a.id = c.actual_word_id
		WHERE c.reported AND c.created_at >= ? AND a.id <> r.id
		GROUP BY a.id, a.word, r.id, r.word
		ORDER BY reports DESC, a.word LIMIT 10`, since).Scan(&q.Confusions).Error; err != nil {
		return nil, err
	}
	// Labels already covered by the bank drop off the list.
	missing := `
		FROM bh_missing_labels m
		WHERE m.day >= ? AND NOT EXISTS (SELECT 1 FROM bh_words w WHERE m.label = ANY(w.model_labels))`
	if err := s.db.Raw("SELECT COUNT(DISTINCT m.label) "+missing, bhDay(since)).Scan(&q.MissingTotal).Error; err != nil {
		return nil, err
	}
	if err := s.db.Raw("SELECT m.label AS label, COUNT(DISTINCT m.child_id) AS children "+missing+
		" GROUP BY m.label ORDER BY children DESC, m.label LIMIT 20", bhDay(since)).Scan(&q.Missing).Error; err != nil {
		return nil, err
	}
	return q, nil
}
