package services

import (
	"strings"
	"testing"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestMomenAgeMonths(t *testing.T) {
	cases := []struct {
		name        string
		birth, on   time.Time
		want        int
		monthDay    int
		monthDayFor time.Month
	}{
		{"19 Jun to 19 Nov", day(2026, 6, 19), day(2026, 11, 19), 5, 19, time.November},
		{"day before month-day", day(2026, 6, 19), day(2026, 11, 18), 4, 19, time.November},
		{"31 Jan on 28 Feb (common year)", day(2027, 1, 31), day(2027, 2, 28), 1, 28, time.February},
		{"31 Jan on 27 Feb", day(2027, 1, 31), day(2027, 2, 27), 0, 28, time.February},
		{"31 Jan on 29 Feb (leap year)", day(2028, 1, 31), day(2028, 2, 29), 1, 29, time.February},
		{"31 Jan on 28 Feb leap year is not yet", day(2028, 1, 31), day(2028, 2, 28), 0, 29, time.February},
		{"31 Jan on 30 Apr", day(2027, 1, 31), day(2027, 4, 30), 3, 30, time.April},
		{"leap-day birth on 28 Feb next year", day(2024, 2, 29), day(2025, 2, 28), 12, 28, time.February},
		{"leap-day birth on 29 Feb four years later", day(2024, 2, 29), day(2028, 2, 29), 48, 29, time.February},
		{"crossing a year", day(2026, 12, 15), day(2027, 1, 15), 1, 15, time.January},
		{"24 months", day(2024, 5, 10), day(2026, 5, 10), 24, 10, time.May},
		{"25 months", day(2024, 5, 10), day(2026, 6, 10), 25, 10, time.June},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, momenAgeMonths(c.birth, c.on))
			assert.Equal(t, c.monthDay, momenMonthDay(c.birth, c.on.Year(), c.monthDayFor))
		})
	}
}

func TestMomenBirthdayToday(t *testing.T) {
	ok, years := momenBirthdayToday(day(2024, 2, 29), day(2026, 2, 28))
	assert.True(t, ok)
	assert.Equal(t, 2, years)
	ok, _ = momenBirthdayToday(day(2024, 2, 29), day(2026, 3, 1))
	assert.False(t, ok)
	ok, years = momenBirthdayToday(day(2024, 2, 29), day(2028, 2, 29))
	assert.True(t, ok)
	assert.Equal(t, 4, years)
	ok, _ = momenBirthdayToday(day(2024, 2, 29), day(2028, 2, 28))
	assert.False(t, ok, "in a leap year the birthday is 29 Feb")
	ok, years = momenBirthdayToday(day(2023, 6, 19), day(2025, 6, 19))
	assert.True(t, ok)
	assert.Equal(t, 2, years)
}

func TestMomenReminderRendering(t *testing.T) {
	texts := map[string]string{
		"monthly":     "{nama} genap {n} bulan hari ini!",
		"birthday":    "Selamat ulang tahun ke-{n}, {nama}!",
		"letter_open": "Surat untuk {nama} siap dibuka",
		"inactive":    "Ada cerita baru dari {nama} minggu ini?",
	}
	assert.Equal(t, "Nara genap 5 bulan hari ini!", momenRender(texts["monthly"], "Nara", 5))
	assert.Equal(t, "Selamat ulang tahun ke-2, Nara!", momenRender(texts["birthday"], " Nara ", 2))
	assert.Equal(t, "Surat untuk Si kecil siap dibuka", momenRender(texts["letter_open"], "  ", 0))
	assert.Equal(t, "Ada cerita baru dari Nara minggu ini?", momenRender(texts["inactive"], "Nara", 0))

	// A job without content rows falls back to the same texts.
	var content *MomenContentService
	assert.Equal(t, texts, content.LiveReminderTexts())
	assert.Equal(t, 21, content.InactiveCapDays())
}

