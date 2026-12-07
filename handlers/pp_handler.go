package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"arunika_backend/petualangan"
	"arunika_backend/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// PpHandler serves the family-facing Peta Petualangan routes.
type PpHandler struct {
	pp   *services.PpService
	gate *services.ParentGateService
}

func NewPpHandler(pp *services.PpService, gate *services.ParentGateService) *PpHandler {
	return &PpHandler{pp: pp, gate: gate}
}

// ── Parent gate ──────────────────────────────────────────────────────────────

func (h *PpHandler) GateChallenge(c *gin.Context) {
	user, ok := ppUser(c)
	if !ok || !ppBody(c, &struct{}{}) {
		return
	}
	out, err := h.gate.Challenge(c.Request.Context(), user, c.GetString("sid"))
	ppReply(c, http.StatusCreated, out, err)
}

func (h *PpHandler) GateVerify(c *gin.Context) {
	user, ok := ppUser(c)
	if !ok {
		return
	}
	var req struct {
		ChallengeID uuid.UUID `json:"challenge_id"`
		Answer      int       `json:"answer"`
	}
	if !ppBody(c, &req) {
		return
	}
	out, err := h.gate.Verify(c.Request.Context(), user, c.GetString("sid"), req.ChallengeID, req.Answer)
	ppReply(c, http.StatusOK, out, err)
}

// ── Library ──────────────────────────────────────────────────────────────────

func (h *PpHandler) LatestPack(c *gin.Context) {
	out, err := h.pp.LatestPack()
	ppReply(c, http.StatusOK, out, err)
}

func (h *PpHandler) Templates(c *gin.Context) {
	if user, ok := ppUser(c); ok {
		out, err := h.pp.Templates(user)
		ppReply(c, http.StatusOK, out, err)
	}
}

func (h *PpHandler) Ideas(c *gin.Context) {
	if user, ok := ppUser(c); ok {
		out, err := h.pp.Ideas(user)
		ppReply(c, http.StatusOK, out, err)
	}
}

func ppRiddleQueryError(field string) error {
	return &services.PpError{Status: http.StatusUnprocessableEntity, Code: "VALIDATION_FAILED",
		Message: "validation failed", Extra: map[string]interface{}{"field": field, "reason": "invalid"}}
}

func (h *PpHandler) Riddles(c *gin.Context) {
	component := c.Query("component_id")
	if !petualangan.ValidComponentID(component) {
		ppError(c, ppRiddleQueryError("component_id"))
		return
	}
	var age *int
	if raw, given := c.GetQuery("age"); given {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 2 || n > 12 {
			ppError(c, ppRiddleQueryError("age"))
			return
		}
		age = &n
	}
	out, err := h.pp.Riddles(component, age)
	ppReply(c, http.StatusOK, out, err)
}

// ── Maps ─────────────────────────────────────────────────────────────────────

func (h *PpHandler) ListMaps(c *gin.Context) {
	user, ok := ppUser(c)
	if !ok {
		return
	}
	maps, deleted, err := h.pp.ListMaps(user)
	if err != nil {
		ppError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": maps, "deleted": deleted})
}

func (h *PpHandler) CreateMap(c *gin.Context) {
	user, ok := ppUser(c)
	if !ok {
		return
	}
	var req struct {
		ID         uuid.UUID       `json:"id"`
		TemplateID string          `json:"template_id"`
		Name       string          `json:"name"`
		ChildID    *uuid.UUID      `json:"child_id"`
		Doc        json.RawMessage `json:"doc"`
	}
	if !ppDecode(c, ppDocBody, "DOC_TOO_LARGE", &req) {
		return
	}
	out, created, err := h.pp.CreateMap(user, services.PpMapCreate{
		ID: req.ID, TemplateID: req.TemplateID, Name: req.Name, ChildID: req.ChildID, Doc: req.Doc,
	})
	ppCreated(c, created, out, err)
}

func (h *PpHandler) GetMap(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	out, err := h.pp.GetMap(user, id)
	if err == nil {
		c.Header("ETag", `"`+strconv.Itoa(out.Rev)+`"`)
	}
	ppReply(c, http.StatusOK, out, err)
}

func (h *PpHandler) SaveMap(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	rev, ok := ppIfMatch(c)
	if !ok {
		return
	}
	var req struct {
		Doc json.RawMessage `json:"doc"`
	}
	if !ppDecode(c, ppDocBody, "DOC_TOO_LARGE", &req) {
		return
	}
	out, err := h.pp.SaveMap(user, id, rev, req.Doc)
	ppReply(c, http.StatusOK, out, err)
}

func (h *PpHandler) DeleteMap(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		ppNoContent(c, h.pp.DeleteMap(user, id))
	}
}

