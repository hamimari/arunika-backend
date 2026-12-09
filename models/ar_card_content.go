package models

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// ErrInvalidCardContent wraps every rejection of an AR card's learning content,
// so a handler can answer 400 and show the message to the admin.
var ErrInvalidCardContent = errors.New("invalid card content")

// Limits keep the content inside the card detail design.
const (
	MaxArCardFacts      = 5
	maxFactTextLen      = 160
	maxEnglishNameLen   = 60
	maxInfoTileValueLen = 24
	maxMediaURLLen      = 2048
	defaultFactIcon     = "star"
)

// factIcons are the keys the app knows how to draw.
var factIcons = map[string]bool{"fur": true, "friends": true, "water": true, "food": true, "home": true, "star": true}

// ArCardFact is one "Fakta seru" on the card detail page.
type ArCardFact struct {
	Text     string `json:"text"`
	Icon     string `json:"icon"`
	AudioURL string `json:"audio_url"`
}

// ArCardFacts is stored as a JSONB array and is never null, neither in the
// database nor in a response.
type ArCardFacts []ArCardFact

func (f ArCardFacts) MarshalJSON() ([]byte, error) {
	if f == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]ArCardFact(f))
}

func (f ArCardFacts) Value() (driver.Value, error) {
	b, err := f.MarshalJSON()
	return string(b), err
}

func (f *ArCardFacts) Scan(src interface{}) error {
	var raw []byte
	switch v := src.(type) {
	case nil:
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return fmt.Errorf("cannot read facts from %T", src)
	}
	facts := []ArCardFact{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &facts); err != nil {
			return err
		}
	}
	if facts == nil { // the stored value was a JSON null
		facts = []ArCardFact{}
	}
	*f = facts
	return nil
}

// NormalizeContent trims the learning content, fills in the default icon and
// rejects anything the app could not show safely.
func (c *ArCards) NormalizeContent() error {
	for _, field := range []struct {
		name  string
		value *string
		max   int
	}{
		{"english_name", &c.EnglishName, maxEnglishNameLen},
		{"habitat", &c.Habitat, maxInfoTileValueLen},
		{"food", &c.Food, maxInfoTileValueLen},
		{"height", &c.Height, maxInfoTileValueLen},
	} {
		*field.value = strings.TrimSpace(*field.value)
		if utf8.RuneCountInString(*field.value) > field.max {
			return invalidContent("%s is longer than %d characters", field.name, field.max)
		}
	}
	if err := normalizeMediaURL("english_audio_url", &c.EnglishAudioURL); err != nil {
		return err
	}
	if len(c.Facts) > MaxArCardFacts {
		return invalidContent("at most %d facts", MaxArCardFacts)
	}
	for i := range c.Facts {
		fact := &c.Facts[i]
		fact.Text = strings.TrimSpace(fact.Text)
		if fact.Text == "" {
			return invalidContent("fact %d has no text", i+1)
		}
		if utf8.RuneCountInString(fact.Text) > maxFactTextLen {
			return invalidContent("fact %d is longer than %d characters", i+1, maxFactTextLen)
		}
		if fact.Icon = strings.TrimSpace(fact.Icon); fact.Icon == "" {
			fact.Icon = defaultFactIcon
		}
		if !factIcons[fact.Icon] {
			return invalidContent("fact %d has an unknown icon", i+1)
		}
		if err := normalizeMediaURL(fmt.Sprintf("fact %d audio_url", i+1), &fact.AudioURL); err != nil {
			return err
		}
	}
	return nil
}

// normalizeMediaURL accepts an empty value or a plain https URL.
func normalizeMediaURL(name string, value *string) error {
	*value = strings.TrimSpace(*value)
	if *value == "" {
		return nil
	}
	u, err := url.Parse(*value)
	if err != nil || len(*value) > maxMediaURLLen || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return invalidContent("%s must be an https URL", name)
	}
	return nil
}

func invalidContent(format string, args ...interface{}) error {
	return fmt.Errorf("%w: "+format, append([]interface{}{ErrInvalidCardContent}, args...)...)
}
