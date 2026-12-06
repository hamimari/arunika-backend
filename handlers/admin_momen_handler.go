package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"arunika_backend/models"
	"arunika_backend/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// AdminMomenHandler serves the backoffice: Momen content, usage counts and
// the support view. Publishing needs the publisher role (checked here).
type AdminMomenHandler struct {
	service *services.MomenAdminService
	db      *gorm.DB
}

func NewAdminMomenHandler(s *services.MomenAdminService, db *gorm.DB) *AdminMomenHandler {
	return &AdminMomenHandler{service: s, db: db}
}

func adminMomenFail(c *gin.Context, err error) {
	var v *services.ValidationFailedError
	switch {
	case errors.As(err, &v):
		field := ""
		if len(v.Fields) > 0 {
			field = v.Fields[0].Path
		}
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "content is not valid", "code": "VALIDATION_FAILED", "field": field, "fields": v.Fields})
	case errors.Is(err, services.ErrMomenContentNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "CONTENT_NOT_FOUND"})
	case errors.Is(err, services.ErrMomenPublisherOnly):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "PUBLISHER_REQUIRED"})
	case errors.Is(err, services.ErrMomenUserMissing):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "USER_NOT_FOUND"})
	case errors.Is(err, services.ErrMomenDeviceNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "DEVICE_NOT_FOUND"})
	case errors.Is(err, services.ErrMomenAlreadySent):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "ALREADY_SENT"})
	case errors.Is(err, services.ErrMomenRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
	default:
		slog.Error("admin momen request failed", "path", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to process request"})
	}
}

// publisher reads the admin's current role from the database.
func (h *AdminMomenHandler) publisher(c *gin.Context) bool {
	adminID, _ := c.Get("adminID")
	var role string
	if err := h.db.Model(&models.AdminUser{}).
		Where("id = ? AND is_deleted = false", adminID).
		Pluck("role", &role).Error; err != nil {
		return false
	}
	return role == models.AdminRolePublisher
}

func contentID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		adminMomenFail(c, services.ErrMomenContentNotFound)
		return 0, false
	}
	return id, true
}

// ListContent handles GET /admin/momen/content?type=&status=&q=.
func (h *AdminMomenHandler) ListContent(c *gin.Context) {
	out, err := h.service.ListContent(c.Query("type"), c.Query("status"), c.Query("q"))
	if err != nil {
		adminMomenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// CreateContent handles POST /admin/momen/content.
func (h *AdminMomenHandler) CreateContent(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var in services.ContentInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body", "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.service.CreateContent(adminID, in)
	if err != nil {
		adminMomenFail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": out})
}

// UpdateContent handles PUT /admin/momen/content/:id.
func (h *AdminMomenHandler) UpdateContent(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	id, ok := contentID(c)
	if !ok {
		return
	}
	var in services.ContentInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body", "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.service.UpdateContent(adminID, h.publisher(c), id, in)
	if err != nil {
		adminMomenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (h *AdminMomenHandler) transition(c *gin.Context, do func(adminID uuid.UUID, id int64) (*services.MomenContentItem, error)) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	id, ok := contentID(c)
	if !ok {
		return
	}
	if !h.publisher(c) {
		adminMomenFail(c, services.ErrMomenPublisherOnly)
		return
	}
	out, err := do(adminID, id)
	if err != nil {
		adminMomenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// PublishContent handles POST /admin/momen/content/:id/publish.
func (h *AdminMomenHandler) PublishContent(c *gin.Context) { h.transition(c, h.service.PublishContent) }

// DeactivateContent handles POST /admin/momen/content/:id/deactivate.
func (h *AdminMomenHandler) DeactivateContent(c *gin.Context) {
	h.transition(c, h.service.DeactivateContent)
}

// Usage handles GET /admin/momen/usage?days=30|7.
func (h *AdminMomenHandler) Usage(c *gin.Context) {
	days := 30
	switch c.Query("days") {
	case "", "30":
	case "7":
		days = 7
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "days must be 7 or 30", "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.service.Usage(days)
	if err != nil {
		adminMomenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func userParam(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		adminMomenFail(c, services.ErrMomenUserMissing)
		return uuid.Nil, false
	}
	return id, true
}

// UserState handles GET /admin/users/:id/momen-state.
func (h *AdminMomenHandler) UserState(c *gin.Context) {
	id, ok := userParam(c)
	if !ok {
		return
	}
	out, err := h.service.UserState(id)
	if err != nil {
		adminMomenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// Resync handles POST /admin/users/:id/momen/resync.
func (h *AdminMomenHandler) Resync(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	id, ok := userParam(c)
	if !ok {
		return
	}
	var in struct {
		DeviceID string `json:"device_id"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body", "code": "INVALID_REQUEST"})
		return
	}
	dev, err := uuid.Parse(in.DeviceID)
	if err != nil {
		adminMomenFail(c, services.ErrMomenDeviceNotFound)
		return
	}
	if err := h.service.RequestResync(adminID, id, dev); err != nil {
		adminMomenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"ok": true}})
}

// DriveGuide handles POST /admin/users/:id/momen/drive-guide.
func (h *AdminMomenHandler) DriveGuide(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	id, ok := userParam(c)
	if !ok {
		return
	}
	if err := h.service.SendDriveGuide(adminID, id); err != nil {
		adminMomenFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"ok": true}})
}
