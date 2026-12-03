package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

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
		errors.Is(err, services.ErrQueueRowNotFound), errors.Is(err, services.ErrARCardNotFound),
		errors.Is(err, services.ErrBadgeNotFound), errors.Is(err, services.ErrMissionNotFound),
		errors.Is(err, services.ErrEvalNotFound):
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

// Quality handles GET /admin/nature/quality.
func (h *AdminNatureHandler) Quality(c *gin.Context) {
	days, _ := strconv.Atoi(c.Query("days"))
	rep, err := h.service.Quality(days)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rep})
}

// StaleClips handles GET /admin/nature/stale-clips.
func (h *AdminNatureHandler) StaleClips(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("limit"))
	rows, err := h.service.StaleClips(limit)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

// Settings handles GET /admin/nature/settings.
func (h *AdminNatureHandler) Settings(c *gin.Context) {
	v, err := h.service.Settings(c.Request.Context())
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

// SaveSettings handles PUT /admin/nature/settings.
func (h *AdminNatureHandler) SaveSettings(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var in map[string]json.RawMessage
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	v, err := h.service.SaveSettings(c.Request.Context(), adminID, in)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

// Missions handles GET /admin/nature/missions.
func (h *AdminNatureHandler) Missions(c *gin.Context) {
	rows, err := h.service.Missions()
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

// SetMissionActive handles PATCH /admin/nature/missions/:id.
func (h *AdminNatureHandler) SetMissionActive(c *gin.Context) {
	adminID, id, ok := h.ids(c)
	if !ok {
		return
	}
	var body struct {
		Active bool `json:"active"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	if err := h.service.SetMissionActive(adminID, id, body.Active); err != nil {
		adminNatureFail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListBadges handles GET /admin/nature/badges.
func (h *AdminNatureHandler) ListBadges(c *gin.Context) {
	rows, err := h.service.ListBadges()
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

// CreateBadge handles POST /admin/nature/badges.
func (h *AdminNatureHandler) CreateBadge(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var in services.BadgeInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	b, err := h.service.CreateBadge(adminID, in)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": b})
}

// SaveBadge handles PUT /admin/nature/badges/:id.
func (h *AdminNatureHandler) SaveBadge(c *gin.Context) {
	adminID, id, ok := h.ids(c)
	if !ok {
		return
	}
	var in services.BadgeInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	b, err := h.service.SaveBadge(adminID, id, in)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": b})
}

// SetBadgeActive handles PATCH /admin/nature/badges/:id.
func (h *AdminNatureHandler) SetBadgeActive(c *gin.Context) {
	adminID, id, ok := h.ids(c)
	if !ok {
		return
	}
	var body struct {
		Active bool `json:"active"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	b, err := h.service.SetBadgeActive(adminID, id, body.Active)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": b})
}

// ListEvaluations handles GET /admin/nature/evaluations.
func (h *AdminNatureHandler) ListEvaluations(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("limit"))
	rows, err := h.service.ListEvaluations(limit)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

// GetEvaluation handles GET /admin/nature/evaluations/:id.
func (h *AdminNatureHandler) GetEvaluation(c *gin.Context) {
	_, id, ok := h.ids(c)
	if !ok {
		return
	}
	rep, err := h.service.Evaluation(id)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rep})
}

// StartEvaluation handles POST /admin/nature/evaluations: a multipart upload
// of the labelled CSV, or JSON with the rows inline.
func (h *AdminNatureHandler) StartEvaluation(c *gin.Context) {
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var (
		items     []services.EvalItem
		name      = c.PostForm("name")
		providers []string
	)
	if p := c.PostForm("providers"); p != "" {
		providers = strings.Split(p, ",")
	}
	file, err := c.FormFile("file")
	switch {
	case err == nil:
		f, err := file.Open()
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "could not read the file"})
			return
		}
		defer f.Close()
		items, err = services.ParseEvalCSV(io.LimitReader(f, 4<<20))
		if err != nil {
			adminNatureFail(c, err)
			return
		}
	default:
		var body struct {
			Name      string              `json:"name"`
			Providers []string            `json:"providers"`
			Items     []services.EvalItem `json:"items"`
			CSV       string              `json:"csv"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
		name, providers = body.Name, body.Providers
		if body.CSV != "" {
			items, err = services.ParseEvalCSV(strings.NewReader(body.CSV))
			if err != nil {
				adminNatureFail(c, err)
				return
			}
		} else {
			items = body.Items
		}
	}
	if len(items) == 0 {
		adminNatureFail(c, services.ParseEvalCSVEmpty())
		return
	}
	run, err := h.service.StartEvaluation(adminID, name, trimAll(providers), items)
	if err != nil {
		adminNatureFail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"data": run})
}

func trimAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ApplyCalibration handles POST /admin/nature/evaluations/:id/calibration.
func (h *AdminNatureHandler) ApplyCalibration(c *gin.Context) {
	adminID, id, ok := h.ids(c)
	if !ok {
		return
	}
	var body struct {
		Provider string `json:"provider"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Provider == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	if err := h.service.ApplyCalibration(adminID, id, body.Provider); err != nil {
		adminNatureFail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
