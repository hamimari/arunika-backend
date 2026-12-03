package services

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"arunika_backend/models"
)

// fakeIdentityStore is an in-memory IdentityStore. The real one is covered
// against PostgreSQL in tests/db.
type fakeIdentityStore struct {
	mu         sync.Mutex
	parents    map[uuid.UUID]*models.Parent
	identities []models.UserIdentity
	created    []*models.Parent
	failCreate error
}

func newFakeStore() *fakeIdentityStore {
	return &fakeIdentityStore{parents: map[uuid.UUID]*models.Parent{}}
}

func (f *fakeIdentityStore) addParent(p *models.Parent) *models.Parent {
	if p.ID == uuid.Nil {
		p.ID = uuid.New()
	}
	f.parents[p.ID] = p
	return p
}

func (f *fakeIdentityStore) addIdentity(i models.UserIdentity) {
	if i.ID == uuid.Nil {
		i.ID = uuid.New()
	}
	f.identities = append(f.identities, i)
}

func (f *fakeIdentityStore) FindIdentity(provider, subject string) (*models.UserIdentity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, i := range f.identities {
		if i.Provider == provider && i.ProviderSubject == subject {
			c := i
			return &c, nil
		}
	}
	return nil, nil
}

func (f *fakeIdentityStore) ListIdentities(userID uuid.UUID) ([]models.UserIdentity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.UserIdentity
	for _, i := range f.identities {
		if i.UserID == userID {
			out = append(out, i)
		}
	}
	return out, nil
}

func (f *fakeIdentityStore) FindParent(id uuid.UUID) (*models.Parent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.parents[id]; ok && !p.IsDeleted {
		c := *p
		return &c, nil
	}
	return nil, nil
}

func (f *fakeIdentityStore) FindParentByEmail(email string) (*models.Parent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.parents {
		if strings.EqualFold(p.EmailAddress, email) && !p.IsDeleted {
			c := *p
			return &c, nil
		}
	}
	return nil, nil
}

func (f *fakeIdentityStore) insertLocked(i *models.UserIdentity) error {
	for _, e := range f.identities {
		if (e.Provider == i.Provider && e.ProviderSubject == i.ProviderSubject) ||
			(e.UserID == i.UserID && e.Provider == i.Provider) {
			return ErrIdentityConflict
		}
	}
	i.ID = uuid.New()
	i.CreatedAt = time.Now()
	f.identities = append(f.identities, *i)
	return nil
}

func (f *fakeIdentityStore) CreateIdentity(i *models.UserIdentity) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.insertLocked(i)
}

func (f *fakeIdentityStore) LinkWithProof(i *models.UserIdentity, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.insertLocked(i); err != nil {
		return err
	}
	p := f.parents[i.UserID]
	p.EmailVerified = true
	p.EmailVerifiedAt = &at
	return nil
}

func (f *fakeIdentityStore) CreateAccount(p *models.Parent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failCreate != nil {
		return f.failCreate
	}
	for _, e := range f.parents {
		if strings.EqualFold(e.EmailAddress, p.EmailAddress) {
			return ErrIdentityConflict
		}
	}
	p.ID = uuid.New()
	for idx := range p.Identities {
		p.Identities[idx].UserID = p.ID
		if err := f.insertLocked(&p.Identities[idx]); err != nil {
			return err
		}
	}
	f.parents[p.ID] = p
	f.created = append(f.created, p)
	return nil
}

func (f *fakeIdentityStore) DeleteIdentity(userID uuid.UUID, provider string, inTx func(tx *gorm.DB) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.identities[:0]
	for _, i := range f.identities {
		if i.UserID != userID || i.Provider != provider {
			kept = append(kept, i)
		}
	}
	f.identities = kept
	if provider == models.IdentityProviderPassword {
		f.parents[userID].Password = ""
	}
	if inTx != nil {
		return inTx(nil)
	}
	return nil
}

func (f *fakeIdentityStore) SetPassword(userID uuid.UUID, hash string, i *models.UserIdentity) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.parents[userID].Password = hash
	for idx, e := range f.identities {
		if e.UserID == userID && e.Provider == models.IdentityProviderPassword {
			f.identities[idx].ProviderSubject = i.ProviderSubject
			return nil
		}
	}
	return f.insertLocked(i)
}

// fakeVerifier maps raw tokens to claims; unknown tokens are invalid.
type fakeVerifier map[string]GoogleClaims

func (f fakeVerifier) Verify(_ context.Context, token string) (GoogleClaims, error) {
	if c, ok := f[token]; ok {
		return c, nil
	}
	return GoogleClaims{}, ErrGoogleTokenInvalid
}

type fakeSessions struct{}

func (fakeSessions) GenerateJwtToken(userID, _ string) (string, string, error) {
	return "access-" + userID, "refresh-" + userID, nil
}

type fakeFlags struct{ on bool }

func (f *fakeFlags) IsEnabled(string) (bool, error) { return f.on, nil }

type fakeEvents struct {
	mu     sync.Mutex
	events []AuthEventInput
}

func (f *fakeEvents) Record(in AuthEventInput) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, in)
}

func (f *fakeEvents) results() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, e := range f.events {
		out = append(out, e.Provider+":"+e.Result)
	}
	return out
}

type sentMail struct{ kind, to, provider string }

type fakeMailer struct {
	mu   sync.Mutex
	sent []sentMail
}

func (f *fakeMailer) LoginMethodAdded(_ uuid.UUID, to, _, provider, _ string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentMail{"added", to, provider})
}

func (f *fakeMailer) LoginMethodRemoved(_ uuid.UUID, to, _, provider string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentMail{"removed", to, provider})
}

type authFixture struct {
	store  *fakeIdentityStore
	flags  *fakeFlags
	events *fakeEvents
	mail   *fakeMailer
	redis  *miniredis.Miniredis
	rdb    *redis.Client
	google fakeVerifier
	svc    *GoogleAuthService
	lm     *LoginMethodsService
}

func newAuthFixture(t *testing.T) *authFixture {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-secret-key-at-least-32-chars!!")
	mr := miniredis.RunT(t)
	f := &authFixture{
		store:  newFakeStore(),
		flags:  &fakeFlags{on: true},
		events: &fakeEvents{},
		mail:   &fakeMailer{},
		redis:  mr,
		rdb:    redis.NewClient(&redis.Options{Addr: mr.Addr()}),
		google: fakeVerifier{},
	}
	f.svc = NewGoogleAuthService(f.google, f.store, fakeSessions{}, f.flags, f.events, f.mail, f.rdb)
	f.lm = NewLoginMethodsService(f.google, f.store, f.flags, f.events, f.mail, nil, f.rdb)
	return f
}

// googleUser registers a token the fake verifier accepts.
func (f *authFixture) googleUser(token, sub, email string) {
	f.google[token] = GoogleClaims{Subject: sub, Email: email, Name: "Rahma Putri", EmailVerified: true}
}

func hashPassword(t *testing.T, pw string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(h)
}

func currentConsentInput() *ConsentInput {
	return &ConsentInput{
		TermsVersion:    CurrentConsentVersions[models.ConsentDocTerms],
		PrivacyVersion:  CurrentConsentVersions[models.ConsentDocPrivacy],
		ParentalVersion: CurrentConsentVersions[models.ConsentDocParental],
	}
}

var testMeta = ClientMeta{IP: "1.2.3.4", UserAgent: "Arunika/2.0 (Pixel 8)"}
