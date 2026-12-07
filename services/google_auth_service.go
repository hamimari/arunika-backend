package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"arunika_backend/models"
)

// GoogleLoginFlag is the app_feature_flags key that switches Google sign-in
// on. While it is off the Google endpoints answer 403, and account deletion
// does not yet ask for a fresh sign-in (the app that sends one ships with
// the flag).
const GoogleLoginFlag = "google_login"

var (
	ErrFeatureDisabled = errors.New("this feature is not available yet")
	// ErrGoogleAccountInUse: the Google account is linked to another user.
	ErrGoogleAccountInUse = errors.New("this Google account is already linked to another account")
	// ErrGoogleEmailInUse: the Google email belongs to an account that
	// already has a different Google account linked.
	ErrGoogleEmailInUse = errors.New("this email belongs to an account linked to a different Google account")
	// ErrSignupConflict: the Google account or its email got an account
	// while the sign-up form was open. The app retries POST /auth/google.
	ErrSignupConflict  = errors.New("an account for this Google account already exists")
	ErrInvalidPassword = errors.New("invalid credential")
	ErrAccountNotFound = errors.New("account not found")
)

// NeedsPasswordError is returned when the Google email matches an account
// whose email has never been proven (PRD R2.4). The app asks for that
// account's password and calls POST /auth/google/link with the ticket.
type NeedsPasswordError struct {
	LinkTicket  string
	EmailMasked string
}

func (e *NeedsPasswordError) Error() string { return "password required to link this Google account" }

// AuthInputError is a 400 with a message safe to show the client.
type AuthInputError struct{ Msg string }

func (e *AuthInputError) Error() string { return e.Msg }

// ClientMeta is what the request says about the caller, for consent
// evidence and sign-in history.
type ClientMeta struct {
	IP        string
	UserAgent string
}

// AuthSession is a normal arunika session (PRD R8.1). Linked is true when
// this sign-in just attached Google to an existing account, so the app shows
// the one-time "Akun Google kamu sudah terhubung" notice.
type AuthSession struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	UserID       uuid.UUID `json:"user_id"`
	Linked       bool      `json:"linked"`
}

// GooglePrefill seeds the Lengkapi profil form.
type GooglePrefill struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// GoogleSignInResult is either a session or a sign-up ticket.
type GoogleSignInResult struct {
	Session      *AuthSession
	SignupTicket string
	Prefill      GooglePrefill
}

// ChildInput is the first child on the Lengkapi profil form (Sudah lahir).
type ChildInput struct {
	Name        string `json:"name"`
	Gender      string `json:"gender"`
	DateOfBirth string `json:"date_of_birth"`
}

// CompleteSignupInput is the Lengkapi profil submission.
type CompleteSignupInput struct {
	SignupTicket string        `json:"signup_ticket"`
	FullName     string        `json:"full_name"`
	Child        *ChildInput   `json:"child"`
	Consent      *ConsentInput `json:"consent"`
}

type flagChecker interface {
	IsEnabled(key string) (bool, error)
}

type sessionIssuer interface {
	GenerateJwtToken(userID, email string) (string, string, error)
}

// GoogleAuthService implements POST /auth/google, /auth/google/link and
// /auth/complete-signup. See docs/rfc/masuk-dengan-google.md.
type GoogleAuthService struct {
	verifier GoogleTokenVerifier
	store    IdentityStore
	sessions sessionIssuer
	flags    flagChecker
	events   AuthEventRecorder
	mail     AuthMailer
	tickets  ticketSpender
	lockout  loginLockout
	now      func() time.Time
}

// NewGoogleAuthService wires the service. verifier nil means Google sign-in
// is not configured (GOOGLE_WEB_CLIENT_ID unset); flags nil means always on.
func NewGoogleAuthService(verifier GoogleTokenVerifier, store IdentityStore, sessions sessionIssuer,
	flags flagChecker, events AuthEventRecorder, mail AuthMailer, rdb *redis.Client) *GoogleAuthService {
	return &GoogleAuthService{
		verifier: verifier,
		store:    store,
		sessions: sessions,
		flags:    flags,
		events:   events,
		mail:     mail,
		tickets:  ticketSpender{rdb: rdb},
		// Shares the password-login counters on purpose: the link step is
		// another way to guess an account's password.
		lockout: loginLockout{rdb: rdb, scope: "user"},
		now:     time.Now,
	}
}

