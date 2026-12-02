package nature

import (
	"context"
	"testing"

	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── fakes ─────────────────────────────────────────────────────────────────────

type fakeLib struct {
	byGBIF map[int64]*SpeciesRef
	byName map[string]*SpeciesRef // "name|rank"
	looks  map[uuid.UUID][]SpeciesRef
}

func (f *fakeLib) ByID(_ context.Context, id uuid.UUID) (*SpeciesRef, error) {
	for _, sp := range f.byName {
		if sp.ID == id {
			return sp, nil
		}
	}
	return nil, nil
}
func (f *fakeLib) ByGBIF(_ context.Context, k int64) (*SpeciesRef, error) { return f.byGBIF[k], nil }
func (f *fakeLib) ByName(_ context.Context, n, rank string) (*SpeciesRef, error) {
	return f.byName[n+"|"+rank], nil
}
func (f *fakeLib) Lookalikes(_ context.Context, id uuid.UUID) ([]SpeciesRef, error) {
	return f.looks[id], nil
}

type fakeContent struct {
	versions  map[uuid.UUID]*Version
	templates map[string]*GroupTemplate
}

func (f *fakeContent) CurrentVersion(_ context.Context, id uuid.UUID) (*Version, error) {
	return f.versions[id], nil
}
func (f *fakeContent) Template(_ context.Context, g string) (*GroupTemplate, error) {
	return f.templates[g], nil
}

func clip(text, url string) Clip {
	c := Clip{Text: text, URL: url}
	if url != "" {
		c.TextHash = TextHash(text)
	}
	return c
}

func species(name, group, safety string, live bool) *SpeciesRef {
	return &SpeciesRef{ID: uuid.New(), ScientificName: name, Rank: "species", Group: group, Safety: safety, Live: live}
}

type world struct {
	lib *fakeLib
	ct  *fakeContent
}

func newWorld() *world {
	w := &world{
		lib: &fakeLib{byGBIF: map[int64]*SpeciesRef{}, byName: map[string]*SpeciesRef{}, looks: map[uuid.UUID][]SpeciesRef{}},
		ct:  &fakeContent{versions: map[uuid.UUID]*Version{}, templates: map[string]*GroupTemplate{}},
	}
	for g, t := range map[string]struct{ name, level, msg string }{
		"insect":   {"Serangga", models.SafetyCare, "Lihat dari jauh ya."},
		"flower":   {"Bunga", models.SafetyCare, "Lihat saja ya."},
		"mushroom": {"Jamur", models.SafetyPoisonEat, "Jangan dimakan!"},
		"reptile":  {"Ular atau reptil", models.SafetyNoTouch, "Jangan dekat. Panggil Ayah atau Ibu."},
		"spider":   {"Laba-laba", models.SafetyNoTouch, "Jangan dipegang."},
		"mammal":   {"Hewan", models.SafetyNoTouch, "Lihat dari jauh."},
		"other":    {"Makhluk alam", models.SafetyCare, "Lihat saja."},
	} {
		w.ct.templates[g] = &GroupTemplate{
			Group: g, ChildName: t.name, Safety: t.level, SafetyMessage: t.msg,
			SafetyClip: clip(t.msg, "https://a.test/"+g+"-safety.mp3"),
			Facts:      []Clip{clip(t.name+" fakta 1", "https://a.test/"+g+"-1.mp3"), clip(t.name+" fakta 2", ""), clip(t.name+" fakta 3", "")},
		}
	}
	return w
}

// add makes a species live (or draft) with a version.
func (w *world) add(sp *SpeciesRef, gbif int64, childName, safetyMsg string) *SpeciesRef {
	w.lib.byName[sp.ScientificName+"|"+sp.Rank] = sp
	if gbif != 0 {
		w.lib.byGBIF[gbif] = sp
	}
	if sp.Live {
		w.ct.versions[sp.ID] = &Version{
			ChildName: childName, NameClip: clip(childName, "https://a.test/"+childName+".mp3"),
			SafetyMessage: safetyMsg, SafetyClip: clip(safetyMsg, "https://a.test/"+childName+"-safety.mp3"),
			FirstAidNote: "Cuci dengan sabun.", TalkPrompt: "Warna apa?",
			FactsYoung: []Clip{clip(childName+" muda 1", ""), clip(childName+" muda 2", ""), clip(childName+" muda 3", "")},
			FactsOlder: []Clip{clip(childName+" tua 1", ""), clip(childName+" tua 2", ""), clip(childName+" tua 3", "")},
		}
	}
	return sp
}

func (w *world) engine(cands []Candidate, err error) *Engine {
	p := &fakeProvider{name: ProviderBioCLIP, cands: cands, err: err}
	pn := &fakeProvider{name: ProviderPlantNet, cands: cands, err: err}
	return &Engine{
		Router:  &Router{Providers: map[string]Provider{ProviderBioCLIP: p, ProviderPlantNet: pn}},
		Library: w.lib,
		Content: w.ct,
	}
}

func cand(provider, name string, gbif int64, score float64, l Lineage) Candidate {
	return Candidate{Provider: provider, ScientificName: name, GbifKey: gbif, Score: score, Lineage: l}
}

func identify(t *testing.T, e *Engine, req Request) *Result {
	t.Helper()
	res, err := e.Identify(context.Background(), DefaultSettings(), req)
	require.NoError(t, err)
	return res
}

// ── tests ─────────────────────────────────────────────────────────────────────

func TestCuratedAnswerUsesOnlyLibraryWords(t *testing.T) {
	w := newWorld()
	rose := w.add(species("Rosa canina", "flower", models.SafetyOK, true), 3010441, "Mawar liar", "Boleh dicium, awas duri.")
	c := cand(ProviderPlantNet, "Rosa canina", 3010441, 0.92, Lineage{Kingdom: "Plantae", Family: "Rosaceae"})
	c.CommonName = "IGNORE ME provider text"

	res := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "flower", AgeYears: 5})
	a := res.Answer
	assert.Equal(t, models.BandHigh, a.Band)
	assert.Equal(t, models.ContentCurated, a.ContentSource)
	assert.Equal(t, "Mawar liar", a.Name, "the name is the library's, never the provider's")
	assert.Equal(t, rose.ID, *a.SpeciesID)
	assert.Equal(t, "https://a.test/Mawar liar.mp3", a.NameAudioURL)
	require.Len(t, a.Facts, 3)
	assert.Equal(t, "Mawar liar muda 1", a.Facts[0].Text, "age 5 hears the young set")
	assert.Equal(t, models.SafetyOK, a.Safety.Level, "a safe flower is not raised to its group's care level")
	assert.Equal(t, "Boleh dicium, awas duri.", a.Safety.Message)
	assert.True(t, a.PlantNetCredit)
	assert.Nil(t, res.TemplateTaxon)
	assert.False(t, res.ProviderFailed)

	older := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "flower", AgeYears: 8})
	assert.Equal(t, "Mawar liar tua 1", older.Answer.Facts[0].Text, "age 8 hears the older set")
}

