package services

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"arunika_backend/models"
)

// Re-auth (PRD R7): five wrong tries lock it for the normal lockout window.
const ReauthMaxFailures = 5

var (
	ErrReauthRequired      = errors.New("a recent sign-in is required for this action")
	ErrLastLoginMethod     = errors.New("the last sign-in method cannot be removed")
	ErrLoginMethodNotFound = errors.New("sign-in method not found")
	ErrGoogleAlreadyLinked = errors.New("a Google account is already linked")
	ErrPasswordEmailInUse  = errors.New("this email is already used for password sign-in by another account")
)

// LoginMethod is one row of Keamanan akun / the backoffice methods table.
// It never carries a secret.
type LoginMethod struct {
	Provider      string     `json:"provider"`
	Email         string     `json:"email"`
	SubjectMasked string     `json:"subject_masked,omitempty"`
	LinkedVia     string     `json:"linked_via"`
	CreatedAt     time.Time  `json:"created_at"`
	LastUsedAt    *time.Time `json:"last_used_at"`
	Removable     bool       `json:"removable"`
}

type auditRecorder interface {
	Record(tx *gorm.DB, adminID uuid.UUID, action, entityType, entityID string, before, after interface{}) error
}

// LoginMethodsService manages a signed-in parent's sign-in methods and the
// re-auth step that guards sensitive actions.
type LoginMethodsService struct {
	verifier GoogleTokenVerifier
	store    IdentityStore
	flags    flagChecker
	events   AuthEventRecorder
	mail     AuthMailer
	audit    auditRecorder
	lockout  loginLockout
}

func NewLoginMethodsService(verifier GoogleTokenVerifier, store IdentityStore, flags flagChecker,
	events AuthEventRecorder, mail AuthMailer, audit auditRecorder, rdb *redis.Client) *LoginMethodsService {
	return &LoginMethodsService{
		verifier: verifier,
		store:    store,
		flags:    flags,
		events:   events,
		mail:     mail,
		audit:    audit,
		lockout:  loginLockout{rdb: rdb, scope: "reauth", max: ReauthMaxFailures},
	}
}

// methods loads the account and its effective methods. An account with a
// password but no password identity row (created by a build older than this
// feature) still lists, and can use, its password.
func (s *LoginMethodsService) methods(userID uuid.UUID, admin bool) (*models.Parent, []LoginMethod, []models.UserIdentity, error) {
	parent, err := s.store.FindParent(userID)
	if err != nil {
		return nil, nil, nil, err
	}
	if parent == nil {
		return nil, nil, nil, ErrAccountNotFound
	}
	identities, err := s.store.ListIdentities(userID)
	if err != nil {
		return nil, nil, nil, err
	}

	var out []LoginMethod
	var google *LoginMethod
	hasPasswordRow := false
	for _, i := range identities {
		m := LoginMethod{Provider: i.Provider, Email: i.Email, LinkedVia: i.LinkedVia,
			CreatedAt: i.CreatedAt, LastUsedAt: i.LastUsedAt}
		switch i.Provider {
		case models.IdentityProviderPassword:
			hasPasswordRow = true
			out = append(out, m)
		case models.IdentityProviderGoogle:
			if admin {
				m.SubjectMasked = MaskSubject(i.ProviderSubject)
			}
			google = &m
		}
	}
	if !hasPasswordRow && parent.HasPassword() {
		out = append(out, LoginMethod{Provider: models.IdentityProviderPassword, Email: parent.EmailAddress,
			LinkedVia: models.LinkedViaMigration, CreatedAt: parent.CreatedAt})
	}
	if google != nil {
		out = append(out, *google)
	}
	for i := range out {
		out[i].Removable = len(out) > 1
	}
	return parent, out, identities, nil
}

func hasMethod(methods []LoginMethod, provider string) bool {
	for _, m := range methods {
		if m.Provider == provider {
			return true
		}
	}
	return false
}

// List returns the parent's sign-in methods, password first.
func (s *LoginMethodsService) List(userID uuid.UUID) ([]LoginMethod, error) {
	_, methods, _, err := s.methods(userID, false)
	return methods, err
}

// AdminList is List with the Google account id masked in (PRD B2).
func (s *LoginMethodsService) AdminList(userID uuid.UUID) ([]LoginMethod, error) {
	_, methods, _, err := s.methods(userID, true)
	return methods, err
}