func ensureFlag(flags flagChecker) error {
	if flags == nil {
		return nil
	}
	on, err := flags.IsEnabled(GoogleLoginFlag)
	if err != nil {
		return fmt.Errorf("read %s flag: %w", GoogleLoginFlag, err)
	}
	if !on {
		return ErrFeatureDisabled
	}
	return nil
}

func record(events AuthEventRecorder, in AuthEventInput) {
	if events != nil {
		events.Record(in)
	}
}

// verifyGoogle checks the token and that Google has verified the email.
func verifyGoogle(ctx context.Context, verifier GoogleTokenVerifier, events AuthEventRecorder,
	idToken string, meta ClientMeta, userID *uuid.UUID) (GoogleClaims, error) {
	if verifier == nil {
		return GoogleClaims{}, ErrGoogleNotConfigured
	}
	reject := func(reason string, err error) (GoogleClaims, error) {
		record(events, AuthEventInput{UserID: userID, Provider: models.IdentityProviderGoogle,
			Result: models.AuthResultRejectedToken, Reason: reason, IP: meta.IP, UserAgent: meta.UserAgent})
		slog.Info("auth google rejected", "event", "auth_google", "result", "rejected", "reason", reason)
		return GoogleClaims{}, err
	}
	if strings.TrimSpace(idToken) == "" {
		return reject("missing_token", ErrGoogleTokenInvalid)
	}
	claims, err := verifier.Verify(ctx, idToken)
	if errors.Is(err, ErrGoogleNotConfigured) {
		return GoogleClaims{}, err
	}
	if err != nil {
		slog.Debug("google token verification failed", "error", err)
		return reject("invalid_token", ErrGoogleTokenInvalid)
	}
	if !claims.EmailVerified || claims.Email == "" {
		return reject("email_unverified", ErrGoogleEmailUnverified)
	}
	return claims, nil
}

func (s *GoogleAuthService) issue(parent *models.Parent, linked bool) (*AuthSession, error) {
	access, refresh, err := s.sessions.GenerateJwtToken(parent.ID.String(), parent.EmailAddress)
	if err != nil {
		return nil, err
	}
	return &AuthSession{AccessToken: access, RefreshToken: refresh, UserID: parent.ID, Linked: linked}, nil
}

func hasProvider(identities []models.UserIdentity, provider string) bool {
	for _, i := range identities {
		if i.Provider == provider {
			return true
		}
	}
	return false
}

// SignIn routes a verified Google account (PRD R2): linked → session;
// verified email match → auto-link + session; unproven email match →
// NeedsPasswordError; otherwise a sign-up ticket for Lengkapi profil.
func (s *GoogleAuthService) SignIn(ctx context.Context, idToken string, meta ClientMeta) (*GoogleSignInResult, error) {
	if err := ensureFlag(s.flags); err != nil {
		return nil, err
	}
	claims, err := verifyGoogle(ctx, s.verifier, s.events, idToken, meta, nil)
	if err != nil {
		return nil, err
	}

	identity, err := s.store.FindIdentity(models.IdentityProviderGoogle, claims.Subject)
	if err != nil {
		return nil, err
	}
	if identity != nil {
		parent, err := s.store.FindParent(identity.UserID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			// Deletion removes identities, so this is an inconsistency, not
			// a normal path. Refuse rather than mint a session for nobody.
			slog.Error("google identity points at a missing account", "user_id", identity.UserID)
			return nil, ErrGoogleTokenInvalid
		}
		return s.signedIn(parent, false, meta, "ok")
	}

	parent, err := s.store.FindParentByEmail(claims.Email)
	if err != nil {
		return nil, err
	}
	if parent != nil {
		identities, err := s.store.ListIdentities(parent.ID)
		if err != nil {
			return nil, err
		}
		if hasProvider(identities, models.IdentityProviderGoogle) {
			slog.Info("auth google email in use", "event", "auth_google", "result", "email_in_use",
				"email", MaskEmail(claims.Email))
			return nil, ErrGoogleEmailInUse
		}
		if parent.EmailVerifiedAt != nil {
			if err := s.store.CreateIdentity(&models.UserIdentity{
				UserID:          parent.ID,
				Provider:        models.IdentityProviderGoogle,
				ProviderSubject: claims.Subject,
				Email:           claims.Email,
				EmailVerified:   true,
				LinkedVia:       models.LinkedViaAutoLink,
			}); err != nil {
				if errors.Is(err, ErrIdentityConflict) {
					return nil, ErrGoogleAccountInUse
				}
				return nil, err
			}
			if s.mail != nil {
				s.mail.LoginMethodAdded(parent.ID, parent.EmailAddress, parent.Name, models.IdentityProviderGoogle, claims.Email)
			}
			return s.signedIn(parent, true, meta, "auto_link")
		}
		ticket, err := signPurposeToken(purposeGoogleLink, purposeClaims{
			UserID:    parent.ID.String(),
			GoogleSub: claims.Subject,
			Email:     claims.Email,
			Name:      claims.Name,
		}, googleTicketTTL)
		if err != nil {
			return nil, err
		}
		slog.Info("auth google needs password", "event", "auth_google", "result", "needs_password", "user_id", parent.ID)
		return nil, &NeedsPasswordError{LinkTicket: ticket, EmailMasked: MaskEmail(parent.EmailAddress)}
	}

	ticket, err := signPurposeToken(purposeGoogleSignup, purposeClaims{
		GoogleSub: claims.Subject,
		Email:     claims.Email,
		Name:      claims.Name,
	}, googleTicketTTL)
	if err != nil {
		return nil, err
	}
	slog.Info("auth google new user", "event", "auth_google", "result", "new", "email", MaskEmail(claims.Email))
	return &GoogleSignInResult{
		SignupTicket: ticket,
		Prefill:      GooglePrefill{Name: claims.Name, Email: claims.Email},
	}, nil
}

