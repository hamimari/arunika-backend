package services

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseBadgeRule(t *testing.T) {
	r, err := ParseBadgeRule([]byte(`{"type":"nature_group_count","group":"insect","count":10}`))
	require.NoError(t, err)
	assert.Equal(t, BadgeRule{Type: BadgeRuleNatureGroupCount, Group: "insect", Count: 10}, *r)

	r, err = ParseBadgeRule([]byte(`{"type":"nature_card_finds","count":3}`))
	require.NoError(t, err)
	assert.Equal(t, 3, r.Count)

	for name, raw := range map[string]string{
		"unknown type":   `{"type":"huruf_letters","count":3}`,
		"no count":       `{"type":"nature_card_finds"}`,
		"group missing":  `{"type":"nature_group_count","count":2}`,
		"not json":       `nope`,
		"zero count":     `{"type":"nature_card_finds","count":0}`,
		"negative count": `{"type":"nature_card_finds","count":-1}`,
	} {
		_, err := ParseBadgeRule([]byte(raw))
		assert.True(t, errors.Is(err, ErrInvalidBadgeRule), name)
	}
}
