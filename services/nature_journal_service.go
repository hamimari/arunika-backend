package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrNatureSpeciesNotSaveable = errors.New("species was not part of this identification")
	ErrMissionNotFound          = errors.New("mission not found")
	ErrMissionNotDone           = errors.New("mission is not finished")
)

const natureWeeklyMissions = 3

// NatureSaveInput is the body of POST …/nature/journal.
type NatureSaveInput struct {
	ClientID         uuid.UUID `json:"client_id"`
	IdentificationID uuid.UUID `json:"identification_id"`
	SpeciesID        uuid.UUID `json:"species_id"`
	PlaceLabel       string    `json:"place_label"`
}

type NatureEntryView struct {
	ID           uuid.UUID `json:"id"`
	SpeciesID    uuid.UUID `json:"species_id"`
	Name         string    `json:"name"`
	Group        string    `json:"group"`
	SafetyLevel  string    `json:"safety_level"`
	PlaceLabel   string    `json:"place_label"`
	TimesFound   int       `json:"times_found"`
	FirstFoundAt time.Time `json:"first_found_at"`
	LastFoundAt  time.Time `json:"last_found_at"`
	HasCard      bool      `json:"has_card"`
}

type NatureLevelUp struct {
	Level int `json:"level"`
}

type NatureMissionView struct {
	MissionID   uuid.UUID  `json:"mission_id"`
	Code        string     `json:"code"`
	Title       string     `json:"title"`
	Progress    int        `json:"progress"`
	Count       int        `json:"count"`
	Completed   bool       `json:"completed"`
	Claimed     bool       `json:"claimed"`
	StickerCode string     `json:"sticker_code,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// NatureCardMatch is the Kartu Koleksi link of a saved species. It carries no
// price and no purchase action, ever.
type NatureCardMatch struct {
	ARCardID uuid.UUID `json:"ar_card_id"`
	Title    string    `json:"title"`
	Owned    bool      `json:"owned"`
	NewFind  bool      `json:"new_find"`
}

type NatureSaveResult struct {
	Entry          NatureEntryView     `json:"entry"`
	LevelUp        *NatureLevelUp      `json:"level_up"`
	NewBadges      []models.Badge      `json:"new_badges"`
	MissionUpdates []NatureMissionView `json:"mission_updates"`
	CardMatch      *NatureCardMatch    `json:"card_match"`
}

type NatureJournal struct {
	Entries  []NatureEntryView   `json:"entries"`
	Species  int                 `json:"species_count"`
	Level    int                 `json:"level"`
	NextAt   *int                `json:"next_level_at"`
	Badges   []models.Badge      `json:"badges"`
	Missions []NatureMissionView `json:"missions"`
}

// natureLevel is the explorer level: how many thresholds the count has reached.
func natureLevel(count int, thresholds []int) int {
	lvl := 0
	for _, t := range thresholds {
		if count >= t {
			lvl++
		}
	}
	return lvl
}

func natureNextAt(count int, thresholds []int) *int {
	for _, t := range thresholds {
		if count < t {
			n := t
			return &n
		}
	}
	return nil
}

// weekStart is the Monday (Asia/Jakarta) of t's week, as a date.
func weekStart(t time.Time) time.Time {
	t = t.In(growthTZ)
	back := (int(t.Weekday()) + 6) % 7
	d := t.AddDate(0, 0, -back)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
}

type missionRule struct {
	Group string `json:"group"`
	Count int    `json:"count"`
}

// missionMatches: "plant" counts flowers and trees too; any other group must
// match exactly; no group matches everything.
func missionMatches(rule missionRule, group string) bool {
	switch {
	case rule.Group == "":
		return true
	case rule.Group == "plant":
		return group == "plant" || group == "flower" || group == "tree"
	default:
		return rule.Group == group
	}
}

// weeklyMissions picks this week's three missions for a child from the active
// list: stable for the week, different between children and weeks.
func weeklyMissions(active []models.NatureMission, childID uuid.UUID, week time.Time) []models.NatureMission {
	type scored struct {
		m models.NatureMission
		h uint64
	}
	var all []scored
	for _, m := range active {
		h := fnv.New64a()
		fmt.Fprintf(h, "%s|%s|%s", childID, week.Format("2006-01-02"), m.Code)
		all = append(all, scored{m, h.Sum64()})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].h < all[j].h })
	out := make([]models.NatureMission, 0, natureWeeklyMissions)
	for i := 0; i < len(all) && i < natureWeeklyMissions; i++ {
		out = append(out, all[i].m)
	}
	return out
}

// ensureMissions makes sure the child has this week's rows and returns them.
func (s *NatureService) ensureMissions(tx *gorm.DB, childID uuid.UUID, week time.Time) ([]NatureMissionView, error) {
	var active []models.NatureMission
	if err := tx.Where("active = TRUE").Order("code").Find(&active).Error; err != nil {
		return nil, err
	}
	chosen := weeklyMissions(active, childID, week)
	var views []NatureMissionView
	for _, m := range chosen {
		var rule missionRule
		if json.Unmarshal(m.Rule, &rule) != nil || rule.Count < 1 {
			continue
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.ChildNatureMission{
			ChildID: childID, MissionID: m.ID, WeekStart: week,
		}).Error; err != nil {
			return nil, err
		}
		var row models.ChildNatureMission
		if err := tx.Where("child_id = ? AND mission_id = ? AND week_start = ?", childID, m.ID, week).First(&row).Error; err != nil {
			return nil, err
		}
		views = append(views, missionView(m, rule, row))
	}
	return views, nil
}

func missionView(m models.NatureMission, rule missionRule, row models.ChildNatureMission) NatureMissionView {
	return NatureMissionView{
		MissionID: m.ID, Code: m.Code, Title: m.Title, Progress: row.Progress, Count: rule.Count,
		Completed: row.CompletedAt != nil, Claimed: row.ClaimedAt != nil, StickerCode: m.StickerCode, CompletedAt: row.CompletedAt,
	}
}

// SaveToJournal saves a found species. It is idempotent on ClientID. Entry,
// level, badges, missions and the card find are written in one transaction.
func (s *NatureService) SaveToJournal(ctx context.Context, userID, childID uuid.UUID, in NatureSaveInput) (*NatureSaveResult, error) {
	if _, err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	if err := s.access.Check(userID); err != nil {
		return nil, err
	}
	if in.ClientID == uuid.Nil {
		return nil, ErrClientIDConflict
	}

	// A replay returns the stored response untouched.
	var saved struct {
		ChildID  uuid.UUID
		Response []byte
	}
	if err := s.db.Raw(`SELECT child_id, response FROM nature_journal_saves WHERE client_id = ?`, in.ClientID).Scan(&saved).Error; err != nil {
		return nil, err
	}
	if saved.ChildID != uuid.Nil {
		if saved.ChildID != childID {
			return nil, ErrClientIDConflict
		}
		var prev NatureSaveResult
		if err := json.Unmarshal(saved.Response, &prev); err == nil {
			return &prev, nil
		}
	}

	set, err := s.library.LoadSettings(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.identification(userID, childID, in.IdentificationID)
	if err != nil {
		return nil, err
	}
	if !identificationAllows(row, in.SpeciesID) {
		return nil, ErrNatureSpeciesNotSaveable
	}
	var sp models.NatureSpecies
	if err := s.db.Where("id = ? AND status = ?", in.SpeciesID, models.SpeciesLive).First(&sp).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNatureSpeciesNotSaveable
		}
		return nil, err
	}

	var result *NatureSaveResult
	err = s.db.Transaction(func(tx *gorm.DB) error {
		now := s.now()
		week := weekStart(now)

		var before models.NatureJournalEntry
		hadBefore := tx.Where("child_id = ? AND species_id = ? AND deleted_at IS NULL", childID, sp.ID).First(&before).Error == nil
		foundThisWeek := hadBefore && !before.LastFoundAt.Before(week)

		var countBefore int64
		if err := tx.Model(&models.NatureJournalEntry{}).Where("child_id = ? AND deleted_at IS NULL", childID).Count(&countBefore).Error; err != nil {
			return err
		}

		var entry models.NatureJournalEntry
		if err := tx.Raw(`
			INSERT INTO nature_journal_entries (child_id, species_id, place_label, times_found, first_found_at, last_found_at)
			VALUES (?, ?, ?, 1, ?, ?)
			ON CONFLICT (child_id, species_id) DO UPDATE SET
				times_found    = CASE WHEN nature_journal_entries.deleted_at IS NULL THEN nature_journal_entries.times_found + 1 ELSE 1 END,
				first_found_at = CASE WHEN nature_journal_entries.deleted_at IS NULL THEN nature_journal_entries.first_found_at ELSE EXCLUDED.first_found_at END,
				last_found_at  = EXCLUDED.last_found_at,
				place_label    = CASE WHEN EXCLUDED.place_label <> '' THEN EXCLUDED.place_label ELSE nature_journal_entries.place_label END,
				deleted_at     = NULL
			RETURNING *`, childID, sp.ID, truncate(in.PlaceLabel, 60), now, now).Scan(&entry).Error; err != nil {
			return err
		}

		countAfter := countBefore
		if !hadBefore {
			countAfter++
		}
		var levelUp *NatureLevelUp
		if lvl := natureLevel(int(countAfter), set.LevelThresholds); lvl > natureLevel(int(countBefore), set.LevelThresholds) {
			levelUp = &NatureLevelUp{Level: lvl}
		}

		newBadges, err := s.badges.Evaluate(tx, childID, "nature")
		if err != nil {
			return err
		}

		updates, err := s.advanceMissions(tx, childID, week, sp.GroupCode, foundThisWeek, now)
		if err != nil {
			return err
		}

		card, err := s.cardMatch(tx, userID, childID, sp)
		if err != nil {
			return err
		}
		if card != nil && card.NewFind {
			// Badges that count card finds must see the new row.
			more, err := s.badges.Evaluate(tx, childID, "nature")
			if err != nil {
				return err
			}
			newBadges = append(newBadges, more...)
		}

		name, err := s.speciesName(tx, sp.ID)
		if err != nil {
			return err
		}
		result = &NatureSaveResult{
			Entry: NatureEntryView{
				ID: entry.ID, SpeciesID: sp.ID, Name: name, Group: sp.GroupCode, SafetyLevel: sp.SafetyLevel,
				PlaceLabel: entry.PlaceLabel, TimesFound: entry.TimesFound, FirstFoundAt: entry.FirstFoundAt,
				LastFoundAt: entry.LastFoundAt, HasCard: sp.ARCardID != nil,
			},
			LevelUp: levelUp, NewBadges: orEmptyBadges(newBadges), MissionUpdates: updates, CardMatch: card,
		}
		body, err := json.Marshal(result)
		if err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO nature_journal_saves (client_id, child_id, response) VALUES (?, ?, ?)
			ON CONFLICT (client_id) DO NOTHING`, in.ClientID, childID, body).Error
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func orEmptyBadges(b []models.Badge) []models.Badge {
	if b == nil {
		return []models.Badge{}
	}
	return b
}