// ── Hunts ────────────────────────────────────────────────────────────────────

func (h *PpHandler) ListHunts(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		out, err := h.pp.ListHunts(user, id)
		ppReply(c, http.StatusOK, out, err)
	}
}

func (h *PpHandler) CreateHunt(c *gin.Context) {
	user, mapID, ok := ppUserAndID(c)
	if !ok {
		return
	}
	var req struct {
		ID        uuid.UUID `json:"id"`
		Title     string    `json:"title"`
		CreatedBy string    `json:"created_by"`
	}
	if !ppBody(c, &req) {
		return
	}
	out, created, err := h.pp.CreateHunt(user, mapID, req.ID, req.Title, req.CreatedBy)
	ppCreated(c, created, out, err)
}

func (h *PpHandler) GetHunt(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		out, err := h.pp.GetHunt(user, id)
		ppReply(c, http.StatusOK, out, err)
	}
}

// ppClueIn accepts a clue as the server sends it: the server-owned fields are
// allowed so a client can send a hunt back, and are ignored.
type ppClueIn struct {
	ID         uuid.UUID  `json:"id"`
	Position   int        `json:"position"`
	IsTreasure bool       `json:"is_treasure"`
	Kind       string     `json:"kind"`
	Layer      string     `json:"layer"`
	X          int        `json:"x"`
	Y          int        `json:"y"`
	RiddleID   *uuid.UUID `json:"riddle_id"`
	Text       *string    `json:"text"`

	AnchorItem     json.RawMessage `json:"anchor_item"`
	RoomID         json.RawMessage `json:"room_id"`
	CrossesDoor    json.RawMessage `json:"crosses_door"`
	NeedsMove      json.RawMessage `json:"needs_move"`
	HasVoice       json.RawMessage `json:"has_voice"`
	VoiceMs        json.RawMessage `json:"voice_ms"`
	VoiceVersion   json.RawMessage `json:"voice_version"`
	RiddleText     json.RawMessage `json:"riddle_text"`
	RiddleAudioURL json.RawMessage `json:"riddle_audio_url"`
}

func (h *PpHandler) SaveHunt(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	rev, ok := ppIfMatch(c)
	if !ok {
		return
	}
	var req struct {
		Title     string                `json:"title"`
		MapRev    int                   `json:"map_rev"`
		Checklist petualangan.Checklist `json:"checklist"`
		Clues     []ppClueIn            `json:"clues"`
	}
	if !ppDecode(c, ppHuntBody, "BODY_TOO_LARGE", &req) {
		return
	}
	in := services.PpHuntSave{Title: req.Title, MapRev: req.MapRev, Checklist: req.Checklist}
	for _, clue := range req.Clues {
		in.Clues = append(in.Clues, services.PpClueIn{
			ID: clue.ID, Position: clue.Position, IsTreasure: clue.IsTreasure, Kind: clue.Kind, Layer: clue.Layer,
			X: clue.X, Y: clue.Y, RiddleID: clue.RiddleID, Text: clue.Text,
		})
	}
	out, err := h.pp.SaveHunt(user, id, rev, in)
	ppReply(c, http.StatusOK, out, err)
}

