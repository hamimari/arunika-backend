package nature

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"

	"arunika_backend/models"

	"github.com/google/uuid"
)

// Clip is a line of text with the URL of its recorded narration. The URL is
// entered in the backoffice; no text-to-speech runs in this system.
type Clip struct {
	Text     string `json:"text"`
	URL      string `json:"url"`
	TextHash string `json:"text_hash"`
}

// TextHash is the hash stored with a clip when its URL is set.
func TextHash(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:8])
}

// Stale reports whether the text changed after the URL was set, so the
// recording no longer says what the text says.
func (c Clip) Stale() bool { return c.URL != "" && c.TextHash != TextHash(c.Text) }

// Missing reports whether a non-empty text has no recording.
func (c Clip) Missing() bool { return strings.TrimSpace(c.Text) != "" && c.URL == "" }

// AudioURL returns the URL to play, or "" when there is none or it is stale.
// A stale clip is never played: the child must not hear old words.
func (c Clip) AudioURL() string {
	if c.URL == "" || c.Stale() {
		return ""
	}
	return c.URL
}

// Version is the child-facing content of a species.
type Version struct {
	ChildName     string
	NameClip      Clip
	SafetyMessage string
	SafetyClip    Clip
	FirstAidNote  string
	TalkPrompt    string
	FactsYoung    []Clip
	FactsOlder    []Clip
}

// GroupTemplate is the answer for a group when the library has no live entry.
type GroupTemplate struct {
	Group         string
	ChildName     string
	Safety        string
	NeverSafe     bool
	SafetyMessage string
	SafetyClip    Clip
	Facts         []Clip
}

// ContentStore reads child-facing content.
type ContentStore interface {
	// CurrentVersion returns the current version of a LIVE species, or nil
	// when the species is not live or has no version. A draft is never served.
	CurrentVersion(ctx context.Context, speciesID uuid.UUID) (*Version, error)
	// Template returns the template of a group, or nil.
	Template(ctx context.Context, group string) (*GroupTemplate, error)
}

// Fact is one fact with its recording.
type Fact struct {
	Text     string `json:"text"`
	AudioURL string `json:"audio_url,omitempty"`
}

// Safety is what the child and parent are told about danger.
type Safety struct {
	Level    string `json:"level"`
	Message  string `json:"message"`
	AudioURL string `json:"audio_url,omitempty"`
	FirstAid string `json:"first_aid,omitempty"` // for the parent, never read to the child
}

// Option is a look-alike the child can choose on the pick screen.
type Option struct {
	SpeciesID uuid.UUID `json:"species_id"`
	Name      string    `json:"name"`
}

// Answer is everything the app shows and plays. It is assembled only from
// library rows and group templates; no provider text, score or model output
// is in it, except a common name that passed NameAllowed on a template answer.
type Answer struct {
	Band          string     `json:"band"`
	ContentSource string     `json:"content_source"`
	Group         string     `json:"group"`
	SpeciesID     *uuid.UUID `json:"species_id,omitempty"`
	ARCardID      *uuid.UUID `json:"ar_card_id,omitempty"`
	Name          string     `json:"name"`
	NameAudioURL  string     `json:"name_audio_url,omitempty"`
	Facts         []Fact     `json:"facts"`
	TalkPrompt    string     `json:"talk_prompt,omitempty"`
	Safety        Safety     `json:"safety"`
	Options       []Option   `json:"options,omitempty"`
	// PlantNetCredit asks the app to show "Identifikasi tumbuhan oleh Pl@ntNet".
	PlantNetCredit bool `json:"plantnet_credit,omitempty"`
}

// GenericSafetyMessage is the fallback words for a level when no reviewed
// message applies (for example a never-safe rule that raised the level above
// what the template says). Written once here and reviewed with the code.
func GenericSafetyMessage(level string) string {
	switch level {
	case models.SafetyOK:
		return "Boleh dilihat. Cuci tangan setelah menyentuh ya."
	case models.SafetyCare:
		return "Lihat saja ya. Hati-hati dan tanya Ayah atau Ibu dulu."
	case models.SafetyNoTouch:
		return "Jangan dipegang ya. Panggil Ayah atau Ibu."
	default:
		return "Jangan dipegang dan jangan dimakan. Panggil Ayah atau Ibu."
	}
}

var blockedWords = []string{
	"damn", "shit", "fuck", "bitch", "kill", "dead", "death", "die ", "sex", "porn", "nude", "naked",
	"bunuh", "mati", "telanjang", "porno", "bangsat", "kontol", "memek", "tolol", "setan",
}

// NameAllowed reports whether a provider's common name may be shown as the
// name of a template answer: short, only letters, spaces and hyphens, and
// none of the blocked words. Anything else falls back to the group name.
func NameAllowed(name string) bool {
	name = strings.TrimSpace(name)
	if n := len([]rune(name)); n < 2 || n > 40 {
		return false
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && r != ' ' && r != '-' && r != '\'' {
			return false
		}
	}
	lower := strings.ToLower(name) + " "
	for _, w := range blockedWords {
		if strings.Contains(lower, w) {
			return false
		}
	}
	return true
}

// factsFor returns the fact set for the child's age (3-6 young, 7-9 older),
// falling back to the other set when one is empty.
func factsFor(v *Version, ageYears int) []Clip {
	young, older := v.FactsYoung, v.FactsOlder
	if ageYears >= 7 {
		if len(older) > 0 {
			return older
		}
		return young
	}
	if len(young) > 0 {
		return young
	}
	return older
}

func toFacts(clips []Clip, limit int) []Fact {
	out := make([]Fact, 0, len(clips))
	for _, c := range clips {
		if strings.TrimSpace(c.Text) == "" {
			continue
		}
		out = append(out, Fact{Text: c.Text, AudioURL: c.AudioURL()})
		if limit > 0 && len(out) == limit {
			break
		}
	}
	return out
}