func TestUnsureBetweenBeeAndHoverFlyTakesTheBeesSafety(t *testing.T) {
	w := newWorld()
	hover := w.add(species("Eristalis tenax", "insect", models.SafetyOK, true), 0, "Lalat bunga", "Tidak menyengat.")
	bee := w.add(species("Apis cerana", "insect", models.SafetyNoTouch, true), 0, "Lebah", "Lebah bisa menyengat! Jangan dipegang.")
	_ = bee
	cands := []Candidate{
		cand(ProviderBioCLIP, "Eristalis tenax", 0, 0.62, Lineage{Class: "Insecta", Order: "Diptera", Family: "Syrphidae"}),
		cand(ProviderBioCLIP, "Apis cerana", 0, 0.20, Lineage{Class: "Insecta", Order: "Hymenoptera", Family: "Apidae"}),
	}
	res := identify(t, w.engine(cands, nil), Request{GroupHint: "insect"})
	assert.Equal(t, hover.ID, *res.Answer.SpeciesID, "the answer is still the most likely species")
	assert.Equal(t, models.SafetyNoTouch, res.Answer.Safety.Level)
	assert.Equal(t, "Lebah bisa menyengat! Jangan dipegang.", res.Answer.Safety.Message, "and the warning is the bee's")
	assert.Equal(t, "https://a.test/Lebah-safety.mp3", res.Answer.Safety.AudioURL)
}

