package handlers

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"arunika_backend/services"
	"arunika_backend/storage"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// NatureHandler serves /children/:childId/nature. Photos and what a child
// found are child data (UU PDP): never log request or response bodies.
type NatureHandler struct {
	service *services.NatureService
}

func NewNatureHandler(s *services.NatureService) *NatureHandler { return &NatureHandler{service: s} }

func (h *NatureHandler) ids(c *gin.Context) (userID, childID uuid.UUID, ok bool) {
	userID, err := requireUserID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	if childID, err = uuid.Parse(c.Param("childId")); err != nil {
		h.fail(c, services.ErrChildNotFound)
		return
	}
	return userID, childID, true
}

func (h *NatureHandler) fail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, services.ErrChildNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "child not found", "code": "CHILD_NOT_FOUND"})
	case errors.Is(err, services.ErrPurchaseRequired):
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "Akses Premium is required", "code": "PURCHASE_REQUIRED"})
	case errors.Is(err, services.ErrTanyaAlamConsentRequired):
		c.JSON(http.StatusForbidden, gin.H{"error": "the Tanya Alam terms must be accepted", "code": "CONSENT_REQUIRED", "terms_version": services.TanyaAlamTermsVersion})
	case errors.Is(err, services.ErrNaturePaused):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Tanya Alam is paused", "code": "PAUSED"})
	case errors.Is(err, services.ErrNatureDailyLimit):
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "daily photo limit reached", "code": "DAILY_LIMIT"})
	case errors.Is(err, services.ErrNatureRateLimited):
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many requests", "code": "RATE_LIMITED"})
	case errors.Is(err, services.ErrNatureFaceRefused):
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"answer": gin.H{"band": "refused"}}})
	case errors.Is(err, services.ErrNaturePhotoKey), errors.Is(err, storage.ErrInvalidKey):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid photo key", "code": "INVALID_PHOTO_KEY"})
	case errors.Is(err, services.ErrNaturePhotoMissing):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "photo was not uploaded", "code": "PHOTO_MISSING"})
	case errors.Is(err, storage.ErrObjectTooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "photo is too large", "code": "PHOTO_TOO_LARGE"})
	case errors.Is(err, services.ErrIdentificationNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "identification not found", "code": "IDENTIFICATION_NOT_FOUND"})
	case errors.Is(err, services.ErrNaturePickInvalid), errors.Is(err, services.ErrNatureSpeciesNotSaveable):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "that species was not part of this identification", "code": "SPECIES_NOT_OFFERED"})
	case errors.Is(err, services.ErrClientIDConflict):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "CLIENT_ID_CONFLICT"})
	case errors.Is(err, services.ErrMissionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "mission not found", "code": "MISSION_NOT_FOUND"})
	case errors.Is(err, services.ErrMissionNotDone):
		c.JSON(http.StatusConflict, gin.H{"error": "mission is not finished", "code": "MISSION_NOT_DONE"})
	case errors.Is(err, services.ErrTanyaAlamTermsVersion):
		c.JSON(http.StatusBadRequest, gin.H{"error": "terms_version is required", "code": "TERMS_VERSION_REQUIRED"})
	default:
		slog.Error("nature request failed", "path", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to process request"})
	}
}

// Config handles GET /children/:childId/nature/config.
func (h *NatureHandler) Config(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	cfg, err := h.service.Config(userID, childID)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": cfg})
}

// Consent handles POST /children/:childId/nature/consent.
func (h *NatureHandler) Consent(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	var in struct {
		TermsVersion string `json:"terms_version"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		h.fail(c, services.ErrTanyaAlamTermsVersion)
		return
	}
	if err := h.service.AcceptTerms(userID, childID, in.TermsVersion, c.ClientIP(), c.Request.UserAgent()); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"terms_version": services.TanyaAlamTermsVersion}})
}

// NewUpload handles POST /children/:childId/nature/uploads.
func (h *NatureHandler) NewUpload(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	up, err := h.service.NewUpload(c.Request.Context(), userID, childID)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": up})
}

// PutUpload handles POST /children/:childId/nature/uploads/data?key=…, used
// when the storage driver cannot presign.
func (h *NatureHandler) PutUpload(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	const max = 4 << 20
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, max+1))
	if err != nil || len(body) > max {
		h.fail(c, storage.ErrObjectTooLarge)
		return
	}
	if err := h.service.PutUpload(c.Request.Context(), userID, childID, c.Query("key"), body); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Identify handles POST /children/:childId/nature/identify.
func (h *NatureHandler) Identify(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	var in services.NatureIdentifyInput
	if err := c.ShouldBindJSON(&in); err != nil {
		h.fail(c, services.ErrNaturePhotoKey)
		return
	}
	in.DeviceID = c.GetHeader("X-Device-Id")
	res, err := h.service.Identify(c.Request.Context(), userID, childID, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// Pick handles POST /children/:childId/nature/identify/:id/pick.
func (h *NatureHandler) Pick(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		h.fail(c, services.ErrIdentificationNotFound)
		return
	}
	var in struct {
		SpeciesID *uuid.UUID `json:"species_id"`
		None      bool       `json:"none"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || (in.SpeciesID == nil && !in.None) {
		h.fail(c, services.ErrNaturePickInvalid)
		return
	}
	if in.None {
		in.SpeciesID = nil
	}
	ans, err := h.service.Pick(c.Request.Context(), userID, childID, id, in.SpeciesID)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"answer": ans}})
}

// Wrong handles POST /children/:childId/nature/identify/:id/wrong.
func (h *NatureHandler) Wrong(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		h.fail(c, services.ErrIdentificationNotFound)
		return
	}
	if err := h.service.MarkWrong(userID, childID, id); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Refused handles POST /children/:childId/nature/refused.
func (h *NatureHandler) Refused(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&in)
	if err := h.service.RefusedCapture(userID, childID, in.Reason); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// SaveJournal handles POST /children/:childId/nature/journal.
func (h *NatureHandler) SaveJournal(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	var in services.NatureSaveInput
	if err := c.ShouldBindJSON(&in); err != nil {
		h.fail(c, services.ErrClientIDConflict)
		return
	}
	res, err := h.service.SaveToJournal(c.Request.Context(), userID, childID, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// Journal handles GET /children/:childId/nature/journal.
func (h *NatureHandler) Journal(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	j, err := h.service.Journal(c.Request.Context(), userID, childID)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": j})
}

// ClaimMission handles POST /children/:childId/nature/missions/:id/claim.
func (h *NatureHandler) ClaimMission(c *gin.Context) {
	userID, childID, ok := h.ids(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		h.fail(c, services.ErrMissionNotFound)
		return
	}
	m, err := h.service.ClaimMission(userID, childID, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": m})
}
