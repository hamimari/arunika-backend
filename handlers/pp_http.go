package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"arunika_backend/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Request bodies of the Peta Petualangan routes are decoded strictly: unknown
// fields are refused, so nothing a client sends reaches a server-owned value.

const (
	ppSmallBody = 8 << 10
	ppHuntBody  = 32 << 10
	ppDocBody   = 64 << 10
)

// ppError writes {"error","code",...extra}.
func ppError(c *gin.Context, err error) {
	var pe *services.PpError
	if !errors.As(err, &pe) {
		// The route, never the path: a media path carries its token.
		slog.Error("pp request failed", "route", c.FullPath(), "error", err)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal server error", "code": "INTERNAL"})
		return
	}
	body := gin.H{"error": pe.Message, "code": pe.Code}
	for k, v := range pe.Extra {
		body[k] = v
	}
	if wait, ok := pe.Extra["retry_after_s"].(int); ok {
		c.Header("Retry-After", strconv.Itoa(wait))
	}
	c.AbortWithStatusJSON(pe.Status, body)
}

func ppBad(c *gin.Context, message string) {
	c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": message, "code": "BAD_REQUEST"})
}

func ppReply(c *gin.Context, status int, data interface{}, err error) {
	if err != nil {
		ppError(c, err)
		return
	}
	c.JSON(status, gin.H{"data": data})
}

func ppNoContent(c *gin.Context, err error) {
	if err != nil {
		ppError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ppCreated answers 201 for a new row and 200 for an idempotent repeat.
func ppCreated(c *gin.Context, created bool, data interface{}, err error) {
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	ppReply(c, status, data, err)
}

// ppDecode reads one JSON object of at most limit bytes into dst.
func ppDecode(c *gin.Context, limit int64, tooLargeCode string, dst interface{}) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		// Nothing may follow the object.
		if _, next := dec.Token(); !errors.Is(next, io.EOF) {
			err = next
			if err == nil {
				err = errors.New("trailing data")
			}
		}
	}
	if err == nil {
		return true
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large", "code": tooLargeCode})
		return false
	}
	ppBad(c, "invalid request body")
	return false
}

func ppBody(c *gin.Context, dst interface{}) bool {
	return ppDecode(c, ppSmallBody, "BODY_TOO_LARGE", dst)
}

// ppUser returns the signed-in account.
func ppUser(c *gin.Context) (uuid.UUID, bool) {
	id, err := requireUserID(c)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return uuid.Nil, false
	}
	return id, true
}

func ppAdmin(c *gin.Context) (uuid.UUID, bool) {
	id, ok := adminIDFrom(c)
	if !ok {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
	}
	return id, ok
}

func ppParam(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		ppBad(c, "invalid id")
		return uuid.Nil, false
	}
	return id, true
}

// ppUserAndID is the usual start of a handler on one resource.
func ppUserAndID(c *gin.Context) (user, id uuid.UUID, ok bool) {
	if user, ok = ppUser(c); !ok {
		return
	}
	id, ok = ppParam(c, "id")
	return
}

// ppIfMatch reads the revision the client based its change on.
func ppIfMatch(c *gin.Context) (int, bool) {
	raw := c.GetHeader("If-Match")
	if raw == "" {
		c.AbortWithStatusJSON(http.StatusPreconditionRequired, gin.H{"error": "If-Match is required", "code": "IF_MATCH_REQUIRED"})
		return 0, false
	}
	rev, err := strconv.Atoi(raw)
	if err != nil {
		ppBad(c, "If-Match must be a revision number")
		return 0, false
	}
	return rev, true
}

// ppUpload reads the multipart field "file" of a request of at most limit bytes.
func ppUpload(c *gin.Context, limit int64) ([]byte, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	file, _, err := c.Request.FormFile("file")
	var data []byte
	if err == nil {
		defer func() { _ = file.Close() }()
		data, err = io.ReadAll(file)
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "file too large", "code": "BODY_TOO_LARGE"})
			return nil, false
		}
		ppBad(c, "file is required")
		return nil, false
	}
	return data, true
}

func ppAudio(c *gin.Context, data []byte, err error) {
	if err != nil {
		ppError(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "audio/aac", data)
}