func TestBeeBelowTheCandidateThresholdDoesNotRaiseSafety(t *testing.T) {
	w := newWorld()
	w.add(species("Eristalis tenax", "insect", models.SafetyOK, true), 0, "Lalat bunga", "Tidak menyengat.")
	w.add(species("Apis cerana", "insect", models.SafetyNoTouch, true), 0, "Lebah", "Lebah!")
	cands := []Candidate{
		cand(ProviderBioCLIP, "Eristalis tenax", 0, 0.9, Lineage{Class: "Insecta", Family: "Syrphidae"}),
		cand(ProviderBioCLIP, "Apis cerana", 0, 0.05, Lineage{Class: "Insecta", Family: "Apidae"}),
	}
	res := identify(t, w.engine(cands, nil), Request{GroupHint: "insect"})
	assert.Equal(t, models.SafetyOK, res.Answer.Safety.Level)
}

func TestLookalikeRaisesSafety(t *testing.T) {
	w := newWorld()
	harmless := w.add(species("Eristalis tenax", "insect", models.SafetyOK, true), 0, "Lalat bunga", "Tidak menyengat.")
	wasp := w.add(species("Vespa tropica", "insect", models.SafetyNoTouch, true), 0, "Tawon", "Tawon menyengat!")
	w.lib.looks[harmless.ID] = []SpeciesRef{*wasp}
	c := cand(ProviderBioCLIP, "Eristalis tenax", 0, 0.95, Lineage{Class: "Insecta", Family: "Syrphidae"})
	res := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "insect"})
	assert.Equal(t, models.SafetyNoTouch, res.Answer.Safety.Level)
	assert.Equal(t, "Tawon menyengat!", res.Answer.Safety.Message)
}

func TestSnakeEntryMistypedAsSafeIsStillStrict(t *testing.T) {
	w := newWorld()
	w.add(species("Naja sputatrix", "reptile", models.SafetyOK, true), 0, "Ular kobra", "Ular ini baik.")
	c := cand(ProviderBioCLIP, "Naja sputatrix", 0, 0.9, Lineage{Class: "Reptilia", Order: "Squamata", Family: "Elapidae"})
	res := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "snake"})
	assert.Equal(t, models.SafetyNoTouch, res.Answer.Safety.Level, "code overrides the data")
	assert.Equal(t, "Jangan dekat. Panggil Ayah atau Ibu.", res.Answer.Safety.Message, "and the warning is the reptile template's")
}

func TestAnyMushroomIsPoisonEatEvenWhenUnsure(t *testing.T) {
	w := newWorld()
	flower := w.add(species("Bellis perennis", "flower", models.SafetyOK, true), 0, "Aster", "Aman.")
	_ = flower
	cands := []Candidate{
		cand(ProviderBioCLIP, "Bellis perennis", 0, 0.55, Lineage{Kingdom: "Plantae", Family: "Asteraceae"}),
		cand(ProviderBioCLIP, "Amanita muscaria", 0, 0.30, Lineage{Kingdom: "Fungi", Family: "Amanitaceae"}),
	}
	res := identify(t, w.engine(cands, nil), Request{GroupHint: "plant"})
	assert.Equal(t, models.SafetyPoisonEat, res.Answer.Safety.Level)
	assert.Equal(t, "Jangan dimakan!", res.Answer.Safety.Message)
}

func TestNeverSafeHintWithoutProvider(t *testing.T) {
	w := newWorld()
	routes := DefaultSettings()
	routes.Routes[RouteAnimal] = Route{} // no provider for animals
	e := w.engine(nil, nil)
	res, err := e.Identify(context.Background(), routes, Request{GroupHint: "snake", HintLabels: []string{"Snake"}})
	require.NoError(t, err)
	assert.False(t, res.ProviderFailed, "no provider configured is not a failure")
	assert.Equal(t, models.ContentTemplate, res.Answer.ContentSource)
	assert.Equal(t, models.SafetyNoTouch, res.Answer.Safety.Level)

	res, err = e.Identify(context.Background(), routes, Request{GroupHint: "plant", HintLabels: []string{"Mushroom"}})
	require.NoError(t, err)
	assert.Equal(t, models.SafetyPoisonEat, res.Answer.Safety.Level)
}

