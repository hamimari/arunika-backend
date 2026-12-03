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
	"net/url"
	"strconv"
	"time"
)

// DayCounter counts Pl@ntNet calls per UTC day, to stay under the free plan's
// 500 a day. Implemented on Redis in production.
type DayCounter interface {
	// Incr adds one to the count for day (UTC, "2006-01-02") and returns the
	// new total.
	Incr(ctx context.Context, day string) (int64, error)
}

// PlantNet is the Pl@ntNet v2 identify adapter. It identifies plants only.
//
// Free plan: 500 identifications a day, commercial use allowed within that
// limit. Above Guard calls in a UTC day, a free-plan adapter stops calling
// (ErrProviderUnavailable) so the router falls back, instead of being cut off
// mid-day. On the pro plan there is no guard.
type PlantNet struct {
	APIKey  string
	BaseURL string // default https://my-api.plantnet.org
	Client  *http.Client
	Counter DayCounter
	// Plan returns "free" or "pro"; read per call so a backoffice change
	// applies immediately.
	Plan func() string
	// Guard is the daily call count the free plan stops at (default 450).
	Guard int64
	Now   func() time.Time
}

func (p *PlantNet) Name() string { return ProviderPlantNet }

func (p *PlantNet) base() string {
	if p.BaseURL != "" {
		return p.BaseURL
	}
	return "https://my-api.plantnet.org"
}

type plantNetResponse struct {
	Results []struct {
		Score   float64 `json:"score"`
		Species struct {
			Name  string `json:"scientificNameWithoutAuthor"`
			Genus struct {
				Name string `json:"scientificNameWithoutAuthor"`
			} `json:"genus"`
			Family struct {
				Name string `json:"scientificNameWithoutAuthor"`
			} `json:"family"`
			CommonNames []string `json:"commonNames"`
		} `json:"species"`
		GBIF struct {
			ID string `json:"id"`
		} `json:"gbif"`
	} `json:"results"`
}

// Identify sends the photo to Pl@ntNet. Pl@ntNet answers 404 "Species not
// found" for a photo it can not place; that is an empty answer, not an error.
func (p *PlantNet) Identify(ctx context.Context, img Image, _ string) ([]Candidate, error) {
	if p.APIKey == "" {
		return nil, fmt.Errorf("%w: plantnet api key not set", ErrProviderUnavailable)
	}
	if p.Plan == nil || p.Plan() != "pro" {
		now := time.Now
		if p.Now != nil {
			now = p.Now
		}
		guard := p.Guard
		if guard <= 0 {
			guard = 450
		}
		if p.Counter != nil {
			n, err := p.Counter.Incr(ctx, now().UTC().Format("2006-01-02"))
			if err != nil {
				return nil, fmt.Errorf("%w: plantnet counter: %v", ErrProviderUnavailable, err)
			}
			if n > guard {
				return nil, fmt.Errorf("%w: plantnet free-tier guard (%d/day)", ErrProviderUnavailable, guard)
			}
		}
	}

	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	ct := img.ContentType
	if ct == "" {
		ct = "image/jpeg"
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="images"; filename="photo.jpg"`)
	h.Set("Content-Type", ct)
	part, err := w.CreatePart(h)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(img.Bytes); err != nil {
		return nil, err
	}
	if err := w.WriteField("organs", "auto"); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}

	q := url.Values{}
	q.Set("api-key", p.APIKey)
	q.Set("nb-results", "5")
	q.Set("lang", "en")
	q.Set("include-related-images", "false")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base()+"/v2/identify/all?"+q.Encode(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	client := p.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, nil // no species found
	case resp.StatusCode != http.StatusOK:
		// 401/403 (key), 429 (quota) and 5xx are all "can't answer now".
		return nil, fmt.Errorf("%w: plantnet status %d", ErrProviderUnavailable, resp.StatusCode)
	}

	var parsed plantNetResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("%w: plantnet response: %v", ErrProviderUnavailable, err)
	}
	out := make([]Candidate, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		if r.Species.Name == "" {
			continue
		}
		c := Candidate{
			Provider:       ProviderPlantNet,
			ScientificName: r.Species.Name,
			Score:          clamp01(r.Score),
			Lineage: Lineage{
				Kingdom: "Plantae",
				Family:  r.Species.Family.Name,
				Genus:   r.Species.Genus.Name,
			},
		}
		if len(r.Species.CommonNames) > 0 {
			c.CommonName = r.Species.CommonNames[0]
		}
		if id, err := strconv.ParseInt(r.GBIF.ID, 10, 64); err == nil {
			c.GbifKey = id
		}
		out = append(out, c)
	}
	return out, nil
}
