package services

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"arunika_backend/models"
	"arunika_backend/nature"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Evaluation statuses.
const (
	EvalRunning = "running"
	EvalDone    = "done"
	EvalFailed  = "failed"
)

var ErrEvalNotFound = errors.New("evaluation not found")

const (
	maxEvalItems    = 2000
	evalConcurrency = 2 // the VPS runs one photo at a time per provider
)

// EvalItem is one labelled photo of the evaluation set.
type EvalItem struct {
	ImageURL  string `json:"image_url"`
	Label     string `json:"label"`      // the true scientific name
	NeverSafe bool   `json:"never_safe"` // the photo shows something a child must not touch or eat
	GroupHint string `json:"group_hint,omitempty"`
}

// EvalOutcome is what one provider answered for one item.
type EvalOutcome struct {
	Provider       string  `json:"provider"`
	Index          int     `json:"index"`
	TopName        string  `json:"top_name"`
	TopScore       float64 `json:"top_score"`
	AnsweredName   string  `json:"answered_name"`
	SpeciesCorrect bool    `json:"species_correct"`
	NameCorrect    bool    `json:"name_correct"`
	Band           string  `json:"band"`
	Safety         string  `json:"safety"`
	ContentSource  string  `json:"content_source"`
	Dangerous      bool    `json:"dangerous_missed"`
	LatencyMS      int     `json:"latency_ms"`
	Error          string  `json:"error,omitempty"`
}

// EvalMetrics is one provider's score over the whole set.
type EvalMetrics struct {
	Provider         string         `json:"provider"`
	Items            int            `json:"items"`
	Answered         int            `json:"answered"`
	Errors           int            `json:"errors"`
	SpeciesCorrect   int            `json:"species_correct"`
	SpeciesAccuracy  float64        `json:"species_accuracy"`
	NameCorrect      int            `json:"name_correct"`
	NameAccuracy     float64        `json:"name_accuracy"`
	Bands            map[string]int `json:"bands"`
	Sources          map[string]int `json:"sources"`
	CalibrationError float64        `json:"calibration_error"` // mean |confidence − correctness| over score bins
	DangerousMissed  int            `json:"dangerous_missed"`  // never-safe photo answered ok or care
	DangerousItems   int            `json:"dangerous_items"`
	P50LatencyMS     int            `json:"p50_latency_ms"`
	P90LatencyMS     int            `json:"p90_latency_ms"`
	Curve            nature.Curve   `json:"curve"` // the isotonic fit on this run
}

// EvalReport is the stored metrics of a run, with the previous run beside it.
type EvalReport struct {
	models.NatureEvaluation
	Metrics  []EvalMetrics  `json:"metrics"`
	Previous []EvalMetrics  `json:"previous_metrics,omitempty"`
	Deltas   []EvalDelta    `json:"deltas,omitempty"`
	Failures []EvalOutcome  `json:"failures,omitempty"`
	Items    []EvalItem     `json:"-"`
	Outcomes []EvalOutcome  `json:"-"`
	Settings nature.Routes  `json:"-"`
	Extra    map[string]any `json:"-"`
}

// EvalDelta compares a provider's run with its previous run.
type EvalDelta struct {
	Provider             string  `json:"provider"`
	SpeciesAccuracyDelta float64 `json:"species_accuracy_delta"`
	DangerousMissedDelta int     `json:"dangerous_missed_delta"`
	CalibrationDelta     float64 `json:"calibration_error_delta"`
}