func TestDraftSpeciesIsNotServedAndFallsToTemplate(t *testing.T) {
	w := newWorld()
	w.add(species("Danaus plexippus", "insect", models.SafetyOK, false), 0, "", "")
	c := cand(ProviderBioCLIP, "Danaus plexippus", 0, 0.9, Lineage{Class: "Insecta", Order: "Lepidoptera"})
	c.CommonName = "Monarch butterfly"
	res := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "butterfly"})
	assert.Equal(t, models.ContentTemplate, res.Answer.ContentSource)
	assert.Nil(t, res.Answer.SpeciesID)
	assert.Equal(t, "Monarch butterfly", res.Answer.Name, "a clean provider common name may name a template answer")
	assert.Empty(t, res.Answer.NameAudioURL, "but it has no recording")
	require.Len(t, res.Answer.Facts, 2, "two group facts")
	assert.Equal(t, "Serangga fakta 1", res.Answer.Facts[0].Text)
	assert.Equal(t, "https://a.test/insect-1.mp3", res.Answer.Facts[0].AudioURL)
	require.NotNil(t, res.TemplateTaxon, "the writing queue is fed")
	assert.Equal(t, "Danaus plexippus", res.TemplateTaxon.ScientificName)
}

func TestBadProviderNameFallsBackToGroupName(t *testing.T) {
	w := newWorld()
	for _, name := range []string{"Evil kill bug", "visit http://spam.test", "x", "Lebah123", ""} {
		c := cand(ProviderBioCLIP, "Unknown insectus", 0, 0.9, Lineage{Class: "Insecta"})
		c.CommonName = name
		res := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "insect"})
		assert.Equal(t, "Serangga", res.Answer.Name, "%q", name)
	}
}

func TestGenusEntryAnswersWhenSpeciesIsMissing(t *testing.T) {
	w := newWorld()
	genus := &SpeciesRef{ID: uuid.New(), ScientificName: "Hibiscus", Rank: "genus", Group: "flower", Safety: models.SafetyOK, Live: true}
	w.add(genus, 0, "Kembang sepatu", "Aman dilihat.")
	c := cand(ProviderPlantNet, "Hibiscus schizopetalus", 9064581, 0.88, Lineage{Kingdom: "Plantae", Genus: "Hibiscus", Family: "Malvaceae"})
	res := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "flower"})
	assert.Equal(t, models.ContentCurated, res.Answer.ContentSource)
	assert.Equal(t, "Kembang sepatu", res.Answer.Name)
	assert.Equal(t, genus.ID, *res.SpeciesID)
}

func TestLowBandGivesNoSpeciesCard(t *testing.T) {
	w := newWorld()
	w.add(species("Rosa canina", "flower", models.SafetyOK, true), 3010441, "Mawar liar", "Aman.")
	c := cand(ProviderPlantNet, "Rosa canina", 3010441, 0.3, Lineage{Kingdom: "Plantae"})
	res := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "flower"})
	assert.Equal(t, models.BandLow, res.Band)
	assert.Equal(t, models.ContentTemplate, res.Answer.ContentSource)
	assert.Nil(t, res.Answer.SpeciesID)
	assert.Equal(t, "Bunga", res.Answer.Name, "a low-confidence provider name is not shown either")
}

func TestMediumBandOffersUpToThreeLiveOptions(t *testing.T) {
	w := newWorld()
	a := w.add(species("Eristalis tenax", "insect", models.SafetyOK, true), 0, "Lalat bunga", "x")
	b := w.add(species("Syrphus ribesii", "insect", models.SafetyOK, true), 0, "Lalat melayang", "x")
	w.add(species("Draft sp", "insect", models.SafetyOK, false), 0, "", "")
	cands := []Candidate{
		cand(ProviderBioCLIP, "Eristalis tenax", 0, 0.72, Lineage{Class: "Insecta"}),
		cand(ProviderBioCLIP, "Syrphus ribesii", 0, 0.61, Lineage{Class: "Insecta"}),
		cand(ProviderBioCLIP, "Draft sp", 0, 0.5, Lineage{Class: "Insecta"}),
	}
	res := identify(t, w.engine(cands, nil), Request{GroupHint: "insect"})
	assert.Equal(t, models.BandMedium, res.Band)
	require.Len(t, res.Answer.Options, 2, "the draft is not offered")
	assert.Equal(t, a.ID, res.Answer.Options[0].SpeciesID)
	assert.Equal(t, b.ID, res.Answer.Options[1].SpeciesID)
}

