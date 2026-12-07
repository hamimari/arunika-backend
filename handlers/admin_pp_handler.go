package handlers

import (
	"context"
	"net/http"
	"strconv"

	"arunika_backend/models"
	"arunika_backend/petualangan"
	"arunika_backend/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// AdminPpHandler serves /admin/pp and the feature roles.
type AdminPpHandler struct{ pp *services.PpAdminService }

func NewAdminPpHandler(pp *services.PpAdminService) *AdminPpHandler { return &AdminPpHandler{pp: pp} }

const (
	ppComponentUpload = 64 << 10
	ppBaseUpload      = 128 << 10
	ppAdminBody       = 128 << 10
)

func ppPage(c *gin.Context) (page, size int) {
	page, size = 1, 50
	if n, err := strconv.Atoi(c.Query("page")); err == nil && n > 0 && n <= 100000 {
		page = n
	}
	if n, err := strconv.Atoi(c.Query("page_size")); err == nil && n > 0 {
		size = min(n, 200)
	}
	return page, size
}

func ppList(c *gin.Context, data interface{}, total int64, err error) {
	if err != nil {
		ppError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "total": total})
}

// ppPaged cuts one page out of a list read whole.
func ppPaged[T any](c *gin.Context, rows []T, err error) {
	page, size := ppPage(c)
	from := min((page-1)*size, len(rows))
	to := min(from+size, len(rows))
	ppList(c, append([]T{}, rows[from:to]...), int64(len(rows)), err)
}

func ppAdminDecode(c *gin.Context, dst interface{}) bool {
	return ppDecode(c, ppAdminBody, "BODY_TOO_LARGE", dst)
}

func ppFieldError(field, reason string) error {
	return &services.PpError{Status: http.StatusUnprocessableEntity, Code: "VALIDATION_FAILED",
		Message: "validation failed", Extra: map[string]interface{}{"field": field, "reason": reason}}
}

// ── Components and bases ─────────────────────────────────────────────────────

func (h *AdminPpHandler) Components(c *gin.Context) {
	rows, err := h.pp.Components(c.Query("grp"))
	ppPaged(c, rows, err)
}

func (h *AdminPpHandler) Component(c *gin.Context) {
	out, err := h.pp.Component(c.Param("id"))
	ppReply(c, http.StatusOK, out, err)
}

type ppComponentRequest struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Grp        string `json:"grp"`
	AppTab     string `json:"app_tab"`
	Layer      string `json:"layer"`
	W          int    `json:"w"`
	H          int    `json:"h"`
	IsPath     bool   `json:"is_path"`
	Unsafe     bool   `json:"unsafe"`
	Blocking   bool   `json:"blocking"`
	Rotatable  bool   `json:"rotatable"`
	Connects   bool   `json:"connects"`
	LinksLayer bool   `json:"links_layer"`
	Visible    *bool  `json:"visible"`
	Sort       int    `json:"sort"`
}

func (r ppComponentRequest) fields(visible bool) models.PpComponentFields {
	if r.Visible != nil {
		visible = *r.Visible
	}
	return models.PpComponentFields{
		ID: r.ID, Name: r.Name, Grp: r.Grp, AppTab: r.AppTab, Layer: r.Layer, W: r.W, H: r.H, IsPath: r.IsPath,
		Unsafe: r.Unsafe, Blocking: r.Blocking, Rotatable: r.Rotatable, Connects: r.Connects,
		LinksLayer: r.LinksLayer, Visible: visible, Sort: r.Sort,
	}
}

func (h *AdminPpHandler) CreateComponent(c *gin.Context) {
	admin, ok := ppAdmin(c)
	var req ppComponentRequest
	if !ok || !ppAdminDecode(c, &req) {
		return
	}
	out, err := h.pp.CreateComponent(admin, req.fields(true))
	ppReply(c, http.StatusCreated, out, err)
}

func (h *AdminPpHandler) UpdateComponent(c *gin.Context) {
	admin, ok := ppAdmin(c)
	var req ppComponentRequest
	if !ok || !ppAdminDecode(c, &req) {
		return
	}
	id := c.Param("id")
	if req.ID != "" && req.ID != id {
		ppError(c, ppFieldError("id", "not_editable"))
		return
	}
	current, err := h.pp.Component(id)
	if err != nil {
		ppError(c, err)
		return
	}
	out, err := h.pp.UpdateComponent(admin, id, req.fields(current.Visible))
	ppReply(c, http.StatusOK, out, err)
}

func (h *AdminPpHandler) svg(c *gin.Context, limit int64,
	store func(context.Context, uuid.UUID, string, []byte) (*services.PpSvg, error)) {
	admin, ok := ppAdmin(c)
	if !ok {
		return
	}
	data, ok := ppUpload(c, limit)
	if !ok {
		return
	}
	out, err := store(c.Request.Context(), admin, c.Param("id"), data)
	ppReply(c, http.StatusOK, out, err)
}

