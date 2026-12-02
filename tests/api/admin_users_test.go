package api_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"arunika_backend/models"
	"arunika_backend/services"
)

const testDefaultPassword = "default-pass-for-tests"

func sessionWithRole(t *testing.T, env *Env, role string) (uuid.UUID, string) {
	t.Helper()
	id, token := adminSession(t, env)
	require.NoError(t, env.DB.Model(&models.AdminUser{}).Where("id = ?", id).Update("role", role).Error)
	return id, token
}

func TestAdminUsers_CreateThenLoginWithDefaultPassword(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)

	res := env.POST("/admin/admins", admin, map[string]string{"email": "Rina@Arunika.id", "role": "reviewer"})
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	data := res.JSON()["data"].(map[string]interface{})
	assert.Equal(t, "rina@arunika.id", data["email"])
	assert.Equal(t, "reviewer", data["role"])

	login := env.POST("/admin/auth/login", "", map[string]string{"email": "rina@arunika.id", "password": testDefaultPassword})
	require.Equal(t, http.StatusOK, login.Code, string(login.Body))
	assert.Equal(t, "reviewer", login.JSON()["role"])

	var hash string
	require.NoError(t, env.DB.Raw("SELECT password_hash FROM admin_users WHERE email = 'rina@arunika.id'").Scan(&hash).Error)
	assert.NotEqual(t, testDefaultPassword, hash)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte(testDefaultPassword)))
}

func TestAdminUsers_CreateRules(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := sessionWithRole(t, env, models.AdminRoleAdmin)
	_, approver := sessionWithRole(t, env, models.AdminRoleApprover)
	_, reviewer := sessionWithRole(t, env, models.AdminRoleReviewer)

	body := map[string]string{"email": "new@arunika.id", "role": "approver"}
	assert.Equal(t, http.StatusForbidden, env.POST("/admin/admins", approver, body).Code)
	assert.Equal(t, http.StatusForbidden, env.POST("/admin/admins", reviewer, body).Code)

	assert.Equal(t, http.StatusCreated, env.POST("/admin/admins", admin, body).Code)
	dup := env.POST("/admin/admins", admin, map[string]string{"email": "NEW@arunika.id", "role": "reviewer"})
	assert.Equal(t, http.StatusConflict, dup.Code)
	assert.Equal(t, "EMAIL_TAKEN", dup.JSON()["code"])

	// New users can't be created as admin, and the email must look like one.
	assert.Equal(t, http.StatusUnprocessableEntity, env.POST("/admin/admins", admin, map[string]string{"email": "x@arunika.id", "role": "admin"}).Code)
	assert.Equal(t, http.StatusUnprocessableEntity, env.POST("/admin/admins", admin, map[string]string{"email": "not-an-email", "role": "reviewer"}).Code)

	var n int64
	env.DB.Model(&models.AdminAuditLog{}).Where("action = 'admin.create'").Count(&n)
	assert.EqualValues(t, 1, n)
}

func TestAdminUsers_RoleMatrixOnPublish(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := sessionWithRole(t, env, models.AdminRoleAdmin)
	_, approver := sessionWithRole(t, env, models.AdminRoleApprover)
	_, reviewer := sessionWithRole(t, env, models.AdminRoleReviewer)
	id := letterID(t, env, reviewer, "C")

	assert.Equal(t, http.StatusForbidden, env.POST("/admin/huruf/letters/"+id+"/hide", reviewer, nil).Code)
	assert.Equal(t, http.StatusNoContent, env.POST("/admin/huruf/letters/"+id+"/hide", approver, nil).Code)
	assert.Equal(t, http.StatusNoContent, env.POST("/admin/huruf/letters/"+id+"/unhide", admin, nil).Code)
}

func TestAdminUsers_RoleChangeAndRemoveAreAdminOnly(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := sessionWithRole(t, env, models.AdminRoleAdmin)
	_, approver := sessionWithRole(t, env, models.AdminRoleApprover)
	targetID, target := sessionWithRole(t, env, models.AdminRoleReviewer)
	path := "/admin/admins/" + targetID.String()

	assert.Equal(t, http.StatusForbidden, env.PATCH(path+"/role", approver, map[string]string{"role": "approver"}).Code)
	assert.Equal(t, http.StatusForbidden, env.DELETE(path, approver).Code)

	res := env.PATCH(path+"/role", admin, map[string]string{"role": "approver"})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))

	assert.Equal(t, http.StatusNoContent, env.DELETE(path, admin).Code)
	assert.Equal(t, http.StatusNotFound, env.DELETE(path, admin).Code)
	// The removed user's valid token no longer passes a role check.
	assert.Equal(t, http.StatusForbidden, env.POST("/admin/huruf/letters/"+uuid.NewString()+"/hide", target, nil).Code)

	var n int64
	env.DB.Model(&models.AdminAuditLog{}).Where("action = 'admin.remove' AND entity_id = ?", targetID.String()).Count(&n)
	assert.EqualValues(t, 1, n)
}

func TestAdminUsers_LastAdminCannotBeRemovedOrDemoted(t *testing.T) {
	env := NewAPIEnv(t)
	adminID, admin := sessionWithRole(t, env, models.AdminRoleAdmin)

	res := env.DELETE("/admin/admins/"+adminID.String(), admin)
	assert.Equal(t, http.StatusConflict, res.Code)
	assert.Equal(t, "LAST_ADMIN", res.JSON()["code"])

	// With a second admin, the first can step down.
	otherID, _ := sessionWithRole(t, env, models.AdminRoleAdmin)
	assert.Equal(t, http.StatusOK, env.PATCH("/admin/admins/"+adminID.String()+"/role", admin, map[string]string{"role": "approver"}).Code)
	_ = otherID
}

func TestAdminUsers_NoDefaultPasswordRefusesCreate(t *testing.T) {
	env := NewAPIEnv(t)
	actor, _ := adminSession(t, env)
	svc := services.NewAdminRoleService(env.DB, services.NewAuditService(env.DB), "")

	_, err := svc.Create(actor, "x@arunika.id", models.AdminRoleReviewer)
	assert.ErrorIs(t, err, services.ErrNoDefaultPassword)

	var n int64
	env.DB.Model(&models.AdminUser{}).Where("email = 'x@arunika.id'").Count(&n)
	assert.EqualValues(t, 0, n)
}