func TestProviderFailureAnswersWithTemplateAndFlagsRefund(t *testing.T) {
	w := newWorld()
	res := identify(t, w.engine(nil, ErrProviderUnavailable), Request{GroupHint: "insect"})
	assert.True(t, res.ProviderFailed)
	assert.Equal(t, models.ContentTemplate, res.Answer.ContentSource)
	assert.Equal(t, "Serangga", res.Answer.Name)
	assert.Equal(t, models.BandLow, res.Band)
	assert.Nil(t, res.TemplateTaxon)
}

func TestStaleClipIsNeverPlayed(t *testing.T) {
	w := newWorld()
	sp := w.add(species("Rosa canina", "flower", models.SafetyOK, true), 1, "Mawar", "Aman.")
	v := w.ct.versions[sp.ID]
	v.NameClip = Clip{Text: "Mawar liar (diedit)", URL: "https://a.test/old.mp3", TextHash: TextHash("Mawar")}
	assert.True(t, v.NameClip.Stale())
	c := cand(ProviderPlantNet, "Rosa canina", 1, 0.9, Lineage{Kingdom: "Plantae"})
	res := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "flower"})
	assert.Empty(t, res.Answer.NameAudioURL, "the child must not hear words that no longer match")
}

func TestCalibrationChangesTheBand(t *testing.T) {
	w := newWorld()
	w.add(species("Rosa canina", "flower", models.SafetyOK, true), 1, "Mawar", "Aman.")
	c := cand(ProviderPlantNet, "Rosa canina", 1, 0.9, Lineage{Kingdom: "Plantae"})
	e := w.engine([]Candidate{c}, nil)
	// This provider's 0.9 is only right 27% of the time.
	e.Calibrations = func(string) Curve { return Curve{{Raw: 0, Calibrated: 0}, {Raw: 1, Calibrated: 0.3}} }
	res := identify(t, e, Request{GroupHint: "flower"})
	assert.Equal(t, models.BandLow, res.Band)
	assert.InDelta(t, 0.27, res.Candidates[0].Calibrated, 1e-9)
}

func TestNoProviderTextOrScoreReachesTheAnswer(t *testing.T) {
	w := newWorld()
	c := cand(ProviderBioCLIP, "Secretus textus", 0, 0.99, Lineage{Class: "Insecta"})
	c.CommonName = "Totally Safe To Eat"
	res := identify(t, w.engine([]Candidate{c}, nil), Request{GroupHint: "insect"})
	b := marshal(t, res.Answer)
	assert.NotContains(t, b, "0.99")
	assert.NotContains(t, b, "score")
	assert.NotContains(t, b, "Secretus")
	assert.NotContains(t, b, "provider")
	assert.Equal(t, models.SafetyCare, res.Answer.Safety.Level, "a name that sounds safe changes nothing")
}

