package services

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

const (
	naturePhotoTTL       = 24 * time.Hour
	natureCandidatesKeep = 90 * 24 * time.Hour
)

// PurgeExpiredPhotos deletes every temporary photo older than 24 hours and
// clears the key on the identification that held it. A failed delete leaves
// the row for the next run. Returns how many objects were removed.
func (s *NatureService) PurgeExpiredPhotos(ctx context.Context) (int, error) {
	var keys []string
	if err := s.db.Raw(`SELECT photo_key FROM nature_uploads WHERE created_at < ? ORDER BY created_at LIMIT 500`,
		s.now().Add(-naturePhotoTTL)).Scan(&keys).Error; err != nil {
		return 0, err
	}
	removed := 0
	for _, k := range keys {
		if err := s.store.Delete(ctx, k); err != nil {
			slog.Warn("nature photo purge failed", "error", err)
			continue
		}
		if err := s.db.Exec(`DELETE FROM nature_uploads WHERE photo_key = ?`, k).Error; err != nil {
			return removed, err
		}
		s.db.Exec(`UPDATE nature_identifications SET photo_key = NULL WHERE photo_key = ?`, k)
		removed++
	}
	return removed, nil
}

// ReduceOldCandidates drops the candidate list of identifications older than 90
// days. What stays is the answered species, the child's pick, the band and the
// safety level, which is what the quality page needs.
func (s *NatureService) ReduceOldCandidates() (int64, error) {
	res := s.db.Exec(`UPDATE nature_identifications SET candidates = '[]'::jsonb
		WHERE created_at < ? AND candidates <> '[]'::jsonb`, s.now().Add(-natureCandidatesKeep))
	return res.RowsAffected, res.Error
}

// CostAlert emails the admins when yesterday's (Asia/Jakarta) identification
// cost passed nature_settings.cost_alert_eur. It alerts once per day: the last
// alerted day is kept in nature_settings. Returns whether an alert was sent.
func (s *NatureService) CostAlert(ctx context.Context, send func(to, subject, htmlBody string) error) (bool, error) {
	set, err := s.library.LoadSettings(ctx)
	if err != nil {
		return false, err
	}
	if set.CostAlertEUR <= 0 {
		return false, nil
	}
	yesterday := s.now().In(growthTZ).AddDate(0, 0, -1)
	from := time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 0, 0, 0, 0, growthTZ)
	day := from.Format("2006-01-02")

	var last []string
	if err := s.db.Raw(`SELECT value #>> '{}' FROM nature_settings WHERE key = 'cost_alert_last_day'`).Scan(&last).Error; err != nil {
		return false, err
	}
	if len(last) > 0 && last[0] == day {
		return false, nil
	}
	var total float64
	var calls int64
	if err := s.db.Raw(`SELECT COALESCE(SUM(cost_eur), 0), COUNT(*) FROM nature_identifications WHERE created_at >= ? AND created_at < ?`,
		from, from.AddDate(0, 0, 1)).Row().Scan(&total, &calls); err != nil {
		return false, err
	}
	if total <= set.CostAlertEUR {
		return false, nil
	}
	var emails []string
	if err := s.db.Raw(`SELECT email FROM admin_users WHERE is_deleted = FALSE`).Scan(&emails).Error; err != nil {
		return false, err
	}
	subject := fmt.Sprintf("Tanya Alam: biaya %s €%.2f melewati batas €%.2f", day, total, set.CostAlertEUR)
	body := fmt.Sprintf("<p>Biaya pengenalan foto Tanya Alam tanggal %s: <b>€%.2f</b> untuk %d foto. Batas peringatan: €%.2f.</p>"+
		"<p>Cek halaman Kualitas di backoffice, lalu ubah rute atau batas harian di Pengaturan bila perlu.</p>", day, total, calls, set.CostAlertEUR)
	sent := 0
	for _, to := range emails {
		if strings.TrimSpace(to) == "" {
			continue
		}
		if err := send(to, subject, body); err != nil {
			slog.Error("nature cost alert email failed", "error", err)
			continue
		}
		sent++
	}
	if sent == 0 {
		return false, nil // try again on the next run
	}
	err = s.db.Exec(`INSERT INTO nature_settings (key, value) VALUES ('cost_alert_last_day', to_jsonb(?::text))
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, day).Error
	return err == nil, err
}
