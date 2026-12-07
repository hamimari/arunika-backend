package handlers

import (
	"arunika_backend/services"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type PlaySyncHandler struct {
	svc *services.PlayPriceSyncService
}

func NewPlaySyncHandler(svc *services.PlayPriceSyncService) *PlaySyncHandler {
	return &PlaySyncHandler{svc: svc}
}

// POST /admin/products/:id/play-sync
func (h *PlaySyncHandler) RetryProduct(c *gin.Context) { h.retry(c, services.PlaySyncProduct) }

// POST /admin/packages/:id/play-sync
func (h *PlaySyncHandler) RetryPackage(c *gin.Context) { h.retry(c, services.PlaySyncPackage) }

func (h *PlaySyncHandler) retry(c *gin.Context, kind services.PlaySyncKind) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	state, err := h.svc.Retry(c.Request.Context(), kind, id.String())
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	case errors.Is(err, services.ErrPlayNotSyncable):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, services.ErrPlaySyncDisabled):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case err != nil:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusOK, gin.H{"data": state})
	}
}

// GET /admin/play-sync/check
func (h *PlaySyncHandler) Check(c *gin.Context) {
	results, err := h.svc.Check(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": results})
}
