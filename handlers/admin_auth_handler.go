package handlers

import (
	"arunika_backend/services"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

type AdminAuthHandler struct {
	svc *services.AdminAuthService
}

func NewAdminAuthHandler(svc *services.AdminAuthService) *AdminAuthHandler {
	return &AdminAuthHandler{svc: svc}
}

// POST /admin/auth/login
func (h *AdminAuthHandler) Login(c *gin.Context) {
	var req struct {
		Email    string `json:"email"    binding:"required,email"`
		Password string `json:"password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	accessToken, refreshToken, adminID, err := h.svc.Login(req.Email, req.Password)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, services.ErrLoginLocked) {
			status = http.StatusTooManyRequests
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	role, _ := h.svc.Role(adminID)
	c.JSON(http.StatusOK, gin.H{
		"access_token":  accessToken,
		"refresh_token": refreshToken,
		"admin_id":      adminID,
		"role":          role,
	})
}

// POST /admin/auth/refresh
func (h *AdminAuthHandler) Refresh(c *gin.Context) {
	var req struct {
		AdminID      string `json:"admin_id"      binding:"required"`
		RefreshToken string `json:"refresh_token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	accessToken, err := h.svc.RefreshToken(req.AdminID, req.RefreshToken)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
		return
	}
	role, _ := h.svc.Role(req.AdminID)
	c.JSON(http.StatusOK, gin.H{"access_token": accessToken, "role": role})
}

// POST /admin/auth/logout
func (h *AdminAuthHandler) Logout(c *gin.Context) {
	adminID, _ := c.Get("adminID")
	jti, _ := c.Get("jti")
	sid, _ := c.Get("sid")
	expiry, _ := c.Get("exp")

	adminIDStr, _ := adminID.(string)
	jtiStr, _ := jti.(string)
	sidStr, _ := sid.(string)
	exp, _ := expiry.(time.Time)

	if err := h.svc.Logout(adminIDStr, sidStr, jtiStr, exp); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "logout failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "logged out"})
}
