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

// AdminReportHandler serves Saran mingguan, report health and the support
// view.
type AdminReportHandler struct {
	service *services.ReportAdminService
	db      *gorm.DB
}

func NewAdminReportHandler(s *services.ReportAdminService, db *gorm.DB) *AdminReportHandler {
	return &AdminReportHandler{service: s, db: db}
}

func adminReportFail(c *gin.Context, err error) {
	var v *services.ValidationFailedError
	switch {
	case errors.As(err, &v):
		field := ""
		if len(v.Fields) > 0 {
			field = v.Fields[0].Path
		}
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "tip is not valid", "code": "VALIDATION_FAILED", "field": field, "fields": v.Fields})
	case errors.Is(err, services.ErrTipNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "TIP_NOT_FOUND"})
	case errors.Is(err, services.ErrTipPublisherOnly):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "PUBLISHER_REQUIRED"})
	case errors.Is(err, services.ErrReportUserMissing):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "USER_NOT_FOUND"})
	default:
		slog.Error("admin report request failed", "path", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to process request"})
	}
}

// publisher reads the admin's current role from the database.
func (h *AdminReportHandler) publisher(c *gin.Context) bool {
	adminID, _ := c.Get("adminID")
	var role string
	if err := h.db.Model(&models.AdminUser{}).
		Where("id = ? AND is_deleted = false", adminID).
		Pluck("role", &role).Error; err != nil {
		return false
	}
	return role == models.AdminRolePublisher
}

// ListTips handles GET /admin/report/tips?feature=&status=.
func (h *AdminReportHandler) ListTips(c *gin.Context) {
	tips, err := h.service.ListTips(c.Query("feature"), c.Query("status"))
	if err != nil {
		adminReportFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"tips": tips, "total": len(tips)}})
}

func (h *AdminReportHandler) save(c *gin.Context, id int64, status int) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var in services.TipInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	tip, err := h.service.SaveTip(adminID, h.publisher(c), id, in)
	if err != nil {
		adminReportFail(c, err)
		return
	}
	c.JSON(status, gin.H{"data": tip})
}

// CreateTip handles POST /admin/report/tips.
func (h *AdminReportHandler) CreateTip(c *gin.Context) { h.save(c, 0, http.StatusCreated) }

// UpdateTip handles PUT /admin/report/tips/:id.
func (h *AdminReportHandler) UpdateTip(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		adminReportFail(c, services.ErrTipNotFound)
		return
	}
	h.save(c, id, http.StatusOK)
}

// Health handles GET /admin/report/health?days=7|30.
func (h *AdminReportHandler) Health(c *gin.Context) {
	days := 7
	switch c.Query("days") {
	case "", "7":
	case "30":
		days = 30
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "days must be 7 or 30", "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.service.Health(days)
	if err != nil {
		adminReportFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// UserState handles GET /admin/users/:id/report-state.
func (h *AdminReportHandler) UserState(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		adminReportFail(c, services.ErrReportUserMissing)
		return
	}
	out, err := h.service.UserState(id)
	if err != nil {
		adminReportFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}
