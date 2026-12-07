// Package ppkit drives the Peta Petualangan API in tests: a real router over a
// migrated database and an in-memory Redis, plus families, maps, hunts and
// shares built through the public routes.
//
// The test package must have set JWT_SECRET and started PostgreSQL.
package ppkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"arunika_backend/models"
	"arunika_backend/registry"
	"arunika_backend/routes"
	"arunika_backend/tests/fixtures"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type Kit struct {
	T      *testing.T
	DB     *gorm.DB
	Redis  *miniredis.Miniredis
	Router *gin.Engine
	Reg    *registry.ServiceRegistry
	// PrivateDir and PublicDir are this kit's own media directories.
	PrivateDir string
	PublicDir  string
}

// New builds a kit with the given flags on; with none given, both are on.
// It uses t.Setenv, so tests using it must not run in parallel.
func New(t *testing.T, flags ...string) *Kit {
	t.Helper()
	k := &Kit{T: t, PrivateDir: t.TempDir(), PublicDir: t.TempDir()}
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_LOCAL_DIR", k.PublicDir)
	t.Setenv("MEDIA_PRIVATE_DRIVER", "local")
	t.Setenv("MEDIA_PRIVATE_LOCAL_DIR", k.PrivateDir)
	t.Setenv("APP_DOMAIN", "http://api.test")
	k.DB = fixtures.FreshDB(t)
	k.Redis = miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: k.Redis.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	if flags == nil {
		flags = []string{models.FeatureFlagPetaPetualangan, models.FeatureFlagPpSharing}
	}
	for _, f := range flags {
		if f != "" {
			k.Exec("UPDATE app_feature_flags SET is_enabled = TRUE WHERE key = ?", f)
		}
	}
	k.Reg = registry.NewServiceRegistry(k.DB, rdb)
	k.Router = routes.SetupRouter(k.Reg, rdb, k.DB)
	return k
}

func (k *Kit) Exec(query string, args ...interface{}) {
	k.T.Helper()
	require.NoError(k.T, k.DB.Exec(query, args...).Error)
}

// Count runs a SELECT count(*) style query.
func (k *Kit) Count(query string, args ...interface{}) int {
	k.T.Helper()
	var n int
	require.NoError(k.T, k.DB.Raw(query, args...).Scan(&n).Error)
	return n
}

// Str reads one text value.
func (k *Kit) Str(query string, args ...interface{}) string {
	k.T.Helper()
	var s string
	require.NoError(k.T, k.DB.Raw(query, args...).Scan(&s).Error)
	return s
}

// ── Requests ─────────────────────────────────────────────────────────────────

type Resp struct {
	T      *testing.T
	Code   int
	Header http.Header
	Body   []byte
}

func (r *Resp) JSON() map[string]interface{} {
	r.T.Helper()
	var out map[string]interface{}
	require.NoError(r.T, json.Unmarshal(r.Body, &out), "body: %s", r.Body)
	return out
}

// Want fails the test unless the status matches.
func (r *Resp) Want(status int) *Resp {
	r.T.Helper()
	require.Equal(r.T, status, r.Code, "body: %s", r.Body)
	return r
}

// Data is the "data" object.
func (r *Resp) Data() map[string]interface{} {
	r.T.Helper()
	d, ok := r.JSON()["data"].(map[string]interface{})
	require.True(r.T, ok, "no data object: %s", r.Body)
	return d
}

// List is the "data" array.
func (r *Resp) List() []interface{} {
	r.T.Helper()
	d, ok := r.JSON()["data"].([]interface{})
	require.True(r.T, ok, "no data array: %s", r.Body)
	return d
}

// ErrCode is the "code" of an error body.
func (r *Resp) ErrCode() string {
	r.T.Helper()
	c, _ := r.JSON()["code"].(string)
	return c
}

// Raw sends bytes. headers are name, value pairs.
func (k *Kit) Raw(method, path, token string, body []byte, headers ...string) *Resp {
	k.T.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	k.Router.ServeHTTP(w, req)
	data, err := io.ReadAll(w.Result().Body)
	require.NoError(k.T, err)
	return &Resp{T: k.T, Code: w.Code, Header: w.Result().Header, Body: data}
}

// Req sends body as JSON (nil sends nothing, []byte and string go as they are).
func (k *Kit) Req(method, path, token string, body interface{}, headers ...string) *Resp {
	k.T.Helper()
	var raw []byte
	switch v := body.(type) {
	case nil:
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		var err error
		raw, err = json.Marshal(v)
		require.NoError(k.T, err)
	}
	return k.Raw(method, path, token, raw, headers...)
}

