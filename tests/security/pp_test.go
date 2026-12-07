// Controls S1–S20 of add-peta-petualangan (design.md, SECURITY).
package security_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"arunika_backend/tests/ppkit"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ppState digests every Peta Petualangan table, to show nothing changed.
func ppState(k *ppkit.Kit) string {
	var out []string
	for _, table := range []string{"pp_maps", "pp_hunts", "pp_clues", "pp_shares", "pp_share_members",
		"pp_share_voices", "pp_family_links", "pp_plays", "pp_clue_holds", "pp_blob_deletions"} {
		out = append(out, table+"="+k.Str("SELECT COALESCE(md5(string_agg(t::text, ',' ORDER BY t::text)), '') FROM "+table+" t"))
	}
	return strings.Join(out, " ")
}

type victim struct {
	owner  *ppkit.Family
	hunt   ppkit.Hunt
	share  string
	member string
	link   string
	play   string
}

// newVictim has one of everything: a map, a ready hunt with a recording, an
// active share with a waiting family, a family link and a play.
func newVictim(k *ppkit.Kit) victim {
	var v victim
	v.owner = k.Family()
	v.hunt = k.ReadyHunt(v.owner)
	first := k.Share(v.owner, v.hunt.ID)
	k.ApprovedGuest(v.owner, first, "Keluarga Teman")
	v.share = first["id"].(string)
	waiting := k.Family()
	v.member = k.Join(waiting, first["code"].(string), "Keluarga Tunggu")
	v.link = k.Str("SELECT id FROM pp_family_links WHERE account_id = ?", v.owner.ID)
	v.play = uuid.NewString()
	k.Do(v.owner, "POST", "/pp/hunts/"+v.hunt.ID.String()+"/plays",
		map[string]interface{}{"id": v.play, "started_at": time.Now().UTC()}).Want(http.StatusCreated)
	k.Voice(v.owner, v.hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	return v
}

func TestPpIDOR_AllRoutes(t *testing.T) {
	k := ppkit.New(t)
	v := newVictim(k)
	attacker := k.Family("Eve")
	mapID, huntID, clueID := v.hunt.MapID.String(), v.hunt.ID.String(), v.hunt.Clues[0].String()
	doc, _ := k.Doc(v.owner, v.hunt.MapID)
	start := map[string]interface{}{"id": uuid.New(), "started_at": time.Now().UTC()}
	label := map[string]string{"family_label": "Keluarga Eve"}

	routes := []struct {
		method, route, path string
		body                interface{}
	}{
		{"GET", "/pp/maps/:id", "/pp/maps/" + mapID, nil},
		{"PUT", "/pp/maps/:id", "/pp/maps/" + mapID, map[string]interface{}{"doc": doc}},
		{"DELETE", "/pp/maps/:id", "/pp/maps/" + mapID, nil},
		{"GET", "/pp/maps/:id/hunts", "/pp/maps/" + mapID + "/hunts", nil},
		{"POST", "/pp/maps/:id/hunts", "/pp/maps/" + mapID + "/hunts",
			map[string]interface{}{"id": uuid.New(), "title": "x", "created_by": "parent"}},
		{"GET", "/pp/hunts/:id", "/pp/hunts/" + huntID, nil},
		{"PUT", "/pp/hunts/:id", "/pp/hunts/" + huntID, ppkit.HuntBody("x", 1, ppkit.Ticked, ppkit.SafeClues())},
		{"POST", "/pp/hunts/:id/ready", "/pp/hunts/" + huntID + "/ready", map[string]int{"rev": 1, "map_rev": 1}},
		{"DELETE", "/pp/hunts/:id", "/pp/hunts/" + huntID, nil},
		{"DELETE", "/pp/clues/:id/voice", "/pp/clues/" + clueID + "/voice", nil},
		{"GET", "/pp/clues/:id/voice", "/pp/clues/" + clueID + "/voice", nil},
		{"POST", "/pp/hunts/:id/plays", "/pp/hunts/" + huntID + "/plays", start},
		{"POST", "/pp/shares/:id/plays", "/pp/shares/" + v.share + "/plays", start},
		{"POST", "/pp/plays/:id/progress", "/pp/plays/" + v.play + "/progress", map[string]int{"found": 3}},
		{"POST", "/pp/plays/:id/finish", "/pp/plays/" + v.play + "/finish",
			map[string]interface{}{"found": 3, "finished_at": time.Now().UTC(), "duration_s": 1}},
		{"POST", "/pp/hunts/:id/shares", "/pp/hunts/" + huntID + "/shares", map[string]bool{"show_nickname": false}},
		{"GET", "/pp/shares/:id", "/pp/shares/" + v.share, nil},
		{"POST", "/pp/shares/:id/code", "/pp/shares/" + v.share + "/code", nil},
		{"POST", "/pp/shares/:id/invites", "/pp/shares/" + v.share + "/invites", map[string]string{"link_id": v.link}},
		{"POST", "/pp/shares/:id/members/:member_id/approve", "/pp/shares/" + v.share + "/members/" + v.member + "/approve", nil},
		{"POST", "/pp/shares/:id/members/:member_id/decline", "/pp/shares/" + v.share + "/members/" + v.member + "/decline", nil},
		{"DELETE", "/pp/shares/:id", "/pp/shares/" + v.share, nil},
		{"POST", "/pp/shares/:id/accept", "/pp/shares/" + v.share + "/accept", label},
		{"POST", "/pp/shares/:id/leave", "/pp/shares/" + v.share + "/leave", nil},
		{"GET", "/pp/shares/:id/snapshot", "/pp/shares/" + v.share + "/snapshot", nil},
		{"DELETE", "/pp/family-links/:id", "/pp/family-links/" + v.link, nil},
	}

	covered := map[string]bool{"POST /pp/clues/:id/voice": true}
	before := ppState(k)
	for _, r := range routes {
		covered[r.method+" "+r.route] = true
		res := k.G(attacker, r.method, r.path, r.body, "If-Match", "1")
		assert.Equal(t, http.StatusNotFound, res.Code, "%s %s: %s", r.method, r.route, res.Body)
	}
	assert.Equal(t, http.StatusNotFound, k.Voice(attacker, v.hunt.Clues[0], ppkit.ADTS(20)).Code)
	assert.Equal(t, before, ppState(k), "nothing of the victim changed")

	// A new route with an id must be added to the table above.
	for _, r := range k.Router.Routes() {
		if strings.HasPrefix(r.Path, "/pp/") && strings.Contains(r.Path, ":") && r.Path != "/pp/media/:token" {
			assert.True(t, covered[r.Method+" "+r.Path], "%s %s is not covered", r.Method, r.Path)
		}
	}

	// Lists show only the caller's own rows.
	for _, path := range []string{"/pp/maps", "/pp/trophies", "/pp/shares", "/pp/shares/received", "/pp/family-links"} {
		res := k.Do(attacker, "GET", path, nil).Want(http.StatusOK)
		assert.Empty(t, res.List(), path)
	}
	// Ids in bodies are checked too.
	stolen := ppkit.MapBody(v.hunt.MapID, "dalam_rumah", "Curi")
	k.Do(attacker, "POST", "/pp/maps", stolen).Want(http.StatusConflict)
	stolen = ppkit.MapBody(uuid.New(), "dalam_rumah", "Curi")
	stolen["child_id"] = v.owner.ChildID
	k.Do(attacker, "POST", "/pp/maps", stolen).Want(http.StatusNotFound)
	own := k.NewMap(attacker, "dalam_rumah")
	res := k.G(attacker, "POST", "/pp/maps/"+own.String()+"/hunts",
		map[string]interface{}{"id": v.hunt.ID, "title": "x", "created_by": "parent"}).Want(http.StatusConflict)
	assert.NotContains(t, string(res.Body), v.owner.ID.String())
}

// gatedRoutes is the Gate column of api-contract.md.
var gatedRoutes = map[string]bool{
	"DELETE /pp/maps/:id": true, "POST /pp/maps/:id/hunts": true, "PUT /pp/hunts/:id": true,
	"POST /pp/hunts/:id/ready": true, "DELETE /pp/hunts/:id": true, "POST /pp/clues/:id/voice": true,
	"DELETE /pp/clues/:id/voice": true, "POST /pp/hunts/:id/shares": true, "POST /pp/shares/:id/code": true,
	"POST /pp/shares/:id/invites": true, "POST /pp/shares/:id/members/:member_id/approve": true,
	"POST /pp/shares/:id/members/:member_id/decline": true, "DELETE /pp/shares/:id": true,
	"POST /pp/shares/lookup": true, "POST /pp/shares/join": true, "POST /pp/shares/:id/accept": true,
	"DELETE /pp/family-links/:id": true,
}

func TestGateRequiredOnEveryGatedRoute(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	id := uuid.NewString()
	seen := 0
	for _, r := range k.Router.Routes() {
		if !strings.HasPrefix(r.Path, "/pp/") || r.Path == "/pp/media/:token" {
			continue
		}
		path := strings.NewReplacer(":member_id", id, ":id", id).Replace(r.Path)
		key := r.Method + " " + r.Path
		for name, header := range map[string]string{"none": "", "junk": "junk", "access token": f.Token} {
			res := k.Do(f, r.Method, path, nil, "X-Parent-Gate", header)
			gated := res.Code == http.StatusForbidden && strings.Contains(string(res.Body), "PARENT_GATE_REQUIRED")
			assert.Equal(t, gatedRoutes[key], gated, "%s with %s header: %d %s", key, name, res.Code, res.Body)
		}
		if gatedRoutes[key] {
			seen++
			// A gate token is no access token.
			k.Req(r.Method, path, f.Gate, nil, "X-Parent-Gate", f.Gate).Want(http.StatusUnauthorized)
		}
	}
	assert.Equal(t, len(gatedRoutes), seen)
}

// gatedCall tries a gated route and returns the response.
func gatedCall(k *ppkit.Kit, access, gate string) *ppkit.Resp {
	return k.Req("DELETE", "/pp/maps/"+uuid.NewString(), access, nil, "X-Parent-Gate", gate)
}

func TestGateTokenOtherUserRejected(t *testing.T) {
	k := ppkit.New(t)
	a, b := k.Family(), k.Family()
	assert.Equal(t, http.StatusNotFound, gatedCall(k, a.Token, a.Gate).Code, "past the gate")
	res := gatedCall(k, a.Token, b.Gate).Want(http.StatusForbidden)
	assert.Equal(t, "PARENT_GATE_REQUIRED", res.ErrCode())
}

func TestGateTokenOtherSessionRejected(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	second := k.Req("POST", "/auth/login", "", map[string]string{"email": f.Email, "password": f.Password}).
		Want(http.StatusOK).JSON()
	token, ok := second["access_token"].(string)
	require.True(t, ok, "login response has no access_token")
	k.Do(&ppkit.Family{Token: token}, "GET", "/pp/maps", nil).Want(http.StatusOK)
	gatedCall(k, token, f.Gate).Want(http.StatusForbidden)
}

func TestGateTokenExpired(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	k.Reg.ParentGateService.SetClock(func() time.Time { return time.Now().Add(-11 * time.Minute) })
	old := k.PassGate(f.Token)
	k.Reg.ParentGateService.SetClock(time.Now)
	gatedCall(k, f.Token, old).Want(http.StatusForbidden)
}

func TestGateLockAfter10Wrong(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	var last *ppkit.Resp
	for i := 0; i < 10; i++ {
		ch := k.Do(f, "POST", "/parent-gate/challenge", "{}").Want(http.StatusCreated).Data()
		last = k.Do(f, "POST", "/parent-gate/verify", map[string]interface{}{"challenge_id": ch["challenge_id"], "answer": 1})
	}
	assert.Equal(t, "GATE_LOCKED", last.Want(http.StatusTooManyRequests).ErrCode())
	assert.Equal(t, "900", last.Header.Get("Retry-After"))
	k.Do(f, "POST", "/parent-gate/challenge", "{}").Want(http.StatusTooManyRequests)
}

func TestGateRedisDownFailsClosed(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	ch := k.Do(f, "POST", "/parent-gate/challenge", "{}").Want(http.StatusCreated).Data()
	k.Redis.SetError("down")
	res := k.Do(f, "POST", "/parent-gate/challenge", "{}").Want(http.StatusServiceUnavailable)
	assert.Equal(t, "GATE_UNAVAILABLE", res.ErrCode())
	res = k.Do(f, "POST", "/parent-gate/verify", map[string]interface{}{"challenge_id": ch["challenge_id"], "answer": 1})
	assert.Equal(t, "GATE_UNAVAILABLE", res.Want(http.StatusServiceUnavailable).ErrCode())
}

// otherCode returns a code that is not the given one.
func otherCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func activeShare(k *ppkit.Kit) (*ppkit.Family, ppkit.Hunt, string, string) {
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	share := k.Share(owner, hunt.ID)
	return owner, hunt, share["id"].(string), share["code"].(string)
}

func TestPpCodeLockAfter10Failures(t *testing.T) {
	k := ppkit.New(t)
	_, _, _, code := activeShare(k)
	guest := k.Family()
	// Successes do not count.
	for i := 0; i < 3; i++ {
		k.Lookup(guest, code).Want(http.StatusOK)
	}
	for i := 0; i < 10; i++ {
		k.Lookup(guest, otherCode(code)).Want(http.StatusNotFound)
	}
	res := k.Lookup(guest, code).Want(http.StatusTooManyRequests)
	assert.Equal(t, "CODE_LOCKED", res.ErrCode())
	assert.NotEmpty(t, res.Header.Get("Retry-After"))
	join := k.G(guest, "POST", "/pp/shares/join", map[string]string{"lookup_token": "x", "family_label": "A"})
	assert.Equal(t, "CODE_LOCKED", join.Want(http.StatusTooManyRequests).ErrCode())
	k.Lookup(k.Family(), code).Want(http.StatusOK)

	k.Redis.FastForward(time.Hour + time.Second)
	k.Reg.ParentGateService.SetClock(time.Now)
	k.Lookup(guest, code).Want(http.StatusOK)
}

func TestPpCodeParallelGuessesStayLimited(t *testing.T) {
	k := ppkit.New(t)
	_, _, _, code := activeShare(k)
	guest := k.Family()
	var wg sync.WaitGroup
	results := make(chan int, 25)
	for i := 0; i < 25; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- k.Lookup(guest, otherCode(code)).Code
		}()
	}
	wg.Wait()
	close(results)
	counts := map[int]int{}
	for c := range results {
		counts[c]++
	}
	assert.LessOrEqual(t, counts[http.StatusNotFound], 10, "%v", counts)
	assert.Equal(t, 25, counts[http.StatusNotFound]+counts[http.StatusTooManyRequests], "%v", counts)
}

