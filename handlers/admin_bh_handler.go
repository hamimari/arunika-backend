package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"arunika_backend/models"
	"arunika_backend/services"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const maxBhCSV = 1 << 20

// AdminBhHandler serves the backoffice word bank and quality pages.
type AdminBhHandler struct {
	service *services.BhAdminService
	db      *gorm.DB
}

func NewAdminBhHandler(s *services.BhAdminService, db *gorm.DB) *AdminBhHandler {
	return &AdminBhHandler{service: s, db: db}
}

func adminBhFail(c *gin.Context, err error) {
	var v *services.ValidationFailedError
	switch {
	case errors.As(err, &v):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "word is not valid", "code": "VALIDATION_FAILED", "fields": v.Fields})
	case errors.Is(err, services.ErrBhWordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "WORD_NOT_FOUND"})
	case errors.Is(err, services.ErrBhDuplicateWord):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "DUPLICATE_WORD"})
	case errors.Is(err, services.ErrBhPublisherOnly):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "ROLE_REQUIRED"})
	case errors.Is(err, services.ErrBhBadCSV):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "BAD_CSV"})
	default:
		slog.Error("admin berburu huruf request failed", "path", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to process request"})
	}
}

// publisher reads the admin's current role from the database, so a demotion
// takes effect immediately.
func (h *AdminBhHandler) publisher(c *gin.Context) bool {
	adminID, _ := c.Get("adminID")
	var role string
	if err := h.db.Model(&models.AdminUser{}).
		Where("id = ? AND is_deleted = false", adminID).
		Pluck("role", &role).Error; err != nil {
		return false
	}
	return role == models.AdminRolePublisher
}

// List handles GET /admin/bh/words?letter=&q=.
func (h *AdminBhHandler) List(c *gin.Context) {
	l, err := h.service.List(c.Query("letter"), c.Query("q"))
	if err != nil {
		adminBhFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": l})
}

func (h *AdminBhHandler) save(c *gin.Context, id int64, status int) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var in services.BhWordInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	w, err := h.service.Save(adminID, h.publisher(c), id, in)
	if err != nil {
		adminBhFail(c, err)
		return
	}
	c.JSON(status, gin.H{"data": w})
}

// Create handles POST /admin/bh/words.
func (h *AdminBhHandler) Create(c *gin.Context) { h.save(c, 0, http.StatusCreated) }

// Update handles PUT /admin/bh/words/:id.
func (h *AdminBhHandler) Update(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		adminBhFail(c, services.ErrBhWordNotFound)
		return
	}
	h.save(c, id, http.StatusOK)
}

// Import handles POST /admin/bh/words/import (multipart "file", CSV).
func (h *AdminBhHandler) Import(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBhCSV)
	header, err := c.FormFile("file")
	if err != nil {
		adminBhFail(c, services.ErrBhBadCSV)
		return
	}
	f, err := header.Open()
	if err != nil {
		adminBhFail(c, services.ErrBhBadCSV)
		return
	}
	defer func() { _ = f.Close() }()
	res, err := h.service.Import(adminID, h.publisher(c), f)
	if err != nil {
		adminBhFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// Quality handles GET /admin/bh/quality?days=7|30|90.
func (h *AdminBhHandler) Quality(c *gin.Context) {
	days, _ := strconv.Atoi(c.Query("days"))
	q, err := h.service.Quality(days)
	if err != nil {
		adminBhFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": q})
}
