package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"arunika_backend/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// maxBhUpload bounds the multipart server check (300 KB image plus fields).
const maxBhUpload = 400 * 1024

// BhHandler serves the app's Berburu Huruf routes. It never logs request
// bodies: the server check carries a child's photo.
type BhHandler struct {
	service *services.BhService
}

func NewBhHandler(s *services.BhService) *BhHandler { return &BhHandler{service: s} }

func bhFail(c *gin.Context, err error) {
	var quota *services.BhQuotaError
	switch {
	case errors.As(err, &quota):
		c.JSON(http.StatusPaymentRequired, gin.H{"error": quota.Error(), "code": "QUOTA_EXHAUSTED", "reason": "quota", "resets_at": quota.ResetsAt})
	case errors.Is(err, services.ErrBhPremium):
		c.JSON(http.StatusPaymentRequired, gin.H{"error": err.Error(), "code": "PREMIUM_REQUIRED", "reason": "premium"})
	case errors.Is(err, services.ErrBhRateLimited):
		c.JSON(http.StatusTooManyRequests, gin.H{"error": err.Error(), "code": "RATE_LIMITED", "reason": "rate_limited"})
	case errors.Is(err, services.ErrChildNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "child not found", "code": "CHILD_NOT_FOUND"})
	case errors.Is(err, services.ErrBhHuntNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "HUNT_NOT_FOUND"})
	case errors.Is(err, services.ErrBhCheckNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "CHECK_NOT_FOUND"})
	case errors.Is(err, services.ErrBhWordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "WORD_NOT_FOUND"})
	case errors.Is(err, services.ErrBhInvalidToken):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_QUOTA_TOKEN"})
	case errors.Is(err, services.ErrBhInvalidImage):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "INVALID_IMAGE"})
	case errors.Is(err, services.ErrBhInvalidRequest):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
	default:
		slog.Error("berburu huruf request failed", "path", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to process request"})
	}
}

func bhBind(c *gin.Context, into interface{}) bool {
	if err := c.ShouldBindJSON(into); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return false
	}
	return true
}

// Pack handles GET /bh/pack[?since=version].
func (h *BhHandler) Pack(c *gin.Context) {
	userID, err := requireUserID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	etag, err := h.service.PackETag(userID)
	if err != nil {
		bhFail(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-cache")
	if c.GetHeader("If-None-Match") == etag {
		c.Header("ETag", etag)
		c.Status(http.StatusNotModified)
		return
	}
	pack, etag, err := h.service.Pack(userID)
	if err != nil {
		bhFail(c, err)
		return
	}
	c.Header("ETag", etag)
	// since is a cheap "anything new?" check without an ETag.
	if since := c.Query("since"); since != "" && c.GetHeader("If-None-Match") == "" && since == jsonNumber(pack.Version) {
		c.Status(http.StatusNotModified)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": pack})
}

func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// Quota handles GET /children/:childId/bh/quota.
func (h *BhHandler) Quota(c *gin.Context) {
	userID, childID, ok := childParam(c)
	if !ok {
		return
	}
	q, err := h.service.Quota(userID, childID)
	if err != nil {
		bhFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": q})
}

// StartHunt handles POST /children/:childId/bh/hunts.
func (h *BhHandler) StartHunt(c *gin.Context) {
	userID, childID, ok := childParam(c)
	if !ok {
		return
	}
	var req services.StartHuntRequest
	if !bhBind(c, &req) {
		return
	}
	v, err := h.service.StartHunt(userID, childID, req)
	if err != nil {
		bhFail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": v})
}

// ServerCheck handles POST /children/:childId/bh/checks/server (multipart:
// image, hunt_id, candidates = JSON array of word ids).
func (h *BhHandler) ServerCheck(c *gin.Context) {
	userID, childID, ok := childParam(c)
	if !ok {
		return
	}
	// Parsed fully in memory so the photo never touches a temp file.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBhUpload)
	if err := c.Request.ParseMultipartForm(maxBhUpload + 1); err != nil {
		bhFail(c, services.ErrBhInvalidImage)
		return
	}
	defer func() { _ = c.Request.MultipartForm.RemoveAll() }()
	huntID, err := uuid.Parse(c.Request.FormValue("hunt_id"))
	if err != nil {
		bhFail(c, services.ErrBhHuntNotFound)
		return
	}
	var candidates []int64
	if raw := c.Request.FormValue("candidates"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &candidates); err != nil {
			bhFail(c, services.ErrBhInvalidRequest)
			return
		}
	}
	f, _, err := c.Request.FormFile("image")
	if err != nil {
		bhFail(c, services.ErrBhInvalidImage)
		return
	}
	defer func() { _ = f.Close() }()
	img, err := io.ReadAll(f)
	if err != nil {
		bhFail(c, services.ErrBhInvalidImage)
		return
	}
	v, err := h.service.ServerCheck(c.Request.Context(), userID, childID, huntID, img, candidates)
	if err != nil {
		bhFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

// RecordCheck handles POST /children/:childId/bh/checks.
func (h *BhHandler) RecordCheck(c *gin.Context) {
	userID, childID, ok := childParam(c)
	if !ok {
		return
	}
	var req services.RecordCheckRequest
	if !bhBind(c, &req) {
		return
	}
	v, err := h.service.RecordCheck(userID, childID, req)
	if err != nil {
		bhFail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": v})
}

// Report handles POST /children/:childId/bh/checks/:id/report ("bukan itu").
func (h *BhHandler) ReportCheck(c *gin.Context) {
	userID, childID, ok := childParam(c)
	if !ok {
		return
	}
	checkID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		bhFail(c, services.ErrBhCheckNotFound)
		return
	}
	var req struct {
		ActualWordID *int64 `json:"actual_word_id"`
	}
	if c.Request.ContentLength != 0 && !bhBind(c, &req) {
		return
	}
	if err := h.service.ReportCheck(userID, childID, checkID, req.ActualWordID); err != nil {
		bhFail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Kamus handles GET /children/:childId/bh/kamus.
func (h *BhHandler) Kamus(c *gin.Context) {
	userID, childID, ok := childParam(c)
	if !ok {
		return
	}
	entries, err := h.service.Kamus(userID, childID)
	if err != nil {
		bhFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": entries})
}

// SyncKamus handles PUT /children/:childId/bh/kamus.
func (h *BhHandler) SyncKamus(c *gin.Context) {
	userID, childID, ok := childParam(c)
	if !ok {
		return
	}
	var req struct {
		Entries []services.KamusSyncEntry `json:"entries"`
	}
	if !bhBind(c, &req) {
		return
	}
	entries, err := h.service.SyncKamus(userID, childID, req.Entries)
	if err != nil {
		bhFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": entries})
}

// ExportKamus handles POST /children/:childId/bh/kamus/export: the Premium
// gate for the PDF the app builds from photos that never leave the phone.
func (h *BhHandler) ExportKamus(c *gin.Context) {
	userID, childID, ok := childParam(c)
	if !ok {
		return
	}
	if err := h.service.AuthorizeKamusExport(userID, childID); err != nil {
		bhFail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ParentReport handles GET /children/:childId/bh/report?week=YYYY-Www.
func (h *BhHandler) ParentReport(c *gin.Context) {
	userID, childID, ok := childParam(c)
	if !ok {
		return
	}
	r, err := h.service.Report(userID, childID, c.Query("week"))
	if err != nil {
		bhFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": r})
}
