package services

import (
	"errors"
	"log/slog"
	"sort"
	"strings"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// ErrReportRequest is a malformed report request (400 INVALID_REQUEST).
var ErrReportRequest = errors.New("invalid request")

const (
	reportCardWindowDays = 28
	reportTotalLetters   = 26
)

// ReportService is Laporan Orang Tua. Every number the weekly report, the
// detail pages, the summary push and support show comes from here.
type ReportService struct {
	db          *gorm.DB
	redis       *redis.Client
	entitlement *EntitlementService
	bh          *BhService
	flags       *FeatureFlagService
	notifier    summarySender
	now         func() time.Time
}

func NewReportService(db *gorm.DB, rdb *redis.Client, entitlement *EntitlementService, bh *BhService,
	flags *FeatureFlagService, notifier *NotificationService) *ReportService {
	return &ReportService{db: db, redis: rdb, entitlement: entitlement, bh: bh, flags: flags, notifier: notifier, now: time.Now}
}

func (s *ReportService) child(userID, childID uuid.UUID) (*models.Children, error) {
	var c models.Children
	err := s.db.Where("id = ? AND parent_id = ? AND is_deleted = false", childID, userID).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrChildNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func reportChildName(c *models.Children) string {
	if n := strings.TrimSpace(c.Name); n != "" {
		return n
	}
	return "Si kecil"
}

// DeviceMinutes is one install's minutes in the week.
type DeviceMinutes struct {
	ID      uuid.UUID `json:"id"`
	Kind    string    `json:"kind"`
	Minutes int       `json:"minutes"`
}

// WeeklyNumbers is the weekly card.
type WeeklyNumbers struct {
	Minutes      int             `json:"minutes"`
	MinutesPrev  *int            `json:"minutes_prev"`
	MinutesSince *string         `json:"minutes_since"`
	ActiveDays   int             `json:"active_days"`
	Found        int             `json:"found"`
	Devices      []DeviceMinutes `json:"devices"`
	Favourite    *string         `json:"favourite"`
	HasActivity  bool            `json:"has_activity"`
}

// deviceMinutes rounds each device's seconds to minutes; the total is their
// sum, so "16 + 26 = 42" always holds.
func (s *ReportService) deviceMinutes(childID uuid.UUID, week ReportWeek) ([]DeviceMinutes, int, error) {
	var rows []struct {
		DeviceID   uuid.UUID
		DeviceKind string
		Seconds    int
	}
	if err := s.db.Raw(`SELECT device_id, MAX(device_kind) AS device_kind, SUM(duration_s) AS seconds
		FROM play_events WHERE child_id = ? AND kind = 'session' AND local_day BETWEEN ? AND ?
		GROUP BY device_id`, childID, week.FromDate(), week.ToDate()).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := []DeviceMinutes{}
	total := 0
	for _, r := range rows {
		m := (r.Seconds + 30) / 60
		if m == 0 {
			continue
		}
		total += m
		out = append(out, DeviceMinutes{ID: r.DeviceID, Kind: r.DeviceKind, Minutes: m})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Minutes != out[j].Minutes {
			return out[i].Minutes > out[j].Minutes
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, total, nil
}

// activitySources are the (day expression, timestamp, table) of everything a
// child does.
const activityDaysSQL = `
	SELECT local_day AS day FROM play_events WHERE child_id = @child AND local_day BETWEEN @fromDay AND @toDay
	UNION SELECT (created_at AT TIME ZONE 'Asia/Jakarta')::date FROM bh_checks WHERE child_id = @child AND created_at >= @from AND created_at < @to
	UNION SELECT (answered_at AT TIME ZONE 'Asia/Jakarta')::date FROM angka_question_results WHERE child_id = @child AND answered_at >= @from AND answered_at < @to
	UNION SELECT (completed_at AT TIME ZONE 'Asia/Jakarta')::date FROM angka_tracing_progress WHERE child_id = @child AND completed_at >= @from AND completed_at < @to
	UNION SELECT (updated_at AT TIME ZONE 'Asia/Jakarta')::date FROM letter_progress WHERE child_id = @child AND updated_at >= @from AND updated_at < @to`

func rangeArgs(childID uuid.UUID, from, to time.Time) map[string]interface{} {
	return map[string]interface{}{
		"child": childID, "from": from, "to": to,
		"fromDay": from.In(reportZone).Format("2006-01-02"),
		"toDay":   to.In(reportZone).AddDate(0, 0, -1).Format("2006-01-02"),
	}
}

func (s *ReportService) weeklyNumbers(childID uuid.UUID, week ReportWeek) (*WeeklyNumbers, error) {
	devices, minutes, err := s.deviceMinutes(childID, week)
	if err != nil {
		return nil, err
	}
	n := &WeeklyNumbers{Minutes: minutes, Devices: devices}

	var since *time.Time
	if err := s.db.Raw("SELECT MIN(local_day) FROM play_events WHERE child_id = ? AND kind = 'session'", childID).
		Row().Scan(&since); err != nil {
		return nil, err
	}
	if since != nil {
		d := since.Format("2006-01-02")
		n.MinutesSince = &d
		if d < week.FromDate() {
			prevFrom := week.From.AddDate(0, 0, -7)
			_, prev, err := s.deviceMinutes(childID, ReportWeek{From: prevFrom, To: week.From})
			if err != nil {
				return nil, err
			}
			n.MinutesPrev = &prev
		}
	}

	if err := s.db.Raw("SELECT COUNT(*) FROM ("+activityDaysSQL+") days", rangeArgs(childID, week.From, week.To)).
		Scan(&n.ActiveDays).Error; err != nil {
		return nil, err
	}
	n.HasActivity = n.ActiveDays > 0

	if n.Found, _, _, err = bhWeekTotals(s.db, childID, week.From, week.To); err != nil {
		return nil, err
	}

	var favourite []string
	if err := s.db.Raw(`SELECT feature FROM play_events
		WHERE child_id = ? AND kind = 'session' AND local_day BETWEEN ? AND ?
		GROUP BY feature
		ORDER BY SUM(duration_s) DESC,
			array_position(ARRAY['berburu_huruf','huruf','angka','dongeng','kartu_ar'], feature)
		LIMIT 1`, childID, week.FromDate(), week.ToDate()).Scan(&favourite).Error; err != nil {
		return nil, err
	}
	if len(favourite) == 1 {
		n.Favourite = &favourite[0]
	}
	return n, nil
}

// used reports whether the child touched a feature in [from, to).
func (s *ReportService) used(feature string, childID uuid.UUID, from, to time.Time) (bool, error) {
	sql := `SELECT EXISTS(SELECT 1 FROM bh_checks WHERE child_id = @child AND created_at >= @from AND created_at < @to)
		OR EXISTS(SELECT 1 FROM letter_progress WHERE child_id = @child AND updated_at >= @from AND updated_at < @to)
		OR EXISTS(SELECT 1 FROM play_events WHERE child_id = @child AND feature IN ('huruf','berburu_huruf') AND local_day BETWEEN @fromDay AND @toDay)`
	if feature == models.TipFeatureAngka {
		sql = `SELECT EXISTS(SELECT 1 FROM angka_question_results WHERE child_id = @child AND answered_at >= @from AND answered_at < @to)
			OR EXISTS(SELECT 1 FROM angka_tracing_progress WHERE child_id = @child AND completed_at >= @from AND completed_at < @to)
			OR EXISTS(SELECT 1 FROM play_events WHERE child_id = @child AND feature = 'angka' AND local_day BETWEEN @fromDay AND @toDay)`
	}
	var ok bool
	err := s.db.Raw(sql, rangeArgs(childID, from, to)).Scan(&ok).Error
	return ok, err
}

// ReportChild identifies whose report this is.
type ReportChild struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// FeatureCard is one "Perkembangan belajar" card.
type FeatureCard struct {
	Feature        string             `json:"feature"`
	PlayedThisWeek bool               `json:"played_this_week"`
	StrongLetters  *int               `json:"strong_letters,omitempty"`
	TotalLetters   *int               `json:"total_letters,omitempty"`
	Range          *models.AngkaRange `json:"range,omitempty"`
	LevelsDone     *int               `json:"levels_done,omitempty"`
	LevelsTotal    *int               `json:"levels_total,omitempty"`
	Tip            *string            `json:"tip"`
	TipLocked      bool               `json:"tip_locked"`
}

// ReportPeriod is the week a page covers.
type ReportPeriod struct {
	Week        string    `json:"week"`
	From        string    `json:"from"`
	To          string    `json:"to"`
	GeneratedAt time.Time `json:"generated_at"`
	Premium     bool      `json:"premium"`
}

func (s *ReportService) period(week ReportWeek, premium bool) ReportPeriod {
	return ReportPeriod{Week: week.ISO, From: week.FromDate(), To: week.ToDate(), GeneratedAt: s.now().UTC(), Premium: premium}
}

// LearningReport is Tumbuh › Belajar.
type LearningReport struct {
	Child ReportChild `json:"child"`
	ReportPeriod
	IsCurrent bool          `json:"is_current"`
	PrevWeek  *string       `json:"prev_week"`
	NextWeek  *string       `json:"next_week"`
	Weekly    WeeklyNumbers `json:"weekly"`
	Features  []FeatureCard `json:"features"`
}

func (s *ReportService) open(userID, childID uuid.UUID, week string) (*models.Children, ReportWeek, bool, error) {
	c, err := s.child(userID, childID)
	if err != nil {
		return nil, ReportWeek{}, false, err
	}
	w, err := ParseReportWeek(week, s.now())
	if err != nil {
		return nil, ReportWeek{}, false, err
	}
	premium, err := s.entitlement.HasActiveSubscription(userID)
	if err != nil {
		return nil, ReportWeek{}, false, err
	}
	return c, w, premium, nil
}

// until is the end of a page's look-back windows.
func (s *ReportService) until(week ReportWeek) time.Time {
	if now := s.now(); now.Before(week.To) {
		return now
	}
	return week.To
}

// Weekly builds the Tumbuh › Belajar report.
func (s *ReportService) Weekly(userID, childID uuid.UUID, week string) (*LearningReport, error) {
	started := time.Now()
	c, w, premium, err := s.open(userID, childID, week)
	if err != nil {
		return nil, err
	}
	numbers, err := s.weeklyNumbers(childID, w)
	if err != nil {
		return nil, err
	}
	r := &LearningReport{
		Child: ReportChild{ID: c.ID, Name: reportChildName(c)}, ReportPeriod: s.period(w, premium),
		IsCurrent: w.IsCurrent(), PrevWeek: w.Prev(), NextWeek: w.Next(), Weekly: *numbers, Features: []FeatureCard{},
	}
	for _, feature := range []string{models.TipFeatureHuruf, models.TipFeatureAngka} {
		shown, err := s.used(feature, childID, w.To.AddDate(0, 0, -reportCardWindowDays), w.To)
		if err != nil {
			return nil, err
		}
		if !shown {
			continue
		}
		card := FeatureCard{Feature: feature, TipLocked: !premium}
		if card.PlayedThisWeek, err = s.used(feature, childID, w.From, w.To); err != nil {
			return nil, err
		}
		if feature == models.TipFeatureHuruf {
			err = s.fillHurufCard(&card, c, w, premium)
		} else {
			err = s.fillAngkaCard(&card, c, w, premium)
		}
		if err != nil {
			return nil, err
		}
		r.Features = append(r.Features, card)
	}
	slog.Info("report", "kind", "weekly", "report_ms", time.Since(started).Milliseconds())
	return r, nil
}
