package petualangan

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// adtsFrames builds AAC-LC mono 16 kHz ADTS: each frame is 64 ms.
func adtsFrames(n int) []byte {
	const size = 20
	var out []byte
	for i := 0; i < n; i++ {
		f := make([]byte, size)
		f[0], f[1], f[2], f[3] = 0xFF, 0xF1, 0x60, 0x40
		f[4], f[5], f[6] = byte(size>>3), byte(size&7)<<5|0x1F, 0xFC
		out = append(out, f...)
	}
	return out
}

func TestInspectADTS(t *testing.T) {
	eight := adtsFrames(125) // 8 s
	ms, err := InspectADTS(eight, 30500)
	require.NoError(t, err)
	assert.Equal(t, 8000, ms)

	_, err = InspectADTS(adtsFrames(485), 30500) // 31 s
	assert.ErrorIs(t, err, ErrAudioTooLong)

	mp4 := append([]byte{0, 0, 0, 0x20}, []byte("ftypM4A \x00\x00\x00\x00M4A mp42isom")...)
	mp3 := []byte{0xFF, 0xFB, 0x90, 0x00, 0, 0, 0, 0}
	id3 := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), eight...)
	truncated := eight[:len(eight)-3]
	trailing := append(append([]byte{}, eight...), "TAG"...)
	otherRate := append([]byte{}, eight...)
	otherRate[22] = 0x50 // second frame claims 32 kHz
	badRate := append([]byte{}, eight...)
	badRate[2] = 0x7C
	shortLength := []byte{0xFF, 0xF1, 0x60, 0x40, 0x00, 0x7F, 0xFC}
	for name, data := range map[string][]byte{
		"empty": nil, "mp4": mp4, "mp3": mp3, "id3": id3, "truncated": truncated, "trailing": trailing,
		"changing_rate": otherRate, "bad_rate": badRate, "short_length": shortLength,
	} {
		_, err := InspectADTS(data, 30500)
		assert.ErrorIs(t, err, ErrNotAAC, name)
	}
}

func TestADTSDuration_IsLenient(t *testing.T) {
	d, ok := ADTSDuration(append(adtsFrames(10), "junk after the frames"...))
	assert.True(t, ok)
	assert.Equal(t, 640*time.Millisecond, d)
	_, ok = ADTSDuration([]byte("nothing here"))
	assert.False(t, ok)
	bad := adtsFrames(1)
	bad[2] = 0x7C
	_, ok = ADTSDuration(bad)
	assert.False(t, ok)
}