func TestPpLookupPerIPLimit(t *testing.T) {
	k := ppkit.New(t)
	_, _, _, code := activeShare(k)
	a, b := k.Family(), k.Family()
	for i := 0; i < 30; i++ {
		k.Lookup(a, code).Want(http.StatusOK)
	}
	assert.Equal(t, "RATE_LIMITED", k.Lookup(a, code).Want(http.StatusTooManyRequests).ErrCode())
	k.Lookup(b, code).Want(http.StatusTooManyRequests)
}

func TestPpLookupRedisDownFailsClosed(t *testing.T) {
	k := ppkit.New(t)
	owner, hunt, shareID, code := activeShare(k)
	guest := k.Family()
	k.Redis.SetError("down")
	for _, res := range []*ppkit.Resp{
		k.Lookup(guest, code),
		k.G(guest, "POST", "/pp/shares/join", map[string]string{"lookup_token": "x", "family_label": "A"}),
		k.G(guest, "POST", "/pp/shares/"+shareID+"/accept", map[string]string{"family_label": "A"}),
		k.G(owner, "POST", "/pp/shares/"+shareID+"/invites", map[string]string{"link_id": uuid.NewString()}),
		k.G(owner, "POST", "/pp/shares/"+shareID+"/code", nil),
		k.G(owner, "POST", "/pp/hunts/"+hunt.ID.String()+"/shares", map[string]bool{"show_nickname": false}),
	} {
		assert.Equal(t, "LIMITER_UNAVAILABLE", res.Want(http.StatusServiceUnavailable).ErrCode())
	}
	// Everyday routes stay open.
	k.Do(owner, "GET", "/pp/shares", nil).Want(http.StatusOK)
}

