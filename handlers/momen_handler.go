package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"arunika_backend/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// MomenHandler serves Momen Tumbuh to the app. Bodies it handles are
// ciphertext and wrapped keys; it never logs them.
type MomenHandler struct {
	devices  *services.MomenDeviceService
	records  *services.MomenRecordService
	letters  *services.MomenLetterService
	settings *services.MomenSettingsService
	content  *services.MomenContentService
	events   *services.MomenEventService
}

func NewMomenHandler(d *services.MomenDeviceService, r *services.MomenRecordService, l *services.MomenLetterService,
	s *services.MomenSettingsService, c *services.MomenContentService, e *services.MomenEventService) *MomenHandler {
	return &MomenHandler{devices: d, records: r, letters: l, settings: s, content: c, events: e}
}

func momenFail(c *gin.Context, err error) {
	var invalid *services.MomenInvalidError
	var sealed *services.MomenSealedError
	var conflict *services.MomenConflictError
	switch {
	case errors.As(err, &invalid):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": invalid.Error(), "code": "VALIDATION_FAILED", "field": invalid.Field})
	case errors.As(err, &sealed):
		c.JSON(http.StatusLocked, gin.H{"error": sealed.Error(), "code": "LETTER_SEALED", "open_on": sealed.OpenOn})
	case errors.As(err, &conflict):
		c.JSON(http.StatusConflict, gin.H{"error": "version conflict", "code": "VERSION_CONFLICT", "server": conflict.Server})
	case errors.Is(err, services.ErrChildNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "CHILD_NOT_FOUND"})
	case errors.Is(err, services.ErrMomenDeviceExists):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "DEVICE_EXISTS"})
	case errors.Is(err, services.ErrMomenDeviceNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "DEVICE_NOT_FOUND"})
	case errors.Is(err, services.ErrMomenNotTrusted):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "DEVICE_NOT_TRUSTED"})
	case errors.Is(err, services.ErrMomenNotWriter):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "NOT_WRITER"})
	case errors.Is(err, services.ErrMomenRecoveryNotSet):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "RECOVERY_NOT_SET"})
	case errors.Is(err, services.ErrMomenRecordDeleted):
		c.JSON(http.StatusGone, gin.H{"error": err.Error(), "code": "RECORD_DELETED"})
	case errors.Is(err, services.ErrMomenRecordTooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": err.Error(), "code": "RECORD_TOO_LARGE"})
	case errors.Is(err, services.ErrMomenRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "RECORD_NOT_FOUND"})
	case errors.Is(err, services.ErrMomenLetterNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "LETTER_NOT_FOUND"})
	case errors.Is(err, services.ErrMomenRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
	default:
		// Never log bodies: they carry ciphertext and keys.
		slog.Error("momen request failed", "path", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to process request"})
	}
}

func momenBadBody(c *gin.Context) { momenFail(c, services.ErrMomenRequest) }

func momenUser(c *gin.Context) (uuid.UUID, bool) {
	id, err := requireUserID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return uuid.Nil, false
	}
	return id, true
}

func momenIDParam(c *gin.Context, notFound error) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		momenFail(c, notFound)
		return uuid.Nil, false
	}
	return id, true
}

// RegisterDevice handles POST /momen/devices.
func (h *MomenHandler) RegisterDevice(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	var in services.RegisterDeviceInput
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	res, err := h.devices.Register(userID, in)
	if err != nil {
		momenFail(c, err)
		return
	}
	status := http.StatusOK
	if res.Created {
		status = http.StatusCreated
	}
	c.JSON(status, gin.H{"data": res})
}

// ListDevices handles GET /momen/devices.
func (h *MomenHandler) ListDevices(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	out, err := h.devices.List(userID, momenDeviceFrom(c))
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// ApproveDevice handles POST /momen/devices/:id/approve.
func (h *MomenHandler) ApproveDevice(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	target, ok := momenIDParam(c, services.ErrMomenDeviceNotFound)
	if !ok {
		return
	}
	var in struct {
		KeyVersion int    `json:"key_version"`
		WrappedKey []byte `json:"wrapped_key"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	if err := h.devices.Approve(userID, momenDeviceFrom(c), target, in.KeyVersion, in.WrappedKey); err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"id": target, "status": "trusted"}})
}

// RejectDevice handles POST /momen/devices/:id/reject.
func (h *MomenHandler) RejectDevice(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	target, ok := momenIDParam(c, services.ErrMomenDeviceNotFound)
	if !ok {
		return
	}
	if err := h.devices.Reject(userID, momenDeviceFrom(c), target); err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"id": target, "status": "revoked"}})
}

// RevokeDevice handles DELETE /momen/devices/:id.
func (h *MomenHandler) RevokeDevice(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	target, ok := momenIDParam(c, services.ErrMomenDeviceNotFound)
	if !ok {
		return
	}
	if err := h.devices.Revoke(userID, momenDeviceFrom(c), target); err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"id": target, "status": "revoked"}})
}

// PutDriveAccount handles PUT /momen/devices/me/drive-account.
func (h *MomenHandler) PutDriveAccount(c *gin.Context) {
	var in struct {
		CT []byte `json:"ct"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	if err := h.devices.SetDriveAccount(momenDeviceFrom(c), in.CT); err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"ok": true}})
}