// identificationAllows: a species may be saved only if the identification
// offered it, answered it or the child picked it.
func identificationAllows(row *models.NatureIdentification, speciesID uuid.UUID) bool {
	if row.ChildPickID != nil && *row.ChildPickID == speciesID {
		return true
	}
	if row.SpeciesID != nil && *row.SpeciesID == speciesID {
		return true
	}
	var logged struct {
		Offered []uuid.UUID `json:"offered"`
	}
	_ = json.Unmarshal(row.Candidates, &logged)
	for _, o := range logged.Offered {
		if o == speciesID {
			return true
		}
	}
	return false
}

func (s *NatureService) speciesName(tx *gorm.DB, speciesID uuid.UUID) (string, error) {
	var names []string
	err := tx.Raw(`SELECT v.child_name FROM nature_species sp
		JOIN nature_species_versions v ON v.id = sp.current_version_id WHERE sp.id = ?`, speciesID).Scan(&names).Error
	if err != nil || len(names) == 0 {
		return "", err
	}
	return names[0], nil
}

// advanceMissions adds one to every unfinished mission of this week whose rule
// matches the species group, unless the species was already found this week.
func (s *NatureService) advanceMissions(tx *gorm.DB, childID uuid.UUID, week time.Time, group string, foundThisWeek bool, now time.Time) ([]NatureMissionView, error) {
	views, err := s.ensureMissions(tx, childID, week)
	if err != nil {
		return nil, err
	}
	updates := []NatureMissionView{}
	if foundThisWeek {
		return updates, nil
	}
	for _, v := range views {
		if v.Completed {
			continue
		}
		var m models.NatureMission
		if err := tx.First(&m, "id = ?", v.MissionID).Error; err != nil {
			return nil, err
		}
		var rule missionRule
		_ = json.Unmarshal(m.Rule, &rule)
		if !missionMatches(rule, group) {
			continue
		}
		v.Progress++
		if v.Progress >= v.Count {
			v.Completed = true
			t := now
			v.CompletedAt = &t
		}
		if err := tx.Model(&models.ChildNatureMission{}).
			Where("child_id = ? AND mission_id = ? AND week_start = ?", childID, v.MissionID, week).
			Updates(map[string]interface{}{"progress": v.Progress, "completed_at": v.CompletedAt}).Error; err != nil {
			return nil, err
		}
		updates = append(updates, v)
	}
	return updates, nil
}

