package services

import (
	"encoding/json"
	"errors"
	"fmt"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Badge rule types. A rule is a JSON object with a "type" and the fields that
// type needs. Add a type here, in ParseBadgeRule and in count, together.
const (
	BadgeRuleNatureGroupCount = "nature_group_count" // {group, count}: distinct species of a group found
	BadgeRuleNatureCardFinds  = "nature_card_finds"  // {count}: Kartu Koleksi cards found in nature
)

// BadgeRule is a parsed badge rule.
type BadgeRule struct {
	Type  string `json:"type"`
	Group string `json:"group,omitempty"`
	Count int    `json:"count"`
}

// ErrInvalidBadgeRule means a badge rule is malformed or of an unknown type.
var ErrInvalidBadgeRule = errors.New("invalid badge rule")

// ParseBadgeRule validates raw and returns the rule.
func ParseBadgeRule(raw []byte) (*BadgeRule, error) {
	var r BadgeRule
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidBadgeRule, err)
	}
	if r.Count < 1 {
		return nil, fmt.Errorf("%w: count must be at least 1", ErrInvalidBadgeRule)
	}
	switch r.Type {
	case BadgeRuleNatureGroupCount:
		if r.Group == "" {
			return nil, fmt.Errorf("%w: group is required", ErrInvalidBadgeRule)
		}
	case BadgeRuleNatureCardFinds:
	default:
		return nil, fmt.Errorf("%w: unknown type %q", ErrInvalidBadgeRule, r.Type)
	}
	return &r, nil
}

// BadgeService awards badges to children.
type BadgeService struct{ db *gorm.DB }

func NewBadgeService(db *gorm.DB) *BadgeService { return &BadgeService{db: db} }

// Evaluate awards every active badge of feature whose rule childID now meets
// and returns only the badges newly earned. Call it inside the transaction
// that changed the counted data, so the count it reads includes that change.
// A badge with a rule that no longer parses is skipped, not fatal.
func (s *BadgeService) Evaluate(tx *gorm.DB, childID uuid.UUID, feature string) ([]models.Badge, error) {
	var badges []models.Badge
	if err := tx.Where("feature = ? AND active = TRUE", feature).
		Where("id NOT IN (?)", tx.Model(&models.ChildBadge{}).Select("badge_id").Where("child_id = ?", childID)).
		Order("sort ASC, code ASC").Find(&badges).Error; err != nil {
		return nil, err
	}
	var earned []models.Badge
	for _, b := range badges {
		rule, err := ParseBadgeRule(b.Rule)
		if err != nil {
			continue
		}
		n, err := s.count(tx, childID, rule)
		if err != nil {
			return nil, err
		}
		if n < rule.Count {
			continue
		}
		// ON CONFLICT DO NOTHING keeps a concurrent evaluation from awarding twice;
		// only the call that inserted the row reports it as new.
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&models.ChildBadge{ChildID: childID, BadgeID: b.ID})
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 1 {
			earned = append(earned, b)
		}
	}
	return earned, nil
}

func (s *BadgeService) count(tx *gorm.DB, childID uuid.UUID, rule *BadgeRule) (int, error) {
	var n int64
	var err error
	switch rule.Type {
	case BadgeRuleNatureGroupCount:
		err = tx.Raw(`SELECT COUNT(DISTINCT e.species_id)
			FROM nature_journal_entries e
			JOIN nature_species s ON s.id = e.species_id
			WHERE e.child_id = ? AND e.deleted_at IS NULL AND s.group_code = ?`,
			childID, rule.Group).Scan(&n).Error
	case BadgeRuleNatureCardFinds:
		err = tx.Model(&models.ChildCardFind{}).Where("child_id = ?", childID).Count(&n).Error
	}
	return int(n), err
}

// BadgesOf lists the badges childID has earned, newest first.
func (s *BadgeService) BadgesOf(childID uuid.UUID, feature string) ([]models.Badge, error) {
	var out []models.Badge
	err := s.db.Joins("JOIN child_badges cb ON cb.badge_id = badges.id").
		Where("cb.child_id = ? AND badges.feature = ?", childID, feature).
		Order("cb.earned_at DESC").Find(&out).Error
	return out, err
}