func fields(errs []FieldError) map[string]string {
	out := map[string]string{}
	for _, e := range errs {
		out[e.Path] = e.Code
	}
	return out
}

func TestValidateContentPayload(t *testing.T) {
	good := map[string]map[string]interface{}{
		"idea":     {"min_months": 4.0, "max_months": 6.0, "text": "Tengkurap pertama", "milestone_label": "Tengkurap sendiri", "tag": "milestone"},
		"event":    {"key": "aqiqah", "name": "Aqiqah", "when_label": "hari ke-7", "note": "Umumnya keluarga muslim", "illustration_asset_id": nil},
		"reminder": {"trigger": "monthly", "text": "{nama} genap {n} bulan hari ini!", "min_months": 1.0, "max_months": 24.0, "cap_days": 28.0, "send_hour": 9.0},
		"theme":    {"key": "krem", "name": "Krem", "bg": "#FFF8F1", "ink": "#231F1C", "accent": "#C8581A", "sticker_set": "angka", "tier": "free"},
		"map_theme": {"year": 1.0, "name": "Kebun", "landmark_label": "Ulang tahun ke-1", "sky": "#CFEAF7", "path": "#F6E6C8", "path_edge": "#E9D3AE", "path_done": "#F3C99A", "ink": "#3F7A1F", "chip": "#FFFFFF", "label_y": 262.0,
			"scenery_url": "https://media.example.com/s.svg", "cloud_url": "https://media.example.com/c.svg", "butterfly_url": "https://media.example.com/b.svg",
			"balloons_url": "https://media.example.com/n.svg", "landmark_url": "https://media.example.com/l.svg"},
	}
	for typ, p := range good {
		assert.Empty(t, ValidateContentPayload(typ, p), typ)
	}

	clone := func(typ string, edit func(map[string]interface{})) map[string]interface{} {
		out := map[string]interface{}{}
		for k, v := range good[typ] {
			out[k] = v
		}
		edit(out)
		return out
	}
	cases := []struct {
		name  string
		typ   string
		edit  func(map[string]interface{})
		field string
		msg   string
	}{
		{"idea min above max", "idea", func(p map[string]interface{}) { p["min_months"] = 7.0 }, "payload.max_months", ""},
		{"idea months out of range", "idea", func(p map[string]interface{}) { p["max_months"] = 97.0 }, "payload.max_months", ""},
		{"idea short text", "idea", func(p map[string]interface{}) { p["text"] = "ab" }, "payload.text", ""},
		{"idea long text", "idea", func(p map[string]interface{}) { p["text"] = strings.Repeat("x", 81) }, "payload.text", ""},
		{"idea unknown tag", "idea", func(p map[string]interface{}) { p["tag"] = "lain" }, "payload.tag", ""},
		{"idea short label", "idea", func(p map[string]interface{}) { p["milestone_label"] = "ab" }, "payload.milestone_label", ""},
		{"idea fractional months", "idea", func(p map[string]interface{}) { p["min_months"] = 1.5 }, "payload.min_months", ""},
		{"event bad key", "event", func(p map[string]interface{}) { p["key"] = "Aqiqah!" }, "payload.key", ""},
		{"event long note", "event", func(p map[string]interface{}) { p["note"] = strings.Repeat("x", 121) }, "payload.note", ""},
		{"event empty when", "event", func(p map[string]interface{}) { p["when_label"] = "" }, "payload.when_label", ""},
		{"event bad asset", "event", func(p map[string]interface{}) { p["illustration_asset_id"] = "nope" }, "payload.illustration_asset_id", ""},
		{"reminder unknown placeholder", "reminder", func(p map[string]interface{}) { p["text"] = "Halo {alamat}, {nama}" }, "payload.text", "unknown placeholder {alamat}"},
		{"reminder {n} in letter_open", "reminder", func(p map[string]interface{}) { p["trigger"] = "letter_open"; p["text"] = "Surat {n} untuk {nama}" }, "payload.text", "unknown placeholder {n}"},
		{"reminder {n} in inactive", "reminder", func(p map[string]interface{}) { p["trigger"] = "inactive" }, "payload.text", "unknown placeholder {n}"},
		{"reminder send hour", "reminder", func(p map[string]interface{}) { p["send_hour"] = 8.0 }, "payload.send_hour", "jam kirim tetap 09.00"},
		{"reminder cap", "reminder", func(p map[string]interface{}) { p["cap_days"] = 366.0 }, "payload.cap_days", ""},
		{"reminder trigger", "reminder", func(p map[string]interface{}) { p["trigger"] = "weekly" }, "payload.trigger", ""},
		{"theme lowercase colour", "theme", func(p map[string]interface{}) { p["bg"] = "#fff8f1" }, "payload.bg", ""},
		{"theme sticker", "theme", func(p map[string]interface{}) { p["sticker_set"] = "bintang" }, "payload.sticker_set", ""},
		{"theme tier", "theme", func(p map[string]interface{}) { p["tier"] = "gold" }, "payload.tier", ""},
		{"theme name", "theme", func(p map[string]interface{}) { p["name"] = "K" }, "payload.name", ""},
	}
	cases = append(cases, []struct {
		name  string
		typ   string
		edit  func(map[string]interface{})
		field string
		msg   string
	}{
		{"map year zero", "map_theme", func(p map[string]interface{}) { p["year"] = 0.0 }, "payload.year", ""},
		{"map year nine", "map_theme", func(p map[string]interface{}) { p["year"] = 9.0 }, "payload.year", ""},
		{"map colour", "map_theme", func(p map[string]interface{}) { p["sky"] = "blue" }, "payload.sky", ""},
		{"map http image", "map_theme", func(p map[string]interface{}) { p["scenery_url"] = "http://media.example.com/s.svg" }, "payload.scenery_url", ""},
		{"map ink", "map_theme", func(p map[string]interface{}) { p["ink"] = "green" }, "payload.ink", ""},
		{"map label high", "map_theme", func(p map[string]interface{}) { p["label_y"] = 900.0 }, "payload.label_y", ""},
		{"map missing image", "map_theme", func(p map[string]interface{}) { delete(p, "landmark_url") }, "payload.landmark_url", ""},
		{"event month out of range", "event", func(p map[string]interface{}) { p["month"] = 97.0 }, "payload.month", ""},
		{"event month not a number", "event", func(p map[string]interface{}) { p["month"] = "7" }, "payload.month", ""},
	}...)
	assert.Empty(t, ValidateContentPayload("event", clone("event", func(p map[string]interface{}) { p["month"] = 0.0 })))
	assert.Empty(t, ValidateContentPayload("event", clone("event", func(p map[string]interface{}) { p["month"] = nil })))
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := fields(ValidateContentPayload(c.typ, clone(c.typ, c.edit)))
			require.Contains(t, got, c.field)
			if c.msg != "" {
				assert.Equal(t, c.msg, got[c.field])
			}
		})
	}
	assert.Contains(t, fields(ValidateContentPayload("poster", nil)), "type")
}