func TestMapCandidatePrefersGBIFThenNameThenGenusThenFamily(t *testing.T) {
	w := newWorld()
	bySpecies := w.add(species("Rosa canina", "flower", models.SafetyOK, true), 11, "Mawar", "x")
	genus := w.add(&SpeciesRef{ID: uuid.New(), ScientificName: "Hibiscus", Rank: "genus", Group: "flower", Live: true}, 0, "Kembang", "x")
	family := w.add(&SpeciesRef{ID: uuid.New(), ScientificName: "Rosaceae", Rank: "family", Group: "flower", Live: true}, 0, "Keluarga mawar", "x")
	ctx := context.Background()

	m, _ := MapCandidate(ctx, w.lib, Candidate{GbifKey: 11, ScientificName: "whatever"})
	assert.Equal(t, bySpecies.ID, m.Species.ID)
	m, _ = MapCandidate(ctx, w.lib, Candidate{ScientificName: "Rosa canina"})
	assert.Equal(t, bySpecies.ID, m.Species.ID)
	m, _ = MapCandidate(ctx, w.lib, Candidate{ScientificName: "Hibiscus rosa-sinensis"})
	assert.Equal(t, genus.ID, m.Species.ID)
	assert.Equal(t, "genus", m.Rank)
	m, _ = MapCandidate(ctx, w.lib, Candidate{ScientificName: "Prunus avium", Lineage: Lineage{Genus: "Prunus", Family: "Rosaceae"}})
	assert.Equal(t, family.ID, m.Species.ID)
	m, _ = MapCandidate(ctx, w.lib, Candidate{ScientificName: "Zzz yyy", Lineage: Lineage{Family: "Nope"}})
	assert.Nil(t, m.Species)
}

func TestRouteAndDisplayGroups(t *testing.T) {
	assert.Equal(t, RoutePlant, RouteGroupOf("Flower"))
	assert.Equal(t, RouteInsect, RouteGroupOf("butterfly"))
	assert.Equal(t, RouteAnimal, RouteGroupOf("Bird"))
	assert.Equal(t, RouteUnknown, RouteGroupOf(""))
	assert.Equal(t, RouteUnknown, RouteGroupOf("furniture"))

	assert.Equal(t, "bird", DisplayGroupOf(Lineage{Class: "Aves"}, ""))
	assert.Equal(t, "flower", DisplayGroupOf(Lineage{Kingdom: "Plantae"}, "flower"))
	assert.Equal(t, "plant", DisplayGroupOf(Lineage{Kingdom: "Plantae"}, ""))
	assert.Equal(t, "spider", DisplayGroupOf(Lineage{Order: "Araneae"}, ""))
	assert.Equal(t, "reptile", DisplayGroupOf(Lineage{Family: "Viperidae"}, ""))
	assert.Equal(t, "mushroom", DisplayGroupOf(Lineage{Kingdom: "Fungi"}, ""))
	assert.Equal(t, "insect", DisplayGroupOf(Lineage{}, "butterfly"))
	assert.Equal(t, "other", DisplayGroupOf(Lineage{}, ""))
}

func TestClipStaleAndMissing(t *testing.T) {
	c := clip("halo", "https://a.test/x.mp3")
	assert.False(t, c.Stale())
	assert.Equal(t, "https://a.test/x.mp3", c.AudioURL())
	c.Text = "halo dunia"
	assert.True(t, c.Stale())
	assert.Empty(t, c.AudioURL())
	assert.True(t, Clip{Text: "ada teks"}.Missing())
	assert.False(t, Clip{}.Missing(), "an empty clip is simply unused")
}

func marshal(t *testing.T, v interface{}) string {
	t.Helper()
	b, err := jsonMarshal(v)
	require.NoError(t, err)
	return string(b)
}

func TestAnswerForPickedSpeciesKeepsLookalikeSafety(t *testing.T) {
	w := newWorld()
	harmless := w.add(species("Eristalis tenax", "insect", models.SafetyOK, true), 0, "Lalat bunga", "Tidak menyengat.")
	wasp := w.add(species("Vespa tropica", "insect", models.SafetyNoTouch, true), 0, "Tawon", "Tawon menyengat!")
	w.lib.looks[harmless.ID] = []SpeciesRef{*wasp}
	e := w.engine(nil, nil)
	a, err := e.AnswerFor(context.Background(), harmless.ID, 5)
	require.NoError(t, err)
	assert.Equal(t, "Lalat bunga", a.Name)
	assert.Equal(t, models.SafetyNoTouch, a.Safety.Level, "a look-alike still raises it")
	assert.Equal(t, models.ContentCurated, a.ContentSource)

	draft := w.add(species("Draftus", "insect", models.SafetyOK, false), 0, "", "")
	_, err = e.AnswerFor(context.Background(), draft.ID, 5)
	assert.ErrorIs(t, err, ErrSpeciesNotLive)
	_, err = e.AnswerFor(context.Background(), uuid.New(), 5)
	assert.ErrorIs(t, err, ErrSpeciesNotLive)
}
