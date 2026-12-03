package nature

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"sort"
	"strings"
	"sync"
	"time"
)

// BioCLIP is the adapter for the self-hosted nature-clip service: BioCLIP 2
// (or BioCLIP v1) exported to ONNX, running on the internal network. It
// classifies a photo against the label set the library defines, so every
// candidate it returns is a taxon we can answer about or walk up from.
//
// The service holds the model and the cached text embeddings of the label set;
// this adapter sends the photo and the label-set version it expects, and the
// service rebuilds the embeddings when that version is new to it.
type BioCLIP struct {
	// BaseURL of nature-clip, e.g. http://nature-clip:8000. Internal only.
	BaseURL string
	Client  *http.Client
	// Labels returns the label set the library wants classified, together with
	// a version string that changes whenever the set changes.
	Labels func(ctx context.Context, group string) (LabelSet, error)
	Now    func() time.Time

	mu       sync.Mutex
	pushedAt map[string]string // route group → label-set version last pushed
}

// LabelSet is what nature-clip classifies against: one entry per taxon the
// library can answer about, plus the group prompts that give the model
// something to fall back to.
type LabelSet struct {
	Version string  `json:"version"`
	Labels  []Label `json:"labels"`
}

// Label is one classifiable taxon. Prompt is the text the model embeds; it is
// built from the scientific name and the common group words, never from
// provider text.
type Label struct {
	Key            string `json:"key"` // "gbif:1234" or the scientific name
	ScientificName string `json:"scientific_name"`
	GbifKey        int64  `json:"gbif_key,omitempty"`
	Group          string `json:"group,omitempty"`
	Prompt         string `json:"prompt"`
	Kingdom        string `json:"kingdom,omitempty"`
	Phylum         string `json:"phylum,omitempty"`
	Class          string `json:"class,omitempty"`
	Order          string `json:"order,omitempty"`
	Family         string `json:"family,omitempty"`
	Genus          string `json:"genus,omitempty"`
}

func (b *BioCLIP) Name() string { return ProviderBioCLIP }

func (b *BioCLIP) client() *http.Client {
	if b.Client != nil {
		return b.Client
	}
	return &http.Client{Timeout: 4 * time.Second}
}

func (b *BioCLIP) base() string {
	if b.BaseURL != "" {
		return strings.TrimRight(b.BaseURL, "/")
	}
	return "http://nature-clip:8000"
}

// classifyResponse is nature-clip's answer. Scores are softmax probabilities
// over the label set, best first.
type classifyResponse struct {
	LabelsVersion string `json:"labels_version"`
	Model         string `json:"model"`
	Results       []struct {
		Key   string  `json:"key"`
		Score float64 `json:"score"`
	} `json:"results"`
	// NeedLabels is set when the service does not have the label-set version
	// the request asked for.
	NeedLabels bool `json:"need_labels"`
}

// Identify classifies one photo. A service that does not know the label-set
// version yet is given it once and the photo is sent again; anything else that
// goes wrong is ErrProviderUnavailable, so the router can fall back.
func (b *BioCLIP) Identify(ctx context.Context, img Image, group string) ([]Candidate, error) {
	if b.Labels == nil {
		return nil, fmt.Errorf("%w: no label set", ErrProviderUnavailable)
	}
	set, err := b.Labels(ctx, group)
	if err != nil {
		return nil, fmt.Errorf("%w: labels: %v", ErrProviderUnavailable, err)
	}
	if len(set.Labels) == 0 {
		return nil, ErrProviderUnavailable
	}
	byKey := make(map[string]Label, len(set.Labels))
	for _, l := range set.Labels {
		byKey[l.Key] = l
	}

	res, err := b.classify(ctx, img, group, set.Version)
	if err != nil {
		return nil, err
	}
	if res.NeedLabels || res.LabelsVersion != set.Version {
		if err := b.pushLabels(ctx, group, set); err != nil {
			return nil, err
		}
		if res, err = b.classify(ctx, img, group, set.Version); err != nil {
			return nil, err
		}
		if res.NeedLabels {
			return nil, fmt.Errorf("%w: label set was not accepted", ErrProviderUnavailable)
		}
	}

	out := make([]Candidate, 0, len(res.Results))
	for _, r := range res.Results {
		l, ok := byKey[r.Key]
		if !ok {
			// A key we did not send: the service is on another label set.
			continue
		}
		out = append(out, Candidate{
			Provider:       ProviderBioCLIP,
			GbifKey:        l.GbifKey,
			ScientificName: l.ScientificName,
			Score:          r.Score,
			Lineage: Lineage{Kingdom: l.Kingdom, Phylum: l.Phylum, Class: l.Class,
				Order: l.Order, Family: l.Family, Genus: l.Genus},
		})
	}
	if len(out) == 0 {
		return nil, ErrProviderUnavailable
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out, nil
}

func (b *BioCLIP) classify(ctx context.Context, img Image, group, version string) (*classifyResponse, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="image"; filename="photo.jpg"`)
	ct := img.ContentType
	if ct == "" {
		ct = "image/jpeg"
	}
	h.Set("Content-Type", ct)
	part, err := w.CreatePart(h)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	if _, err := part.Write(img.Bytes); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	_ = w.WriteField("labels_version", version)
	_ = w.WriteField("group", group)
	_ = w.WriteField("top_k", "5")
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base()+"/classify", &body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, err := b.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	// 409 is the service's way of saying it has another label set.
	if res.StatusCode == http.StatusConflict {
		return &classifyResponse{NeedLabels: true}, nil
	}
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%w: status %d", ErrProviderUnavailable, res.StatusCode)
	}
	var out classifyResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	return &out, nil
}

// pushLabels sends the label set so the service can embed it. The embeddings
// are the expensive part, so this happens only when the version changes, which
// is when a species goes live or comes down.
func (b *BioCLIP) pushLabels(ctx context.Context, group string, set LabelSet) error {
	b.mu.Lock()
	if b.pushedAt == nil {
		b.pushedAt = map[string]string{}
	}
	b.mu.Unlock()

	raw, err := json.Marshal(set)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base()+"/labels", bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := b.client().Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%w: labels status %d", ErrProviderUnavailable, res.StatusCode)
	}
	b.mu.Lock()
	b.pushedAt[group] = set.Version
	b.mu.Unlock()
	return nil
}

// GroupPrompt is the wording a label gets when it has no better one: BioCLIP
// answers a prompt, so the prompt is part of the label set and is reviewed
// with the code, never taken from a provider.
func GroupPrompt(group, scientificName string) string {
	noun := map[string]string{
		"flower": "a flower", "tree": "a tree", "plant": "a plant", "insect": "an insect",
		"bird": "a bird", "mammal": "a mammal", "reptile": "a reptile", "amphibian": "an amphibian",
		"fish": "a fish", "spider": "a spider", "mushroom": "a mushroom", "pet": "a pet animal",
		"farm": "a farm animal",
	}[group]
	if noun == "" {
		noun = "a living thing"
	}
	if scientificName == "" {
		return "a photo of " + noun
	}
	return fmt.Sprintf("a photo of %s, %s", scientificName, noun)
}
