package services

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
)

var ctx = context.Background()

// ─── POST /auth/google ───────────────────────────────────────────────────────

func TestGoogleSignIn_ReturningUser_GetsSession(t *testing.T) {
	f := newAuthFixture(t)
	parent := f.store.addParent(&models.Parent{EmailAddress: "rahma@gmail.com"})
	f.store.addIdentity(models.UserIdentity{UserID: parent.ID, Provider: "google", ProviderSubject: "sub-1"})
	f.googleUser("tok", "sub-1", "rahma@gmail.com")

	res, err := f.svc.SignIn(ctx, "tok", testMeta)

	require.NoError(t, err)
	require.NotNil(t, res.Session)
	assert.Equal(t, parent.ID, res.Session.UserID)
	assert.False(t, res.Session.Linked)
	assert.Equal(t, []string{"google:success"}, f.events.results())
	assert.Empty(t, f.mail.sent)
}

// The Google account, not the email, identifies the user (PRD R2.1).
func TestGoogleSignIn_IdentifiedBySubjectNotEmail(t *testing.T) {
	f := newAuthFixture(t)
	parent := f.store.addParent(&models.Parent{EmailAddress: "old@gmail.com"})
	f.store.addIdentity(models.UserIdentity{UserID: parent.ID, Provider: "google", ProviderSubject: "sub-1"})
	f.googleUser("tok", "sub-1", "renamed@gmail.com")

	res, err := f.svc.SignIn(ctx, "tok", testMeta)

	require.NoError(t, err)
	assert.Equal(t, parent.ID, res.Session.UserID)
}

func TestGoogleSignIn_VerifiedEmailMatch_AutoLinks(t *testing.T) {
	f := newAuthFixture(t)
	verifiedAt := time.Now().Add(-24 * time.Hour)
	parent := f.store.addParent(&models.Parent{EmailAddress: "Bunda.Rahma@gmail.com",
		EmailVerified: true, EmailVerifiedAt: &verifiedAt, Password: "hash"})
	f.googleUser("tok", "sub-2", "bunda.rahma@gmail.com")

	res, err := f.svc.SignIn(ctx, "tok", testMeta)

	require.NoError(t, err)
	require.NotNil(t, res.Session)
	assert.Equal(t, parent.ID, res.Session.UserID)
	assert.True(t, res.Session.Linked, "the app shows the one-time linked notice")
	ids, _ := f.store.ListIdentities(parent.ID)
	require.Len(t, ids, 1)
	assert.Equal(t, models.LinkedViaAutoLink, ids[0].LinkedVia)
	assert.Equal(t, "sub-2", ids[0].ProviderSubject)
	assert.Equal(t, []sentMail{{"added", "Bunda.Rahma@gmail.com", "google"}}, f.mail.sent)
}

// V55 marked every pre-existing account verified without proof. Such an
// account must not capture a Google sign-in for its address.
func TestGoogleSignIn_GrandfatheredAccount_NeedsPassword(t *testing.T) {
	f := newAuthFixture(t)
	parent := f.store.addParent(&models.Parent{EmailAddress: "rahma@gmail.com", EmailVerified: true, Password: "hash"})
	f.googleUser("tok", "sub-3", "rahma@gmail.com")

	res, err := f.svc.SignIn(ctx, "tok", testMeta)

	assert.Nil(t, res)
	var np *NeedsPasswordError
	require.True(t, errors.As(err, &np), "got %v", err)
	assert.NotEmpty(t, np.LinkTicket)
	assert.Equal(t, "r•••@gmail.com", np.EmailMasked)
	ids, _ := f.store.ListIdentities(parent.ID)
	assert.Empty(t, ids, "nothing is linked before the password is confirmed")
}

func TestGoogleSignIn_EmailBelongsToAccountWithOtherGoogle(t *testing.T) {
	f := newAuthFixture(t)
	verifiedAt := time.Now()
	parent := f.store.addParent(&models.Parent{EmailAddress: "rahma@gmail.com", EmailVerifiedAt: &verifiedAt})
	f.store.addIdentity(models.UserIdentity{UserID: parent.ID, Provider: "google", ProviderSubject: "sub-other"})
	f.googleUser("tok", "sub-4", "rahma@gmail.com")

	_, err := f.svc.SignIn(ctx, "tok", testMeta)

	assert.ErrorIs(t, err, ErrGoogleEmailInUse)
}

