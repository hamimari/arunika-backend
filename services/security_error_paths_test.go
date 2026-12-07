package services

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A failed ownership check must not fall through to saving progress.
func TestSaveProgress_OwnershipQueryFails(t *testing.T) {
	boom := errors.New("db down")

	t.Run("counting", func(t *testing.T) {
		db, mock := setupMockDB(t)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT count(*) FROM "children"`)).WillReturnError(boom)

		_, err := NewCountingService(db).SaveProgress(uuid.New(), SaveCountingProgressRequest{ChildID: uuid.New()})
		assert.ErrorIs(t, err, boom)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("tracing", func(t *testing.T) {
		db, mock := setupMockDB(t)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT count(*) FROM "children"`)).WillReturnError(boom)

		_, err := NewTracingService(db).SaveProgress(uuid.New(), SaveTracingProgressRequest{ChildID: uuid.New()})
		assert.ErrorIs(t, err, boom)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyPlayPurchase_MalformedTokenRejectedBeforeAnyQuery(t *testing.T) {
	db, mock := setupMockDB(t)
	svc := &PaymentService{db: db}

	_, err := svc.VerifyPlayPurchase(context.Background(), uuid.New(), uuid.New(), "../not a token")
	assert.ErrorIs(t, err, ErrInvalidPurchaseToken)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// One purchase that cannot be reconciled is logged and skipped, not fatal.
func TestReconcileVoidedPurchases_SkipsFailedPurchase(t *testing.T) {
	db, mock := setupMockDB(t)
	svc := &PaymentService{db: db, playVerifier: &fakePlayVerifier{
		voided: []VoidedPurchase{{PurchaseToken: "token-123456789"}},
	}}
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM "payments"`)).WillReturnError(errors.New("db down"))

	n, err := svc.ReconcileVoidedPurchases(context.Background(), time.Now())
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMaskToken(t *testing.T) {
	assert.Equal(t, "…", maskToken("short"))
	assert.Equal(t, "abcdef…", maskToken("abcdefghij"))
}
