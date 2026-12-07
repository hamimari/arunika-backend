package petualangan

import (
	"errors"
	"time"
)

var (
	ErrNotAAC       = errors.New("not ADTS AAC")
	ErrAudioTooLong = errors.New("audio is too long")
)

var adtsSampleRates = [...]int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

// IsADTS reports a 12-bit sync 0xFFF with layer bits 00.
func IsADTS(b []byte) bool {
	return len(b) >= 7 && b[0] == 0xFF && b[1]&0xF6 == 0xF0
}

// adtsFrame reads the header at the start of b: the frame length and its
// duration in seconds. ok is false for a header that cannot be trusted.
func adtsFrame(b []byte) (length int, seconds float64, ok bool) {
	if !IsADTS(b) {
		return 0, 0, false
	}
	srIdx := int(b[2]>>2) & 0x0F
	if srIdx >= len(adtsSampleRates) {
		return 0, 0, false
	}
	length = int(b[3]&0x03)<<11 | int(b[4])<<3 | int(b[5]>>5)
	header := 7
	if b[1]&0x01 == 0 { // CRC present
		header = 9
	}
	if length < header {
		return 0, 0, false
	}
	blocks := int(b[6]&0x03) + 1
	return length, float64(blocks*1024) / float64(adtsSampleRates[srIdx]), true
}

// ADTSDuration walks frames until the data stops looking like frames: the
// lenient reading used for backoffice audio uploads.
func ADTSDuration(b []byte) (time.Duration, bool) {
	var total float64
	frames := 0
	for len(b) >= 7 {
		if !IsADTS(b) {
			break
		}
		if int(b[2]>>2)&0x0F >= len(adtsSampleRates) {
			return 0, false
		}
		length, seconds, ok := adtsFrame(b)
		if !ok || length > len(b) {
			break
		}
		total += seconds
		frames++
		b = b[length:]
	}
	return time.Duration(total * float64(time.Second)), frames > 0
}

// InspectADTS is the strict reading for family voice clues: frames from the
// first byte to the last (no ID3 tag, no trailing data), all with the same
// profile, sample rate and channels. It returns the duration in milliseconds;
// over maxMs is ErrAudioTooLong.
func InspectADTS(data []byte, maxMs int) (int, error) {
	if !IsADTS(data) {
		return 0, ErrNotAAC
	}
	first := [3]byte{data[1], data[2] &^ 0x02, data[3] & 0xC0}
	var total float64
	for b := data; len(b) > 0; {
		length, seconds, ok := adtsFrame(b)
		if !ok || length > len(b) {
			return 0, ErrNotAAC
		}
		if first != [3]byte{b[1], b[2] &^ 0x02, b[3] & 0xC0} {
			return 0, ErrNotAAC
		}
		total += seconds
		b = b[length:]
	}
	ms := int(total*1000 + 0.5)
	if ms > maxMs {
		return ms, ErrAudioTooLong
	}
	return ms, nil
}
