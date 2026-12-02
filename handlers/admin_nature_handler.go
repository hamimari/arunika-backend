package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"arunika_backend/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// AdminNatureHandler serves /admin/nature/*: the Tanya Alam species library,
// review, templates and writing queue.
type AdminNatureHandler struct {
	service *services.NatureAdminService
}

func NewAdminNatureHandler(s *services.NatureAdminService) *AdminNatureHandler {
	return &AdminNatureHandler{service: s}
}

func adminNatureFail(c *gin.Context, err error) {
	var fe *services.NatureFieldError
	switch {
	case errors.As(err, &fe):
		status := http.StatusUnprocessableEntity
		c.JSON(status, gin.H{"error": err.Error(), "code": fe.Code, "fields": fe.Fields})
	case errors.Is(err, services.ErrSpeciesNotFound), errors.Is(err, services.ErrTemplateNotFound),
		errors.Is(err, services.ErrQueueRowNotFound), errors.Is(err, services.ErrARCardNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "NOT_FOUND"})
	case errors.Is(err, services.ErrSpeciesNameTaken):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "SPECIES_EXISTS"})
	case errors.Is(err, services.ErrSpeciesConflict):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "SPECIES_CONFLICT"})
	case errors.Is(err, services.ErrNeedsApprover):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "APPROVER_REQUIRED"})
	case errors.Is(err, services.ErrSafetyTooLow):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "SAFETY_TOO_LOW"})
	case errors.Is(err, services.ErrNotSubmitted):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "NOT_SUBMITTED"})
	default:
		slog.Error("admin nature request failed", "path", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to process request"})
	}
}

func (h *AdminNatureHandler) ids(c *gin.Context) (uuid.UUID, uuid.UUID, bool) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return uuid.Nil, uuid.Nil, false
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		adminNatureFail(c, services.ErrSpeciesNotFound)
		return uuid.Nil, uuid.Nil, false
	}
	return adminID, id, true
}

// ListSpecies handles GET /admin/nature/species.
func (h *AdminNatureHandler) ListSpecies(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	per, _ := strconv.Atoi(c.Query("per_page"))
	rows, total, err := h.service.ListSpecies(services.SpeciesListFilter{
		Status: c.Query("status"), Group: c.Query("group"), Query: c.Query("q"),
		Pending: c.Query("pending") == "true", Page: page, PerPage: per,
	})
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows, "total": total})
}

// GetSpecies handles GET /admin/nature/species/:id.
func (h *AdminNatureHandler) GetSpecies(c *gin.Context) {
	_, id, ok := h.ids(c)
	if !ok {
		return
	}
	d, err := h.service.GetSpecies(id)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": d})
}

// CreateSpecies handles POST /admin/nature/species.
func (h *AdminNatureHandler) CreateSpecies(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var in services.SpeciesSaveInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	d, err := h.service.CreateSpecies(adminID, in)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": d})
}

// SaveSpecies handles PUT /admin/nature/species/:id.
func (h *AdminNatureHandler) SaveSpecies(c *gin.Context) {
	adminID, id, ok := h.ids(c)
	if !ok {
		return
	}
	var in services.SpeciesSaveInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	d, err := h.service.SaveSpecies(c.Request.Context(), adminID, id, in)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": d})
}

// Submit handles POST /admin/nature/species/:id/submit.
func (h *AdminNatureHandler) Submit(c *gin.Context) {
	adminID, id, ok := h.ids(c)
	if !ok {
		return
	}
	d, err := h.service.SubmitSpecies(adminID, id)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": d})
}

// Approve handles POST /admin/nature/species/:id/approve.
func (h *AdminNatureHandler) Approve(c *gin.Context) {
	adminID, id, ok := h.ids(c)
	if !ok {
		return
	}
	d, err := h.service.ApproveSpecies(adminID, id)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": d})
}

// Return handles POST /admin/nature/species/:id/return.
func (h *AdminNatureHandler) Return(c *gin.Context) {
	adminID, id, ok := h.ids(c)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&body)
	d, err := h.service.ReturnSpecies(adminID, id, body.Reason)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": d})
}

// SetLookalikes handles PUT /admin/nature/species/:id/lookalikes.
func (h *AdminNatureHandler) SetLookalikes(c *gin.Context) {
	adminID, id, ok := h.ids(c)
	if !ok {
		return
	}
	var body struct {
		IDs []uuid.UUID `json:"ids"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	d, err := h.service.SetLookalikes(adminID, id, body.IDs)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": d})
}

// ListTemplates handles GET /admin/nature/templates.
func (h *AdminNatureHandler) ListTemplates(c *gin.Context) {
	rows, err := h.service.ListTemplates()
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

// SaveTemplate handles PUT /admin/nature/templates/:group.
func (h *AdminNatureHandler) SaveTemplate(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var in services.TemplateInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	v, err := h.service.SaveTemplate(c.Request.Context(), adminID, c.Param("group"), in)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

// Queue handles GET /admin/nature/queue.
func (h *AdminNatureHandler) Queue(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("limit"))
	rows, err := h.service.Queue(limit)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

// Curate handles POST /admin/nature/queue/curate.
func (h *AdminNatureHandler) Curate(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var body struct {
		Provider string `json:"provider"`
		TaxonKey string `json:"taxon_key"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.TaxonKey == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	d, err := h.service.Curate(adminID, body.Provider, body.TaxonKey)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": d})
}
