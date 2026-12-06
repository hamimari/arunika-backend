package services

import (
	"errors"
	"fmt"
	"time"
)

// Momen Tumbuh errors. The handler maps each to its HTTP status and code.
var (
	ErrMomenDeviceExists    = errors.New("device id is already registered")
	ErrMomenDeviceNotFound  = errors.New("device not found")
	ErrMomenNotTrusted      = errors.New("device is not trusted")
	ErrMomenBadKey          = errors.New("wrapped key is not valid")
	ErrMomenRecoveryNotSet  = errors.New("recovery copy is not set")
	ErrMomenRecordDeleted   = errors.New("record was deleted")
	ErrMomenRecordTooLarge  = errors.New("record is too large")
	ErrMomenRecordNotFound  = errors.New("record not found")
	ErrMomenLetterNotFound  = errors.New("letter not found")
	ErrMomenNotWriter       = errors.New("only the writer's device can change this letter")
	ErrMomenRequest         = errors.New("invalid request")
	ErrMomenContentNotFound = errors.New("content not found")
	ErrMomenPublisherOnly   = errors.New("only a publisher can publish or deactivate content")
	ErrMomenAlreadySent     = errors.New("the guide was already sent in the last 24 hours")
	ErrMomenUserMissing     = errors.New("user not found")
)

// MomenInvalidError is a 422 VALIDATION_FAILED naming one field.
type MomenInvalidError struct {
	Field string
	Msg   string
}

func (e *MomenInvalidError) Error() string { return fmt.Sprintf("%s: %s", e.Field, e.Msg) }

func momenInvalid(field, msg string) error { return &MomenInvalidError{Field: field, Msg: msg} }

// MomenSealedError is 423 LETTER_SEALED with the open date (YYYY-MM-DD).
type MomenSealedError struct{ OpenOn string }

func (e *MomenSealedError) Error() string { return "letter is sealed" }

// MomenConflictError is 409 VERSION_CONFLICT with the server copy.
type MomenConflictError struct{ Server *RecordView }

func (e *MomenConflictError) Error() string { return "version conflict" }

// ErrMomenVersionConflict is the sentinel for errors.Is on a MomenConflictError.
var ErrMomenVersionConflict = errors.New("version conflict")

func (e *MomenConflictError) Is(target error) bool { return target == ErrMomenVersionConflict }

// momenKeyBytes is the size of a key sealed to a device (D3).
const momenKeyBytes = 105

func momenNowOrDefault(f func() time.Time) func() time.Time {
	if f == nil {
		return time.Now
	}
	return f
}