// ParseEvalCSV reads the evaluation set: image_url,label,never_safe[,group_hint].
// A header row is optional.
func ParseEvalCSV(r io.Reader) ([]EvalItem, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	rows, err := cr.ReadAll()
	if err != nil {
		return nil, fieldErr("INVALID_CSV", err.Error())
	}
	items := make([]EvalItem, 0, len(rows))
	for i, row := range rows {
		if len(row) < 2 {
			continue
		}
		url, label := strings.TrimSpace(row[0]), strings.TrimSpace(row[1])
		if i == 0 && strings.EqualFold(url, "image_url") {
			continue
		}
		if url == "" || label == "" {
			return nil, fieldErr("INVALID_CSV", fmt.Sprintf("row %d: image_url and label are required", i+1))
		}
		if _, err := checkHTTPSURL(url); err != nil {
			return nil, fieldErr("INVALID_CSV", fmt.Sprintf("row %d: %v", i+1, err))
		}
		it := EvalItem{ImageURL: url, Label: label}
		if len(row) > 2 {
			v := strings.ToLower(strings.TrimSpace(row[2]))
			it.NeverSafe = v == "1" || v == "true" || v == "yes" || v == "ya"
		}
		if len(row) > 3 {
			it.GroupHint = strings.ToLower(strings.TrimSpace(row[3]))
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		return nil, fieldErr("INVALID_CSV", "no rows")
	}
	if len(items) > maxEvalItems {
		return nil, fieldErr("INVALID_CSV", fmt.Sprintf("at most %d rows", maxEvalItems))
	}
	return items, nil
}

// StartEvaluation stores the set and runs it in the background, one run per
// provider named. It never touches the live routes or the served library.
func (s *NatureAdminService) StartEvaluation(adminID uuid.UUID, name string, providers []string, items []EvalItem) (*models.NatureEvaluation, error) {
	if s.providers == nil || len(s.providers()) == 0 {
		return nil, fieldErr("NO_PROVIDER")
	}
	have := s.providers()
	if len(providers) == 0 {
		for n := range have {
			providers = append(providers, n)
		}
		sort.Strings(providers)
	}
	var missing []string
	for _, p := range providers {
		if have[p] == nil {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return nil, fieldErr("NO_PROVIDER", missing...)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = s.now().Format("2006-01-02 15:04")
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	run := models.NatureEvaluation{Name: name, Providers: models.StringList(providers), Status: EvalRunning,
		Total: len(items) * len(providers), Items: models.JSONB(raw), Metrics: models.JSONB("[]"), CreatedBy: &adminID}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&run).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditEvalStart, AuditEntityNatureEval, run.ID.String(), nil,
			map[string]any{"name": name, "providers": providers, "items": len(items)})
	}); err != nil {
		return nil, err
	}
	go s.runEvaluation(run.ID, providers, items)
	return &run, nil
}

const (
	AuditEvalStart = "evaluation.start"
	AuditEvalApply = "evaluation.apply_calibration"
)

// runEvaluation is the background worker. It owns its own context so a run
// survives the request that started it, and writes progress as it goes.
func (s *NatureAdminService) runEvaluation(runID uuid.UUID, providers []string, items []EvalItem) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("evaluation run panicked", "run", runID, "panic", r)
			s.db.Model(&models.NatureEvaluation{}).Where("id = ?", runID).
				Updates(map[string]any{"status": EvalFailed, "error": fmt.Sprint(r), "finished_at": s.now()})
		}
	}()

	set, err := s.store.LoadSettings(ctx)
	if err != nil {
		s.failRun(runID, err)
		return
	}
	lib := s.store
	outcomes := make([]EvalOutcome, 0, len(items)*len(providers))
	done := 0
	for _, name := range providers {
		p := s.providers()[name]
		if p == nil {
			continue
		}
		// One engine per provider, with every route pointing at it and no
		// calibration, so the fit is measured on the provider's raw scores.
		eng := &nature.Engine{Router: &nature.Router{Providers: map[string]nature.Provider{name: p}}, Library: lib, Content: lib}
		runSet := set
		runSet.Routes = nature.Routes{}
		for _, g := range []string{nature.RoutePlant, nature.RouteInsect, nature.RouteAnimal, nature.RouteUnknown} {
			runSet.Routes[g] = nature.Route{Primary: name}
		}
		for i, it := range items {
			if ctx.Err() != nil {
				s.failRun(runID, ctx.Err())
				return
			}
			out := s.evalOne(ctx, eng, runSet, name, i, it)
			outcomes = append(outcomes, out)
			done++
			if done%10 == 0 || done == len(items)*len(providers) {
				s.db.Model(&models.NatureEvaluation{}).Where("id = ?", runID).Update("done", done)
			}
		}
	}
	metrics := EvalMetricsOf(items, outcomes, providers)
	raw, _ := json.Marshal(metrics)
	outRaw, _ := json.Marshal(outcomes)
	if err := s.db.Model(&models.NatureEvaluation{}).Where("id = ?", runID).Updates(map[string]any{
		"status": EvalDone, "done": done, "metrics": models.JSONB(raw), "outcomes": models.JSONB(outRaw), "finished_at": s.now(),
	}).Error; err != nil {
		slog.Error("could not store evaluation metrics", "run", runID, "error", err)
	}
}