// LinkGoogle attaches a Google account from Keamanan akun (PRD R6.2).
func (s *LoginMethodsService) LinkGoogle(ctx context.Context, userID uuid.UUID, idToken string, meta ClientMeta) error {
	if err := ensureFlag(s.flags); err != nil {
		return err
	}
	claims, err := verifyGoogle(ctx, s.verifier, s.events, idToken, meta, &userID)
	if err != nil {
		return err
	}
	parent, methods, _, err := s.methods(userID, false)
	if err != nil {
		return err
	}
	existing, err := s.store.FindIdentity(models.IdentityProviderGoogle, claims.Subject)
	if err != nil {
		return err
	}
	if existing != nil {
		if existing.UserID == userID {
			return nil // already linked to this account: nothing to do
		}
		return ErrGoogleAccountInUse
	}
	if hasMethod(methods, models.IdentityProviderGoogle) {
		return ErrGoogleAlreadyLinked
	}
	if err := s.store.CreateIdentity(&models.UserIdentity{
		UserID:          userID,
		Provider:        models.IdentityProviderGoogle,
		ProviderSubject: claims.Subject,
		Email:           claims.Email,
		EmailVerified:   true,
		LinkedVia:       models.LinkedViaSettings,
	}); err != nil {
		if errors.Is(err, ErrIdentityConflict) {
			return ErrGoogleAccountInUse
		}
		return err
	}
	if s.mail != nil {
		s.mail.LoginMethodAdded(userID, parent.EmailAddress, parent.Name, models.IdentityProviderGoogle, claims.Email)
	}
	slog.Info("login method linked", "event", "login_method_link", "provider", "google", "user_id", userID)
	return nil
}

func validProvider(provider string) bool {
	return provider == models.IdentityProviderPassword || provider == models.IdentityProviderGoogle
}

// Unlink removes a sign-in method after a fresh re-auth (PRD R6.4, R7.1).
func (s *LoginMethodsService) Unlink(userID uuid.UUID, provider, reauthToken string) error {
	if err := s.VerifyReauth(reauthToken, userID); err != nil {
		return err
	}
	return s.unlink(userID, provider, nil)
}

func (s *LoginMethodsService) unlink(userID uuid.UUID, provider string, inTx func(tx *gorm.DB) error) error {
	if !validProvider(provider) {
		return ErrLoginMethodNotFound
	}
	parent, methods, _, err := s.methods(userID, false)
	if err != nil {
		return err
	}
	if !hasMethod(methods, provider) {
		return ErrLoginMethodNotFound
	}
	if len(methods) <= 1 {
		return ErrLastLoginMethod
	}
	if err := s.store.DeleteIdentity(userID, provider, inTx); err != nil {
		return err
	}
	if s.mail != nil {
		s.mail.LoginMethodRemoved(userID, parent.EmailAddress, parent.Name, provider)
	}
	slog.Info("login method removed", "event", "login_method_unlink", "provider", provider, "user_id", userID)
	return nil
}

// AdminUnlinkGoogle is the backoffice "Lepas tautan" (PRD B3): it needs a
// written reason, is audited in the same transaction, and emails the user.
func (s *LoginMethodsService) AdminUnlinkGoogle(adminID, userID uuid.UUID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return &AuthInputError{Msg: "reason is required"}
	}
	if len([]rune(reason)) > 500 {
		return &AuthInputError{Msg: "reason is too long (max 500 characters)"}
	}
	var before map[string]string
	if _, methods, _, err := s.methods(userID, true); err == nil {
		for _, m := range methods {
			if m.Provider == models.IdentityProviderGoogle {
				before = map[string]string{"provider": m.Provider, "email": m.Email, "subject": m.SubjectMasked}
			}
		}
	}
	return s.unlink(userID, models.IdentityProviderGoogle, func(tx *gorm.DB) error {
		if s.audit == nil {
			return nil
		}
		return s.audit.Record(tx, adminID, "login_method.unlink", "user", userID.String(),
			before, map[string]string{"reason": reason})
	})
}

