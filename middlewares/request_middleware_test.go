package middlewares

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestMaxBodyMiddleware(t *testing.T) {
	r := gin.New()
	r.Use(MaxBodyMiddleware(10, "/upload"))
	read := func(c *gin.Context) {
		if _, err := c.GetRawData(); err != nil {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		c.Status(http.StatusOK)
	}
	r.POST("/x", read)
	r.POST("/upload", read)

	do := func(path, body string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		return w.Code
	}
	assert.Equal(t, http.StatusOK, do("/x", "small"))
	assert.Equal(t, http.StatusRequestEntityTooLarge, do("/x", strings.Repeat("a", 100)))
	assert.Equal(t, http.StatusOK, do("/upload", strings.Repeat("a", 100)))
}
