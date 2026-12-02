package services

import (
	"errors"
	"strings"

	"arunika_backend/models"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

var (
	ErrAdminNotFound = errors.New("admin not found")
	ErrInvalidRole   = errors.New("invalid role")
	// ErrLastAdmin stops a role change or removal that would leave nobody able
	// to manage users.
	ErrLastAdmin = errors.New("at least one admin is required")
	// ErrAdminEmailTaken is returned when the email already belongs to a user,
	// including a removed one (the email column is unique).
	ErrAdminEmailTaken = errors.New("email already used")
	// ErrNoDefaultPassword is returned when ADMIN_DEFAULT_PASSWORD is not set.
	ErrNoDefaultPassword = errors.New("ADMIN_DEFAULT_PASSWORD is not set")
	ErrInvalidEmail      = errors.New("invalid email")
)

// AdminRoleService lists backoffice users and manages their accounts and roles.
type AdminRoleService struct {
	db              *gorm.DB
	audit           *AuditService
	defaultPassword string
}

// NewAdminRoleService builds the service. defaultPassword is the initial
// password given to users created by an admin (ADMIN_DEFAULT_PASSWORD); when
// empty, Create refuses to run.
func NewAdminRoleService(db *gorm.DB, audit *AuditService, defaultPassword string) *AdminRoleService {
	return &AdminRoleService{db: db, audit: audit, defaultPassword: defaultPassword}
}

type AdminView struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
	Role  string    `json:"role"`
}

func (s *AdminRoleService) List() ([]AdminView, error) {
	var out []AdminView
	err := s.db.Model(&models.AdminUser{}).
		Where("is_deleted = false").Order("email ASC").
		Select("id, email, role").Scan(&out).Error
	return out, err
}

// Create adds a user with the default password, by actorID.
func (s *AdminRoleService) Create(actorID uuid.UUID, email, role string) (*AdminView, error) {
	if s.defaultPassword == "" {
		return nil, ErrNoDefaultPassword
	}
	if !models.IsCreatableAdminRole(role) {
		return nil, ErrInvalidRole
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if !strings.Contains(email, "@") || strings.ContainsAny(email, " \t") {
		return nil, ErrInvalidEmail
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(s.defaultPassword), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	var out *AdminView
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&models.AdminUser{}).Where("lower(email) = ?", email).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrAdminEmailTaken
		}
		admin := models.AdminUser{Email: email, PasswordHash: string(hash), Role: role}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		if err := s.audit.Record(tx, actorID, AuditAdminCreate, "admin", admin.ID.String(),
			nil, map[string]string{"email": email, "role": role}); err != nil {
			return err
		}
		out = &AdminView{ID: admin.ID, Email: admin.Email, Role: role}
		return nil
	})
	return out, err
}

// lockAdmins locks every live admin row and returns their ids, so two
// concurrent demotions or removals can't both pass the last-admin check.
func lockAdmins(tx *gorm.DB) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := tx.Raw(`SELECT id FROM admin_users
		WHERE role = 'admin' AND is_deleted = false FOR UPDATE`).Scan(&ids).Error
	return ids, err
}

func findLive(tx *gorm.DB, id uuid.UUID) (*models.AdminUser, error) {
	var admin models.AdminUser
	if err := tx.Where("id = ? AND is_deleted = false", id).First(&admin).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdminNotFound
		}
		return nil, err
	}
	return &admin, nil
}

// SetRole changes targetID's role, by actorID.
func (s *AdminRoleService) SetRole(actorID, targetID uuid.UUID, role string) (*AdminView, error) {
	if !models.IsValidAdminRole(role) {
		return nil, ErrInvalidRole
	}
	var out *AdminView
	err := s.db.Transaction(func(tx *gorm.DB) error {
		admins, err := lockAdmins(tx)
		if err != nil {
			return err
		}
		admin, err := findLive(tx, targetID)
		if err != nil {
			return err
		}
		if admin.Role == role {
			out = &AdminView{ID: admin.ID, Email: admin.Email, Role: role}
			return nil
		}
		if admin.Role == models.AdminRoleAdmin && len(admins) <= 1 {
			return ErrLastAdmin
		}
		before := admin.Role
		if err := tx.Model(admin).Update("role", role).Error; err != nil {
			return err
		}
		if err := s.audit.Record(tx, actorID, AuditRoleChange, "admin", admin.ID.String(),
			map[string]string{"role": before}, map[string]string{"role": role}); err != nil {
			return err
		}
		out = &AdminView{ID: admin.ID, Email: admin.Email, Role: role}
		return nil
	})
	return out, err
}

// Remove soft-deletes targetID and revokes their refresh tokens, by actorID.
func (s *AdminRoleService) Remove(actorID, targetID uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		admins, err := lockAdmins(tx)
		if err != nil {
			return err
		}
		admin, err := findLive(tx, targetID)
		if err != nil {
			return err
		}
		if admin.Role == models.AdminRoleAdmin && len(admins) <= 1 {
			return ErrLastAdmin
		}
		if err := tx.Model(admin).Update("is_deleted", true).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.RefreshToken{}).Where("user_id = ?", admin.ID.String()).Update("is_deleted", true).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, actorID, AuditAdminRemove, "admin", admin.ID.String(),
			map[string]string{"email": admin.Email, "role": admin.Role}, nil)
	})
}