// Upload posts a multipart "file".
func (k *Kit) Upload(path, token string, data []byte, headers ...string) *Resp {
	k.T.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	f, err := w.CreateFormFile("file", "../../etc/clip.aac")
	require.NoError(k.T, err)
	_, err = f.Write(data)
	require.NoError(k.T, err)
	require.NoError(k.T, w.Close())
	return k.Raw(http.MethodPost, path, token, body.Bytes(),
		append([]string{"Content-Type", w.FormDataContentType()}, headers...)...)
}

// ── Families ─────────────────────────────────────────────────────────────────

type Family struct {
	ID           uuid.UUID
	Token        string
	RefreshToken string
	Gate         string
	ChildID      uuid.UUID
	Email        string
	Password     string
}

func (k *Kit) unlimitedSignup() {
	for _, key := range k.Redis.Keys() {
		if strings.HasPrefix(key, "ratelimit:signup") {
			k.Redis.Del(key)
		}
	}
}

// Family signs up an account with the given children (default "Budi") and
// passes the parent gate.
func (k *Kit) Family(children ...string) *Family {
	k.T.Helper()
	if len(children) == 0 {
		children = []string{"Budi"}
	}
	var kids []map[string]string
	for _, name := range children {
		kids = append(kids, map[string]string{"name": name, "gender": "M", "date_of_birth": "2020-01-02T00:00:00.000"})
	}
	k.unlimitedSignup()
	f := &Family{Email: fmt.Sprintf("pp-%d@example.test", fixtures.NextSeq()), Password: "secret123"}
	data := k.Req("POST", "/auth/signup", "", map[string]interface{}{
		"name": "Orang Tua", "phone_number": fmt.Sprintf("0813%08d", fixtures.NextSeq()),
		"email_address": f.Email, "address": "Jl. Test", "city": "Jakarta", "password": f.Password, "child": kids,
	}).Want(http.StatusCreated).Data()
	f.ID = uuid.MustParse(data["id"].(string))
	f.Token = data["token"].(string)
	f.RefreshToken = data["refresh_token"].(string)
	var child string
	require.NoError(k.T, k.DB.Raw("SELECT id FROM children WHERE parent_id = ? ORDER BY created_at, id LIMIT 1", f.ID).Scan(&child).Error)
	f.ChildID = uuid.MustParse(child)
	f.Gate = k.PassGate(f.Token)
	return f
}

// Answer solves "a × b".
func Answer(t *testing.T, question string) int {
	t.Helper()
	parts := strings.Split(question, " × ")
	require.Len(t, parts, 2, question)
	a, err := strconv.Atoi(parts[0])
	require.NoError(t, err)
	b, err := strconv.Atoi(parts[1])
	require.NoError(t, err)
	return a * b
}

// PassGate answers a challenge and returns the gate token.
func (k *Kit) PassGate(token string) string {
	k.T.Helper()
	ch := k.Req("POST", "/parent-gate/challenge", token, map[string]string{}).Want(http.StatusCreated).Data()
	return k.Req("POST", "/parent-gate/verify", token, map[string]interface{}{
		"challenge_id": ch["challenge_id"], "answer": Answer(k.T, ch["question"].(string)),
	}).Want(http.StatusOK).Data()["gate_token"].(string)
}

// Do is a request by f without the gate header.
func (k *Kit) Do(f *Family, method, path string, body interface{}, headers ...string) *Resp {
	k.T.Helper()
	return k.Req(method, path, f.Token, body, headers...)
}

// G is a request by f with the gate header.
func (k *Kit) G(f *Family, method, path string, body interface{}, headers ...string) *Resp {
	k.T.Helper()
	return k.Req(method, path, f.Token, body, append([]string{"X-Parent-Gate", f.Gate}, headers...)...)
}

// Premium gives the family an active subscription.
func (k *Kit) Premium(f *Family) {
	k.T.Helper()
	fixtures.NewSubscription(k.T, k.DB, &models.Parent{BaseModel: models.BaseModel{ID: f.ID}})
}

// EndPremium expires it.
func (k *Kit) EndPremium(f *Family) {
	k.T.Helper()
	k.Exec("UPDATE user_subscriptions SET status = 'free', expires_at = now() - interval '1 day' WHERE user_id = ?", f.ID)
}

// ── Maps and hunts ───────────────────────────────────────────────────────────

// MapBody is a create-map request.
func MapBody(id uuid.UUID, template, name string) map[string]interface{} {
	return map[string]interface{}{"id": id, "template_id": template, "name": name}
}

// NewMap creates a map from a template and returns its id.
func (k *Kit) NewMap(f *Family, template string) uuid.UUID {
	k.T.Helper()
	id := uuid.New()
	k.Do(f, "POST", "/pp/maps", MapBody(id, template, "Rumah kita")).Want(http.StatusCreated)
	return id
}

