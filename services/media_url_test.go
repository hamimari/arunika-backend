package services

import (
	"testing"

	"arunika_backend/models"

	"github.com/stretchr/testify/assert"
)

func TestExternalMediaProblem(t *testing.T) {
	audio, image := models.AssetKindAudio, models.AssetKindImage
	for _, c := range []struct {
		url, kind, want string
	}{
		{"https://media.haloarunika.com/sounds/a.mp3", audio, ""},
		{"https://media.haloarunika.com/img/apel.PNG", image, ""},
		{"https://cdn.example.test/stream?id=1", audio, ""}, // no extension: can't tell
		{"https://raw.githubusercontent.com/o/r/main/a.mp3", audio, ""},
		{"http://media.haloarunika.com/a.mp3", audio, "INVALID_URL"},
		{"/media/a.mp3", audio, "INVALID_URL"},
		// A GitHub file page is HTML, not the file.
		{"https://github.com/o/r/blob/main/sample.mp3", audio, "NOT_A_FILE"},
		// An mp3 in an image slot, and the other way round.
		{"https://media.haloarunika.com/sounds/Aple.mp3", image, "WRONG_KIND"},
		{"https://media.haloarunika.com/img/apel.webp", audio, "WRONG_KIND"},
	} {
		assert.Equal(t, c.want, externalMediaProblem(c.url, c.kind), "%s as %s", c.url, c.kind)
	}
}