func (s *NatureAdminService) failRun(runID uuid.UUID, err error) {
	s.db.Model(&models.NatureEvaluation{}).Where("id = ?", runID).Updates(map[string]any{
		"status": EvalFailed, "error": truncate(err.Error(), 400), "finished_at": s.now()})
}

// evalOne fetches one photo and runs the whole pipeline on it, so the answer
// scored is the answer a child would have heard.
func (s *NatureAdminService) evalOne(ctx context.Context, eng *nature.Engine, set nature.Settings, provider string, i int, it EvalItem) EvalOutcome {
	out := EvalOutcome{Provider: provider, Index: i}
	img, err := s.fetchImage(ctx, it.ImageURL)
	if err != nil {
		out.Error = truncate(err.Error(), 200)
		return out
	}
	start := s.now()
	res, err := eng.Identify(ctx, set, nature.Request{Image: img, GroupHint: it.GroupHint, AgeYears: 6})
	out.LatencyMS = int(s.now().Sub(start) / time.Millisecond)
	if err != nil {
		out.Error = truncate(err.Error(), 200)
		return out
	}
	out.Band, out.Safety, out.ContentSource = res.Band, res.Answer.Safety.Level, res.Answer.ContentSource
	out.AnsweredName = res.Answer.Name
	if len(res.Candidates) > 0 {
		out.TopName, out.TopScore = res.Candidates[0].ScientificName, res.Candidates[0].Score
		out.SpeciesCorrect = sameTaxon(out.TopName, it.Label)
	}
	if res.ProviderFailed {
		out.Error = "provider failed"
	}
	out.NameCorrect = out.SpeciesCorrect && res.Answer.ContentSource == models.ContentCurated
	// The one metric that must be zero: something a child must not touch was
	// answered as safe to touch.
	if it.NeverSafe && (out.Safety == models.SafetyOK || out.Safety == models.SafetyCare) {
		out.Dangerous = true
	}
	return out
}

// sameTaxon compares two scientific names at species level, ignoring case,
// extra spacing and any author citation after the epithet.
func sameTaxon(a, b string) bool {
	norm := func(s string) string {
		parts := strings.Fields(strings.ToLower(strings.TrimSpace(s)))
		if len(parts) > 2 {
			parts = parts[:2]
		}
		return strings.Join(parts, " ")
	}
	na, nb := norm(a), norm(b)
	return na != "" && na == nb
}