func TestGoogleSignIn_NewUser_GetsTicketAndWritesNothing(t *testing.T) {
	f := newAuthFixture(t)
	f.googleUser("tok", "sub-5", "baru@gmail.com")

	res, err := f.svc.SignIn(ctx, "tok", testMeta)

	require.NoError(t, err)
	assert.Nil(t, res.Session)
	assert.NotEmpty(t, res.SignupTicket)
	assert.Equal(t, GooglePrefill{Name: "Rahma Putri", Email: "baru@gmail.com"}, res.Prefill)
	assert.Empty(t, f.store.parents)
	assert.Empty(t, f.store.identities)
}

func TestGoogleSignIn_Rejections(t *testing.T) {
	f := newAuthFixture(t)
	f.google["unverified"] = GoogleClaims{Subject: "s", Email: "x@gmail.com", EmailVerified: false}

	_, err := f.svc.SignIn(ctx, "bogus", testMeta)
	assert.ErrorIs(t, err, ErrGoogleTokenInvalid)
	_, err = f.svc.SignIn(ctx, "", testMeta)
	assert.ErrorIs(t, err, ErrGoogleTokenInvalid)
	_, err = f.svc.SignIn(ctx, "unverified", testMeta)
	assert.ErrorIs(t, err, ErrGoogleEmailUnverified)

	assert.Equal(t, []string{"google:rejected_token", "google:rejected_token", "google:rejected_token"},
		f.events.results())
}

func TestGoogleSignIn_NotConfigured(t *testing.T) {
	f := newAuthFixture(t)
	svc := NewGoogleAuthService(nil, f.store, fakeSessions{}, f.flags, f.events, f.mail, f.rdb)

	_, err := svc.SignIn(ctx, "tok", testMeta)

	assert.ErrorIs(t, err, ErrGoogleNotConfigured)
}

func TestGoogleSignIn_FlagOff(t *testing.T) {
	f := newAuthFixture(t)
	f.flags.on = false
	f.googleUser("tok", "sub", "a@gmail.com")

	_, err := f.svc.SignIn(ctx, "tok", testMeta)
	assert.ErrorIs(t, err, ErrFeatureDisabled)
	_, err = f.svc.CompleteSignup(ctx, CompleteSignupInput{}, testMeta)
	assert.ErrorIs(t, err, ErrFeatureDisabled)
	_, err = f.svc.LinkWithPassword(ctx, "t", "p", testMeta)
	assert.ErrorIs(t, err, ErrFeatureDisabled)
}

// ─── POST /auth/complete-signup ──────────────────────────────────────────────

func newUserTicket(t *testing.T, f *authFixture, sub, email string) string {
	t.Helper()
	f.googleUser("tok-"+sub, sub, email)
	res, err := f.svc.SignIn(ctx, "tok-"+sub, testMeta)
	require.NoError(t, err)
	require.NotEmpty(t, res.SignupTicket)
	return res.SignupTicket
}

func completeInput(ticket string) CompleteSignupInput {
	return CompleteSignupInput{
		SignupTicket: ticket,
		FullName:     "  Rahma Putri  ",
		Child:        &ChildInput{Name: "Hamiz", Gender: "M", DateOfBirth: "2022-05-01"},
		Consent:      currentConsentInput(),
	}
}

