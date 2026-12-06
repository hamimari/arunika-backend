package services

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	momenFirstHour       = 9
	momenLastHour        = 21 // exclusive
	momenBatch           = 500
	momenInactiveQuiet   = 21 // days without a record before the nudge
	momenMaxMonthly      = 24
	momenBirthdayMin     = 2
	momenBirthdayMax     = 8
	momenInactiveMaxAge  = 36
	momenReminderTitle   = "Momen Tumbuh"
	momenReminderTypePfx = "momen_"
)

type momenFlagReader interface {
	IsEnabled(key string) (bool, error)
}

// MomenReminderJob sends the monthly, birthday, inactivity and letter-open
// pushes. Each is logged first in momen_reminder_log so a rerun, a second
// instance or a crash never sends one twice.
type MomenReminderJob struct {
	db      *gorm.DB
	flags   momenFlagReader
	notif   summarySender
	content *MomenContentService
	now     func() time.Time
}

func NewMomenReminderJob(db *gorm.DB, flags momenFlagReader, notif summarySender, content *MomenContentService) *MomenReminderJob {
	return &MomenReminderJob{db: db, flags: flags, notif: notif, content: content, now: time.Now}
}

// SetClock replaces the clock (tests).
func (j *MomenReminderJob) SetClock(f func() time.Time) { j.now = momenNowOrDefault(f) }

