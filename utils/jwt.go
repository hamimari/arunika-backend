package utils

import (
	"fmt"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"os"
	"time"
)

// signingMethod is a variable only so a test can make signing fail.
var signingMethod jwt.SigningMethod = jwt.SigningMethodHS256

// GenerateJWT creates a signed access token and a refresh token UUID.
// sessionID identifies the refresh token's row and goes in the "sid" claim,
// so logout can end the session; the refresh token itself is never put in
// the access token, whose payload is readable by anyone who sees it.
// The JWT_SECRET is read at call-time (not at package init) so that it is
// always available regardless of when godotenv.Load() was called.
func GenerateJWT(userID, email, sessionID string) (string, string, error) {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		return "", "", fmt.Errorf("JWT_SECRET is not set")
	}

	refreshToken := uuid.NewString()
	jti := uuid.NewString()

	claims := jwt.MapClaims{
		"sub":   userID,
		"email": email,
		"sid":   sessionID,
		"jti":   jti,
		"exp":   time.Now().Add(15 * time.Minute).Unix(),
	}

	token := jwt.NewWithClaims(signingMethod, claims)
	tokenString, err := token.SignedString([]byte(secret))
	if err != nil {
		return "", "", fmt.Errorf("failed to sign token: %w", err)
	}
	return tokenString, refreshToken, nil
}