func TestMomenEventProps(t *testing.T) {
	good := []struct {
		event string
		props map[string]interface{}
	}{
		{"moment_created", map[string]interface{}{"src": "gallery"}},
		{"monthly_photo", map[string]interface{}{"on_time": true}},
		{"card_shared", map[string]interface{}{"dest": "whatsapp", "shape": "sq", "theme": "krem"}},
		{"drive_connected", nil},
		{"drive_disconnected", map[string]interface{}{}},
		{"kabari_saya", nil},
		{"export", map[string]interface{}{"kind": "zip"}},
		{"letter_sealed", nil},
		{"quick_save", map[string]interface{}{"src": "measurement", "action": "skip"}},
	}
	for _, g := range good {
		assert.True(t, validMomenProps(g.event, g.props), g.event)
	}
	bad := []struct {
		event string
		props map[string]interface{}
	}{
		{"card_shared", map[string]interface{}{"dest": "instagram", "caption": "hi"}},
		{"card_shared", map[string]interface{}{"dest": "instagram", "shape": "sq", "theme": "krem"}},
		{"card_shared", map[string]interface{}{"dest": "whatsapp", "shape": "sq", "theme": "Krem Baru!"}},
		{"moment_created", map[string]interface{}{"src": "manual", "title": "x"}},
		{"moment_created", map[string]interface{}{}},
		{"monthly_photo", map[string]interface{}{"on_time": "yes"}},
		{"kabari_saya", map[string]interface{}{"email": "a@b.c"}},
		{"quick_save", map[string]interface{}{"src": "milestone", "action": "photo"}},
		{"export", map[string]interface{}{"kind": 3}},
	}
	for _, b := range bad {
		assert.False(t, validMomenProps(b.event, b.props), b.event)
	}
}