// Doc reads a map's document and revision.
func (k *Kit) Doc(f *Family, mapID uuid.UUID) (map[string]interface{}, int) {
	k.T.Helper()
	data := k.Do(f, "GET", "/pp/maps/"+mapID.String(), nil).Want(http.StatusOK).Data()
	return data["doc"].(map[string]interface{}), int(data["rev"].(float64))
}

// SaveDoc puts a document.
func (k *Kit) SaveDoc(f *Family, mapID uuid.UUID, rev int, doc interface{}) *Resp {
	k.T.Helper()
	return k.Do(f, "PUT", "/pp/maps/"+mapID.String(), map[string]interface{}{"doc": doc}, "If-Match", strconv.Itoa(rev))
}

// Layer returns the document layer with the id.
func Layer(doc map[string]interface{}, id string) map[string]interface{} {
	for _, l := range doc["layers"].([]interface{}) {
		if layer := l.(map[string]interface{}); layer["id"] == id {
			return layer
		}
	}
	return nil
}

// AddItem places a component on a layer of doc.
func AddItem(doc map[string]interface{}, layer, id, component string, x, y int) {
	l := Layer(doc, layer)
	l["items"] = append(l["items"].([]interface{}), map[string]interface{}{
		"id": id, "c": component, "x": x, "y": y, "rot": 0, "by": "child",
	})
}

// Clue builds a clue of a save request.
func Clue(position int, layer string, x, y int, treasure bool, text string) map[string]interface{} {
	return map[string]interface{}{
		"id": uuid.NewString(), "position": position, "is_treasure": treasure, "kind": "riddle",
		"layer": layer, "x": x, "y": y, "riddle_id": nil, "text": text,
	}
}

// SafeClues are two clues and a treasure that pass every rule on the
// dalam_rumah template.
func SafeClues() []map[string]interface{} {
	return []map[string]interface{}{
		Clue(1, "dalam", 2, 2, false, "Cari di tempat tidur"),
		Clue(2, "dalam", 9, 2, false, "Lihat di bantal"),
		Clue(3, "dalam", 3, 14, true, "Harta menunggu"),
	}
}

var Ticked = map[string]bool{"reachable": true, "no_unsafe_places": true, "door_adult": true, "treat_hidden": true}

func HuntBody(title string, mapRev int, checklist map[string]bool, clues []map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{"title": title, "map_rev": mapRev, "checklist": checklist, "clues": clues}
}

// NewHunt creates an empty draft hunt.
func (k *Kit) NewHunt(f *Family, mapID uuid.UUID) uuid.UUID {
	k.T.Helper()
	id := uuid.New()
	k.G(f, "POST", "/pp/maps/"+mapID.String()+"/hunts",
		map[string]interface{}{"id": id, "title": "Harta Karun", "created_by": "parent"}).Want(http.StatusCreated)
	return id
}

func (k *Kit) HuntData(f *Family, huntID uuid.UUID) map[string]interface{} {
	k.T.Helper()
	return k.Do(f, "GET", "/pp/hunts/"+huntID.String(), nil).Want(http.StatusOK).Data()
}

// SaveHunt puts the clue list with the hunt's current revision.
func (k *Kit) SaveHunt(f *Family, huntID uuid.UUID, body map[string]interface{}) *Resp {
	k.T.Helper()
	rev := int(k.HuntData(f, huntID)["rev"].(float64))
	return k.G(f, "PUT", "/pp/hunts/"+huntID.String(), body, "If-Match", strconv.Itoa(rev))
}

// Ready marks the hunt ready at the current revisions.
func (k *Kit) Ready(f *Family, huntID uuid.UUID) *Resp {
	k.T.Helper()
	h := k.HuntData(f, huntID)
	_, mapRev := k.Doc(f, uuid.MustParse(h["map_id"].(string)))
	return k.G(f, "POST", "/pp/hunts/"+huntID.String()+"/ready",
		map[string]interface{}{"rev": h["rev"], "map_rev": mapRev})
}

type Hunt struct {
	MapID uuid.UUID
	ID    uuid.UUID
	Clues []uuid.UUID
}

// ReadyHunt makes a map from dalam_rumah (or uses mapID) with a ready hunt.
func (k *Kit) ReadyHunt(f *Family, mapID ...uuid.UUID) Hunt {
	k.T.Helper()
	var h Hunt
	if len(mapID) > 0 {
		h.MapID = mapID[0]
	} else {
		h.MapID = k.NewMap(f, "dalam_rumah")
	}
	h.ID = k.NewHunt(f, h.MapID)
	clues := SafeClues()
	for _, c := range clues {
		h.Clues = append(h.Clues, uuid.MustParse(c["id"].(string)))
	}
	_, rev := k.Doc(f, h.MapID)
	k.SaveHunt(f, h.ID, HuntBody("Harta Karun", rev, Ticked, clues)).Want(http.StatusOK)
	k.Ready(f, h.ID).Want(http.StatusOK)
	return h
}