func TestCompleteSignup_CreatesAccountInOneStep(t *testing.T) {
	f := newAuthFixture(t)
	ticket := newUserTicket(t, f, "sub-new", "rahma.putri@gmail.com")

	session, err := f.svc.CompleteSignup(ctx, completeInput(ticket), testMeta)

	require.NoError(t, err)
	require.Len(t, f.store.created, 1)
	p := f.store.created[0]
	assert.Equal(t, p.ID, session.UserID)
	assert.Equal(t, "Rahma Putri", p.Name)
	assert.Equal(t, "rahma.putri@gmail.com", p.EmailAddress)
	assert.True(t, p.EmailVerified)
	assert.NotNil(t, p.EmailVerifiedAt, "Google verified the address, so it may auto-link later")
	assert.False(t, p.HasPassword())
	assert.Empty(t, p.PhoneNumber)
	assert.Empty(t, p.Address)

	require.Len(t, p.Children, 1)
	assert.Equal(t, "Hamiz", p.Children[0].Name)
	assert.Equal(t, "2022-05-01", p.Children[0].DateOfBirth.Format("2006-01-02"))

	require.Len(t, p.Consents, 3)
	for _, c := range p.Consents {
		assert.Equal(t, models.ConsentChannelGoogleSignup, c.Channel)
		assert.Equal(t, "1.2.3.4", c.IPAddress)
	}

	require.Len(t, p.Identities, 1)
	assert.Equal(t, models.IdentityProviderGoogle, p.Identities[0].Provider)
	assert.Equal(t, "sub-new", p.Identities[0].ProviderSubject)
	assert.Equal(t, models.LinkedViaSignup, p.Identities[0].LinkedVia)
}

func TestCompleteSignup_TicketIsSingleUse_ConcurrentCalls(t *testing.T) {
	f := newAuthFixture(t)
	ticket := newUserTicket(t, f, "sub-race", "race@gmail.com")

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = f.svc.CompleteSignup(ctx, completeInput(ticket), testMeta)
		}(i)
	}
	wg.Wait()

	succeeded, spent := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrTicketSpent):
			spent++
		}
	}
	assert.Equal(t, 1, succeeded)
	assert.Equal(t, 1, spent)
	assert.Len(t, f.store.created, 1)
}

// Bad input is rejected before the ticket is spent, so the parent can fix
// the form and submit again.
func TestCompleteSignup_InvalidInput_KeepsTicket(t *testing.T) {
	f := newAuthFixture(t)
	ticket := newUserTicket(t, f, "sub-v", "v@gmail.com")

	cases := map[string]func(in *CompleteSignupInput){
		"no name":         func(in *CompleteSignupInput) { in.FullName = " " },
		"no child":        func(in *CompleteSignupInput) { in.Child = nil },
		"child no name":   func(in *CompleteSignupInput) { in.Child.Name = "" },
		"bad birth date":  func(in *CompleteSignupInput) { in.Child.DateOfBirth = "kemarin" },
		"future birth":    func(in *CompleteSignupInput) { in.Child.DateOfBirth = time.Now().AddDate(1, 0, 0).Format("2006-01-02") },
		"no consent":      func(in *CompleteSignupInput) { in.Consent = nil },
		"partial consent": func(in *CompleteSignupInput) { in.Consent.ParentalVersion = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := completeInput(ticket)
			mutate(&in)
			_, err := f.svc.CompleteSignup(ctx, in, testMeta)
			var invalid *AuthInputError
			assert.True(t, errors.As(err, &invalid) || errors.Is(err, ErrConsentIncomplete), "got %v", err)
		})
	}

	_, err := f.svc.CompleteSignup(ctx, completeInput(ticket), testMeta)
	assert.NoError(t, err, "the ticket survives rejected submissions")
}

func TestCompleteSignup_AccountAppearedMeanwhile(t *testing.T) {
	f := newAuthFixture(t)
	ticket := newUserTicket(t, f, "sub-c", "c@gmail.com")
	f.store.failCreate = ErrIdentityConflict

	_, err := f.svc.CompleteSignup(ctx, completeInput(ticket), testMeta)

	assert.ErrorIs(t, err, ErrSignupConflict)
}

func TestCompleteSignup_RejectsOtherTickets(t *testing.T) {
	f := newAuthFixture(t)
	link, err := signPurposeToken(purposeGoogleLink, purposeClaims{GoogleSub: "s"}, time.Minute)
	require.NoError(t, err)

	_, err = f.svc.CompleteSignup(ctx, completeInput(link), testMeta)
	assert.ErrorIs(t, err, ErrTicketInvalid)
	_, err = f.svc.CompleteSignup(ctx, completeInput("garbage"), testMeta)
	assert.ErrorIs(t, err, ErrTicketInvalid)
}

