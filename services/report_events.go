package services

import (
	"context"
	"log/slog"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	maxPlayEvents       = 200
	maxPlayDurationS    = 3600
	playEventMaxAge     = 30 * 24 * time.Hour
	playEventFutureSkew = 5 * time.Minute
	playEventRetention  = 120 * 24 * time.Hour
	rejectedKeyPrefix   = "report:rejected:"
)

// PlayEventInput is one uploaded session. It carries no content.
type PlayEventInput struct {
	ID         string `json:"id"`
	DeviceID   string `json:"device_id"`
	DeviceKind string `json:"device_kind"`
	Feature    string `json:"feature"`
	Kind       string `json:"kind"`
	StartedAt  string `json:"started_at"`
	DurationS  int    `json:"duration_s"`
}

// RejectedEvent says why an event was not stored.
type RejectedEvent struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// PlayEventResult is the upload outcome.
type PlayEventResult struct {
	Accepted   int             `json:"accepted"`
	Duplicates int             `json:"duplicates"`
	Rejected   []RejectedEvent `json:"rejected"`
}

var playFeatures = map[string]bool{
	models.PlayFeatureHuruf: true, models.PlayFeatureBerburuHuruf: true, models.PlayFeatureAngka: true,
	models.PlayFeatureDongeng: true, models.PlayFeatureKartuAr: true,
}

// validatePlayEvent returns the row to store, or the reject reason.
func validatePlayEvent(childID uuid.UUID, in PlayEventInput, now time.Time) (*models.PlayEvent, string) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, "invalid_id"
	}
	device, err := uuid.Parse(in.DeviceID)
	if err != nil || (in.DeviceKind != "phone" && in.DeviceKind != "tablet") {
		return nil, "invalid_device"
	}
	if !playFeatures[in.Feature] {
		return nil, "invalid_feature"
	}
	if in.Kind != "session" {
		return nil, "invalid_kind"
	}
	if in.DurationS < 1 || in.DurationS > maxPlayDurationS {
		return nil, "invalid_duration"
	}
	started, err := time.Parse(time.RFC3339, in.StartedAt)
	if err != nil || started.After(now.Add(playEventFutureSkew)) || started.Before(now.Add(-playEventMaxAge)) {
		return nil, "invalid_time"
	}
	return &models.PlayEvent{
		ID: id, ChildID: childID, DeviceID: device, DeviceKind: in.DeviceKind, Feature: in.Feature,
		Kind: in.Kind, StartedAt: started, DurationS: in.DurationS, LocalDay: reportLocalDay(started),
	}, ""
}

// IngestPlayEvents stores valid events once each; bad ones are reported back
// and never fail the batch.
func (s *ReportService) IngestPlayEvents(userID, childID uuid.UUID, events []PlayEventInput) (*PlayEventResult, error) {
	if _, err := s.child(userID, childID); err != nil {
		return nil, err
	}
	if len(events) == 0 || len(events) > maxPlayEvents {
		return nil, ErrReportRequest
	}
	now := s.now()
	res := &PlayEventResult{Rejected: []RejectedEvent{}}
	var rows []*models.PlayEvent
	for _, in := range events {
		row, reason := validatePlayEvent(childID, in, now)
		if reason != "" {
			res.Rejected = append(res.Rejected, RejectedEvent{ID: in.ID, Reason: reason})
			continue
		}
		row.ReceivedAt = now
		rows = append(rows, row)
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			r := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).Create(row)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected == 1 {
				res.Accepted++
			} else {
				res.Duplicates++
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.countRejected(len(res.Rejected), now)
	return res, nil
}

func (s *ReportService) countRejected(n int, now time.Time) {
	if n == 0 || s.redis == nil {
		return
	}
	key := rejectedKeyPrefix + reportLocalDay(now).Format("2006-01-02")
	pipe := s.redis.TxPipeline()
	pipe.IncrBy(context.Background(), key, int64(n))
	pipe.Expire(context.Background(), key, 40*24*time.Hour)
	if _, err := pipe.Exec(context.Background()); err != nil {
		slog.Warn("report: count rejected events", "error", err)
	}
}

// PurgePlayEvents deletes sessions older than the retention period.
func (s *ReportService) PurgePlayEvents() (int64, error) {
	r := s.db.Where("received_at < ?", s.now().Add(-playEventRetention)).Delete(&models.PlayEvent{})
	return r.RowsAffected, r.Error
}
