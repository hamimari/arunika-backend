package handlers

import (
	"errors"
	"log/slog"
	"net/http"

	"arunika_backend/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// ReportHandler serves Laporan Orang Tua to the app.
type ReportHandler struct {
	service *services.ReportService
}

func NewReportHandler(s *services.ReportService) *ReportHandler { return &ReportHandler{service: s} }

func reportFail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, services.ErrChildNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "CHILD_NOT_FOUND"})
	case errors.Is(err, services.ErrInvalidWeek):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_WEEK"})
	case errors.Is(err, services.ErrReportRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
	default:
		slog.Error("report request failed", "path", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to process request"})
	}
}

func reportChildParam(c *gin.Context) (uuid.UUID, uuid.UUID, bool) {
	userID, err := requireUserID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return uuid.Nil, uuid.Nil, false
	}
	childID, err := uuid.Parse(c.Param("childId"))
	if err != nil {
		reportFail(c, services.ErrChildNotFound)
		return uuid.Nil, uuid.Nil, false
	}
	return userID, childID, true
}

func reportPage[T any](c *gin.Context, build func(userID, childID uuid.UUID, week string) (T, error)) {
	userID, childID, ok := reportChildParam(c)
	if !ok {
		return
	}
	out, err := build(userID, childID, c.Query("week"))
	if err != nil {
		reportFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// Weekly handles GET /children/:childId/report?week=.
func (h *ReportHandler) Weekly(c *gin.Context) { reportPage(c, h.service.Weekly) }

// Huruf handles GET /children/:childId/report/huruf?week=.
func (h *ReportHandler) Huruf(c *gin.Context) { reportPage(c, h.service.Huruf) }

// Angka handles GET /children/:childId/report/angka?week=.
func (h *ReportHandler) Angka(c *gin.Context) { reportPage(c, h.service.Angka) }

// IngestPlayEvents handles POST /children/:childId/play-events.
func (h *ReportHandler) IngestPlayEvents(c *gin.Context) {
	userID, childID, ok := reportChildParam(c)
	if !ok {
		return
	}
	var body struct {
		Events []services.PlayEventInput `json:"events"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		reportFail(c, services.ErrReportRequest)
		return
	}
	res, err := h.service.IngestPlayEvents(userID, childID, body.Events)
	if err != nil {
		reportFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}