func TestPpLookupUniformErrors(t *testing.T) {
	k := ppkit.New(t)
	guest := k.Family()
	bodies := map[string]string{}
	record := func(name string, res *ppkit.Resp) {
		bodies[name] = fmt.Sprintf("%d %s", res.Code, res.Body)
	}

	owner, _, shareID, code := activeShare(k)
	record("unknown", k.Lookup(guest, otherCode(code)))
	record("own share", k.Lookup(owner, code))
	declined := k.Join(guest, code, "Keluarga Sari")
	k.Decide(owner, shareID, declined, "decline").Want(http.StatusOK)
	record("declined", k.Lookup(guest, code))
	other := k.Family()
	member := k.Join(k.Family(), code, "Keluarga Penuh")
	k.Decide(owner, shareID, member, "approve").Want(http.StatusOK)
	k.Exec("UPDATE pp_shares SET max_families = 1")
	record("full", k.Lookup(other, code))
	k.Exec("UPDATE pp_shares SET max_families = 5, code_expires_at = now() - interval '1 second'")
	record("expired code", k.Lookup(other, code))
	k.Exec("UPDATE pp_shares SET code_expires_at = now() + interval '1 hour', access_until = now() - interval '1 second'")
	record("ended", k.Lookup(other, code))
	k.Exec("UPDATE pp_shares SET access_until = now() + interval '1 day'")
	k.Lookup(other, code).Want(http.StatusOK)
	k.G(owner, "DELETE", "/pp/shares/"+shareID, nil).Want(http.StatusNoContent)
	record("revoked", k.Lookup(other, code))

	require.Len(t, bodies, 7)
	for name, body := range bodies {
		assert.Equal(t, bodies["unknown"], body, name)
	}
	assert.True(t, strings.HasPrefix(bodies["unknown"], "404 "))
}