func (h *AdminPpHandler) ComponentSVG(c *gin.Context) {
	h.svg(c, ppComponentUpload, h.pp.ComponentSVG)
}
func (h *AdminPpHandler) BaseSVG(c *gin.Context) { h.svg(c, ppBaseUpload, h.pp.BaseSVG) }

func (h *AdminPpHandler) UnsafeImpact(c *gin.Context) {
	hunts, maps, err := h.pp.UnsafeImpact(c.Param("id"))
	ppReply(c, http.StatusOK, gin.H{"hunts": hunts, "maps": maps}, err)
}

func (h *AdminPpHandler) Bases(c *gin.Context) {
	rows, err := h.pp.Bases()
	ppPaged(c, rows, err)
}

func (h *AdminPpHandler) CreateBase(c *gin.Context) {
	admin, ok := ppAdmin(c)
	var req struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	if !ok || !ppAdminDecode(c, &req) {
		return
	}
	out, err := h.pp.CreateBase(admin, req.ID, req.Name, req.Kind)
	ppReply(c, http.StatusCreated, out, err)
}

// ── Packs ────────────────────────────────────────────────────────────────────

func (h *AdminPpHandler) Packs(c *gin.Context) {
	page, size := ppPage(c)
	rows, total, err := h.pp.Packs(page, size)
	ppList(c, rows, total, err)
}

func (h *AdminPpHandler) ValidatePack(c *gin.Context) {
	if !ppAdminDecode(c, &struct{}{}) {
		return
	}
	out, err := h.pp.ValidatePack(c.Request.Context())
	ppReply(c, http.StatusOK, out, err)
}

func (h *AdminPpHandler) PublishPack(c *gin.Context) {
	admin, ok := ppAdmin(c)
	var req struct {
		ConfirmUnsafeChanges bool `json:"confirm_unsafe_changes"`
	}
	if !ok || !ppAdminDecode(c, &req) {
		return
	}
	out, err := h.pp.PublishPack(c.Request.Context(), admin, req.ConfirmUnsafeChanges)
	ppReply(c, http.StatusCreated, out, err)
}

// ── Riddles, templates, ideas ────────────────────────────────────────────────

func (h *AdminPpHandler) Riddles(c *gin.Context) {
	filter := services.PpRiddleFilter{ComponentID: c.Query("component_id"), Status: c.Query("status")}
	if raw := c.Query("age"); raw != "" {
		age, err := strconv.Atoi(raw)
		if err != nil || age < 2 || age > 12 {
			ppError(c, ppFieldError("age", "invalid"))
			return
		}
		filter.Age = &age
	}
	page, size := ppPage(c)
	rows, total, err := h.pp.Riddles(filter, page, size)
	ppList(c, rows, total, err)
}

func (h *AdminPpHandler) saveRiddle(c *gin.Context, id *uuid.UUID, status int) {
	admin, ok := ppAdmin(c)
	var req struct {
		ComponentID  string     `json:"component_id"`
		Text         string     `json:"text"`
		AgeMin       int        `json:"age_min"`
		AgeMax       int        `json:"age_max"`
		VoiceAssetID *uuid.UUID `json:"voice_asset_id"`
		Status       string     `json:"status"`
	}
	if !ok || !ppAdminDecode(c, &req) {
		return
	}
	out, err := h.pp.SaveRiddle(admin, id, services.PpRiddleInput{
		ComponentID: req.ComponentID, Text: req.Text, AgeMin: req.AgeMin, AgeMax: req.AgeMax,
		VoiceAssetID: req.VoiceAssetID, Status: req.Status,
	})
	ppReply(c, status, out, err)
}

func (h *AdminPpHandler) CreateRiddle(c *gin.Context) { h.saveRiddle(c, nil, http.StatusCreated) }

func (h *AdminPpHandler) UpdateRiddle(c *gin.Context) {
	if id, ok := ppParam(c, "id"); ok {
		h.saveRiddle(c, &id, http.StatusOK)
	}
}

func (h *AdminPpHandler) Templates(c *gin.Context) {
	rows, err := h.pp.Templates()
	ppPaged(c, rows, err)
}

type ppTemplateRequest struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Layers      []string     `json:"layers"`
	Doc         models.JSONB `json:"doc"`
	Premium     bool         `json:"premium"`
	AgeMin      *int         `json:"age_min"`
	AgeMax      *int         `json:"age_max"`
	Status      string       `json:"status"`
	Sort        int          `json:"sort"`
}

