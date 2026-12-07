package services

import (
	"errors"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrAdminNotFound = errors.New("admin not found")
	ErrInvalidRole   = errors.New("invalid role")
	// ErrLastPublisher stops a role change that would leave nobody able to
	// publish or manage roles.
	ErrLastPublisher = errors.New("at least one publisher is required")
)

// AdminRoleService lists admins and changes their content role.
type AdminRoleService struct {
	db    *gorm.DB
	audit *AuditService
}

func NewAdminRoleService(db *gorm.DB, audit *AuditService) *AdminRoleService {
	return &AdminRoleService{db: db, audit: audit}
}

type AdminView struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
	Role  string    `json:"role"`
	// FeatureRoles are the per-feature grants (V79), never null.
	FeatureRoles []string `json:"feature_roles" gorm:"-"`
}

// withFeatureRoles fills FeatureRoles for the given admins.
func withFeatureRoles(tx *gorm.DB, admins []AdminView) error {
	if len(admins) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(admins))
	for i := range admins {
		ids[i] = admins[i].ID
		admins[i].FeatureRoles = []string{}
	}
	var grants []models.AdminFeatureRole
	if err := tx.Where("admin_id IN ?", ids).Order("role").Find(&grants).Error; err != nil {
		return err
	}
	for _, g := range grants {
		for i := range admins {
			if admins[i].ID == g.AdminID {
				admins[i].FeatureRoles = append(admins[i].FeatureRoles, g.Role)
			}
		}
	}
	return nil
}

func (s *AdminRoleService) List() ([]AdminView, error) {
	var out []AdminView
	err := s.db.Model(&models.AdminUser{}).
		Where("is_deleted = false").Order("email ASC").
		Select("id, email, role").Scan(&out).Error
	if err != nil {
		return nil, err
	}
	return out, withFeatureRoles(s.db, out)
}

// SetRole changes targetID's role, by actorID.
func (s *AdminRoleService) SetRole(actorID, targetID uuid.UUID, role string) (*AdminView, error) {
	if role != models.AdminRoleEditor && role != models.AdminRolePublisher {
		return nil, ErrInvalidRole
	}
	var out *AdminView
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// Lock every publisher row so two concurrent demotions can't both
		// pass the last-publisher check.
		var publishers []uuid.UUID
		if err := tx.Raw(`SELECT id FROM admin_users
			WHERE role = 'publisher' AND is_deleted = false FOR UPDATE`).
			Scan(&publishers).Error; err != nil {
			return err
		}
		var admin models.AdminUser
		if err := tx.Where("id = ? AND is_deleted = false", targetID).First(&admin).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdminNotFound
			}
			return err
		}
		if admin.Role == role {
			out = &AdminView{ID: admin.ID, Email: admin.Email, Role: role}
			return nil
		}
		if admin.Role == models.AdminRolePublisher && len(publishers) <= 1 {
			return ErrLastPublisher
		}
		before := admin.Role
		if err := tx.Model(&admin).Update("role", role).Error; err != nil {
			return err
		}
		if err := s.audit.Record(tx, actorID, AuditRoleChange, "admin", admin.ID.String(),
			map[string]string{"role": before}, map[string]string{"role": role}); err != nil {
			return err
		}
		out = &AdminView{ID: admin.ID, Email: admin.Email, Role: role}
		return nil
	})
	if err != nil {
		return nil, err
	}
	one := []AdminView{*out}
	if err := withFeatureRoles(s.db, one); err != nil {
		return nil, err
	}
	return &one[0], nil
}