func TestPpSnapshotAccessMatrix(t *testing.T) {
	k := ppkit.New(t)
	owner, _, shareID, code := activeShare(k)
	people := map[string]*ppkit.Family{"owner": owner, "stranger": k.Family()}
	for _, name := range []string{"requested", "declined", "approved", "left"} {
		f := k.Family()
		people[name] = f
		member := k.Join(f, code, "Keluarga "+name)
		switch name {
		case "declined":
			k.Decide(owner, shareID, member, "decline").Want(http.StatusOK)
		case "approved", "left":
			k.Decide(owner, shareID, member, "approve").Want(http.StatusOK)
		}
		if name == "left" {
			k.Do(f, "POST", "/pp/shares/"+shareID+"/leave", nil).Want(http.StatusNoContent)
		}
	}
	check := func(state string, approved int) {
		for name, f := range people {
			want := http.StatusNotFound
			if name == "approved" {
				want = approved
			}
			res := k.Do(f, "GET", "/pp/shares/"+shareID+"/snapshot", nil)
			assert.Equal(t, want, res.Code, "%s, share %s: %s", name, state, res.Body)
		}
	}
	check("active", http.StatusOK)
	k.Exec("UPDATE pp_shares SET status = 'ended', ended_at = now()")
	check("ended", http.StatusGone)
	k.Exec("UPDATE pp_shares SET status = 'revoked', revoked_at = now()")
	check("revoked", http.StatusGone)
	k.Exec("UPDATE pp_shares SET status = 'pending_review'")
	check("pending", http.StatusGone)
}