// ADTS builds AAC-LC mono 16 kHz audio; each frame lasts 64 ms.
func ADTS(frames int) []byte {
	const size = 20
	var out []byte
	for i := 0; i < frames; i++ {
		f := make([]byte, size)
		f[0], f[1], f[2], f[3] = 0xFF, 0xF1, 0x60, 0x40
		f[4], f[5], f[6] = byte(size>>3), byte(size&7)<<5|0x1F, 0xFC
		out = append(out, f...)
	}
	return out
}

// Voice uploads a recording to a clue.
func (k *Kit) Voice(f *Family, clueID uuid.UUID, data []byte) *Resp {
	k.T.Helper()
	return k.Upload("/pp/clues/"+clueID.String()+"/voice", f.Token, data, "X-Parent-Gate", f.Gate)
}

// ── Sharing ──────────────────────────────────────────────────────────────────

// Share shares a ready hunt and returns the owner view.
func (k *Kit) Share(owner *Family, huntID uuid.UUID) map[string]interface{} {
	k.T.Helper()
	return k.G(owner, "POST", "/pp/hunts/"+huntID.String()+"/shares",
		map[string]interface{}{"show_nickname": true, "nickname": nil}).Want(http.StatusCreated).Data()
}

// Lookup asks for the preview behind a code.
func (k *Kit) Lookup(guest *Family, code string) *Resp {
	k.T.Helper()
	return k.G(guest, "POST", "/pp/shares/lookup", map[string]string{"code": code})
}

// Join looks the code up and asks to join, returning the member id.
func (k *Kit) Join(guest *Family, code, label string) string {
	k.T.Helper()
	token := k.Lookup(guest, code).Want(http.StatusOK).Data()["lookup_token"]
	return k.G(guest, "POST", "/pp/shares/join", map[string]interface{}{"lookup_token": token, "family_label": label}).
		Want(http.StatusAccepted).Data()["member_id"].(string)
}

// Decide approves or declines a member.
func (k *Kit) Decide(owner *Family, shareID, memberID, decision string) *Resp {
	k.T.Helper()
	return k.G(owner, "POST", "/pp/shares/"+shareID+"/members/"+memberID+"/"+decision, nil)
}

// ApprovedGuest joins and is approved.
func (k *Kit) ApprovedGuest(owner *Family, share map[string]interface{}, label string) (*Family, string) {
	k.T.Helper()
	guest := k.Family("Sari")
	member := k.Join(guest, share["code"].(string), label)
	k.Decide(owner, share["id"].(string), member, "approve").Want(http.StatusOK)
	return guest, member
}

// ── Back office ──────────────────────────────────────────────────────────────

type Admin struct {
	ID    uuid.UUID
	Token string
}

// Admin creates a back office account with a core role and feature roles.
func (k *Kit) Admin(coreRole string, featureRoles ...string) Admin {
	k.T.Helper()
	a := models.AdminUser{Email: fmt.Sprintf("pp-admin-%d@example.test", fixtures.NextSeq()), PasswordHash: "x", Role: coreRole}
	require.NoError(k.T, k.DB.Create(&a).Error)
	for _, r := range featureRoles {
		require.NoError(k.T, k.DB.Create(&models.AdminFeatureRole{AdminID: a.ID, Role: r}).Error)
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": a.ID.String(), "email": a.Email, "role": "admin",
		"jti": uuid.NewString(), "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte(os.Getenv("JWT_SECRET")))
	require.NoError(k.T, err)
	return Admin{ID: a.ID, Token: token}
}

// SVG is a valid piece of artwork; label makes it distinct.
func SVG(label string) []byte {
	return []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><title>` + label +
		`</title><rect x="2" y="2" width="20" height="20" fill="#C8581A"/></svg>`)
}

// UploadAllArt gives every component and base artwork, as the content team
// would before the first publish.
func (k *Kit) UploadAllArt(admin Admin) {
	k.T.Helper()
	for table, route := range map[string]string{"pp_components": "components", "pp_bases": "bases"} {
		var ids []string
		require.NoError(k.T, k.DB.Raw("SELECT id FROM "+table+" ORDER BY id").Scan(&ids).Error)
		for _, id := range ids {
			k.Upload("/admin/pp/"+route+"/"+id+"/svg", admin.Token, SVG(id)).Want(http.StatusOK)
		}
	}
}

// Publish publishes the next pack.
func (k *Kit) Publish(admin Admin, confirm bool) *Resp {
	k.T.Helper()
	return k.Req("POST", "/admin/pp/packs", admin.Token, map[string]bool{"confirm_unsafe_changes": confirm})
}