// GetKeys handles GET /momen/keys.
func (h *MomenHandler) GetKeys(c *gin.Context) {
	out, err := h.devices.Keys(momenDeviceFrom(c))
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// PutKeys handles PUT /momen/keys.
func (h *MomenHandler) PutKeys(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	var in struct {
		KeyVersion int                     `json:"key_version"`
		Keys       []services.PutKeysEntry `json:"keys"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	if err := h.devices.PutKeys(userID, momenDeviceFrom(c), in.KeyVersion, in.Keys); err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"ok": true}})
}

// GetRecovery handles GET /momen/recovery.
func (h *MomenHandler) GetRecovery(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	out, err := h.devices.GetRecovery(userID)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// PutRecovery handles PUT /momen/recovery.
func (h *MomenHandler) PutRecovery(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	var in struct {
		KeyVersion int    `json:"key_version"`
		WrappedKey []byte `json:"wrapped_key"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	if err := h.devices.PutRecovery(userID, momenDeviceFrom(c), in.KeyVersion, in.WrappedKey); err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"ok": true}})
}

// PullRecords handles GET /momen/records?since=&limit=.
func (h *MomenHandler) PullRecords(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	since, limit := int64(0), 0
	if v := c.Query("since"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			momenBadBody(c)
			return
		}
		since = n
	}
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			momenBadBody(c)
			return
		}
		limit = n
	}
	out, err := h.records.Pull(userID, since, limit)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// PutRecord handles PUT /momen/records/:id.
func (h *MomenHandler) PutRecord(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	id, ok := momenIDParam(c, services.ErrMomenRecordNotFound)
	if !ok {
		return
	}
	var in services.PutRecordInput
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	out, err := h.records.Put(userID, momenDeviceFrom(c), id, in)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// DeleteRecord handles DELETE /momen/records/:id?base_version=.
func (h *MomenHandler) DeleteRecord(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	id, ok := momenIDParam(c, services.ErrMomenRecordNotFound)
	if !ok {
		return
	}
	base, err := strconv.Atoi(c.Query("base_version"))
	if err != nil || base < 0 {
		momenBadBody(c)
		return
	}
	out, err := h.records.Delete(userID, momenDeviceFrom(c), id, base)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// LockLetter handles PUT /momen/letters/:id/lock.
func (h *MomenHandler) LockLetter(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	id, ok := momenIDParam(c, services.ErrMomenRecordNotFound)
	if !ok {
		return
	}
	var in services.LockInput
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	out, err := h.letters.Lock(userID, momenDeviceFrom(c), id, in)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// LetterKey handles GET /momen/letters/:id/key.
func (h *MomenHandler) LetterKey(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	id, ok := momenIDParam(c, services.ErrMomenLetterNotFound)
	if !ok {
		return
	}
	out, err := h.letters.Key(userID, momenDeviceFrom(c), id)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// GetDriveLink handles GET /momen/drive-link.
func (h *MomenHandler) GetDriveLink(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	out, err := h.settings.DriveLink(userID)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// PutDriveLink handles PUT /momen/drive-link.
func (h *MomenHandler) PutDriveLink(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	var in services.DriveLinkInput
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	out, err := h.settings.PutDriveLink(userID, momenDeviceFrom(c), in)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// Heartbeat handles POST /momen/heartbeat.
func (h *MomenHandler) Heartbeat(c *gin.Context) {
	var in services.HeartbeatInput
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	resync, err := h.devices.Heartbeat(momenDeviceFrom(c), in)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"resync_requested": resync}})
}

func (h *MomenHandler) childParam(c *gin.Context) (uuid.UUID, uuid.UUID, bool) {
	userID, ok := momenUser(c)
	if !ok {
		return uuid.Nil, uuid.Nil, false
	}
	childID, err := uuid.Parse(c.Param("childId"))
	if err != nil {
		momenFail(c, services.ErrChildNotFound)
		return uuid.Nil, uuid.Nil, false
	}
	return userID, childID, true
}

// GetSettings handles GET /children/:childId/momen/settings.
func (h *MomenHandler) GetSettings(c *gin.Context) {
	userID, childID, ok := h.childParam(c)
	if !ok {
		return
	}
	out, err := h.settings.ChildSettings(userID, childID)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// PutSettings handles PUT /children/:childId/momen/settings.
func (h *MomenHandler) PutSettings(c *gin.Context) {
	userID, childID, ok := h.childParam(c)
	if !ok {
		return
	}
	var in services.ChildSettingsInput
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	out, err := h.settings.PutChildSettings(userID, childID, in)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// Content handles GET /momen/content (JWT only, ETag).
func (h *MomenHandler) Content(c *gin.Context) {
	out, err := h.content.PublicContent()
	if err != nil {
		momenFail(c, err)
		return
	}
	c.Header("ETag", `"`+out.ETag+`"`)
	if m := strings.Trim(strings.TrimSpace(strings.TrimPrefix(c.GetHeader("If-None-Match"), "W/")), `"`); m != "" && m == out.ETag {
		c.Status(http.StatusNotModified)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// PostEvents handles POST /momen/events.
func (h *MomenHandler) PostEvents(c *gin.Context) {
	userID, ok := momenUser(c)
	if !ok {
		return
	}
	var in struct {
		Events []services.MomenEventInput `json:"events"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		momenBadBody(c)
		return
	}
	out, err := h.events.Ingest(userID, in.Events)
	if err != nil {
		momenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}