// cardMatch links a saved species to its Kartu Koleksi card. Access to Tanya
// Alam needs an active Akses Premium subscription, which unlocks every card,
// so a caller who got this far owns it; the check stays because the rule is
// about the card, not about the subscription.
func (s *NatureService) cardMatch(tx *gorm.DB, userID, childID uuid.UUID, sp models.NatureSpecies) (*NatureCardMatch, error) {
	if sp.ARCardID == nil {
		return nil, nil
	}
	var cards []struct {
		Title  string
		Hidden bool
	}
	if err := tx.Raw(`SELECT title, hidden FROM ar_cards WHERE id = ?`, *sp.ARCardID).Scan(&cards).Error; err != nil {
		return nil, err
	}
	if len(cards) == 0 || cards[0].Hidden {
		return nil, nil
	}
	owned, err := s.arAccess.HasActiveSubscription(userID)
	if err != nil {
		return nil, err
	}
	match := &NatureCardMatch{ARCardID: *sp.ARCardID, Title: cards[0].Title, Owned: owned}
	if !owned {
		return match, nil
	}
	res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.ChildCardFind{ChildID: childID, ARCardID: *sp.ARCardID})
	if res.Error != nil {
		return nil, res.Error
	}
	match.NewFind = res.RowsAffected == 1
	return match, nil
}