func TestPpSnapshotHasNoOwnerIds(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family("Zulfikar Wibisono")
	hunt := k.ReadyHunt(owner)
	k.Voice(owner, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	k.Reg.PpService.SetTranscriber(silent{})
	share := k.Share(owner, hunt.ID)
	guest, _ := k.ApprovedGuest(owner, share, "Keluarga Sari")
	res := k.Do(guest, "GET", "/pp/shares/"+share["id"].(string)+"/snapshot", nil).Want(http.StatusOK)
	secrets := []string{owner.ID.String(), owner.ChildID.String(), owner.Email, "Wibisono", "Orang Tua",
		hunt.ID.String(), hunt.MapID.String(), "pp/voice", "pp/share", `"by"`, `"strokes"`, "transcript"}
	for _, c := range hunt.Clues {
		secrets = append(secrets, c.String())
	}
	for _, secret := range secrets {
		assert.NotContains(t, string(res.Body), secret)
	}
}

type silent struct{}

func (silent) Transcribe(context.Context, []byte) (string, error) { return "halo", nil }

// ownVoicePath returns the media path of a fresh recording.
func ownVoicePath(k *ppkit.Kit) (*ppkit.Family, ppkit.Hunt, string) {
	f := k.Family()
	hunt := k.ReadyHunt(f)
	k.Voice(f, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	link := k.Do(f, "GET", "/pp/clues/"+hunt.Clues[0].String()+"/voice", nil).Want(http.StatusOK).Data()
	return f, hunt, strings.TrimPrefix(link["url"].(string), "http://api.test")
}

func TestPpMediaTokenExpires(t *testing.T) {
	k := ppkit.New(t)
	k.Reg.PpService.SetClock(func() time.Time { return time.Now().Add(-11 * time.Minute) })
	f, hunt, old := ownVoicePath(k)
	k.Reg.PpService.SetClock(time.Now)
	res := k.Req("GET", old, "", nil).Want(http.StatusNotFound)
	assert.Equal(t, "MEDIA_NOT_FOUND", res.ErrCode())
	link := k.Do(f, "GET", "/pp/clues/"+hunt.Clues[0].String()+"/voice", nil).Data()
	k.Req("GET", strings.TrimPrefix(link["url"].(string), "http://api.test"), "", nil).Want(http.StatusOK)
}

// forge signs a media token the way the server derives its key.
func forge(t *testing.T, key []byte, claims jwt.MapClaims) string {
	t.Helper()
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
	require.NoError(t, err)
	return signed
}

func TestPpMediaWrongPrefix404(t *testing.T) {
	k := ppkit.New(t)
	f, hunt, path := ownVoicePath(k)
	good := k.Req("GET", path, "", nil).Want(http.StatusOK)
	require.NotEmpty(t, good.Body)
	voiceKey := k.Str("SELECT voice_key FROM pp_clues WHERE id = ?", hunt.Clues[0])

	derive := hmac.New(sha256.New, []byte(os.Getenv("JWT_SECRET")))
	derive.Write([]byte("arunika/purpose-token/pp_media"))
	derived := derive.Sum(nil)
	claims := func(object, user string) jwt.MapClaims {
		return jwt.MapClaims{"typ": "pp_media", "jti": uuid.NewString(), "uid": user, "k": object,
			"exp": time.Now().Add(time.Minute).Unix()}
	}
	// The forging recipe is right: the real key serves.
	k.Req("GET", "/pp/media/"+forge(t, derived, claims(voiceKey, f.ID.String())), "", nil).Want(http.StatusOK)
	for name, token := range map[string]string{
		"other prefix":   forge(t, derived, claims("huruf/secret.mp3", f.ID.String())),
		"traversal":      forge(t, derived, claims("pp/voice/../../../etc/passwd", f.ID.String())),
		"someone else":   forge(t, derived, claims(voiceKey, k.Family().ID.String())),
		"not in a share": forge(t, derived, claims("pp/share/x/y.aac", f.ID.String())),
		"login secret":   forge(t, []byte(os.Getenv("JWT_SECRET")), claims(voiceKey, f.ID.String())),
		"access token":   f.Token,
		"gate token":     f.Gate,
		"tampered":       strings.TrimPrefix(path, "/pp/media/") + "x",
	} {
		res := k.Req("GET", "/pp/media/"+token, "", nil)
		assert.Equal(t, http.StatusNotFound, res.Code, name)
	}
}

func TestPpUnknownFieldRejected(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)
	mapID := k.NewMap(f, "halaman")
	body := ppkit.MapBody(uuid.New(), "halaman", "A")
	body["account_id"] = uuid.New()
	k.Do(f, "POST", "/pp/maps", body).Want(http.StatusBadRequest)
	for _, r := range []struct{ method, path, body string }{
		{"PUT", "/pp/maps/" + mapID.String(), `{"doc":{},"rev":99}`},
		{"POST", "/pp/maps/" + mapID.String() + "/hunts", `{"id":"` + uuid.NewString() + `","title":"a","created_by":"parent","status":"ready"}`},
		{"PUT", "/pp/hunts/" + hunt.ID.String(), `{"title":"a","map_rev":1,"checklist":{},"clues":[],"status":"ready"}`},
		{"PUT", "/pp/hunts/" + hunt.ID.String(), `{"title":"a","map_rev":1,"checklist":{"x":true},"clues":[]}`},
		{"POST", "/pp/hunts/" + hunt.ID.String() + "/ready", `{"rev":1,"map_rev":1,"force":true}`},
		{"POST", "/pp/hunts/" + hunt.ID.String() + "/shares", `{"show_nickname":true,"status":"active"}`},
		{"POST", "/pp/hunts/" + hunt.ID.String() + "/plays", `{"id":"` + uuid.NewString() + `","player_account":"x"}`},
		{"POST", "/pp/shares/lookup", `{"code":"123456","share_id":"x"}`},
		{"POST", "/pp/shares/join", `{"lookup_token":"x","family_label":"a","status":"approved"}`},
		{"POST", "/parent-gate/verify", `{"challenge_id":"` + uuid.NewString() + `","answer":1,"user_id":"x"}`},
		{"PUT", "/pp/maps/" + mapID.String(), `{"doc":{}} {"doc":{}}`},
	} {
		res := k.G(f, r.method, r.path, r.body, "If-Match", "1")
		assert.Equal(t, http.StatusBadRequest, res.Code, "%s %s %s: %s", r.method, r.path, r.body, res.Body)
	}
	admin := k.Admin("editor", "pp_content")
	k.Req("POST", "/admin/pp/bases", admin.Token, `{"id":"ab","name":"a","kind":"inside","svg_key":"x"}`).Want(http.StatusBadRequest)
}

func TestPpServerFieldsIgnored(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID := k.NewMap(f, "dalam_rumah")
	huntID := k.NewHunt(f, mapID)
	clues := ppkit.SafeClues()
	for _, c := range clues {
		c["has_voice"], c["voice_ms"], c["voice_version"] = true, 9000, 7
		c["anchor_item"], c["room_id"], c["needs_move"] = "i99", "r99", true
		c["riddle_text"], c["riddle_audio_url"] = "palsu", "https://example.test/x.aac"
		c["crosses_door"] = "door_palsu"
	}
	saved := k.SaveHunt(f, huntID, ppkit.HuntBody("A", 1, ppkit.Ticked, clues)).Want(http.StatusOK).Data()
	first := saved["hunt"].(map[string]interface{})["clues"].([]interface{})[0].(map[string]interface{})
	assert.Equal(t, false, first["has_voice"])
	assert.EqualValues(t, 0, first["voice_version"])
	assert.Equal(t, "i1", first["anchor_item"])
	assert.Equal(t, "r1", first["room_id"])
	assert.Equal(t, false, first["needs_move"])
	assert.Nil(t, first["crosses_door"])
	assert.Nil(t, first["riddle_text"])
	assert.Nil(t, first["riddle_audio_url"])
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_clues WHERE voice_key IS NOT NULL OR needs_move"))

	// The document cannot move itself to another map or choose its revision.
	doc, rev := k.Doc(f, mapID)
	doc["rev"] = 500
	k.SaveDoc(f, mapID, rev, doc).Want(http.StatusOK)
	assert.Equal(t, 2, k.Count("SELECT rev FROM pp_maps WHERE id = ?", mapID))
	doc["map_id"] = uuid.NewString()
	k.SaveDoc(f, mapID, 2, doc).Want(http.StatusUnprocessableEntity)
}

func preset(k *ppkit.Kit, key string, n int) {
	require.NoError(k.T, k.Redis.Set(key, fmt.Sprint(n)))
	k.Redis.SetTTL(key, time.Hour)
}

func TestPpVoiceRateLimit(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)
	for i := 0; i < 30; i++ {
		k.Voice(f, hunt.Clues[0], ppkit.ADTS(10)).Want(http.StatusOK)
	}
	res := k.Voice(f, hunt.Clues[0], ppkit.ADTS(10)).Want(http.StatusTooManyRequests)
	assert.Equal(t, "RATE_LIMITED", res.ErrCode())
	assert.NotEmpty(t, res.Header.Get("Retry-After"))
}