func (h *PpHandler) ReadyHunt(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	var req struct {
		Rev    int `json:"rev"`
		MapRev int `json:"map_rev"`
	}
	if !ppBody(c, &req) {
		return
	}
	out, err := h.pp.ReadyHunt(user, id, req.Rev, req.MapRev)
	ppReply(c, http.StatusOK, out, err)
}

func (h *PpHandler) DeleteHunt(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		ppNoContent(c, h.pp.DeleteHunt(user, id))
	}
}

// ── Voice ────────────────────────────────────────────────────────────────────

func (h *PpHandler) UploadVoice(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	// Ownership first: a stranger's body is never read.
	if err := h.pp.CheckClueOwner(user, id); err != nil {
		ppError(c, err)
		return
	}
	data, ok := ppUpload(c, services.PpMaxVoiceRequest)
	if !ok {
		return
	}
	out, err := h.pp.SaveVoice(c.Request.Context(), user, id, data)
	ppReply(c, http.StatusOK, out, err)
}

func (h *PpHandler) DeleteVoice(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		ppNoContent(c, h.pp.DeleteVoice(user, id))
	}
}

func (h *PpHandler) VoiceLink(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		out, err := h.pp.VoiceLink(user, id)
		ppReply(c, http.StatusOK, out, err)
	}
}

func (h *PpHandler) Media(c *gin.Context) {
	data, err := h.pp.Media(c.Request.Context(), c.Param("token"))
	ppAudio(c, data, err)
}

// ── Plays ────────────────────────────────────────────────────────────────────

func (h *PpHandler) startPlay(c *gin.Context,
	start func(user, id uuid.UUID, in services.PpPlayStart) (*services.PpPlayView, bool, error)) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	var req struct {
		ID        uuid.UUID  `json:"id"`
		ChildID   *uuid.UUID `json:"child_id"`
		StartedAt time.Time  `json:"started_at"`
	}
	if !ppBody(c, &req) {
		return
	}
	out, created, err := start(user, id, services.PpPlayStart{ID: req.ID, ChildID: req.ChildID, StartedAt: req.StartedAt})
	ppCreated(c, created, out, err)
}

func (h *PpHandler) StartPlay(c *gin.Context)      { h.startPlay(c, h.pp.StartPlay) }
func (h *PpHandler) StartSharePlay(c *gin.Context) { h.startPlay(c, h.pp.StartSharePlay) }

func (h *PpHandler) PlayProgress(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	var req struct {
		Found int       `json:"found"`
		At    time.Time `json:"at"`
	}
	if !ppBody(c, &req) {
		return
	}
	found, err := h.pp.PlayProgress(user, id, req.Found)
	ppReply(c, http.StatusOK, gin.H{"found": found}, err)
}

func (h *PpHandler) FinishPlay(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	var req struct {
		Found         int       `json:"found"`
		FinishedAt    time.Time `json:"finished_at"`
		DurationS     int       `json:"duration_s"`
		CrossedLayers bool      `json:"crossed_layers"`
	}
	if !ppBody(c, &req) {
		return
	}
	trophy, err := h.pp.FinishPlay(user, id, services.PpPlayFinish{
		Found: req.Found, FinishedAt: req.FinishedAt, DurationS: req.DurationS, CrossedLayers: req.CrossedLayers,
	})
	ppReply(c, http.StatusOK, gin.H{"trophy": trophy}, err)
}

func (h *PpHandler) Trophies(c *gin.Context) {
	if user, ok := ppUser(c); ok {
		out, err := h.pp.Trophies(user)
		ppReply(c, http.StatusOK, out, err)
	}
}

// ── Sharing ──────────────────────────────────────────────────────────────────