func (s *GoogleAuthService) signedIn(parent *models.Parent, linked bool, meta ClientMeta, result string) (*GoogleSignInResult, error) {
	session, err := s.issue(parent, linked)
	if err != nil {
		return nil, err
	}
	record(s.events, AuthEventInput{UserID: &parent.ID, Provider: models.IdentityProviderGoogle,
		Result: models.AuthResultSuccess, Reason: result, IP: meta.IP, UserAgent: meta.UserAgent})
	slog.Info("auth google signed in", "event", "auth_google", "result", result, "user_id", parent.ID)
	return &GoogleSignInResult{Session: session}, nil
}

// childDateLayouts accepts what the existing sign-up sends plus plain dates.
var childDateLayouts = []string{"2006-01-02T15:04:05.000", time.RFC3339, "2006-01-02"}

func (in *ChildInput) toModel(now time.Time) (models.Children, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 100 {
		return models.Children{}, &AuthInputError{Msg: "child.name is required (max 100 characters)"}
	}
	gender := strings.TrimSpace(in.Gender)
	if gender == "" {
		return models.Children{}, &AuthInputError{Msg: "child.gender is required"}
	}
	var dob time.Time
	var err error
	for _, layout := range childDateLayouts {
		if dob, err = time.Parse(layout, strings.TrimSpace(in.DateOfBirth)); err == nil {
			break
		}
	}
	if err != nil {
		return models.Children{}, &AuthInputError{Msg: "child.date_of_birth must be a date (YYYY-MM-DD)"}
	}
	if dob.After(now) {
		return models.Children{}, &AuthInputError{Msg: "child.date_of_birth cannot be in the future"}
	}
	return models.Children{Name: name, Gender: gender, DateOfBirth: dob}, nil
}

