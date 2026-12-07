package services

import (
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAccountDeletionService_DeleteAccount_Success(t *testing.T) {
	gormDB, mock := setupMockDB(t)
	svc := NewAccountDeletionService(gormDB)

	userID := uuid.New()
	childID := uuid.New()
	now := time.Now()

	mock.ExpectBegin()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM "parents" WHERE id = $1 AND is_deleted = false`)).
		WithArgs(userID, 1).
		WillReturnRows(sqlmock.NewRows(parentCols()).
			AddRow(userID, now, now, false, "Jane", "0812", "jane@example.com", "hash", "Jl. Mawar", "Jakarta"))

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT "id" FROM "children" WHERE parent_id = $1`)).
		WithArgs(userID.String()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(childID))

	// Peta Petualangan: maps and hunts locked, recordings queued, then rows, before the
	// children.
	mock.ExpectExec(regexp.QuoteMeta(`SELECT id FROM pp_maps WHERE account_id`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`SELECT id FROM pp_hunts WHERE account_id`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	for _, statement := range []string{
		`INSERT INTO pp_blob_deletions (store, key)`, `INSERT INTO pp_blob_deletions (store, key)`,
		`DELETE FROM pp_clue_holds`, `DELETE FROM pp_share_voices`, `DELETE FROM pp_share_members`,
		`DELETE FROM pp_shares WHERE owner_account`, `DELETE FROM pp_share_members WHERE guest_account`,
		`DELETE FROM pp_family_links`, `DELETE FROM pp_plays WHERE player_account`,
		`DELETE FROM pp_clues`, `DELETE FROM pp_hunts WHERE account_id`, `DELETE FROM pp_maps WHERE account_id`,
	} {
		mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	// Momen Tumbuh, by child.
	for _, table := range []string{"momen_reminder_log", "momen_child_settings", "momen_records"} {
		mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM ` + table + ` WHERE child_id IN ($1)`)).
			WithArgs(childID).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}

	for _, table := range []string{
		"bh_checks", "bh_hunts", "bh_hunt_quota", "bh_kamus", "bh_letter_stats", "bh_missing_labels",
	} {
		mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "` + table + `" WHERE child_id IN ($1)`)).
			WithArgs(childID).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}

	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "play_events" WHERE child_id IN ($1)`)).
		WithArgs(childID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "growth_measurements" WHERE child_id IN ($1)`)).
		WithArgs(childID).
		WillReturnResult(sqlmock.NewResult(0, 0))

	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "letter_progress" WHERE child_id IN ($1)`)).
		WithArgs(childID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "angka_question_results" WHERE child_id IN ($1)`)).
		WithArgs(childID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "angka_tracing_progress" WHERE child_id IN ($1)`)).
		WithArgs(childID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "angka_child_settings" WHERE child_id IN ($1)`)).
		WithArgs(childID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "angka_level_progress" WHERE child_id IN ($1)`)).
		WithArgs(childID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "angka_sessions" WHERE child_id IN ($1)`)).
		WithArgs(childID).
		WillReturnResult(sqlmock.NewResult(0, 0))

	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "children" WHERE parent_id = $1`)).
		WithArgs(userID.String()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Momen Tumbuh, by account.
	for _, table := range []string{"momen_events", "momen_drive_links", "momen_recovery_keys", "momen_family_keys",
		"momen_letter_locks", "momen_records", "momen_devices"} {
		mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM ` + table + ` WHERE user_id = $1`)).
			WithArgs(userID).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}

	for _, table := range []string{
		"user_badges", "notification_preferences", "report_summary_log", "tracing_progress", "counting_progress", "dongeng_play_history",
		"user_entitlements", "user_subscriptions", "notifications", "fcm_tokens",
		"user_sessions", "refresh_tokens", "user_consents", "user_identities",
	} {
		mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM "` + table + `" WHERE user_id = $1`)).
			WithArgs(userID).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}

	// Sign-in history stays for its retention window, anonymised.
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE "auth_events" SET "user_id"=$1 WHERE user_id = $2`)).
		WithArgs(nil, userID).
		WillReturnResult(sqlmock.NewResult(0, 0))

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE "parents" SET`)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectCommit()

	err := svc.DeleteAccount(userID)

	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountDeletionService_DeleteAccount_AlreadyDeleted(t *testing.T) {
	gormDB, mock := setupMockDB(t)
	svc := NewAccountDeletionService(gormDB)

	userID := uuid.New()

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM "parents" WHERE id = $1 AND is_deleted = false`)).
		WithArgs(userID, 1).
		WillReturnRows(sqlmock.NewRows(parentCols()))
	mock.ExpectRollback()

	err := svc.DeleteAccount(userID)

	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.NoError(t, mock.ExpectationsWereMet())
}
