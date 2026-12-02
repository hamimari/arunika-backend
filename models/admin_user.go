package models

import (
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"time"
)

type AdminUser struct {
	ID           uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey" json:"id"`
	Email        string    `gorm:"uniqueIndex;not null"                            json:"email"`
	PasswordHash string    `gorm:"not null"                                        json:"-"`
	Role         string    `gorm:"not null;default:reviewer"                       json:"role"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	IsDeleted    bool      `gorm:"default:false"                                   json:"-"`
}

func (AdminUser) TableName() string { return "admin_users" }

// Backoffice roles. Reviewers edit drafts and upload assets; approvers can
// also publish, hide, reorder and roll back; admins can also manage users.
const (
	AdminRoleAdmin    = "admin"
	AdminRoleApprover = "approver"
	AdminRoleReviewer = "reviewer"
)

// IsValidAdminRole reports whether role is one of the three known roles.
func IsValidAdminRole(role string) bool {
	return role == AdminRoleAdmin || role == AdminRoleApprover || role == AdminRoleReviewer
}

// IsCreatableAdminRole reports whether a new user may be created with role.
// New users start as approver or reviewer; an existing admin can promote them
// later through a role change.
func IsCreatableAdminRole(role string) bool {
	return role == AdminRoleApprover || role == AdminRoleReviewer
}

// CanApprove reports whether role may publish and approve content.
func CanApprove(role string) bool {
	return role == AdminRoleApprover || role == AdminRoleAdmin
}

// IsAdmin reports whether role may manage users.
func IsAdmin(role string) bool { return role == AdminRoleAdmin }

func FindAdminByEmail(db *gorm.DB, email string) (*AdminUser, error) {
	var admin AdminUser
	err := db.Where("email = ? AND is_deleted = false", email).First(&admin).Error
	if err != nil {
		return nil, err
	}
	return &admin, nil
}

func CheckAdminPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
