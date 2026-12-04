package services

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

var (
	ErrTipNotFound       = errors.New("tip not found")
	ErrTipPublisherOnly  = errors.New("only a publisher can make a tip live")
	ErrReportUserMissing = errors.New("user not found")
)

// ReportAdminService serves the backoffice tip editor, health and support
// views.
type ReportAdminService struct {
	db     *gorm.DB
	redis  *redis.Client
	audit  *AuditService
	report *ReportService
	now    func() time.Time
}

func NewReportAdminService(db *gorm.DB, rdb *redis.Client, audit *AuditService, report *ReportService) *ReportAdminService {
	return &ReportAdminService{db: db, redis: rdb, audit: audit, report: report, now: time.Now}
}

// TipInput is the editable part of a tip.
type TipInput struct {
	Feature string   `json:"feature"`
	Rule    string   `json:"rule"`
	Letters []string `json:"letters"`
	Age     *int     `json:"age"`
	Text    string   `json:"text"`
	MinAge  *int     `json:"min_age"`
	MaxAge  *int     `json:"max_age"`
	Status  string   `json:"status"`
}

// TipView is a tip as the backoffice sees it.
type TipView struct {
	ID int64 `json:"id"`
	TipInput
	ReviewedBy *string    `json:"reviewed_by"`
	ReviewedAt *time.Time `json:"reviewed_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

var tipRulesByFeature = map[string][]string{
	models.TipFeatureHuruf: {models.TipRuleHurufConfusion, models.TipRuleHurufNextLetter},
	models.TipFeatureAngka: {models.TipRuleAngkaAge},
	models.TipFeatureUmum:  {models.TipRuleUmum},
}

// validateTip normalises in and returns the field errors.
func validateTip(in *TipInput) []FieldError {
	var errs []FieldError
	fail := func(field, msg string) { errs = append(errs, FieldError{Path: field, Code: msg}) }

	rules, ok := tipRulesByFeature[in.Feature]
	if !ok {
		fail("feature", "must be huruf, angka or umum")
	}
	valid := false
	for _, r := range rules {
		valid = valid || r == in.Rule
	}
	if ok && !valid {
		fail("rule", "does not belong to this feature")
	}

	letters := []string{}
	seen := map[string]bool{}
	for _, l := range in.Letters {
		l = strings.ToUpper(strings.TrimSpace(l))
		if !validLetter(l) || seen[l] {
			fail("letters", "must be distinct letters A-Z")
			break
		}
		seen[l] = true
		letters = append(letters, l)
	}
	in.Letters = letters
	switch {
	case in.Rule == models.TipRuleHurufConfusion && len(letters) != 0 && len(letters) != 2:
		fail("letters", "give a pair of letters or none")
	case in.Rule == models.TipRuleHurufNextLetter && len(letters) > 1:
		fail("letters", "give one letter or none")
	case in.Rule != models.TipRuleHurufConfusion && in.Rule != models.TipRuleHurufNextLetter && len(letters) > 0:
		fail("letters", "this rule takes no letters")
	}
	if in.Age != nil && (in.Rule != models.TipRuleAngkaAge || *in.Age < 3 || *in.Age > 6) {
		fail("age", "only for the Angka age rule, 3 to 6")
	}
	in.Text = strings.TrimSpace(in.Text)
	if n := utf8.RuneCountInString(in.Text); n < 10 || n > 280 {
		fail("text", "must be 10 to 280 characters")
	} else if bad := unknownPlaceholders(in.Text, in.Rule); len(bad) > 0 {
		fail("text", "unknown placeholder "+strings.Join(bad, ", "))
	}
	for field, v := range map[string]*int{"min_age": in.MinAge, "max_age": in.MaxAge} {
		if v != nil && (*v < 2 || *v > 8) {
			fail(field, "must be 2 to 8")
		}
	}
	if in.MinAge != nil && in.MaxAge != nil && *in.MinAge > *in.MaxAge {
		fail("max_age", "must not be below the minimum")
	}
	if in.Status != models.TipStatusDraft && in.Status != models.TipStatusReview && in.Status != models.TipStatusLive {
		fail("status", "must be draft, review or live")
	}
	sort.SliceStable(errs, func(i, j int) bool { return errs[i].Path < errs[j].Path })
	return errs
}

func (s *ReportAdminService) views(rows []models.ReportTip) ([]TipView, error) {
	var ids []uuid.UUID
	for _, r := range rows {
		if r.ReviewedBy != nil {
			ids = append(ids, *r.ReviewedBy)
		}
	}
	names := map[uuid.UUID]string{}
	if len(ids) > 0 {
		var admins []models.AdminUser
		if err := s.db.Where("id IN ?", ids).Find(&admins).Error; err != nil {
			return nil, err
		}
		for _, a := range admins {
			names[a.ID] = a.Email
		}
	}
	out := make([]TipView, 0, len(rows))
	for _, r := range rows {
		v := TipView{
			ID: r.ID, ReviewedAt: r.ReviewedAt, UpdatedAt: r.UpdatedAt,
			TipInput: TipInput{
				Feature: r.Feature, Rule: r.RuleKind, Letters: append([]string{}, r.Letters...), Age: r.Age,
				Text: r.Text, MinAge: r.MinAge, MaxAge: r.MaxAge, Status: r.Status,
			},
		}
		if r.ReviewedBy != nil {
			if n, ok := names[*r.ReviewedBy]; ok {
				v.ReviewedBy = &n
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// ListTips returns tips filtered by feature and status ("" for any).
func (s *ReportAdminService) ListTips(feature, status string) ([]TipView, error) {
	q := s.db.Order("feature, rule_kind, id")
	if feature != "" {
		q = q.Where("feature = ?", feature)
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var rows []models.ReportTip
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return s.views(rows)
}

// SaveTip creates (id 0) or updates a tip. Live needs a publisher, who is
// recorded as the reviewer.
func (s *ReportAdminService) SaveTip(adminID uuid.UUID, publisher bool, id int64, in TipInput) (*TipView, error) {
	if errs := validateTip(&in); len(errs) > 0 {
		return nil, &ValidationFailedError{Fields: errs}
	}
	if in.Status == models.TipStatusLive && !publisher {
		return nil, ErrTipPublisherOnly
	}
	var row models.ReportTip
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var before interface{}
		action := "report_tip.create"
		if id != 0 {
			if err := tx.First(&row, id).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrTipNotFound
				}
				return err
			}
			before, action = row, "report_tip.update"
		}
		reviewed := in.Status == models.TipStatusLive &&
			(row.Status != models.TipStatusLive || row.Text != in.Text || row.ReviewedBy == nil)
		row.Feature, row.RuleKind, row.Letters, row.Age = in.Feature, in.Rule, models.TextArray(in.Letters), in.Age
		row.Text, row.MinAge, row.MaxAge, row.Status = in.Text, in.MinAge, in.MaxAge, in.Status
		row.UpdatedBy = &adminID
		if reviewed {
			now := s.now()
			row.ReviewedBy, row.ReviewedAt = &adminID, &now
		}
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, action, "report_tip", strconv.FormatInt(row.ID, 10), before, row)
	})
	if err != nil {
		return nil, err
	}
	v, err := s.views([]models.ReportTip{row})
	if err != nil {
		return nil, err
	}
	return &v[0], nil
}

// ReportHealth is counts only.
type ReportHealth struct {
	Days             int              `json:"days"`
	Events           []EventHealthDay `json:"events"`
	Summaries        []SummaryWeek    `json:"summaries"`
	SummaryOffUsers  int64            `json:"summary_off_users"`
	SummaryTurnedOff int64            `json:"summary_turned_off"`
}

// EventHealthDay is one WIB day of uploads.
type EventHealthDay struct {
	Day      string `json:"day"`
	Received int    `json:"received"`
	Late     int    `json:"late"`
	Rejected int    `json:"rejected"`
}

// SummaryWeek is one Sunday send.
type SummaryWeek struct {
	WeekStart    string `json:"week_start"`
	Sent         int    `json:"sent"`
	SkippedOff   int    `json:"skipped_off"`
	SkippedEmpty int    `json:"skipped_empty"`
	Failed       int    `json:"failed"`
	Opened       int    `json:"opened"`
}

// Health covers the last days WIB days.
func (s *ReportAdminService) Health(days int) (*ReportHealth, error) {
	today := reportLocalDay(s.now())
	first := today.AddDate(0, 0, -(days - 1))
	since := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, reportZone)
	h := &ReportHealth{Days: days, Events: []EventHealthDay{}, Summaries: []SummaryWeek{}}

	var rows []EventHealthDay
	if err := s.db.Raw(`SELECT to_char(received_at AT TIME ZONE 'Asia/Jakarta', 'YYYY-MM-DD') AS day,
			COUNT(*) AS received,
			COUNT(*) FILTER (WHERE received_at - started_at > interval '24 hours') AS late
		FROM play_events WHERE received_at >= ? GROUP BY 1`, since).Scan(&rows).Error; err != nil {
		return nil, err
	}
	byDay := map[string]EventHealthDay{}
	for _, r := range rows {
		byDay[r.Day] = r
	}
	for i := 0; i < days; i++ {
		day := first.AddDate(0, 0, i).Format("2006-01-02")
		d := byDay[day]
		d.Day = day
		if s.redis != nil {
			d.Rejected, _ = s.redis.Get(context.Background(), rejectedKeyPrefix+day).Int()
		}
		h.Events = append(h.Events, d)
	}

	if err := s.db.Raw(`SELECT to_char(l.week_start, 'YYYY-MM-DD') AS week_start,
			COUNT(*) FILTER (WHERE l.status = 'sent') AS sent,
			COUNT(*) FILTER (WHERE l.status = 'skipped_off') AS skipped_off,
			COUNT(*) FILTER (WHERE l.status = 'skipped_empty') AS skipped_empty,
			COUNT(*) FILTER (WHERE l.status = 'failed') AS failed,
			COUNT(*) FILTER (WHERE n.is_read) AS opened
		FROM report_summary_log l LEFT JOIN notifications n ON n.id = l.notification_id
		WHERE l.week_start >= ? OR l.week_start = (SELECT MAX(week_start) FROM report_summary_log)
		GROUP BY l.week_start ORDER BY l.week_start DESC`, first.Format("2006-01-02")).Scan(&h.Summaries).Error; err != nil {
		return nil, err
	}
	off := s.db.Model(&models.NotificationPreference{}).Where("weekly_summary = false")
	if err := off.Count(&h.SummaryOffUsers).Error; err != nil {
		return nil, err
	}
	if err := s.db.Model(&models.NotificationPreference{}).
		Where("weekly_summary = false AND weekly_summary_changed_at >= ?", since).
		Count(&h.SummaryTurnedOff).Error; err != nil {
		return nil, err
	}
	return h, nil
}

// ChildReportState is what support sees: numbers, never names or content.
type ChildReportState struct {
	Index          int        `json:"index"`
	AgeYears       *int       `json:"age_years"`
	LastActivityAt *time.Time `json:"last_activity_at"`
	Minutes        int        `json:"minutes"`
	ActiveDays     int        `json:"active_days"`
	Found          int        `json:"found"`
	AngkaAnswers   int64      `json:"angka_answers"`
}

// UserReportState is a parent's current week, per child.
type UserReportState struct {
	Week     string             `json:"week"`
	Children []ChildReportState `json:"children"`
}

// UserState builds the support view.
func (s *ReportAdminService) UserState(userID uuid.UUID) (*UserReportState, error) {
	var n int64
	if err := s.db.Model(&models.Parent{}).Where("id = ?", userID).Count(&n).Error; err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrReportUserMissing
	}
	week, err := ParseReportWeek("", s.now())
	if err != nil {
		return nil, err
	}
	var children []models.Children
	if err := s.db.Where("parent_id = ? AND is_deleted = false", userID).Order("created_at, id").Find(&children).Error; err != nil {
		return nil, err
	}
	out := &UserReportState{Week: week.ISO, Children: []ChildReportState{}}
	for i := range children {
		c := &children[i]
		numbers, err := s.report.weeklyNumbers(c.ID, week)
		if err != nil {
			return nil, err
		}
		st := ChildReportState{
			Index: i + 1, AgeYears: reportAge(c, s.now()),
			Minutes: numbers.Minutes, ActiveDays: numbers.ActiveDays, Found: numbers.Found,
		}
		var last *time.Time
		if err := s.db.Raw(`SELECT GREATEST(
				(SELECT MAX(started_at) FROM play_events WHERE child_id = @child),
				(SELECT MAX(created_at) FROM bh_checks WHERE child_id = @child),
				(SELECT MAX(answered_at) FROM angka_question_results WHERE child_id = @child),
				(SELECT MAX(completed_at) FROM angka_tracing_progress WHERE child_id = @child),
				(SELECT MAX(updated_at) FROM letter_progress WHERE child_id = @child))`,
			map[string]interface{}{"child": c.ID}).Row().Scan(&last); err != nil {
			return nil, err
		}
		st.LastActivityAt = last
		if err := s.db.Model(&models.AngkaQuestionResult{}).
			Where("child_id = ? AND answered_at >= ? AND answered_at < ?", c.ID, week.From, week.To).
			Count(&st.AngkaAnswers).Error; err != nil {
			return nil, err
		}
		out.Children = append(out.Children, st)
	}
	return out, nil
}
