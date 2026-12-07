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
	ppBlobBatch       = 100
	ppBlobMaxAttempts = 10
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

// deleteBlobs retries a failed delete with a doubling delay and gives up, with
// an alert in the log, after ten attempts. The row stays for a person.
func (j *PpJobs) deleteBlobs(ctx context.Context, now time.Time) error {
	var rows []struct {
		ID       int64
		Key      string
		Attempts int
	}
	err := j.db.Raw(`SELECT id, key, attempts FROM pp_blob_deletions
		WHERE not_before <= ? AND attempts < ? ORDER BY id LIMIT ?`, now, ppBlobMaxAttempts, ppBlobBatch).Scan(&rows).Error
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := j.private.Delete(ctx, row.Key); err != nil {
			attempts := row.Attempts + 1
			if attempts >= ppBlobMaxAttempts {
				slog.Error("pp: giving up on a file deletion", "blob_deletion_id", row.ID, "attempts", attempts)
			}
			err = j.db.Exec("UPDATE pp_blob_deletions SET attempts = ?, not_before = ? WHERE id = ?",
				attempts, now.Add(time.Duration(1<<attempts)*time.Minute), row.ID).Error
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
