package services

import (
	"encoding/json"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MomenEventService stores enum-only usage events. Free text never gets in.
type MomenEventService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewMomenEventService(db *gorm.DB) *MomenEventService {
	return &MomenEventService{db: db, now: time.Now}
}

// SetClock replaces the clock (tests).
func (s *MomenEventService) SetClock(f func() time.Time) { s.now = momenNowOrDefault(f) }

// MomenEventInput is one event in POST /momen/events.
type MomenEventInput struct {
	Event string                 `json:"event"`
	Props map[string]interface{} `json:"props"`
	At    time.Time              `json:"at"`
}

// MomenEventRejection names an event that was not stored.
type MomenEventRejection struct {
	IDIndex int    `json:"id_index"`
	Reason  string `json:"reason"`
}

// MomenEventResult is the response of Ingest.
type MomenEventResult struct {
	Accepted int                   `json:"accepted"`
	Rejected []MomenEventRejection `json:"rejected"`
}

type momenProp struct {
	enum   []string // allowed string values
	isBool bool
	regex  bool // theme key pattern
}

var momenEventSpecs = map[string]map[string]momenProp{
	"moment_created": {"src": {enum: []string{"manual", "gallery", "monthly", "measurement", "milestone", "mpasi", "tradisi"}}},
	"monthly_photo":  {"on_time": {isBool: true}},
	"card_shared": {
		"dest":  {enum: []string{"whatsapp", "social", "other", "gallery"}},
		"shape": {enum: []string{"sq", "port", "tall"}},
		"theme": {regex: true},
	},
	"drive_connected":    {},
	"drive_disconnected": {},
	"kabari_saya":        {},
	"export":             {"kind": {enum: []string{"zip", "pdf"}}},
	"letter_sealed":      {},
	"quick_save": {
		"src":    {enum: []string{"measurement"}},
		"action": {enum: []string{"photo", "gallery", "skip"}},
	},
}

// validMomenProps reports whether props has exactly the event's keys, each
// with an allowed value.
func validMomenProps(event string, props map[string]interface{}) bool {
	spec := momenEventSpecs[event]
	if len(props) != len(spec) {
		return false
	}
	for k, rule := range spec {
		v, ok := props[k]
		if !ok {
			return false
		}
		switch {
		case rule.isBool:
			if _, ok := v.(bool); !ok {
				return false
			}
		case rule.regex:
			s, ok := v.(string)
			if !ok || !momenThemeKey.MatchString(s) {
				return false
			}
		default:
			s, ok := v.(string)
			if !ok || !inList(s, rule.enum) {
				return false
			}
		}
	}
	return true
}

// Ingest stores the valid events and reports the rest.
func (s *MomenEventService) Ingest(userID uuid.UUID, events []MomenEventInput) (*MomenEventResult, error) {
	if len(events) < 1 || len(events) > 100 {
		return nil, ErrMomenRequest
	}
	now := s.now()
	out := &MomenEventResult{Rejected: []MomenEventRejection{}}
	var rows []models.MomenEvent
	for i, e := range events {
		if _, known := momenEventSpecs[e.Event]; !known {
			out.Rejected = append(out.Rejected, MomenEventRejection{i, "invalid_event"})
			continue
		}
		if !validMomenProps(e.Event, e.Props) {
			out.Rejected = append(out.Rejected, MomenEventRejection{i, "invalid_props"})
			continue
		}
		if e.At.IsZero() || e.At.Before(now.Add(-30*24*time.Hour)) || e.At.After(now.Add(5*time.Minute)) {
			out.Rejected = append(out.Rejected, MomenEventRejection{i, "invalid_time"})
			continue
		}
		props, _ := json.Marshal(e.Props)
		if len(e.Props) == 0 {
			props = []byte("{}")
		}
		rows = append(rows, models.MomenEvent{UserID: userID, Event: e.Event, Props: props, At: e.At})
	}
	if len(rows) > 0 {
		if err := s.db.Create(&rows).Error; err != nil {
			return nil, err
		}
	}
	out.Accepted = len(rows)
	return out, nil
}