// TestPpRateLimits has one subtest per limited route of api-contract.md. The
// counter is preset to the limit, so the next call must be refused.
func TestPpRateLimits(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	admin := k.Admin("editor", "pp_content")
	id := uuid.NewString()
	user := f.ID.String()
	const ip = "192.0.2.1"
	for _, c := range []struct {
		method, path, prefix, who string
		limit                     int
	}{
		{"POST", "/pp/maps", "pp-maps", user, 120},
		{"PUT", "/pp/maps/" + id, "pp-maps", user, 120},
		{"PUT", "/pp/hunts/" + id, "pp-hunts", user, 60},
		{"POST", "/pp/hunts/" + id + "/ready", "pp-hunts", user, 60},
		{"POST", "/pp/clues/" + id + "/voice", "pp-voice-up", user, 30},
		{"GET", "/pp/clues/" + id + "/voice", "pp-voice", user, 120},
		{"GET", "/pp/shares/" + id + "/snapshot", "pp-snapshot", user, 120},
		{"POST", "/pp/hunts/" + id + "/shares", "pp-share-create", user, 10},
		{"POST", "/pp/shares/" + id + "/code", "pp-share-code", user, 10},
		{"POST", "/pp/shares/lookup", "pp-lookup", "ip:" + ip, 30},
		{"POST", "/pp/shares/join", "pp-join", user, 30},
		{"POST", "/pp/shares/" + id + "/accept", "pp-accept", user, 30},
		{"POST", "/pp/shares/" + id + "/invites", "pp-invite", user, 30},
		{"POST", "/pp/shares/" + id + "/members/" + id + "/approve", "pp-members", user, 60},
		{"POST", "/pp/shares/" + id + "/members/" + id + "/decline", "pp-members", user, 60},
		{"POST", "/pp/hunts/" + id + "/plays", "pp-plays", user, 300},
		{"POST", "/pp/shares/" + id + "/plays", "pp-plays", user, 300},
		{"POST", "/pp/plays/" + id + "/progress", "pp-plays", user, 300},
		{"POST", "/pp/plays/" + id + "/finish", "pp-plays", user, 300},
		{"GET", "/pp/media/x", "pp-media", "ip:" + ip, 300},
		{"POST", "/admin/pp/packs", "pp-publish", admin.ID.String(), 10},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			key := "ratelimit:" + c.prefix + ":" + c.who
			k.Redis.Del(key)
			token := f.Token
			if strings.HasPrefix(c.path, "/admin/") {
				token = admin.Token
			}
			call := func() *ppkit.Resp {
				return k.Req(c.method, c.path, token, "{}", "X-Parent-Gate", f.Gate, "If-Match", "1")
			}
			preset(k, key, c.limit-1)
			assert.NotEqual(t, http.StatusTooManyRequests, call().Code, "the last allowed call")
			res := call()
			require.Equal(t, http.StatusTooManyRequests, res.Code, "%s", res.Body)
			assert.Contains(t, string(res.Body), "RATE_LIMITED")
			k.Redis.Del(key)
		})
	}
}

func TestPpDocTooLarge413(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID := k.NewMap(f, "halaman")
	huge := `{"doc":{"x":"` + strings.Repeat("a", 70<<10) + `"}}`
	res := k.Do(f, "PUT", "/pp/maps/"+mapID.String(), huge, "If-Match", "1").Want(http.StatusRequestEntityTooLarge)
	assert.Equal(t, "DOC_TOO_LARGE", res.ErrCode())
	create := `{"id":"` + uuid.NewString() + `","template_id":"halaman","name":"a","doc":{"x":"` + strings.Repeat("a", 70<<10) + `"}}`
	k.Do(f, "POST", "/pp/maps", create).Want(http.StatusRequestEntityTooLarge)
}

func problemCode(t *testing.T, res *ppkit.Resp) string {
	t.Helper()
	res.Want(http.StatusUnprocessableEntity)
	return res.JSON()["problems"].([]interface{})[0].(map[string]interface{})["code"].(string)
}

func TestPpDocTooDeep(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID := k.NewMap(f, "halaman")
	for _, depth := range []int{9, 20000} {
		body := `{"doc":` + strings.Repeat("[", depth) + strings.Repeat("]", depth) + `}`
		res := k.Do(f, "PUT", "/pp/maps/"+mapID.String(), body, "If-Match", "1")
		if depth == 9 {
			assert.Equal(t, "DOC_TOO_DEEP", problemCode(t, res))
		} else {
			assert.Contains(t, []int{http.StatusBadRequest, http.StatusUnprocessableEntity}, res.Code)
		}
	}
}

func TestPpDocLimits(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID := k.NewMap(f, "halaman")
	doc, rev := k.Doc(f, mapID)
	for i := 0; i < 301; i++ {
		ppkit.AddItem(doc, "luar", fmt.Sprintf("n%d", i), "bunga", i%14, i%18)
	}
	assert.Equal(t, "DOC_LIMIT", problemCode(t, k.SaveDoc(f, mapID, rev, doc)))
	assert.Equal(t, 1, k.Count("SELECT rev FROM pp_maps WHERE id = ?", mapID))
}

func TestPpHuntBodyTooLarge(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)
	body := `{"title":"` + strings.Repeat("a", 33<<10) + `","map_rev":1,"checklist":{},"clues":[]}`
	res := k.G(f, "PUT", "/pp/hunts/"+hunt.ID.String(), body, "If-Match", "1").Want(http.StatusRequestEntityTooLarge)
	assert.Equal(t, "BODY_TOO_LARGE", res.ErrCode())
	k.Do(f, "POST", "/pp/shares/lookup", `{"code":"`+strings.Repeat("1", 9<<10)+`"}`, "X-Parent-Gate", f.Gate).
		Want(http.StatusRequestEntityTooLarge)
}

func TestPpDocRejectsUrlFields(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID := k.NewMap(f, "halaman")
	for _, mutate := range []func(map[string]interface{}){
		func(d map[string]interface{}) { d["photo_url"] = "https://example.test/a.jpg" },
		func(d map[string]interface{}) { ppkit.Layer(d, "luar")["image"] = "data:image/png;base64,AAAA" },
		func(d map[string]interface{}) {
			items := ppkit.Layer(d, "luar")["items"].([]interface{})
			items[0].(map[string]interface{})["url"] = "https://example.test/a.jpg"
		},
	} {
		doc, rev := k.Doc(f, mapID)
		mutate(doc)
		assert.Equal(t, "DOC_UNKNOWN_FIELD", problemCode(t, k.SaveDoc(f, mapID, rev, doc)))
	}
	doc, rev := k.Doc(f, mapID)
	ppkit.AddItem(doc, "luar", "u1", "https://example.test/a.svg", 0, 0)
	k.SaveDoc(f, mapID, rev, doc).Want(http.StatusUnprocessableEntity)
}

