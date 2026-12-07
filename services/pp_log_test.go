package services

import (
	"bytes"
	"errors"
	"log"
	"log/slog"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The push body carries a family label and a hunt title; a failing or slow
// notification query must not write them to the log.
func TestPpPushKeepsTextOutOfSQLLogs(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(previous)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
		Logger: logger.New(log.New(&out, "", 0), logger.Config{LogLevel: logger.Info}),
	})
	require.NoError(t, err)
	mock.ExpectBegin()
	mock.ExpectQuery("INSERT INTO").WillReturnError(errors.New("boom"))
	mock.ExpectRollback()

	core := newPpCore(PpDeps{Notify: NewNotificationService(db)})
	core.notifyJoinRequest(uuid.New(), uuid.New(), "Keluarga Rahasia", "Harta Tersembunyi")

	assert.NotContains(t, out.String(), "Rahasia")
	assert.NotContains(t, out.String(), "Tersembunyi")
}
