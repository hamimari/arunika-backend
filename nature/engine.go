package nature

import (
	"context"
	"errors"
	"strings"

	"arunika_backend/models"

	"github.com/google/uuid"
)

// Engine turns a photo into an Answer. It owns the pipeline order from the
// plan: route, call, calibrate, band, map to the library, strictest safety,
// assemble from reviewed content.
type Engine struct {
	Router  *Router
	Library Library
	Content ContentStore
	// Calibrations returns the fitted curve of a provider; nil means identity.
	Calibrations func(provider string) Curve
}

// Request is one identify call.
type Request struct {
	Image      Image
	GroupHint  string   // on-device label, e.g. "flower"
	HintLabels []string // on-device labels, used for the never-safe floor
	AgeYears   int      // the child's age, for the fact set
}

// Result is the engine's output and what the service logs.
type Result struct {
	Answer       Answer
	Band         string
	Provider     string
	FallbackUsed bool
	RouteGroup   string
	// Candidates are calibrated and sorted, for the log. Never sent to the app.
	Candidates []Candidate
	// SpeciesID is the curated species answered, if any.
	SpeciesID *uuid.UUID
	// ProviderFailed is true when providers were tried and all failed; the
	// caller refunds the quota.
	ProviderFailed bool
	// TemplateTaxon is the provider taxon that fell to a template answer, for
	// the writing queue; nil when none.
	TemplateTaxon *Candidate
}

// factor is one reason for a safety level, with the words that go with it.
type factor struct {
	level    string
	message  string
	clip     Clip
	firstAid string
	reason   string
}