func (h *AdminPpHandler) saveTemplate(c *gin.Context, create bool) {
	admin, ok := ppAdmin(c)
	var req ppTemplateRequest
	if !ok || !ppAdminDecode(c, &req) {
		return
	}
	status := http.StatusCreated
	if !create {
		status = http.StatusOK
		// The path names the template; a body id is optional.
		if id := c.Param("id"); req.ID == "" {
			req.ID = id
		} else if req.ID != id {
			ppError(c, ppFieldError("id", "not_editable"))
			return
		}
	}
	if len(req.Doc) == 0 || len(req.Doc) > petualangan.MaxDocBytes {
		ppError(c, ppFieldError("doc", "invalid"))
		return
	}
	out, err := h.pp.SaveTemplate(admin, create, models.PpTemplate{
		ID: req.ID, Name: req.Name, Description: req.Description, Layers: req.Layers, Doc: req.Doc,
		Premium: req.Premium, AgeMin: req.AgeMin, AgeMax: req.AgeMax, Status: req.Status, Sort: req.Sort,
	})
	ppReply(c, status, out, err)
}

func (h *AdminPpHandler) CreateTemplate(c *gin.Context) { h.saveTemplate(c, true) }
func (h *AdminPpHandler) UpdateTemplate(c *gin.Context) { h.saveTemplate(c, false) }

func (h *AdminPpHandler) Ideas(c *gin.Context) {
	rows, err := h.pp.Ideas()
	ppPaged(c, rows, err)
}

func (h *AdminPpHandler) saveIdea(c *gin.Context, id *uuid.UUID, status int) {
	admin, ok := ppAdmin(c)
	var req struct {
		Name    string                `json:"name"`
		Steps   []services.PpIdeaStep `json:"steps"`
		AgeMin  int                   `json:"age_min"`
		AgeMax  int                   `json:"age_max"`
		Premium bool                  `json:"premium"`
		Status  string                `json:"status"`
	}
	if !ok || !ppAdminDecode(c, &req) {
		return
	}
	out, err := h.pp.SaveIdea(admin, id, services.PpIdeaInput{
		Name: req.Name, Steps: req.Steps, AgeMin: req.AgeMin, AgeMax: req.AgeMax, Premium: req.Premium, Status: req.Status,
	})
	ppReply(c, status, out, err)
}

func (h *AdminPpHandler) CreateIdea(c *gin.Context) { h.saveIdea(c, nil, http.StatusCreated) }

func (h *AdminPpHandler) UpdateIdea(c *gin.Context) {
	if id, ok := ppParam(c, "id"); ok {
		h.saveIdea(c, &id, http.StatusOK)
	}
}

// ── Moderation, stats, roles ─────────────────────────────────────────────────

func (h *AdminPpHandler) Holds(c *gin.Context) {
	page, size := ppPage(c)
	rows, total, err := h.pp.Holds(c.Query("status"), page, size)
	ppList(c, rows, total, err)
}

func (h *AdminPpHandler) Hold(c *gin.Context) {
	admin, ok := ppAdmin(c)
	if !ok {
		return
	}
	if id, ok := ppParam(c, "id"); ok {
		out, err := h.pp.Hold(admin, id)
		c.Header("Cache-Control", "private, no-store")
		ppReply(c, http.StatusOK, out, err)
	}
}

func (h *AdminPpHandler) DecideHold(c *gin.Context) {
	admin, ok := ppAdmin(c)
	if !ok {
		return
	}
	id, ok := ppParam(c, "id")
	var req struct {
		Decision string `json:"decision"`
	}
	if !ok || !ppAdminDecode(c, &req) {
		return
	}
	out, err := h.pp.DecideHold(admin, id, req.Decision)
	ppReply(c, http.StatusOK, out, err)
}

func (h *AdminPpHandler) Media(c *gin.Context) {
	if admin, ok := ppAdmin(c); ok {
		data, err := h.pp.Media(c.Request.Context(), admin, c.Param("token"))
		ppAudio(c, data, err)
	}
}

func (h *AdminPpHandler) Stats(c *gin.Context) {
	days := 7
	if raw := c.Query("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			ppError(c, ppFieldError("days", "invalid"))
			return
		}
		days = n
	}
	out, err := h.pp.Stats(days)
	ppReply(c, http.StatusOK, out, err)
}

func (h *AdminPpHandler) MyFeatureRoles(c *gin.Context) {
	if admin, ok := ppAdmin(c); ok {
		roles, err := h.pp.FeatureRoles(admin)
		ppReply(c, http.StatusOK, gin.H{"roles": roles}, err)
	}
}

func (h *AdminPpHandler) SetFeatureRoles(c *gin.Context) {
	admin, ok := ppAdmin(c)
	if !ok {
		return
	}
	target, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "admin not found", "code": "ADMIN_NOT_FOUND"})
		return
	}
	var req struct {
		Roles []string `json:"roles"`
	}
	if !ppAdminDecode(c, &req) {
		return
	}
	if req.Roles == nil {
		ppError(c, ppFieldError("roles", "required"))
		return
	}
	roles, err := h.pp.SetFeatureRoles(admin, target, req.Roles)
	ppReply(c, http.StatusOK, gin.H{"id": target, "roles": roles}, err)
}
