package services

import (
	"log/slog"

	"arunika_backend/models"

	"github.com/google/uuid"
)

// Push types (api-contract.md). Bodies never contain clue text, codes or child
// names; a family label is chosen by the other parent and filter-checked, and is
// pushed but never stored.
const (
	PushPpJoinRequest     = "pp_join_request"
	PushPpJoinDecided     = "pp_join_decided"
	PushPpInvite          = "pp_invite"
	PushPpShareReady      = "pp_share_ready"
	PushPpHoldHidden      = "pp_hold_hidden"
	PushPpHuntNeedsReview = "pp_hunt_needs_review"

	ppPackTopic = "pp_pack"
)

func (c *ppCore) push(userID uuid.UUID, kind, title, body, target string, linkID uuid.UUID) {
	c.send(userID, kind, PushMessage{Title: title, Body: body}, target, linkID)
}

func (c *ppCore) send(userID uuid.UUID, kind string, msg PushMessage, target string, linkID uuid.UUID) {
	if c.Notify == nil {
		return
	}
	msg.Data = map[string]string{"link_type": "pp", "target": target, "link_id": linkID.String()}
	_, _, err := c.Notify.SendToUser(userID, kind, msg)
	if err != nil {
		slog.Warn("pp: push failed", "type", kind, "id", linkID, "error", err)
	}
}

func (c *ppCore) notifyJoinRequest(owner, shareID uuid.UUID, familyLabel, title string) {
	c.send(owner, PushPpJoinRequest, PushMessage{
		Title: "Permintaan main bareng", Body: familyLabel + " ingin memainkan " + title + ".",
		storedBody: "Ada keluarga yang ingin memainkan " + title + ".",
	}, "share", shareID)
}

func (c *ppCore) notifyJoinDecided(guest, shareID uuid.UUID, approved bool) {
	title, body := "Main bareng belum disetujui", "Keluarga itu belum bisa main bareng kali ini."
	if approved {
		title, body = "Main bareng disetujui", "Perburuannya sudah bisa dimainkan."
	}
	c.push(guest, PushPpJoinDecided, title, body, "received", shareID)
}

func (c *ppCore) notifyInvite(guest, shareID uuid.UUID) {
	c.push(guest, PushPpInvite, "Ada perburuan dari teman", "Buka arunika untuk melihatnya.", "received", shareID)
}

func (c *ppCore) notifyShareReady(owner, shareID uuid.UUID) {
	c.push(owner, PushPpShareReady, "Perburuan siap dibagikan", "Sudah diperiksa. Buat kode untuk keluarga teman.", "share", shareID)
}

func (c *ppCore) notifyHoldHidden(owner, shareID uuid.UUID) {
	c.push(owner, PushPpHoldHidden, "Satu petunjuk tidak dikirim", "Kamu bisa mengubahnya lalu membagikan lagi.", "share", shareID)
}

func (c *ppCore) notifyNeedsReview(hunts []models.PpHunt) {
	for _, h := range hunts {
		c.push(h.AccountID, PushPpHuntNeedsReview, "Pindahkan titik perburuan",
			"Ada titik yang perlu dipindah sebelum dimainkan lagi.", "hunt", h.ID)
	}
}