// Identify runs the pipeline. A provider failure is not an error: the answer
// is then a group template and Result.ProviderFailed is set. Only an
// infrastructure error (database) is returned.
func (e *Engine) Identify(ctx context.Context, set Settings, req Request) (*Result, error) {
	res := &Result{RouteGroup: RouteGroupOf(req.GroupHint)}

	outcome, err := e.Router.Run(ctx, set.Routes, res.RouteGroup, req.Image, req.GroupHint)
	switch {
	case err == nil:
		res.Provider, res.FallbackUsed = outcome.Provider, outcome.FallbackUsed
		res.Candidates = outcome.Candidates
	case errors.Is(err, ErrNoProvider):
		// The group goes straight to its template.
	default:
		res.ProviderFailed = true
	}

	for i := range res.Candidates {
		var curve Curve
		if e.Calibrations != nil {
			curve = e.Calibrations(res.Candidates[i].Provider)
		}
		res.Candidates[i].Calibrated = curve.Apply(res.Candidates[i].Score)
	}
	SortByCalibrated(res.Candidates)
	th := set.ThresholdsFor(res.Provider)
	res.Band = BandOf(res.Candidates, th)

	// Map the candidates that matter: the top three, plus anything the safety
	// rule considers (calibrated >= safety_candidate).
	var matches []Match
	for i, c := range res.Candidates {
		if i >= 5 || (i >= 3 && c.Calibrated < th.SafetyCandidate) {
			break
		}
		m, err := MapCandidate(ctx, e.Library, c)
		if err != nil {
			return nil, err
		}
		matches = append(matches, m)
	}

	var top *Match
	if len(matches) > 0 {
		top = &matches[0]
	}

	// Curated only when we are at least somewhat sure, the species is live
	// and its current version exists.
	var curated *SpeciesRef
	var version *Version
	if top != nil && res.Band != models.BandLow && top.Species != nil && top.Species.Live {
		v, err := e.Content.CurrentVersion(ctx, top.Species.ID)
		if err != nil {
			return nil, err
		}
		if v != nil {
			curated, version = top.Species, v
		}
	}

	// The display group: the curated species', else derived from what the
	// provider reported and what the phone saw.
	group := ""
	switch {
	case curated != nil:
		group = curated.Group
	case top != nil && top.Species != nil && top.Species.Group != "":
		group = top.Species.Group
	case len(res.Candidates) > 0:
		group = DisplayGroupOf(res.Candidates[0].Lineage, req.GroupHint)
	default:
		group = DisplayGroupOf(Lineage{}, req.GroupHint)
	}
	tmpl, err := e.Content.Template(ctx, group)
	if err != nil {
		return nil, err
	}

	// Safety factors, strictest wins.
	var factors []factor
	if hint, ok := HintSafety(req.HintLabels); ok {
		factors = append(factors, factor{level: hint, reason: "on-device label"})
	}
	// The group template's level is the base of a template answer only. A
	// curated species carries its own reviewed level; applying the template
	// would make every flower as careful as the flower group.
	if tmpl != nil && curated == nil {
		factors = append(factors, factor{level: tmpl.Safety, message: tmpl.SafetyMessage, clip: tmpl.SafetyClip, reason: "group template"})
	}
	for i, m := range matches {
		considered := i == 0 || m.Candidate.Calibrated >= th.SafetyCandidate
		if !considered {
			continue
		}
		// The species' own reviewed words come before the never-safe rule's
		// borrowed template words, so a tie in level keeps the specific text.
		if m.Species != nil {
			f, err := e.speciesFactor(ctx, m.Species, "candidate "+m.Candidate.ScientificName)
			if err != nil {
				return nil, err
			}
			factors = append(factors, f)
		}
		if lvl, g, ok := NeverSafe(m.Candidate.Lineage); ok {
			factors = append(factors, e.neverSafeFactor(ctx, lvl, g))
		}
		if m.Species == nil {
			continue
		}
		if i == 0 {
			looks, err := e.Library.Lookalikes(ctx, m.Species.ID)
			if err != nil {
				return nil, err
			}
			for j := range looks {
				lf, err := e.speciesFactor(ctx, &looks[j], "look-alike of "+m.Species.ScientificName)
				if err != nil {
					return nil, err
				}
				factors = append(factors, lf)
			}
		}
	}
	winner := pickFactor(factors)

	ans := Answer{
		Band:           res.Band,
		Group:          group,
		PlantNetCredit: res.Provider == ProviderPlantNet,
	}
	ans.Safety = Safety{Level: winner.level}
	switch {
	case winner.message != "":
		ans.Safety.Message = winner.message
		ans.Safety.AudioURL = winner.clip.AudioURL()
	default:
		ans.Safety.Message = GenericSafetyMessage(winner.level)
	}
	ans.Safety.FirstAid = winner.firstAid

	if curated != nil {
		ans.ContentSource = models.ContentCurated
		id := curated.ID
		ans.SpeciesID = &id
		res.SpeciesID = &id
		ans.ARCardID = curated.ARCardID
		ans.Name = version.ChildName
		ans.NameAudioURL = version.NameClip.AudioURL()
		ans.Facts = toFacts(factsFor(version, req.AgeYears), 3)
		ans.TalkPrompt = version.TalkPrompt
		if ans.Safety.FirstAid == "" && winner.level == curated.Safety {
			ans.Safety.FirstAid = version.FirstAidNote
		}
		// The pick screen: up to three distinct live species when unsure.
		if res.Band == models.BandMedium {
			ans.Options, err = e.options(ctx, matches)
			if err != nil {
				return nil, err
			}
		}
	} else {
		ans.ContentSource = models.ContentTemplate
		ans.Name = "Makhluk alam"
		if tmpl != nil {
			ans.Name = tmpl.ChildName
			ans.Facts = toFacts(tmpl.Facts, 2)
		}
		// A provider's common name is shown only when it is reasonably sure
		// and the name passes the blocklist. It has no recording.
		if top != nil && res.Band != models.BandLow && NameAllowed(top.Candidate.CommonName) {
			ans.Name = strings.TrimSpace(top.Candidate.CommonName)
		}
		if top != nil {
			c := top.Candidate
			res.TemplateTaxon = &c
		}
	}
	res.Answer = ans
	return res, nil
}

func (e *Engine) neverSafeFactor(ctx context.Context, level, group string) factor {
	f := factor{level: level, reason: "never-safe group " + group}
	// Borrow the words of the matching template so the child hears the right
	// warning. If its level is lower than the rule's, the generic words are used.
	tmplGroup := map[string]string{"Fungi": "mushroom", "Serpentes": "reptile", "Araneae": "spider"}[group]
	if tmplGroup == "" {
		return f
	}
	if t, err := e.Content.Template(ctx, tmplGroup); err == nil && t != nil && SafetyRank(t.Safety) >= SafetyRank(level) {
		f.message, f.clip = t.SafetyMessage, t.SafetyClip
	}
	return f
}