func TestPpSQLInjectionStrings(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	const evil = `a'); DROP TABLE pp_maps; --`
	mapID := uuid.New()
	k.Do(f, "POST", "/pp/maps", ppkit.MapBody(mapID, "dalam_rumah", evil)).Want(http.StatusCreated)
	assert.Equal(t, evil, k.Str("SELECT name FROM pp_maps WHERE id = ?", mapID))
	k.Do(f, "POST", "/pp/maps", ppkit.MapBody(uuid.New(), evil, "a")).Want(http.StatusNotFound)
	huntID := k.NewHunt(f, mapID)
	clues := ppkit.SafeClues()
	clues[0]["text"] = evil
	k.SaveHunt(f, huntID, ppkit.HuntBody(evil, 1, ppkit.Ticked, clues)).Want(http.StatusOK)
	assert.Equal(t, evil, k.Str("SELECT title FROM pp_hunts WHERE id = ?", huntID))

	quoted := urlEscape("' OR '1'='1")
	assert.Contains(t, []int{http.StatusOK, http.StatusUnprocessableEntity},
		k.Do(f, "GET", "/pp/riddles?component_id="+quoted, nil).Code)
	for _, path := range []string{"/pp/maps/" + quoted, "/pp/hunts/" + quoted, "/pp/shares/" + quoted} {
		k.Do(f, "GET", path, nil).Want(http.StatusBadRequest)
	}
	k.Do(f, "GET", "/pp/media/"+quoted, nil).Want(http.StatusNotFound)

	admin := k.Admin("editor", "pp_content", "pp_moderator")
	assert.Empty(t, k.Req("GET", "/admin/pp/components?grp="+quoted, admin.Token, nil).Want(http.StatusOK).List())
	assert.Empty(t, k.Req("GET", "/admin/pp/riddles?component_id="+quoted+"&status="+quoted, admin.Token, nil).Want(http.StatusOK).List())
	k.Req("GET", "/admin/pp/components/"+quoted, admin.Token, nil).Want(http.StatusNotFound)
	k.Req("GET", "/admin/pp/holds?status="+quoted, admin.Token, nil).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_maps"))
	assert.Equal(t, 32, k.Count("SELECT count(*) FROM pp_components"))
}

type adminRoute struct{ method, path string }

// adminPpRoutes lists /admin/pp/* from the router.
func adminPpRoutes(k *ppkit.Kit) []adminRoute {
	var out []adminRoute
	for _, r := range k.Router.Routes() {
		if strings.HasPrefix(r.Path, "/admin/pp/") {
			path := strings.NewReplacer(":id", uuid.NewString(), ":token", "x").Replace(r.Path)
			out = append(out, adminRoute{r.Method, path})
		}
	}
	return out
}

func roleRefused(res *ppkit.Resp) bool {
	return res.Code == http.StatusForbidden && strings.Contains(string(res.Body), "ROLE_REQUIRED")
}

func TestAdminPpRoutesNeedFeatureRole(t *testing.T) {
	k := ppkit.New(t)
	plain := k.Admin("publisher")
	family := k.Family()
	routes := adminPpRoutes(k)
	require.Len(t, routes, 26)
	for _, r := range routes {
		assert.True(t, roleRefused(k.Req(r.method, r.path, plain.Token, "{}")), "%s %s", r.method, r.path)
		k.Req(r.method, r.path, "", "{}").Want(http.StatusUnauthorized)
		k.Req(r.method, r.path, family.Token, "{}").Want(http.StatusForbidden)
	}
	// A revoked grant stops at once.
	admin := k.Admin("editor", "pp_content")
	k.Req("GET", "/admin/pp/components", admin.Token, nil).Want(http.StatusOK)
	k.Exec("DELETE FROM admin_feature_roles WHERE admin_id = ?", admin.ID)
	k.Req("GET", "/admin/pp/components", admin.Token, nil).Want(http.StatusForbidden)
}

func TestAdminPpModeratorCannotPublish(t *testing.T) {
	k := ppkit.New(t)
	moderator := k.Admin("publisher", "pp_moderator")
	for _, r := range adminPpRoutes(k) {
		allowed := strings.HasPrefix(r.path, "/admin/pp/holds") || strings.HasPrefix(r.path, "/admin/pp/media/") ||
			r.path == "/admin/pp/stats"
		assert.Equal(t, !allowed, roleRefused(k.Req(r.method, r.path, moderator.Token, "{}")), "%s %s", r.method, r.path)
	}
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_packs"))
}

func TestAdminPpContentCannotDecideHolds(t *testing.T) {
	k := ppkit.New(t)
	content := k.Admin("publisher", "pp_content")
	for _, r := range adminPpRoutes(k) {
		denied := strings.HasPrefix(r.path, "/admin/pp/holds") || strings.HasPrefix(r.path, "/admin/pp/media/")
		assert.Equal(t, denied, roleRefused(k.Req(r.method, r.path, content.Token, "{}")), "%s %s", r.method, r.path)
	}
}