// Journal returns the child's entries, level, badges and this week's missions.
func (s *NatureService) Journal(ctx context.Context, userID, childID uuid.UUID) (*NatureJournal, error) {
	if _, err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	if err := s.access.Check(userID); err != nil {
		return nil, err
	}
	set, err := s.library.LoadSettings(ctx)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID           uuid.UUID
		SpeciesID    uuid.UUID
		ChildName    string
		GroupCode    string
		SafetyLevel  string
		PlaceLabel   string
		TimesFound   int
		FirstFoundAt time.Time
		LastFoundAt  time.Time
		HasCard      bool
	}
	err = s.db.Raw(`
		SELECT e.id, e.species_id, v.child_name, sp.group_code, sp.safety_level, e.place_label, e.times_found,
		       e.first_found_at, e.last_found_at, (sp.ar_card_id IS NOT NULL) AS has_card
		FROM nature_journal_entries e
		JOIN nature_species sp ON sp.id = e.species_id
		JOIN nature_species_versions v ON v.id = sp.current_version_id
		WHERE e.child_id = ? AND e.deleted_at IS NULL
		ORDER BY e.last_found_at DESC`, childID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := &NatureJournal{Entries: make([]NatureEntryView, 0, len(rows))}
	for _, r := range rows {
		out.Entries = append(out.Entries, NatureEntryView{
			ID: r.ID, SpeciesID: r.SpeciesID, Name: r.ChildName, Group: r.GroupCode, SafetyLevel: r.SafetyLevel,
			PlaceLabel: r.PlaceLabel, TimesFound: r.TimesFound, FirstFoundAt: r.FirstFoundAt, LastFoundAt: r.LastFoundAt, HasCard: r.HasCard,
		})
	}
	out.Species = len(out.Entries)
	out.Level = natureLevel(out.Species, set.LevelThresholds)
	out.NextAt = natureNextAt(out.Species, set.LevelThresholds)
	if out.Badges, err = s.badges.BadgesOf(childID, "nature"); err != nil {
		return nil, err
	}
	out.Badges = orEmptyBadges(out.Badges)
	if out.Missions, err = s.ensureMissions(s.db, childID, weekStart(s.now())); err != nil {
		return nil, err
	}
	if out.Missions == nil {
		out.Missions = []NatureMissionView{}
	}
	return out, nil
}

// ClaimMission marks a finished mission of this week as claimed and returns
// its sticker. Claiming twice returns the same result.
func (s *NatureService) ClaimMission(userID, childID, missionID uuid.UUID) (*NatureMissionView, error) {
	if _, err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	if err := s.access.Check(userID); err != nil {
		return nil, err
	}
	week := weekStart(s.now())
	var out *NatureMissionView
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row models.ChildNatureMission
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("child_id = ? AND mission_id = ? AND week_start = ?", childID, missionID, week).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrMissionNotFound
		}
		if err != nil {
			return err
		}
		var m models.NatureMission
		if err := tx.First(&m, "id = ?", missionID).Error; err != nil {
			return err
		}
		var rule missionRule
		_ = json.Unmarshal(m.Rule, &rule)
		if row.CompletedAt == nil || row.Progress < rule.Count {
			return ErrMissionNotDone
		}
		if row.ClaimedAt == nil {
			now := s.now()
			row.ClaimedAt = &now
			if err := tx.Model(&row).Where("child_id = ? AND mission_id = ? AND week_start = ?", childID, missionID, week).
				Update("claimed_at", now).Error; err != nil {
				return err
			}
		}
		v := missionView(m, rule, row)
		out = &v
		return nil
	})
	return out, err
}

// Test hooks: the pure helpers of the weekly missions.
func WeeklyMissionCodesForTest(active []models.NatureMission, childID uuid.UUID, week time.Time) []string {
	var out []string
	for _, m := range weeklyMissions(active, childID, week) {
		out = append(out, m.Code)
	}
	return out
}

func WeekStartForTest(t time.Time) time.Time { return weekStart(t) }
