package services

import (
	"context"
	"log/slog"
	"time"

	"arunika_backend/models"
	"arunika_backend/storage"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ppBlobBatch = 100
	// From this many failures on, every further one is logged as an alert.
	ppBlobAlertAttempts = 10
	ppBlobMaxDelay      = 24 * time.Hour
)

// PpJobs is the periodic housekeeping. Every step is safe to repeat.
type PpJobs struct {
	db      *gorm.DB
	private storage.PrivateStore
}

func NewPpJobs(db *gorm.DB, private storage.PrivateStore) *PpJobs {
	return &PpJobs{db: db.Session(&gorm.Session{Logger: ppSQLLogger}), private: private}
}

// RunOnce ends expired and never-reviewed shares, drops expired codes, deletes queued files and
// purges maps deleted more than thirty days ago.
func (j *PpJobs) RunOnce(ctx context.Context, now time.Time) {
	for name, step := range map[string]func(context.Context, time.Time) error{
		"end_shares": j.endShares, "expire_codes": j.expireCodes,
		"delete_blobs": j.deleteBlobs, "purge_maps": j.purgeMaps,
	} {
		if err := step(ctx, now); err != nil {
			slog.Error("pp job failed", "job", name, "error", err)
		}
	}
}

func (j *PpJobs) endShares(_ context.Context, now time.Time) error {
	return j.db.Transaction(func(tx *gorm.DB) error {
		var shares []models.PpShare
		err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("(status = ? AND access_until <= ?) OR (status = ? AND created_at <= ?)",
				models.PpShareActive, now, models.PpSharePendingReview, now.Add(-ppPendingDuration)).
			Find(&shares).Error
		if err != nil {
			return err
		}
		for i := range shares {
			if err := endShare(tx, &shares[i], models.PpShareEnded, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (j *PpJobs) expireCodes(_ context.Context, now time.Time) error {
	return j.db.Model(&models.PpShare{}).Where("code_hash IS NOT NULL AND code_expires_at <= ?", now).
		Updates(map[string]interface{}{"code_hash": nil, "code_expires_at": nil}).Error
}

// blobDelay doubles from two minutes up to a day.
func blobDelay(attempts int) time.Duration {
	if attempts > 10 { // 2^11 minutes is already more than a day
		return ppBlobMaxDelay
	}
	return min(time.Duration(1<<attempts)*time.Minute, ppBlobMaxDelay)
}

// deleteBlobs retries a failed delete for as long as it fails: a family's
// recording is never abandoned.
func (j *PpJobs) deleteBlobs(ctx context.Context, now time.Time) error {
	var rows []struct {
		ID       int64
		Key      string
		Attempts int
	}
	// Longest due first, so rows that keep failing cannot starve new ones.
	err := j.db.Raw(`SELECT id, key, attempts FROM pp_blob_deletions
		WHERE not_before <= ? ORDER BY not_before, id LIMIT ?`, now, ppBlobBatch).Scan(&rows).Error
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := j.private.Delete(ctx, row.Key); err != nil {
			attempts := row.Attempts + 1
			if attempts >= ppBlobAlertAttempts {
				slog.Error("pp: a file deletion keeps failing", "blob_deletion_id", row.ID, "attempts", attempts)
			}
			err = j.db.Exec("UPDATE pp_blob_deletions SET attempts = ?, not_before = ? WHERE id = ?",
				attempts, now.Add(blobDelay(attempts)), row.ID).Error
			if err != nil {
				return err
			}
			continue
		}
		if err := j.db.Exec("DELETE FROM pp_blob_deletions WHERE id = ?", row.ID).Error; err != nil {
			return err
		}
	}
	return nil
}

func (j *PpJobs) purgeMaps(_ context.Context, now time.Time) error {
	return j.db.Where("deleted_at <= ?", now.Add(-ppDeletedWindow)).Delete(&models.PpMap{}).Error
}