// ─── POST /auth/google/link ──────────────────────────────────────────────────

func linkTicketFor(t *testing.T, f *authFixture, email string) (string, *models.Parent) {
	t.Helper()
	parent := f.store.addParent(&models.Parent{Name: "Bunda", EmailAddress: email,
		EmailVerified: true, Password: hashPassword(t, "rahasia123")})
	f.googleUser("tok-link", "sub-link", email)
	_, err := f.svc.SignIn(ctx, "tok-link", testMeta)
	var np *NeedsPasswordError
	require.True(t, errors.As(err, &np), "got %v", err)
	return np.LinkTicket, parent
}

func TestLinkWithPassword_CorrectPassword_Links(t *testing.T) {
	f := newAuthFixture(t)
	ticket, parent := linkTicketFor(t, f, "lama@gmail.com")

	session, err := f.svc.LinkWithPassword(ctx, ticket, "rahasia123", testMeta)

	require.NoError(t, err)
	assert.Equal(t, parent.ID, session.UserID)
	assert.True(t, session.Linked)
	ids, _ := f.store.ListIdentities(parent.ID)
	require.Len(t, ids, 1)
	assert.Equal(t, models.LinkedViaPasswordConfirm, ids[0].LinkedVia)
	stored, _ := f.store.FindParent(parent.ID)
	assert.NotNil(t, stored.EmailVerifiedAt, "password + Google-verified email now prove the address")
	assert.Len(t, f.mail.sent, 1)

	// Next time the same Google account signs straight in.
	res, err := f.svc.SignIn(ctx, "tok-link", testMeta)
	require.NoError(t, err)
	assert.Equal(t, parent.ID, res.Session.UserID)
	assert.False(t, res.Session.Linked)
}

func TestLinkWithPassword_WrongPassword_KeepsTicket(t *testing.T) {
	f := newAuthFixture(t)
	ticket, parent := linkTicketFor(t, f, "lama@gmail.com")

	_, err := f.svc.LinkWithPassword(ctx, ticket, "salah", testMeta)
	assert.ErrorIs(t, err, ErrInvalidPassword)
	ids, _ := f.store.ListIdentities(parent.ID)
	assert.Empty(t, ids)
	assert.Contains(t, f.events.results(), "password:wrong_password")

	_, err = f.svc.LinkWithPassword(ctx, ticket, "rahasia123", testMeta)
	assert.NoError(t, err, "a typo does not burn the ticket")

	_, err = f.svc.LinkWithPassword(ctx, ticket, "rahasia123", testMeta)
	assert.ErrorIs(t, err, ErrTicketSpent)
}

func TestLinkWithPassword_LockedAfterRepeatedFailures(t *testing.T) {
	f := newAuthFixture(t)
	ticket, _ := linkTicketFor(t, f, "lama@gmail.com")

	for i := 0; i < LoginMaxFailures; i++ {
		_, _ = f.svc.LinkWithPassword(ctx, ticket, "salah", testMeta)
	}
	_, err := f.svc.LinkWithPassword(ctx, ticket, "rahasia123", testMeta)

	assert.ErrorIs(t, err, ErrLoginLocked)
}

func TestLinkWithPassword_AccountEmailChanged_TicketInvalid(t *testing.T) {
	f := newAuthFixture(t)
	ticket, parent := linkTicketFor(t, f, "lama@gmail.com")
	f.store.parents[parent.ID].EmailAddress = "baru@gmail.com"

	_, err := f.svc.LinkWithPassword(ctx, ticket, "rahasia123", testMeta)

	assert.ErrorIs(t, err, ErrTicketInvalid)
}

func TestLinkWithPassword_UnknownAccount(t *testing.T) {
	f := newAuthFixture(t)
	ticket, err := signPurposeToken(purposeGoogleLink, purposeClaims{UserID: uuid.NewString(), Email: "x@y.z"}, time.Minute)
	require.NoError(t, err)

	_, err = f.svc.LinkWithPassword(ctx, ticket, "pw", testMeta)

	assert.ErrorIs(t, err, ErrTicketInvalid)
}