// CompleteSignup creates the account for a new Google user (PRD R3.5). The
// input is validated before the ticket is spent, so a typo can be fixed and
// resubmitted; once spent, the ticket cannot be replayed.
func (s *GoogleAuthService) CompleteSignup(ctx context.Context, in CompleteSignupInput, meta ClientMeta) (*AuthSession, error) {
	if err := ensureFlag(s.flags); err != nil {
		return nil, err
	}
	ticket, err := parsePurposeToken(purposeGoogleSignup, in.SignupTicket)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(in.FullName)
	if name == "" || len([]rune(name)) > 100 {
		return nil, &AuthInputError{Msg: "full_name is required (max 100 characters)"}
	}
	if in.Child == nil {
		return nil, &AuthInputError{Msg: "child is required"}
	}
	now := s.now()
	child, err := in.Child.toModel(now)
	if err != nil {
		return nil, err
	}
	if in.Consent == nil {
		return nil, ErrConsentIncomplete
	}
	consents, err := in.Consent.RowsFor(uuid.Nil, models.ConsentChannelGoogleSignup, meta.IP, meta.UserAgent)
	if err != nil {
		return nil, err
	}

	if err := s.tickets.spend(ctx, ticket); err != nil {
		return nil, err
	}

	parent := &models.Parent{
		Name:            name,
		EmailAddress:    ticket.Email,
		EmailVerified:   true,
		EmailVerifiedAt: &now,
		Children:        []models.Children{child},
		Consents:        consents,
		Identities: []models.UserIdentity{{
			Provider:        models.IdentityProviderGoogle,
			ProviderSubject: ticket.GoogleSub,
			Email:           ticket.Email,
			EmailVerified:   true,
			LinkedVia:       models.LinkedViaSignup,
		}},
	}
	if err := s.store.CreateAccount(parent); err != nil {
		if errors.Is(err, ErrIdentityConflict) {
			slog.Info("auth complete signup conflict", "event", "auth_complete_signup", "result", "conflict")
			return nil, ErrSignupConflict
		}
		return nil, err
	}

	session, err := s.issue(parent, false)
	if err != nil {
		return nil, err
	}
	record(s.events, AuthEventInput{UserID: &parent.ID, Provider: models.IdentityProviderGoogle,
		Result: models.AuthResultSuccess, Reason: "signup", IP: meta.IP, UserAgent: meta.UserAgent})
	slog.Info("auth complete signup", "event", "auth_complete_signup", "result", "ok", "user_id", parent.ID)
	return session, nil
}

// LinkWithPassword finishes PRD R2.4: the parent proves they own the account
// the Google email matched by typing its password. The ticket is spent only
// after the password checks out, so a typo does not burn it.
func (s *GoogleAuthService) LinkWithPassword(ctx context.Context, linkTicket, password string, meta ClientMeta) (*AuthSession, error) {
	if err := ensureFlag(s.flags); err != nil {
		return nil, err
	}
	ticket, err := parsePurposeToken(purposeGoogleLink, linkTicket)
	if err != nil {
		return nil, err
	}
	userID, err := uuid.Parse(ticket.UserID)
	if err != nil {
		return nil, ErrTicketInvalid
	}
	parent, err := s.store.FindParent(userID)
	if err != nil {
		return nil, err
	}
	// The account must still be the one the ticket was issued for.
	if parent == nil || !strings.EqualFold(parent.EmailAddress, ticket.Email) {
		return nil, ErrTicketInvalid
	}

	if s.lockout.locked(parent.EmailAddress) {
		record(s.events, AuthEventInput{UserID: &parent.ID, Provider: models.IdentityProviderPassword,
			Result: models.AuthResultLocked, Reason: "google_link", IP: meta.IP, UserAgent: meta.UserAgent})
		return nil, ErrLoginLocked
	}
	if !parent.HasPassword() || !models.CheckPassword(parent.Password, password) {
		s.lockout.fail(parent.EmailAddress)
		record(s.events, AuthEventInput{UserID: &parent.ID, Provider: models.IdentityProviderPassword,
			Result: models.AuthResultWrongPassword, Reason: "google_link", IP: meta.IP, UserAgent: meta.UserAgent})
		return nil, ErrInvalidPassword
	}

	if err := s.tickets.spend(ctx, ticket); err != nil {
		return nil, err
	}
	if err := s.store.LinkWithProof(&models.UserIdentity{
		UserID:          parent.ID,
		Provider:        models.IdentityProviderGoogle,
		ProviderSubject: ticket.GoogleSub,
		Email:           ticket.Email,
		EmailVerified:   true,
		LinkedVia:       models.LinkedViaPasswordConfirm,
	}, s.now()); err != nil {
		if errors.Is(err, ErrIdentityConflict) {
			return nil, ErrGoogleAccountInUse
		}
		return nil, err
	}
	s.lockout.reset(parent.EmailAddress)
	if s.mail != nil {
		s.mail.LoginMethodAdded(parent.ID, parent.EmailAddress, parent.Name, models.IdentityProviderGoogle, ticket.Email)
	}

	session, err := s.issue(parent, true)
	if err != nil {
		return nil, err
	}
	record(s.events, AuthEventInput{UserID: &parent.ID, Provider: models.IdentityProviderGoogle,
		Result: models.AuthResultSuccess, Reason: "password_confirm", IP: meta.IP, UserAgent: meta.UserAgent})
	slog.Info("auth google linked with password", "event", "auth_google", "result", "password_confirm", "user_id", parent.ID)
	return session, nil
}
