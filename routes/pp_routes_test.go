package routes

import (
	"slices"
	"testing"

	"arunika_backend/handlers"
	"arunika_backend/models"

	"github.com/stretchr/testify/assert"
)

// S4: the routes that carry the parent gate are exactly these.
func TestPpGatedRouteTable(t *testing.T) {
	want := []string{
		"DELETE /pp/maps/:id", "POST /pp/maps/:id/hunts", "PUT /pp/hunts/:id", "POST /pp/hunts/:id/ready",
		"DELETE /pp/hunts/:id", "POST /pp/clues/:id/voice", "DELETE /pp/clues/:id/voice", "POST /pp/hunts/:id/shares",
		"POST /pp/shares/:id/code", "POST /pp/shares/:id/invites", "POST /pp/shares/:id/members/:member_id/approve",
		"POST /pp/shares/:id/members/:member_id/decline", "DELETE /pp/shares/:id", "POST /pp/shares/lookup",
		"POST /pp/shares/join", "POST /pp/shares/:id/accept", "DELETE /pp/family-links/:id",
	}
	var got []string
	for _, r := range ppAppRoutes(&handlers.PpHandler{}) {
		if r.gate {
			got = append(got, r.method+" "+r.path)
		}
	}
	assert.ElementsMatch(t, want, got)
}

// S13: every back office route names a feature role; moderation and publishing
// never share one.
func TestPpAdminRoutesAllHaveARole(t *testing.T) {
	for _, r := range ppAdminRoutes(&handlers.AdminPpHandler{}) {
		assert.NotEmpty(t, r.roles, "%s %s", r.method, r.path)
		if r.path == "/pp/packs" {
			assert.Equal(t, []string{models.AdminFeatureRoleContent}, r.roles)
		}
		if r.path == "/pp/holds/:id/decide" {
			assert.False(t, slices.Contains(r.roles, models.AdminFeatureRoleContent))
		}
	}
}