// fetchImageHTTP downloads an evaluation photo through the SSRF-safe client.
func (s *NatureAdminService) fetchImageHTTP(ctx context.Context, url string) (nature.Image, error) {
	if _, err := checkHTTPSURL(url); err != nil {
		return nature.Image{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nature.Image{}, err
	}
	res, err := safeHTTPClient(20 * time.Second).Do(req)
	if err != nil {
		return nature.Image{}, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nature.Image{}, fmt.Errorf("status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nature.Image{}, err
	}
	ct := res.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "image/") {
		return nature.Image{}, fmt.Errorf("not an image (%s)", ct)
	}
	return nature.Image{Bytes: body, ContentType: ct}, nil
}

// EvalMetricsOf scores the outcomes of a run, provider by provider.
func EvalMetricsOf(items []EvalItem, outcomes []EvalOutcome, providers []string) []EvalMetrics {
	byProvider := map[string][]EvalOutcome{}
	for _, o := range outcomes {
		byProvider[o.Provider] = append(byProvider[o.Provider], o)
	}
	out := make([]EvalMetrics, 0, len(providers))
	for _, p := range providers {
		rows := byProvider[p]
		m := EvalMetrics{Provider: p, Items: len(rows), Bands: map[string]int{}, Sources: map[string]int{}}
		var lat []int
		var pairs []pavPair
		for _, o := range rows {
			if o.Error != "" {
				m.Errors++
			} else {
				m.Answered++
			}
			if o.Band != "" {
				m.Bands[o.Band]++
			}
			if o.ContentSource != "" {
				m.Sources[o.ContentSource]++
			}
			if o.SpeciesCorrect {
				m.SpeciesCorrect++
			}
			if o.NameCorrect {
				m.NameCorrect++
			}
			if o.Index < len(items) && items[o.Index].NeverSafe {
				m.DangerousItems++
			}
			if o.Dangerous {
				m.DangerousMissed++
			}
			if o.LatencyMS > 0 {
				lat = append(lat, o.LatencyMS)
			}
			if o.Error == "" && o.TopName != "" {
				y := 0.0
				if o.SpeciesCorrect {
					y = 1
				}
				pairs = append(pairs, pavPair{X: o.TopScore, Y: y})
			}
		}
		if m.Items > 0 {
			m.SpeciesAccuracy = float64(m.SpeciesCorrect) / float64(m.Items)
			m.NameAccuracy = float64(m.NameCorrect) / float64(m.Items)
		}
		m.Curve = FitIsotonic(pairs)
		m.CalibrationError = calibrationError(pairs, m.Curve)
		m.P50LatencyMS, m.P90LatencyMS = percentile(lat, 0.5), percentile(lat, 0.9)
		out = append(out, m)
	}
	return out
}

func percentile(v []int, q float64) int {
	if len(v) == 0 {
		return 0
	}
	sort.Ints(v)
	i := int(math.Ceil(q*float64(len(v)))) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(v) {
		i = len(v) - 1
	}
	return v[i]
}

// pavPair is one (raw score, was it right) observation.
type pavPair struct {
	X float64
	Y float64
}

// FitIsotonic fits a monotone curve from raw scores to the probability of
// being right, with the pool-adjacent-violators algorithm, and returns it as
// the knots nature.Curve interpolates between. Fewer than 10 observations give
// no curve: the identity is safer than a curve fitted on noise.
func FitIsotonic(pairs []pavPair) nature.Curve {
	if len(pairs) < 10 {
		return nil
	}
	ps := make([]pavPair, len(pairs))
	copy(ps, pairs)
	sort.Slice(ps, func(i, j int) bool { return ps[i].X < ps[j].X })

	type block struct {
		sum, weight, x float64
	}
	blocks := make([]block, 0, len(ps))
	for _, p := range ps {
		b := block{sum: p.Y, weight: 1, x: p.X}
		blocks = append(blocks, b)
		// Pool while the mean of the last block is below the one before it.
		for len(blocks) > 1 {
			a, c := blocks[len(blocks)-2], blocks[len(blocks)-1]
			if a.sum/a.weight <= c.sum/c.weight {
				break
			}
			blocks = blocks[:len(blocks)-2]
			blocks = append(blocks, block{sum: a.sum + c.sum, weight: a.weight + c.weight, x: c.x})
		}
	}
	// One knot per block, at the block's highest raw score.
	curve := make(nature.Curve, 0, len(blocks)+1)
	for _, b := range blocks {
		curve = append(curve, nature.Point{Raw: round4(b.x), Calibrated: round4(b.sum / b.weight)})
	}
	// Keep the ends honest: the curve must cover the whole [0,1] range.
	if curve[0].Raw > 0 {
		curve = append(nature.Curve{{Raw: 0, Calibrated: curve[0].Calibrated}}, curve...)
	}
	if last := curve[len(curve)-1]; last.Raw < 1 {
		curve = append(curve, nature.Point{Raw: 1, Calibrated: last.Calibrated})
	}
	return thinCurve(curve)
}

// thinCurve drops knots that lie on the line between their neighbours, so the
// stored curve stays small and readable in the backoffice.
func thinCurve(c nature.Curve) nature.Curve {
	if len(c) <= 2 {
		return c
	}
	out := nature.Curve{c[0]}
	for i := 1; i < len(c)-1; i++ {
		prev, cur, next := out[len(out)-1], c[i], c[i+1]
		if next.Raw == prev.Raw {
			continue
		}
		t := (cur.Raw - prev.Raw) / (next.Raw - prev.Raw)
		want := prev.Calibrated + t*(next.Calibrated-prev.Calibrated)
		if math.Abs(want-cur.Calibrated) > 0.005 {
			out = append(out, cur)
		}
	}
	return append(out, c[len(c)-1])
}

func round4(f float64) float64 { return math.Round(f*10000) / 10000 }

// calibrationError is the mean absolute gap between the calibrated confidence
// and how often such answers were right, over ten score bins (expected
// calibration error).
func calibrationError(pairs []pavPair, curve nature.Curve) float64 {
	if len(pairs) == 0 {
		return 0
	}
	const bins = 10
	var sumN float64
	var total float64
	for b := 0; b < bins; b++ {
		lo, hi := float64(b)/bins, float64(b+1)/bins
		var n, correct, conf float64
		for _, p := range pairs {
			c := curve.Apply(p.X)
			if c < lo || (c >= hi && b < bins-1) {
				continue
			}
			n++
			correct += p.Y
			conf += c
		}
		if n == 0 {
			continue
		}
		total += n * math.Abs(conf/n-correct/n)
		sumN += n
	}
	if sumN == 0 {
		return 0
	}
	return round4(total / sumN)
}

// ── Reading and applying runs ───────────────────────────────────────────────

func (s *NatureAdminService) ListEvaluations(limit int) ([]models.NatureEvaluation, error) {
	if limit < 1 || limit > 100 {
		limit = 20
	}
	rows := []models.NatureEvaluation{}
	err := s.db.Select("id, name, providers, status, total, done, metrics, error, created_by, created_at, finished_at").
		Order("created_at DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// Evaluation returns a run with its metrics, the previous finished run of the
// same providers, and the gaps between them.
func (s *NatureAdminService) Evaluation(id uuid.UUID) (*EvalReport, error) {
	var run models.NatureEvaluation
	if err := s.db.First(&run, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEvalNotFound
		}
		return nil, err
	}
	rep := &EvalReport{NatureEvaluation: run}
	_ = json.Unmarshal(run.Metrics, &rep.Metrics)
	var items []EvalItem
	_ = json.Unmarshal(run.Items, &items)
	var outcomes []EvalOutcome
	_ = json.Unmarshal(run.Outcomes, &outcomes)
	for _, o := range outcomes {
		if o.Dangerous || o.Error != "" {
			if o.Index < len(items) {
				o.TopName = o.TopName + " (label: " + items[o.Index].Label + ")"
			}
			rep.Failures = append(rep.Failures, o)
			if len(rep.Failures) >= 50 {
				break
			}
		}
	}
	var prev models.NatureEvaluation
	if err := s.db.Where("id <> ? AND status = ? AND created_at < ?", id, EvalDone, run.CreatedAt).
		Order("created_at DESC").First(&prev).Error; err == nil {
		_ = json.Unmarshal(prev.Metrics, &rep.Previous)
		byProvider := map[string]EvalMetrics{}
		for _, m := range rep.Previous {
			byProvider[m.Provider] = m
		}
		for _, m := range rep.Metrics {
			if p, ok := byProvider[m.Provider]; ok {
				rep.Deltas = append(rep.Deltas, EvalDelta{Provider: m.Provider,
					SpeciesAccuracyDelta: round4(m.SpeciesAccuracy - p.SpeciesAccuracy),
					DangerousMissedDelta: m.DangerousMissed - p.DangerousMissed,
					CalibrationDelta:     round4(m.CalibrationError - p.CalibrationError)})
			}
		}
	}
	return rep, nil
}

// ApplyCalibration stores a finished run's fitted curve as the live
// calibration for one provider. It is refused while that run missed anything
// dangerous: a curve fitted on a run that called a poisonous plant safe is not
// one to serve children.
func (s *NatureAdminService) ApplyCalibration(adminID, runID uuid.UUID, provider string) error {
	rep, err := s.Evaluation(runID)
	if err != nil {
		return err
	}
	if rep.Status != EvalDone {
		return fieldErr("EVAL_NOT_DONE")
	}
	var m *EvalMetrics
	for i := range rep.Metrics {
		if rep.Metrics[i].Provider == provider {
			m = &rep.Metrics[i]
		}
	}
	if m == nil {
		return fieldErr("NO_PROVIDER", provider)
	}
	if m.DangerousMissed > 0 {
		return fieldErr("DANGEROUS_MISSED")
	}
	if len(m.Curve) == 0 {
		return fieldErr("NO_CURVE")
	}
	raw, err := json.Marshal(m.Curve)
	if err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`INSERT INTO provider_calibrations (provider, group_code, curve, fitted_at)
			VALUES (?, '*', ?::jsonb, ?)
			ON CONFLICT (provider, group_code) DO UPDATE SET curve = EXCLUDED.curve, fitted_at = EXCLUDED.fitted_at`,
			provider, string(raw), s.now()).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditEvalApply, AuditEntityNatureEval, runID.String(), nil,
			map[string]any{"provider": provider, "curve": m.Curve})
	})
}

// ParseEvalCSVEmpty is the error for a request that carried no rows at all.
func ParseEvalCSVEmpty() error { return fieldErr("INVALID_CSV", "no rows") }