func TestAdminFeatureRoleGrantNeedsPublisher(t *testing.T) {
	k := ppkit.New(t)
	editor := k.Admin("editor", "pp_content", "pp_moderator")
	body := map[string]interface{}{"roles": []string{"pp_content"}}
	k.Req("PUT", "/admin/admins/"+editor.ID.String()+"/feature-roles", editor.Token, body).Want(http.StatusForbidden)
	k.Req("PUT", "/admin/admins/"+editor.ID.String()+"/feature-roles", k.Family().Token, body).Want(http.StatusForbidden)
	k.Req("PUT", "/admin/admins/"+editor.ID.String()+"/feature-roles", "", body).Want(http.StatusUnauthorized)
	assert.Equal(t, 2, k.Count("SELECT count(*) FROM admin_feature_roles WHERE admin_id = ?", editor.ID))
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestPpNoPIIInLogs(t *testing.T) {
	var logs syncBuffer
	previous, flags, out := slog.Default(), log.Flags(), log.Writer()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	log.SetOutput(&logs)
	access := gin.DefaultWriter
	gin.DefaultWriter = &logs
	t.Cleanup(func() {
		gin.DefaultWriter = access
		slog.SetDefault(previous)
		log.SetFlags(flags)
		log.SetOutput(out)
	})

	k := ppkit.New(t)
	owner := k.Family("Zulfikar")
	mapID := uuid.New()
	k.Do(owner, "POST", "/pp/maps", ppkit.MapBody(mapID, "dalam_rumah", "PetaRahasia")).Want(http.StatusCreated)
	huntID := k.NewHunt(owner, mapID)
	clues := ppkit.SafeClues()
	clues[0]["text"] = "PetunjukRahasia 0812 3456 7890"
	k.SaveHunt(owner, huntID, ppkit.HuntBody("JudulRahasia", 1, ppkit.Ticked, clues)).Want(http.StatusOK)
	k.Voice(owner, uuid.MustParse(clues[1]["id"].(string)), ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, huntID).Want(http.StatusOK)
	share := k.G(owner, "POST", "/pp/hunts/"+huntID.String()+"/shares",
		map[string]interface{}{"show_nickname": true, "nickname": "PanggilanRahasia"}).Want(http.StatusCreated).Data()
	assert.Equal(t, "pending_review", share["status"])
	moderator := k.Admin("editor", "pp_moderator")
	var token string
	for _, h := range k.Req("GET", "/admin/pp/holds", moderator.Token, nil).List() {
		id := h.(map[string]interface{})["id"].(string)
		detail := k.Req("GET", "/admin/pp/holds/"+id, moderator.Token, nil).Want(http.StatusOK).Data()
		if url, ok := detail["voice_url"].(string); ok {
			token = url[strings.LastIndex(url, "/")+1:]
			k.Req("GET", "/admin/pp/media/"+token, moderator.Token, nil).Want(http.StatusOK)
		}
		k.Req("POST", "/admin/pp/holds/"+id+"/decide", moderator.Token, map[string]string{"decision": "allow"}).Want(http.StatusOK)
	}
	code := k.G(owner, "POST", "/pp/shares/"+share["id"].(string)+"/code", nil).Want(http.StatusCreated).Data()["code"].(string)
	guest := k.Family()
	lookup := k.Lookup(guest, code).Want(http.StatusOK).Data()["lookup_token"].(string)
	member := k.G(guest, "POST", "/pp/shares/join", map[string]string{"lookup_token": lookup, "family_label": "KeluargaRahasia"}).
		Want(http.StatusAccepted).Data()["member_id"].(string)
	k.Decide(owner, share["id"].(string), member, "approve").Want(http.StatusOK)
	snap := k.Do(guest, "GET", "/pp/shares/"+share["id"].(string)+"/snapshot", nil).Want(http.StatusOK)
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(snap.Body, &body))
	voice := k.Do(owner, "GET", "/pp/clues/"+clues[1]["id"].(string)+"/voice", nil).Data()["url"].(string)
	k.Req("GET", strings.TrimPrefix(voice, "http://api.test"), "", nil).Want(http.StatusOK)
	// A failing query is logged without its values.
	late := k.Share(owner, huntID)
	lateCode, ok := late["code"].(string)
	if !ok {
		k.Exec("UPDATE pp_shares SET status = 'active', access_until = now() + interval '1 day' WHERE id = ?", late["id"])
		lateCode = k.G(owner, "POST", "/pp/shares/"+late["id"].(string)+"/code", nil).Want(http.StatusCreated).Data()["code"].(string)
	}
	waiting := k.Join(k.Family(), lateCode, "KeluargaRahasiaDua")
	k.Exec("ALTER TABLE pp_family_links RENAME COLUMN peer_label TO gone")
	k.Decide(owner, late["id"].(string), waiting, "approve").Want(http.StatusInternalServerError)

	text := logs.String()
	require.Contains(t, text, "pp sql", "the failing query was captured")
	require.Contains(t, text, "/pp/shares/lookup", "the access log was captured")
	require.NotEmpty(t, token)
	for name, secret := range map[string]string{
		"map name": "PetaRahasia", "clue": "PetunjukRahasia", "title": "JudulRahasia", "nickname": "PanggilanRahasia",
		"family label": "KeluargaRahasia", "child": "Zulfikar", "code": `"` + code + `"`, "lookup token": lookup,
		"gate token": owner.Gate, "media token": voice[strings.LastIndex(voice, "/")+1:], "admin media token": token,
	} {
		assert.NotContains(t, text, secret, name)
	}
}

func TestPpGuestOfDeletedOwner404(t *testing.T) {
	k := ppkit.New(t)
	owner, _, shareID, code := activeShare(k)
	guest := k.Family()
	member := k.Join(guest, code, "Keluarga Sari")
	k.Decide(owner, shareID, member, "approve").Want(http.StatusOK)
	url := "/pp/shares/" + shareID + "/snapshot"
	k.Do(guest, "GET", url, nil).Want(http.StatusOK)
	require.NoError(t, k.Reg.AccountDeletionService.DeleteAccount(owner.ID))
	k.Do(guest, "GET", url, nil).Want(http.StatusNotFound)
	assert.Empty(t, k.Do(guest, "GET", "/pp/shares/received", nil).List())
	assert.Empty(t, k.Do(guest, "GET", "/pp/family-links", nil).List())
	k.Lookup(guest, code).Want(http.StatusNotFound)
}

func TestPpCreateIdempotent(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID, huntID, playID := uuid.New(), uuid.New(), uuid.New()
	post := func(path string, body interface{}) {
		k.G(f, "POST", path, body).Want(http.StatusCreated)
		for i := 0; i < 2; i++ {
			k.G(f, "POST", path, body).Want(http.StatusOK)
		}
	}
	post("/pp/maps", ppkit.MapBody(mapID, "dalam_rumah", "A"))
	post("/pp/maps/"+mapID.String()+"/hunts", map[string]interface{}{"id": huntID, "title": "A", "created_by": "parent"})
	k.SaveHunt(f, huntID, ppkit.HuntBody("A", 1, ppkit.Ticked, ppkit.SafeClues())).Want(http.StatusOK)
	k.Ready(f, huntID).Want(http.StatusOK)
	post("/pp/hunts/"+huntID.String()+"/plays", map[string]interface{}{"id": playID, "started_at": time.Now().UTC()})
	for table, want := range map[string]int{"pp_maps": 1, "pp_hunts": 1, "pp_plays": 1} {
		assert.Equal(t, want, k.Count("SELECT count(*) FROM "+table), table)
	}
}