func momenDaysIn(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// momenMonthDay is the day of month a child's month-day falls on: the birth
// day, clamped to the month's last day.
func momenMonthDay(birth time.Time, year int, month time.Month) int {
	d := momenDaysIn(year, month)
	if birth.Day() < d {
		return birth.Day()
	}
	return d
}

// momenAgeMonths is the number of completed months from birth to on, with
// month-day clamping (born 31 Jan: one month old on 28/29 Feb).
func momenAgeMonths(birth, on time.Time) int {
	m := (on.Year()-birth.Year())*12 + int(on.Month()) - int(birth.Month())
	if on.Day() < momenMonthDay(birth, on.Year(), on.Month()) {
		m--
	}
	return m
}

// momenBirthdayToday reports whether on is the child's birthday (29 Feb
// births celebrate on 28 Feb in common years) and the age in years.
func momenBirthdayToday(birth, on time.Time) (bool, int) {
	if on.Month() != birth.Month() {
		return false, 0
	}
	day := birth.Day()
	if birth.Month() == time.February && day == 29 && momenDaysIn(on.Year(), time.February) == 28 {
		day = 28
	}
	return on.Day() == day, on.Year() - birth.Year()
}

func momenRender(text, name string, n int) string {
	if strings.TrimSpace(name) == "" {
		name = "Si kecil"
	}
	return strings.NewReplacer("{nama}", strings.TrimSpace(name), "{n}", fmt.Sprint(n)).Replace(text)
}

type momenCandidate struct {
	ID          uuid.UUID
	ParentID    uuid.UUID
	Name        string
	DateOfBirth time.Time
	RemindersOn bool
}

// RunOnce sends everything due at now. It does nothing unless momen_enabled
// is on and it is 09.00-20.59 WIB.
func (j *MomenReminderJob) RunOnce(now time.Time) (sent, skipped, failed int, err error) {
	if h := now.In(bhJakarta).Hour(); h < momenFirstHour || h >= momenLastHour {
		return 0, 0, 0, nil
	}
	on, err := j.flags.IsEnabled("momen_enabled")
	if err != nil || !on {
		return 0, 0, 0, err
	}
	today := bhDay(now)
	texts := j.content.LiveReminderTexts()
	capDays := j.content.InactiveCapDays()

	tally := func(st string) {
		switch st {
		case models.SummarySent:
			sent++
		case models.SummaryFailed:
			failed++
		default:
			skipped++
		}
	}

	after := uuid.Nil
	for {
		var kids []momenCandidate
		if err = j.db.Raw(`SELECT c.id, c.parent_id, c.name, c.date_of_birth, COALESCE(s.reminders_on, TRUE) AS reminders_on
			FROM children c JOIN parents p ON p.id = c.parent_id
			LEFT JOIN momen_child_settings s ON s.child_id = c.id
			WHERE c.is_deleted = false AND p.is_deleted = false AND c.id > ?
			AND EXISTS (SELECT 1 FROM momen_devices d WHERE d.user_id = c.parent_id AND d.status = 'trusted')
			ORDER BY c.id LIMIT ?`, after, momenBatch).Scan(&kids).Error; err != nil {
			return sent, skipped, failed, err
		}
		for _, c := range kids {
			after = c.ID
			if !c.RemindersOn {
				continue
			}
			birth := c.DateOfBirth
			months := momenAgeMonths(birth, today)
			if birth.After(today) {
				continue
			}
			if months >= 1 && months <= momenMaxMonthly && today.Day() == momenMonthDay(birth, today.Year(), today.Month()) {
				birthday, years := momenBirthdayToday(birth, today)
				// The second birthday is the 24th month-day too; one push.
				if !birthday || years < momenBirthdayMin {
					tally(j.send(c, models.MomenTriggerMonthly, fmt.Sprintf("m%d", months), texts, months, "monthly", now))
				}
			}
			if birthday, years := momenBirthdayToday(birth, today); birthday && years >= momenBirthdayMin && years <= momenBirthdayMax {
				tally(j.send(c, models.MomenTriggerBirthday, fmt.Sprintf("y%d", years), texts, years, "timeline", now))
			}
			if months <= momenInactiveMaxAge {
				due, e := j.inactiveDue(c.ID, now, capDays)
				if e != nil {
					return sent, skipped, failed, e
				}
				if due {
					tally(j.send(c, models.MomenTriggerInactive, "i"+today.Format("2006-01-02"), texts, 0, "timeline", now))
				}
			}
		}
		if len(kids) < momenBatch {
			break
		}
	}

	// Letters: any child, any account with a trusted device; reminders_on
	// does not apply to a letter the child's family sealed.
	var locks []struct {
		RecordID uuid.UUID
		ChildID  uuid.UUID
		ParentID uuid.UUID
		Name     string
	}
	if err = j.db.Raw(`SELECT l.record_id, r.child_id, c.parent_id, c.name
		FROM momen_letter_locks l JOIN momen_records r ON r.id = l.record_id
		JOIN children c ON c.id = r.child_id JOIN parents p ON p.id = c.parent_id
		WHERE l.open_on <= ? AND l.released_at IS NULL AND r.deleted_at IS NULL
		AND c.is_deleted = false AND p.is_deleted = false
		AND EXISTS (SELECT 1 FROM momen_devices d WHERE d.user_id = c.parent_id AND d.status = 'trusted')
		ORDER BY l.open_on, l.record_id LIMIT 1000`, today).Scan(&locks).Error; err != nil {
		return sent, skipped, failed, err
	}
	for _, l := range locks {
		cand := momenCandidate{ID: l.ChildID, ParentID: l.ParentID, Name: l.Name}
		tally(j.send(cand, models.MomenTriggerLetterOpen, "l"+l.RecordID.String(), texts, 0, "letters", now))
		if e := j.db.Model(&models.MomenLetterLock{}).Where("record_id = ?", l.RecordID).
			Update("released_at", now).Error; e != nil {
			slog.Error("momen letter release failed", "error", e)
		}
	}
	return sent, skipped, failed, nil
}

// inactiveDue is true when the child has records, none written in the last
// 21 days, and no nudge within capDays.
func (j *MomenReminderJob) inactiveDue(childID uuid.UUID, now time.Time, capDays int) (bool, error) {
	var last *time.Time
	if err := j.db.Raw(`SELECT MAX(updated_at) FROM momen_records WHERE child_id = ? AND deleted_at IS NULL`, childID).
		Row().Scan(&last); err != nil {
		return false, err
	}
	if last == nil || last.After(now.Add(-momenInactiveQuiet*24*time.Hour)) {
		return false, nil
	}
	if capDays <= 0 {
		return true, nil
	}
	var n int64
	if err := j.db.Model(&models.MomenReminderLog{}).
		Where("child_id = ? AND trigger = ? AND created_at > ?", childID, models.MomenTriggerInactive, now.Add(-time.Duration(capDays)*24*time.Hour)).
		Count(&n).Error; err != nil {
		return false, err
	}
	return n == 0, nil
}

// send logs, then pushes. It returns a SummarySent/SummaryFailed/skipped tag.
func (j *MomenReminderJob) send(c momenCandidate, trigger, period string, texts map[string]string, n int, target string, now time.Time) string {
	res := j.db.Exec(`INSERT INTO momen_reminder_log (child_id, user_id, trigger, period_key, status, created_at)
		VALUES (?, ?, ?, ?, 'pending', ?) ON CONFLICT DO NOTHING`, c.ID, c.ParentID, trigger, period, now)
	if res.Error != nil {
		slog.Error("momen reminder log failed", "trigger", trigger, "error", res.Error)
		return models.SummaryFailed
	}
	if res.RowsAffected == 0 {
		return "skipped"
	}
	body := momenRender(texts[trigger], c.Name, n)
	typ := momenReminderTypePfx + trigger
	_, _, err := j.notif.SendToUser(c.ParentID, typ, PushMessage{
		Title: momenReminderTitle, Body: body,
		Data: map[string]string{"link_type": "momen", "link_id": c.ID.String(), "target": target},
	})
	status := "sent"
	var notifID *uuid.UUID
	if err != nil {
		status = "failed"
	} else {
		var id uuid.UUID
		if e := j.db.Raw(`SELECT id FROM notifications WHERE user_id = ? AND type = ? ORDER BY created_at DESC LIMIT 1`,
			c.ParentID, typ).Row().Scan(&id); e == nil {
			notifID = &id
		}
	}
	j.db.Exec(`UPDATE momen_reminder_log SET status = ?, notification_id = ? WHERE child_id = ? AND trigger = ? AND period_key = ?`,
		status, notifID, c.ID, trigger, period)
	if err != nil {
		slog.Error("momen reminder send failed", "trigger", trigger, "error", err)
		return models.SummaryFailed
	}
	return models.SummarySent
}
