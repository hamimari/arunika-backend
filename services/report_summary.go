package services

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm/clause"
)

// The Sunday 19.00 WIB summary push.

const (
	summaryType      = "weekly_summary"
	summaryTitle     = "Ringkasan minggu ini"
	summaryHour      = 19
	summaryBatchSize = 500
)

// summaryTemplates is the whole vocabulary of the push: a child's name and at
// most two numbers.
var summaryTemplates = map[string]string{
	"minutes_found": "{nama} main {m} menit minggu ini dan menemukan {f} benda.",
	"minutes":       "{nama} main {m} menit minggu ini, {d} hari aktif.",
	"found":         "{nama} menemukan {f} benda minggu ini, {d} hari aktif.",
	"days":          "{nama} belajar {d} hari minggu ini. Lihat perkembangannya.",
	"two":           "Laporan belajar {nama1} dan {nama2} minggu ini sudah siap.",
	"many":          "Laporan belajar {nama1}, {nama2} dan {k} anak lainnya minggu ini sudah siap.",
}

type summaryChild struct {
	ID      uuid.UUID
	Name    string
	Numbers WeeklyNumbers
}

func summaryBody(children []summaryChild) string {
	first := children[0]
	key := "days"
	switch {
	case len(children) == 2:
		key = "two"
	case len(children) > 2:
		key = "many"
	case first.Numbers.Minutes > 0 && first.Numbers.Found > 0:
		key = "minutes_found"
	case first.Numbers.Minutes > 0:
		key = "minutes"
	case first.Numbers.Found > 0:
		key = "found"
	}
	second := ""
	if len(children) > 1 {
		second = children[1].Name
	}
	return strings.NewReplacer(
		"{nama}", first.Name, "{nama1}", first.Name, "{nama2}", second,
		"{m}", fmt.Sprint(first.Numbers.Minutes), "{f}", fmt.Sprint(first.Numbers.Found),
		"{d}", fmt.Sprint(first.Numbers.ActiveDays), "{k}", fmt.Sprint(len(children)-2),
	).Replace(summaryTemplates[key])
}

func summaryDue(now time.Time) bool {
	l := now.In(reportZone)
	return l.Weekday() == time.Sunday && l.Hour() >= summaryHour
}

type summarySender interface {
	SendToUser(userID uuid.UUID, notifType string, msg PushMessage) (delivered, failed int, err error)
}

// RunSummary sends this week's summary to every parent who has not had it.
// It does nothing unless report_v1 is on and it is Sunday evening.
func (s *ReportService) RunSummary(now time.Time) (sent, skipped, failed int, err error) {
	if !summaryDue(now) {
		return 0, 0, 0, nil
	}
	on, err := s.flags.IsEnabled("report_v1")
	if err != nil || !on {
		return 0, 0, 0, err
	}
	week, err := ParseReportWeek("", now)
	if err != nil {
		return 0, 0, 0, err
	}
	args := rangeArgs(uuid.Nil, week.From, week.To)
	args["week"] = week.FromDate()
	args["limit"] = summaryBatchSize
	for {
		var parents []uuid.UUID
		// Each handled parent gets a log row, so the next query skips them.
		if err := s.db.Raw(`SELECT DISTINCT c.parent_id FROM children c JOIN parents p ON p.id = c.parent_id
			WHERE c.is_deleted = false AND p.is_deleted = false AND (
				EXISTS (SELECT 1 FROM play_events e WHERE e.child_id = c.id AND e.local_day BETWEEN @fromDay AND @toDay)
				OR EXISTS (SELECT 1 FROM bh_checks b WHERE b.child_id = c.id AND b.created_at >= @from AND b.created_at < @to)
				OR EXISTS (SELECT 1 FROM angka_question_results a WHERE a.child_id = c.id AND a.answered_at >= @from AND a.answered_at < @to)
				OR EXISTS (SELECT 1 FROM angka_tracing_progress t WHERE t.child_id = c.id AND t.completed_at >= @from AND t.completed_at < @to)
				OR EXISTS (SELECT 1 FROM letter_progress l WHERE l.child_id = c.id AND l.updated_at >= @from AND l.updated_at < @to))
			AND NOT EXISTS (SELECT 1 FROM report_summary_log s WHERE s.user_id = c.parent_id AND s.week_start = @week)
			ORDER BY c.parent_id LIMIT @limit`, args).Scan(&parents).Error; err != nil {
			return sent, skipped, failed, err
		}
		for _, parent := range parents {
			status, err := s.summariseParent(parent, week, now)
			if err != nil {
				return sent, skipped, failed, err
			}
			switch status {
			case models.SummarySent:
				sent++
			case models.SummaryFailed:
				failed++
			case models.SummarySkippedOff, models.SummarySkippedEmpty:
				skipped++
			}
		}
		if len(parents) < summaryBatchSize {
			return sent, skipped, failed, nil
		}
	}
}

// summariseParent claims the (parent, week) row first, so a retry or a second
// instance never sends twice.
func (s *ReportService) summariseParent(parent uuid.UUID, week ReportWeek, now time.Time) (string, error) {
	weekStart := time.Date(week.From.Year(), week.From.Month(), week.From.Day(), 0, 0, 0, 0, time.UTC)
	row := models.ReportSummaryLog{UserID: parent, WeekStart: weekStart, Status: models.SummaryPending, CreatedAt: now}
	claim := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if claim.Error != nil || claim.RowsAffected != 1 {
		return "", claim.Error
	}
	finish := func(status string, extra map[string]interface{}) (string, error) {
		if extra == nil {
			extra = map[string]interface{}{}
		}
		extra["status"] = status
		return status, s.db.Model(&models.ReportSummaryLog{}).
			Where("user_id = ? AND week_start = ?", parent, week.FromDate()).Updates(extra).Error
	}

	on, err := weeklySummaryOn(s.db, parent)
	if err != nil {
		return "", err
	}
	if !on {
		return finish(models.SummarySkippedOff, nil)
	}
	var rows []models.Children
	if err := s.db.Where("parent_id = ? AND is_deleted = false", parent).Order("created_at, id").Find(&rows).Error; err != nil {
		return "", err
	}
	var active []summaryChild
	for i := range rows {
		n, err := s.weeklyNumbers(rows[i].ID, week)
		if err != nil {
			return "", err
		}
		if n.HasActivity {
			active = append(active, summaryChild{ID: rows[i].ID, Name: reportChildName(&rows[i]), Numbers: *n})
		}
	}
	if len(active) == 0 {
		return finish(models.SummarySkippedEmpty, nil)
	}
	msg := PushMessage{
		Title: summaryTitle, Body: summaryBody(active),
		Data: map[string]string{"link_type": "report", "link_id": active[0].ID.String(), "week": week.ISO},
	}
	delivered, undelivered, err := s.notifier.SendToUser(parent, summaryType, msg)
	if err != nil {
		slog.Warn("report summary: send", "error", err)
		return finish(models.SummaryFailed, nil)
	}
	extra := map[string]interface{}{
		"children_count": len(active), "delivered": delivered, "failed": undelivered, "sent_at": now,
	}
	var notif models.Notification
	if err := s.db.Where("user_id = ? AND type = ?", parent, summaryType).
		Order("created_at DESC").Limit(1).Find(&notif).Error; err != nil {
		return "", err
	}
	if notif.ID != uuid.Nil {
		extra["notification_id"] = notif.ID
	}
	return finish(models.SummarySent, extra)
}
