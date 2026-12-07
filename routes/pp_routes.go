package routes

import (
	"net/http"
	"path/filepath"
	"time"

	"arunika_backend/handlers"
	"arunika_backend/middlewares"
	"arunika_backend/models"
	"arunika_backend/registry"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// The Peta Petualangan routes are listed as data, so tests can check that
// every one of them carries the gate, flag and role it needs.

type ppLimit struct {
	prefix     string
	limit      int
	window     time.Duration
	failClosed bool
	perIP      bool
}

type ppRoute struct {
	method, path string
	gate         bool // needs X-Parent-Gate
	sharing      bool // also needs the pp_sharing flag
	limit        *ppLimit
	handler      gin.HandlerFunc
}

func perUser(prefix string, n int, window time.Duration) *ppLimit {
	return &ppLimit{prefix: prefix, limit: n, window: window}
}

func perUserStrict(prefix string, n int, window time.Duration) *ppLimit {
	return &ppLimit{prefix: prefix, limit: n, window: window, failClosed: true}
}

// ppAppRoutes are the signed-in /pp routes (api-contract.md).
func ppAppRoutes(h *handlers.PpHandler) []ppRoute {
	const day = 24 * time.Hour
	maps := perUser("pp-maps", 120, time.Minute)
	hunts := perUser("pp-hunts", 60, time.Minute)
	plays := perUser("pp-plays", 300, time.Hour)
	members := perUser("pp-members", 60, time.Hour)
	return []ppRoute{
		{method: "GET", path: "/pp/packs/latest", handler: h.LatestPack},
		{method: "GET", path: "/pp/templates", handler: h.Templates},
		{method: "GET", path: "/pp/ideas", handler: h.Ideas},
		{method: "GET", path: "/pp/riddles", handler: h.Riddles},

		{method: "GET", path: "/pp/maps", handler: h.ListMaps},
		{method: "POST", path: "/pp/maps", limit: maps, handler: h.CreateMap},
		{method: "GET", path: "/pp/maps/:id", handler: h.GetMap},
		{method: "PUT", path: "/pp/maps/:id", limit: maps, handler: h.SaveMap},
		{method: "DELETE", path: "/pp/maps/:id", gate: true, handler: h.DeleteMap},
		{method: "GET", path: "/pp/maps/:id/hunts", handler: h.ListHunts},
		{method: "POST", path: "/pp/maps/:id/hunts", gate: true, handler: h.CreateHunt},

		{method: "GET", path: "/pp/hunts/:id", handler: h.GetHunt},
		{method: "PUT", path: "/pp/hunts/:id", gate: true, limit: hunts, handler: h.SaveHunt},
		{method: "POST", path: "/pp/hunts/:id/ready", gate: true, limit: hunts, handler: h.ReadyHunt},
		{method: "DELETE", path: "/pp/hunts/:id", gate: true, handler: h.DeleteHunt},

		{method: "POST", path: "/pp/clues/:id/voice", gate: true, limit: perUser("pp-voice-up", 30, time.Hour), handler: h.UploadVoice},
		{method: "DELETE", path: "/pp/clues/:id/voice", gate: true, handler: h.DeleteVoice},
		{method: "GET", path: "/pp/clues/:id/voice", limit: perUser("pp-voice", 120, time.Hour), handler: h.VoiceLink},

		{method: "POST", path: "/pp/hunts/:id/plays", limit: plays, handler: h.StartPlay},
		{method: "POST", path: "/pp/shares/:id/plays", limit: plays, handler: h.StartSharePlay},
		{method: "POST", path: "/pp/plays/:id/progress", limit: plays, handler: h.PlayProgress},
		{method: "POST", path: "/pp/plays/:id/finish", limit: plays, handler: h.FinishPlay},
		{method: "GET", path: "/pp/trophies", handler: h.Trophies},

		{method: "POST", path: "/pp/hunts/:id/shares", sharing: true, gate: true, limit: perUserStrict("pp-share-create", 10, day), handler: h.CreateShare},
		{method: "GET", path: "/pp/shares", sharing: true, handler: h.ListShares},
		{method: "GET", path: "/pp/shares/received", sharing: true, handler: h.Received},
		{method: "GET", path: "/pp/shares/:id", sharing: true, handler: h.GetShare},
		{method: "POST", path: "/pp/shares/:id/code", sharing: true, gate: true, limit: perUserStrict("pp-share-code", 10, day), handler: h.NewCode},
		{method: "POST", path: "/pp/shares/:id/invites", sharing: true, gate: true, limit: perUserStrict("pp-invite", 30, time.Hour), handler: h.Invite},
		{method: "POST", path: "/pp/shares/:id/members/:member_id/approve", sharing: true, gate: true, limit: members, handler: h.Approve},
		{method: "POST", path: "/pp/shares/:id/members/:member_id/decline", sharing: true, gate: true, limit: members, handler: h.Decline},
		{method: "DELETE", path: "/pp/shares/:id", sharing: true, gate: true, handler: h.RevokeShare},
		// Ten failures lock the account (in the service); this caps the address.
		{method: "POST", path: "/pp/shares/lookup", sharing: true, gate: true,
			limit: &ppLimit{prefix: "pp-lookup", limit: 30, window: time.Hour, failClosed: true, perIP: true}, handler: h.Lookup},
		{method: "POST", path: "/pp/shares/join", sharing: true, gate: true, limit: perUserStrict("pp-join", 30, time.Hour), handler: h.Join},
		{method: "POST", path: "/pp/shares/:id/accept", sharing: true, gate: true, limit: perUserStrict("pp-accept", 30, time.Hour), handler: h.Accept},
		{method: "POST", path: "/pp/shares/:id/leave", sharing: true, handler: h.Leave},
		{method: "GET", path: "/pp/shares/:id/snapshot", sharing: true, limit: perUser("pp-snapshot", 120, time.Hour), handler: h.Snapshot},
		{method: "GET", path: "/pp/family-links", sharing: true, handler: h.Links},
		{method: "DELETE", path: "/pp/family-links/:id", sharing: true, gate: true, handler: h.DeleteLink},
	}
}

type ppAdminRoute struct {
	method, path string // path is under /admin
	roles        []string
	limit        *ppLimit
	handler      gin.HandlerFunc
}

// ppAdminRoutes are /admin/pp/*; every one needs a feature role.
func ppAdminRoutes(h *handlers.AdminPpHandler) []ppAdminRoute {
	content := []string{models.AdminFeatureRoleContent}
	moderator := []string{models.AdminFeatureRoleModerator}
	either := []string{models.AdminFeatureRoleContent, models.AdminFeatureRoleModerator}
	return []ppAdminRoute{
		{method: "GET", path: "/pp/components", roles: content, handler: h.Components},
		{method: "POST", path: "/pp/components", roles: content, handler: h.CreateComponent},
		{method: "GET", path: "/pp/components/:id", roles: content, handler: h.Component},
		{method: "PUT", path: "/pp/components/:id", roles: content, handler: h.UpdateComponent},
		{method: "POST", path: "/pp/components/:id/svg", roles: content, handler: h.ComponentSVG},
		{method: "GET", path: "/pp/components/:id/unsafe-impact", roles: content, handler: h.UnsafeImpact},
		{method: "GET", path: "/pp/bases", roles: content, handler: h.Bases},
		{method: "POST", path: "/pp/bases", roles: content, handler: h.CreateBase},
		{method: "POST", path: "/pp/bases/:id/svg", roles: content, handler: h.BaseSVG},
		{method: "GET", path: "/pp/packs", roles: content, handler: h.Packs},
		{method: "POST", path: "/pp/packs/validate", roles: content, handler: h.ValidatePack},
		{method: "POST", path: "/pp/packs", roles: content, limit: perUser("pp-publish", 10, time.Hour), handler: h.PublishPack},
		{method: "GET", path: "/pp/riddles", roles: content, handler: h.Riddles},
		{method: "POST", path: "/pp/riddles", roles: content, handler: h.CreateRiddle},
		{method: "PUT", path: "/pp/riddles/:id", roles: content, handler: h.UpdateRiddle},
		{method: "GET", path: "/pp/templates", roles: content, handler: h.Templates},
		{method: "POST", path: "/pp/templates", roles: content, handler: h.CreateTemplate},
		{method: "PUT", path: "/pp/templates/:id", roles: content, handler: h.UpdateTemplate},
		{method: "GET", path: "/pp/ideas", roles: content, handler: h.Ideas},
		{method: "POST", path: "/pp/ideas", roles: content, handler: h.CreateIdea},
		{method: "PUT", path: "/pp/ideas/:id", roles: content, handler: h.UpdateIdea},
		{method: "GET", path: "/pp/stats", roles: either, handler: h.Stats},
		{method: "GET", path: "/pp/holds", roles: moderator, handler: h.Holds},
		{method: "GET", path: "/pp/holds/:id", roles: moderator, handler: h.Hold},
		{method: "GET", path: "/pp/media/:token", roles: moderator, handler: h.Media},
		{method: "POST", path: "/pp/holds/:id/decide", roles: moderator, handler: h.DecideHold},
	}
}

func limiter(rdb *redis.Client, l *ppLimit) gin.HandlerFunc {
	if l.perIP {
		return middlewares.IPRateLimit(rdb, l.prefix, l.limit, l.window, l.failClosed)
	}
	return middlewares.UserRateLimit(rdb, l.prefix, l.limit, l.window, l.failClosed)
}

// registerPp wires the app routes: JWT, flag, gate, rate limit, handler.
func registerPp(r *gin.Engine, reg *registry.ServiceRegistry, rdb *redis.Client) {
	h := handlers.NewPpHandler(reg.PpService, reg.ParentGateService)
	auth := middlewares.JWTAuthMiddleware(rdb)
	gate := middlewares.RequireParentGate(reg.ParentGateService.VerifyToken)
	feature := middlewares.RequireFlag(reg.FeatureFlagService.IsEnabled, models.FeatureFlagPetaPetualangan)
	sharing := middlewares.RequireFlag(reg.FeatureFlagService.IsEnabled, models.FeatureFlagPpSharing)

	// The service applies the gate's own limits.
	r.POST("/parent-gate/challenge", auth, h.GateChallenge)
	r.POST("/parent-gate/verify", auth, h.GateVerify)

	// The token is the credential, so no JWT and no flag.
	r.GET("/pp/media/:token", middlewares.IPRateLimit(rdb, "pp-media", 300, time.Hour, false), h.Media)

	limiters := map[*ppLimit]gin.HandlerFunc{}
	for _, route := range ppAppRoutes(h) {
		chain := []gin.HandlerFunc{auth, feature}
		if route.sharing {
			chain = append(chain, sharing)
		}
		if route.gate {
			chain = append(chain, gate)
		}
		if route.limit != nil {
			if limiters[route.limit] == nil {
				limiters[route.limit] = limiter(rdb, route.limit)
			}
			chain = append(chain, limiters[route.limit])
		}
		r.Handle(route.method, route.path, append(chain, route.handler)...)
	}
}

// registerPpAdmin adds the back office routes to the authenticated /admin group.
func registerPpAdmin(admin *gin.RouterGroup, reg *registry.ServiceRegistry, rdb *redis.Client, db *gorm.DB) {
	h := handlers.NewAdminPpHandler(reg.PpAdminService)
	admin.GET("/me/feature-roles", h.MyFeatureRoles)
	// After feat/backoffice-roles renames the core roles, "admin" must be
	// accepted here too.
	admin.PUT("/admins/:id/feature-roles",
		middlewares.RequireAdminRole(db, models.AdminRolePublisher), h.SetFeatureRoles)
	for _, route := range ppAdminRoutes(h) {
		chain := []gin.HandlerFunc{middlewares.RequireAdminFeatureRole(db, route.roles...)}
		if route.limit != nil {
			chain = append(chain, limiter(rdb, route.limit))
		}
		admin.Handle(route.method, route.path, append(chain, route.handler)...)
	}
}

// registerPpMedia serves the public artwork and packs of a local media store
// (development and tests); in production R2 serves them.
func registerPpMedia(r *gin.Engine, dir string) {
	serve := func(contentType string, parts ...string) gin.HandlerFunc {
		return func(c *gin.Context) {
			// Artwork must never run as a document.
			c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
			c.Header("Content-Type", contentType)
			path := append([]string{dir}, parts...)
			c.File(filepath.Join(append(path, filepath.Base(c.Param("file")))...))
		}
	}
	r.Handle(http.MethodGet, "/media/pp/svg/:file", serve("image/svg+xml", "pp", "svg"))
	r.Handle(http.MethodGet, "/media/packs/komponen/:file", serve("application/zip", "packs", "komponen"))
}

// skipAccessLog keeps signed media tokens, which are in the path, out of the
// access log.
func skipAccessLog(c *gin.Context) bool {
	route := c.FullPath()
	return route == "/pp/media/:token" || route == "/admin/pp/media/:token"
}
