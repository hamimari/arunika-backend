package services

import (
	"arunika_backend/models"
	"context"
	"errors"
	"fmt"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"os"
	"time"
)

// AdminAuthService handles authentication for admin users.
type AdminAuthService struct {
	db    *gorm.DB
	redis *redis.Client
}

func NewAdminAuthService(db *gorm.DB, redis *redis.Client) *AdminAuthService {
	return &AdminAuthService{db: db, redis: redis}
}

// Login validates credentials and returns (accessToken, refreshToken, adminID, error).
// adminID is returned to the client so it can later authenticate a refresh
// call — RefreshToken validates the stored token against this same id.
// After LoginMaxFailures wrong attempts on one email it returns
// ErrLoginLocked for LoginLockoutWindow.
func (s *AdminAuthService) Login(email, password string) (string, string, string, error) {
	lockout := loginLockout{rdb: s.redis, scope: "admin"}
	if lockout.locked(email) {
		return "", "", "", ErrLoginLocked
	}
	admin, err := models.FindAdminByEmail(s.db, email)
	if err != nil || !models.CheckAdminPassword(admin.PasswordHash, password) {
		lockout.fail(email)
		return "", "", "", errors.New("invalid credentials")
	}
	lockout.reset(email)
	accessToken, refreshToken, err := s.generateTokens(admin.ID.String(), admin.Email)
	if err != nil {
		return "", "", "", err
	}
	return accessToken, refreshToken, admin.ID.String(), nil
}

// RefreshToken validates an admin refresh token and issues a new access
// token for the same session.
func (s *AdminAuthService) RefreshToken(adminID, refreshToken string) (string, error) {
	// Validate stored refresh token
	var stored models.RefreshToken
	err := s.db.Where("user_id = ? AND token = ? AND is_deleted = false", adminID, refreshToken).First(&stored).Error
	if err != nil {
		return "", errors.New("token not found")
	}
	if time.Now().After(stored.ExpiresAt) {
		return "", errors.New("token expired")
	}
	var email string
	if err := s.db.Model(&models.AdminUser{}).
		Where("id = ? AND is_deleted = false", adminID).
		Pluck("email", &email).Error; err != nil || email == "" {
		return "", errors.New("token not found")
	}
	return s.generateAdminJWT(adminID, email, stored.ID.String())
}

// Logout blacklists the JTI in Redis and deletes the session's refresh
// token (sessionID is the access token's sid claim).
func (s *AdminAuthService) Logout(adminID, sessionID, jti string, expiry time.Time) error {
	ctx := context.Background()
	ttl := time.Until(expiry)
	if ttl > 0 {
		s.redis.Set(ctx, "blacklist:"+jti, "revoked", ttl)
	}
	if sessionID != "" {
		_ = models.DeleteRefreshTokenByID(s.db, sessionID, adminID)
	}
	return nil
}

// Role returns the admin's content role, for the login and refresh responses.
func (s *AdminAuthService) Role(adminID string) (string, error) {
	var role string
	err := s.db.Model(&models.AdminUser{}).
		Where("id = ? AND is_deleted = false", adminID).
		Pluck("role", &role).Error
	if err == nil && role == "" {
		err = errors.New("admin not found")
	}
	return role, err
}

// HashPassword creates a bcrypt hash at cost 12.
func HashPassword(plain string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(plain), 12)
	return string(b), err
}

// --- internal helpers ---

func (s *AdminAuthService) generateTokens(adminID, email string) (string, string, error) {
	// The row id is the session id carried in the access token's sid claim.
	sessionID := uuid.New()
	accessToken, err := s.generateAdminJWT(adminID, email, sessionID.String())
	if err != nil {
		return "", "", err
	}
	refreshToken := uuid.NewString()

	// Persist refresh token (reuse refresh_tokens table, same structure).
	rt := models.RefreshToken{
		BaseModel: models.BaseModel{ID: sessionID},
		UserId:    adminID,
		Token:     refreshToken,
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
	}
	if err := s.db.Create(&rt).Error; err != nil {
		return "", "", err
	}
	return accessToken, refreshToken, nil
}

// generateAdminJWT signs an admin access token. It carries the session id
// (sid), never the refresh token: a JWT payload is readable by anyone who
// sees the token.
func (s *AdminAuthService) generateAdminJWT(adminID, email, sessionID string) (string, error) {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		return "", fmt.Errorf("JWT_SECRET not set")
	}
	claims := jwt.MapClaims{
		"sub":   adminID,
		"email": email,
		"role":  "admin",
		"sid":   sessionID,
		"jti":   uuid.NewString(),
		"exp":   time.Now().Add(15 * time.Minute).Unix(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(secret))
}