func TestMomenRecordInputValidation(t *testing.T) {
	tag := "bebas"
	ok := PutRecordInput{
		ChildID: uuid.NewString(), Kind: "moment", Tag: &tag, Source: "manual", MomentDate: "2026-11-19",
		Ciphertext: []byte{1}, Nonce: make([]byte, 24), KeyVersion: 1,
	}
	_, date, err := ok.validate()
	require.NoError(t, err)
	assert.Equal(t, "2026-11-19", date.Format("2006-01-02"))

	big := ok
	big.Ciphertext = make([]byte, 65537)
	_, _, err = big.validate()
	assert.ErrorIs(t, err, ErrMomenRecordTooLarge)
	atLimit := ok
	atLimit.Ciphertext = make([]byte, 65536)
	_, _, err = atLimit.validate()
	assert.NoError(t, err)

	mutate := map[string]func(*PutRecordInput){
		"child_id":    func(p *PutRecordInput) { p.ChildID = "x" },
		"kind":        func(p *PutRecordInput) { p.Kind = "photo" },
		"tag":         func(p *PutRecordInput) { p.Tag = nil },
		"source":      func(p *PutRecordInput) { p.Source = "import" },
		"nonce":       func(p *PutRecordInput) { p.Nonce = []byte{1, 2} },
		"ciphertext":  func(p *PutRecordInput) { p.Ciphertext = nil },
		"moment_date": func(p *PutRecordInput) { p.MomentDate = "19-11-2026" },
		"key_version": func(p *PutRecordInput) { p.KeyVersion = 0 },
	}
	for field, edit := range mutate {
		p := ok
		edit(&p)
		_, _, err := p.validate()
		var inv *MomenInvalidError
		require.ErrorAs(t, err, &inv, field)
		assert.Equal(t, field, inv.Field)
	}
	letter := ok
	letter.Kind = "letter"
	_, _, err = letter.validate()
	assert.Error(t, err, "a letter has no tag")
	letter.Tag = nil
	_, _, err = letter.validate()
	assert.NoError(t, err)
}

func TestMomenConflictError(t *testing.T) {
	var err error = &MomenConflictError{Server: &RecordView{Version: 3}}
	assert.ErrorIs(t, err, ErrMomenVersionConflict)
}

func TestMomenRecordViewHidesTombstone(t *testing.T) {
	now := time.Now()
	row := momenRecordRow{MomenRecord: models.MomenRecord{
		ID: uuid.New(), Kind: "moment", MomentDate: day(2026, 11, 19), Ciphertext: []byte{1}, Nonce: []byte{2}, DeletedAt: &now,
	}}
	v := momenView(row)
	assert.True(t, v.Deleted)
	assert.Empty(t, v.Ciphertext)
	assert.Empty(t, v.Nonce)
	assert.Equal(t, "2026-11-19", v.MomentDate)
}
