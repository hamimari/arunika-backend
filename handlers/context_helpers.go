package handlers

import (
	"arunika_backend/middlewares"
	"arunika_backend/models"
	"errors"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

var errNoUserID = errors.New("no authenticated user")

// requireUserID returns the authenticated user's ID, or an error if the
// request has none (caller must have gone through JWTAuthMiddleware).
func requireUserID(c *gin.Context) (uuid.UUID, error) {
	if id := optionalUserID(c); id != nil {
		return *id, nil
	}
	return uuid.Nil, errNoUserID
}

// optionalUserID returns the authenticated user's ID if OptionalAuthMiddleware
// (or JWTAuthMiddleware) set one on the context, or nil for an unauthenticated request.
func optionalUserID(c *gin.Context) *uuid.UUID {
	val, exists := c.Get("userID")
	if !exists {
		return nil
	}
	str, ok := val.(string)
	if !ok {
		return nil
	}
	id, err := uuid.Parse(str)
	if err != nil {
		return nil
	}
	return &id
}

// momenDeviceFrom returns the device the MomenDevice middleware loaded.
func momenDeviceFrom(c *gin.Context) *models.MomenDevice {
	v, _ := c.Get(middlewares.MomenDeviceKey)
	d, _ := v.(*models.MomenDevice)
	return d
}
