package services

import (
	"fmt"
	"html/template"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"arunika_backend/models"
)

// AuthMailer sends the security notices PRD R2.3, R5.2 and R6.5 ask for.
// Notices are fire-and-forget: a mail outage must never fail a sign-in.
type AuthMailer interface {
	LoginMethodAdded(userID uuid.UUID, to, name, provider, identityEmail string)
	LoginMethodRemoved(userID uuid.UUID, to, name, provider string)
}

type smtpAuthMailer struct{}

// NewAuthMailer returns the SMTP-backed mailer.
func NewAuthMailer() AuthMailer { return smtpAuthMailer{} }

func providerLabel(provider string) string {
	if provider == models.IdentityProviderGoogle {
		return "Google"
	}
	return "Email & password"
}

func (smtpAuthMailer) LoginMethodAdded(userID uuid.UUID, to, name, provider, identityEmail string) {
	subject := "Metode masuk baru di akun arunika kamu"
	detail := "Kamu sekarang bisa masuk dengan email dan password."
	if provider == models.IdentityProviderGoogle {
		subject = "Akun Google kamu sudah terhubung ke arunika"
		detail = fmt.Sprintf("Akun Google <b>%s</b> sekarang terhubung. Mulai sekarang kamu bisa masuk dengan Google.",
			template.HTMLEscapeString(identityEmail))
	}
	sendAuthNotice(userID, to, subject, name, detail)
}

func (smtpAuthMailer) LoginMethodRemoved(userID uuid.UUID, to, name, provider string) {
	detail := fmt.Sprintf("Metode masuk <b>%s</b> telah dilepas dari akun arunika kamu.", providerLabel(provider))
	sendAuthNotice(userID, to, "Metode masuk dilepas dari akun arunika kamu", name, detail)
}

func sendAuthNotice(userID uuid.UUID, to, subject, name, detailHTML string) {
	body := fmt.Sprintf(
		"<p>Halo %s,</p><p>%s</p><p>Bukan kamu yang melakukannya? Segera ganti password kamu dan hubungi tim arunika dengan membalas email ini.</p><p>Salam,<br>Tim arunika</p>",
		template.HTMLEscapeString(name), detailHTML,
	)
	go func() {
		if err := SendGenericEmail(to, subject, body); err != nil {
			slog.Error("auth notice email failed", "user_id", userID, "subject", subject, "error", err)
		}
	}()
}

// sendGoogleOnlyResetEmail answers "Lupa password" for an account that has
// no password (PRD R5.2). Synchronous, like the reset-link email it replaces.
func sendGoogleOnlyResetEmail(to, name string) error {
	body := fmt.Sprintf(
		"<p>Halo %s,</p><p>Akun arunika dengan email ini masuk menggunakan <b>Google</b>, jadi tidak ada password yang perlu direset.</p><p>Buka aplikasi arunika lalu pilih <b>Lanjutkan dengan Google</b> dan pilih akun Google dengan email ini.</p><p>Kalau kamu ingin juga bisa masuk dengan password, setelah masuk buka <b>Profil › Keamanan akun</b> lalu pilih <b>Buat password</b>.</p><p>Salam,<br>Tim arunika</p>",
		template.HTMLEscapeString(name),
	)
	return SendGenericEmail(to, "Cara masuk ke akun arunika kamu", body)
}

// MaskEmail hides most of the local part for logs and client hints:
// "rahma.putri@gmail.com" → "r•••@gmail.com".
func MaskEmail(email string) string {
	at := strings.LastIndex(email, "@")
	if at <= 0 {
		return "•••"
	}
	return email[:1] + "•••" + email[at:]
}

// MaskSubject shows only the last four characters of a Google account id.
func MaskSubject(sub string) string {
	if len(sub) <= 4 {
		return "••••"
	}
	return "••••" + sub[len(sub)-4:]
}