func (h *PpHandler) CreateShare(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	var req struct {
		ShowNickname bool    `json:"show_nickname"`
		Nickname     *string `json:"nickname"`
	}
	if !ppBody(c, &req) {
		return
	}
	out, err := h.pp.CreateShare(c.Request.Context(), user, id,
		services.PpShareCreate{ShowNickname: req.ShowNickname, Nickname: req.Nickname})
	ppReply(c, http.StatusCreated, out, err)
}

func (h *PpHandler) ListShares(c *gin.Context) {
	if user, ok := ppUser(c); ok {
		out, err := h.pp.ListShares(user)
		ppReply(c, http.StatusOK, out, err)
	}
}

func (h *PpHandler) GetShare(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		out, err := h.pp.GetShare(user, id)
		ppReply(c, http.StatusOK, out, err)
	}
}

func (h *PpHandler) NewCode(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		out, err := h.pp.NewCode(user, id)
		ppReply(c, http.StatusCreated, out, err)
	}
}

func (h *PpHandler) Invite(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	var req struct {
		LinkID uuid.UUID `json:"link_id"`
	}
	if !ppBody(c, &req) {
		return
	}
	out, err := h.pp.Invite(user, id, req.LinkID)
	ppReply(c, http.StatusCreated, out, err)
}

func (h *PpHandler) decideMember(c *gin.Context, approve bool) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	member, ok := ppParam(c, "member_id")
	if !ok {
		return
	}
	out, err := h.pp.DecideMember(user, id, member, approve)
	ppReply(c, http.StatusOK, out, err)
}

func (h *PpHandler) Approve(c *gin.Context) { h.decideMember(c, true) }
func (h *PpHandler) Decline(c *gin.Context) { h.decideMember(c, false) }

func (h *PpHandler) RevokeShare(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		ppNoContent(c, h.pp.RevokeShare(user, id))
	}
}

func (h *PpHandler) Lookup(c *gin.Context) {
	user, ok := ppUser(c)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if !ppBody(c, &req) {
		return
	}
	out, err := h.pp.Lookup(c.Request.Context(), user, req.Code)
	ppReply(c, http.StatusOK, out, err)
}

func (h *PpHandler) Join(c *gin.Context) {
	user, ok := ppUser(c)
	if !ok {
		return
	}
	var req struct {
		LookupToken string `json:"lookup_token"`
		FamilyLabel string `json:"family_label"`
	}
	if !ppBody(c, &req) {
		return
	}
	out, err := h.pp.Join(c.Request.Context(), user, req.LookupToken, req.FamilyLabel)
	ppReply(c, http.StatusAccepted, out, err)
}

func (h *PpHandler) Received(c *gin.Context) {
	if user, ok := ppUser(c); ok {
		out, err := h.pp.Received(user)
		ppReply(c, http.StatusOK, out, err)
	}
}

func (h *PpHandler) Accept(c *gin.Context) {
	user, id, ok := ppUserAndID(c)
	if !ok {
		return
	}
	var req struct {
		FamilyLabel string `json:"family_label"`
	}
	if !ppBody(c, &req) {
		return
	}
	out, err := h.pp.Accept(user, id, req.FamilyLabel)
	ppReply(c, http.StatusOK, out, err)
}

func (h *PpHandler) Leave(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		ppNoContent(c, h.pp.Leave(user, id))
	}
}

func (h *PpHandler) Snapshot(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		out, err := h.pp.SharedSnapshot(user, id)
		c.Header("Cache-Control", "private, no-store")
		ppReply(c, http.StatusOK, out, err)
	}
}

func (h *PpHandler) Links(c *gin.Context) {
	if user, ok := ppUser(c); ok {
		out, err := h.pp.Links(user)
		ppReply(c, http.StatusOK, out, err)
	}
}

func (h *PpHandler) DeleteLink(c *gin.Context) {
	if user, id, ok := ppUserAndID(c); ok {
		ppNoContent(c, h.pp.DeleteLink(user, id))
	}
}
