package middlewares

import (
	"net/http"
	"sync"
	"time"

	"arunika_backend/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MomenDeviceKey is the gin context key holding the caller's *models.MomenDevice.
const MomenDeviceKey = "momenDevice"

const momenLastSeenEvery = 5 * time.Minute

// MomenDevice checks the X-Momen-Device header after JWTAuthMiddleware: the
// device must be registered to the JWT user and not revoked. A pending device
// passes only when allowPending is true.
func MomenDevice(db *gorm.DB, allowPending bool) gin.HandlerFunc {
	var mu sync.Mutex
	seen := map[uuid.UUID]time.Time{}
	deny := func(c *gin.Context, msg, code string) {
		c.JSON(http.StatusForbidden, gin.H{"error": msg, "code": code})
		c.Abort()
	}
	return func(c *gin.Context) {
		rawUser, _ := c.Get("userID")
		userStr, _ := rawUser.(string)
		userID, err := uuid.Parse(userStr)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			c.Abort()
			return
		}
		deviceID, err := uuid.Parse(c.GetHeader("X-Momen-Device"))
		if err != nil {
			deny(c, "momen device is not registered", "DEVICE_NOT_REGISTERED")
			return
		}
		var d models.MomenDevice
		err = db.Where("id = ? AND user_id = ?", deviceID, userID).First(&d).Error
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				deny(c, "momen device is not registered", "DEVICE_NOT_REGISTERED")
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to process request"})
			c.Abort()
			return
		}
		switch {
		case d.Status == models.MomenDeviceRevoked:
			deny(c, "momen device was removed", "DEVICE_REVOKED")
			return
		case d.Status == models.MomenDevicePending && !allowPending:
			deny(c, "momen device is waiting for approval", "DEVICE_PENDING")
			return
		}
		now := time.Now()
		if now.Sub(d.LastSeenAt) >= momenLastSeenEvery {
			mu.Lock()
			last := seen[d.ID]
			ok := now.Sub(last) >= momenLastSeenEvery
			if ok {
				seen[d.ID] = now
			}
			mu.Unlock()
			if ok {
				db.Model(&models.MomenDevice{}).Where("id = ?", d.ID).UpdateColumn("last_seen_at", now)
				d.LastSeenAt = now
			}
		}
		c.Set(MomenDeviceKey, &d)
		c.Next()
	}
}
