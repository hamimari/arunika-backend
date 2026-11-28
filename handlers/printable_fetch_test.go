package handlers

import (
	"bytes"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The printable PDF fetches admin-entered image URLs; none of them may reach
// the server's own network.
func TestFetchImageBytes_RefusesNonPublicTargets(t *testing.T) {
	img := pngBytes(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(img)
	}))
	defer srv.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(img)
	}))
	defer plain.Close()

	assert.Nil(t, fetchImageBytes(srv.URL), "https on loopback")
	assert.Nil(t, fetchImageBytes(plain.URL), "plain http")
	assert.Nil(t, fetchImageBytes("https://169.254.169.254/latest/meta-data/"), "cloud metadata")
	assert.Nil(t, fetchImageBytes("file:///etc/passwd"), "non-http scheme")
}

func TestIsPublicIP(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "172.17.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "::1", "fd00::1", "0.0.0.0"} {
		assert.False(t, isPublicIP(net.ParseIP(s)), s)
	}
	for _, s := range []string{"8.8.8.8", "104.16.0.1", "2606:4700::1"} {
		assert.True(t, isPublicIP(net.ParseIP(s)), s)
	}
}