// SetPassword sets a password (PRD R6.3 "Buat password", or "Ubah"). Changing
// an existing password needs a fresh re-auth; creating the first one does
// not, since a Google-only parent has nothing to re-auth with but Google.
func (s *LoginMethodsService) SetPassword(userID uuid.UUID, newPassword, reauthToken string) error {
	if len(newPassword) < 8 {
		return &AuthInputError{Msg: "password must be at least 8 characters"}
	}
	if len(newPassword) > 72 {
		return &AuthInputError{Msg: "password must be at most 72 characters"}
	}
	parent, methods, _, err := s.methods(userID, false)
	if err != nil {
		return err
	}
	hadPassword := hasMethod(methods, models.IdentityProviderPassword)
	if hadPassword {
		if err := s.VerifyReauth(reauthToken, userID); err != nil {
			return err
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	linkedVia := models.LinkedViaSettings
	if err := s.store.SetPassword(userID, string(hash), &models.UserIdentity{
		UserID:          userID,
		Provider:        models.IdentityProviderPassword,
		ProviderSubject: strings.ToLower(strings.TrimSpace(parent.EmailAddress)),
		Email:           parent.EmailAddress,
		EmailVerified:   parent.EmailVerified,
		LinkedVia:       linkedVia,
	}); err != nil {
		if errors.Is(err, ErrIdentityConflict) {
			return ErrPasswordEmailInUse
		}
		return err
	}
	if !hadPassword && s.mail != nil {
		s.mail.LoginMethodAdded(userID, parent.EmailAddress, parent.Name, models.IdentityProviderPassword, parent.EmailAddress)
	}
	return nil
}

// Reauth confirms the signed-in parent is present, by password or by signing
// in with the same Google account again (PRD R7.2), and returns a token that
// authorises sensitive actions for five minutes.
func (s *LoginMethodsService) Reauth(ctx context.Context, userID uuid.UUID, password, idToken string, meta ClientMeta) (string, error) {
	if password == "" && idToken == "" {
		return "", &AuthInputError{Msg: "password or id_token is required"}
	}
	key := userID.String()
	if s.lockout.locked(key) {
		return "", ErrLoginLocked
	}
	parent, _, identities, err := s.methods(userID, false)
	if err != nil {
		return "", err
	}

	provider := models.IdentityProviderPassword
	ok := false
	if idToken != "" {
		provider = models.IdentityProviderGoogle
		claims, err := verifyGoogle(ctx, s.verifier, s.events, idToken, meta, &userID)
		if errors.Is(err, ErrGoogleNotConfigured) {
			return "", err
		}
		if err == nil {
			for _, i := range identities {
				if i.Provider == models.IdentityProviderGoogle && i.ProviderSubject == claims.Subject {
					ok = true
				}
			}
		}
	} else {
		ok = parent.HasPassword() && models.CheckPassword(parent.Password, password)
	}

	if !ok {
		s.lockout.fail(key)
		result := models.AuthResultWrongPassword
		if provider == models.IdentityProviderGoogle {
			result = models.AuthResultRejectedToken
		}
		record(s.events, AuthEventInput{UserID: &userID, Provider: provider, Result: result,
			Reason: "reauth", IP: meta.IP, UserAgent: meta.UserAgent})
		return "", ErrInvalidPassword
	}
	s.lockout.reset(key)
	token, err := signPurposeToken(purposeReauth, purposeClaims{UserID: key}, reauthTTL)
	if err != nil {
		return "", err
	}
	record(s.events, AuthEventInput{UserID: &userID, Provider: provider, Result: models.AuthResultSuccess,
		Reason: "reauth", IP: meta.IP, UserAgent: meta.UserAgent})
	return token, nil
}

// VerifyReauth checks a re-auth token belongs to userID and is unexpired.
func (s *LoginMethodsService) VerifyReauth(token string, userID uuid.UUID) error {
	c, err := parsePurposeToken(purposeReauth, strings.TrimSpace(token))
	if err != nil || c.UserID != userID.String() {
		return ErrReauthRequired
	}
	return nil
}

// RequireReauthForDeletion guards DELETE /user/me. Re-auth is enforced only
// while google_login is on, because the app build that sends the token ships
// with that flag; until then the existing delete flow keeps working.
func (s *LoginMethodsService) RequireReauthForDeletion(token string, userID uuid.UUID) error {
	if err := ensureFlag(s.flags); err != nil {
		if errors.Is(err, ErrFeatureDisabled) {
			return nil
		}
		return err
	}
	return s.VerifyReauth(token, userID)
}