func (e *Engine) speciesFactor(ctx context.Context, sp *SpeciesRef, reason string) (factor, error) {
	level := sp.Safety
	if sp.NeverSafe {
		level = Strictest(level, models.SafetyNoTouch)
	}
	f := factor{level: level, reason: reason}
	if sp.Live {
		v, err := e.Content.CurrentVersion(ctx, sp.ID)
		if err != nil {
			return f, err
		}
		if v != nil {
			f.message, f.clip, f.firstAid = v.SafetyMessage, v.SafetyClip, v.FirstAidNote
		}
	}
	return f, nil
}

// pickFactor returns the most severe factor. Among equals the earlier one
// wins, so the top candidate's own words are used when nothing is stricter.
func pickFactor(fs []factor) factor {
	if len(fs) == 0 {
		return factor{level: models.SafetyCare}
	}
	best := fs[0]
	for _, f := range fs[1:] {
		if SafetyRank(f.level) > SafetyRank(best.level) {
			best = f
		}
	}
	if SafetyRank(best.level) > SafetyRank(models.SafetyPoisonEat) {
		best.level, best.message = models.SafetyPoisonEat, ""
	}
	return best
}

func (e *Engine) options(ctx context.Context, matches []Match) ([]Option, error) {
	var out []Option
	seen := map[uuid.UUID]bool{}
	for _, m := range matches {
		if m.Species == nil || !m.Species.Live || seen[m.Species.ID] {
			continue
		}
		v, err := e.Content.CurrentVersion(ctx, m.Species.ID)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		seen[m.Species.ID] = true
		out = append(out, Option{SpeciesID: m.Species.ID, Name: v.ChildName})
		if len(out) == 3 {
			break
		}
	}
	return out, nil
}

// ErrSpeciesNotLive is returned by AnswerFor for a species that is missing,
// still a draft, or has no current version.
var ErrSpeciesNotLive = errors.New("species is not live")

// FaceDetector is the optional server-side face check (settings
// require_server_face_check). No implementation ships yet; the on-device check
// is the guard until one is configured.
type FaceDetector interface {
	HasFace(ctx context.Context, img Image) (bool, error)
}

// AnswerFor assembles the curated answer for one live species the child chose
// on the pick screen. The safety is still the strictest of the species and its
// look-alikes. The caller must not let it fall below the level of the answer
// the child was shown first.
func (e *Engine) AnswerFor(ctx context.Context, id uuid.UUID, ageYears int) (*Answer, error) {
	sp, err := e.Library.ByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if sp == nil || !sp.Live {
		return nil, ErrSpeciesNotLive
	}
	v, err := e.Content.CurrentVersion(ctx, sp.ID)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrSpeciesNotLive
	}
	f, err := e.speciesFactor(ctx, sp, "chosen species")
	if err != nil {
		return nil, err
	}
	factors := []factor{f}
	looks, err := e.Library.Lookalikes(ctx, sp.ID)
	if err != nil {
		return nil, err
	}
	for i := range looks {
		lf, err := e.speciesFactor(ctx, &looks[i], "look-alike of "+sp.ScientificName)
		if err != nil {
			return nil, err
		}
		factors = append(factors, lf)
	}
	winner := pickFactor(factors)
	sid := sp.ID
	ans := &Answer{
		Band:          models.BandHigh, // the child confirmed it
		ContentSource: models.ContentCurated,
		Group:         sp.Group,
		SpeciesID:     &sid,
		ARCardID:      sp.ARCardID,
		Name:          v.ChildName,
		NameAudioURL:  v.NameClip.AudioURL(),
		Facts:         toFacts(factsFor(v, ageYears), 3),
		TalkPrompt:    v.TalkPrompt,
		Safety:        Safety{Level: winner.level, FirstAid: winner.firstAid},
	}
	if winner.message != "" {
		ans.Safety.Message = winner.message
		ans.Safety.AudioURL = winner.clip.AudioURL()
	} else {
		ans.Safety.Message = GenericSafetyMessage(winner.level)
	}
	if ans.Safety.FirstAid == "" && winner.level == sp.Safety {
		ans.Safety.FirstAid = v.FirstAidNote
	}
	return ans, nil
}
