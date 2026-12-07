package services

import (
	"arunika_backend/models"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// AccountDeletionService implements Google Play's account/data deletion
// requirement: personal data the user directly owns is deleted outright,
// while financial ledger rows (orders, payments) that must be retained for
// accounting stay in place, linked to a Parent row that has had its
// personally-identifying fields scrubbed and is flagged IsDeleted so it can
// never authenticate again.
type AccountDeletionService struct {
	db *gorm.DB
}

func NewAccountDeletionService(db *gorm.DB) *AccountDeletionService {
	return &AccountDeletionService{db: db}
}

// DeleteAccount deletes/anonymizes everything owned by userID. Safe to call
// only once — a second call finds no non-deleted parent row and returns
// gorm.ErrRecordNotFound.
func (s *AccountDeletionService) DeleteAccount(userID uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var parent models.Parent
		if err := tx.Where("id = ? AND is_deleted = false", userID).First(&parent).Error; err != nil {
			return err
		}

		var childIDs []uuid.UUID
		if err := tx.Model(&models.Children{}).Where("parent_id = ?", userID).Pluck("id", &childIDs).Error; err != nil {
			return fmt.Errorf("list children: %w", err)
		}

		// Peta Petualangan, before the children its maps and plays point at.
		for _, query := range ppDeletionSQL {
			if err := tx.Exec(query, sql.Named("user", userID)).Error; err != nil {
				return fmt.Errorf("delete peta petualangan data: %w", err)
			}
		}

		if len(childIDs) > 0 {
			// Momen Tumbuh, by child. Records take their letter locks with
			// them (cascade).
			for _, t := range []string{"momen_reminder_log", "momen_child_settings", "momen_records"} {
				if err := tx.Exec("DELETE FROM "+t+" WHERE child_id IN ?", childIDs).Error; err != nil {
					return fmt.Errorf("delete %s: %w", t, err)
				}
			}
			// Berburu Huruf. Checks go before the hunts they point at.
			for _, m := range []interface{}{
				&models.BhCheck{}, &models.BhHunt{}, &models.BhHuntQuota{},
				&models.BhKamus{}, &models.BhLetterStats{}, &models.BhMissingLabel{},
			} {
				if err := tx.Where("child_id IN ?", childIDs).Delete(m).Error; err != nil {
					return fmt.Errorf("delete berburu huruf data: %w", err)
				}
			}
			if err := tx.Where("child_id IN ?", childIDs).Delete(&models.PlayEvent{}).Error; err != nil {
				return fmt.Errorf("delete play events: %w", err)
			}
			if err := tx.Where("child_id IN ?", childIDs).Delete(&models.GrowthMeasurement{}).Error; err != nil {
				return fmt.Errorf("delete growth measurements: %w", err)
			}
			if err := tx.Where("child_id IN ?", childIDs).Delete(&models.LetterProgress{}).Error; err != nil {
				return fmt.Errorf("delete letter progress: %w", err)
			}
			if err := tx.Where("child_id IN ?", childIDs).Delete(&models.AngkaQuestionResult{}).Error; err != nil {
				return fmt.Errorf("delete angka results: %w", err)
			}
			if err := tx.Where("child_id IN ?", childIDs).Delete(&models.AngkaTracingProgress{}).Error; err != nil {
				return fmt.Errorf("delete angka tracing: %w", err)
			}
			if err := tx.Where("child_id IN ?", childIDs).Delete(&models.AngkaChildSettings{}).Error; err != nil {
				return fmt.Errorf("delete angka settings: %w", err)
			}
			// Progress first: it points at the current session.
			if err := tx.Where("child_id IN ?", childIDs).Delete(&models.AngkaLevelProgress{}).Error; err != nil {
				return fmt.Errorf("delete angka progress: %w", err)
			}
			if err := tx.Where("child_id IN ?", childIDs).Delete(&models.AngkaSession{}).Error; err != nil {
				return fmt.Errorf("delete angka sessions: %w", err)
			}
		}
		if err := tx.Where("parent_id = ?", userID).Delete(&models.Children{}).Error; err != nil {
			return fmt.Errorf("delete children: %w", err)
		}

		// Momen Tumbuh, by account. Photos live on the family's phones and
		// Drive; nothing of them is here.
		for _, t := range []string{"momen_events", "momen_drive_links", "momen_recovery_keys", "momen_family_keys",
			"momen_letter_locks", "momen_records", "momen_devices"} {
			if err := tx.Exec("DELETE FROM "+t+" WHERE user_id = ?", userID).Error; err != nil {
				return fmt.Errorf("delete %s: %w", t, err)
			}
		}

		// Personal/behavioral data with no accounting relevance — deleted
		// outright.
		for _, del := range []struct {
			table interface{}
			col   string
		}{
			{&models.UserBadge{}, "user_id"},
			{&models.NotificationPreference{}, "user_id"},
			{&models.ReportSummaryLog{}, "user_id"},
			{&models.TracingProgress{}, "user_id"},
			{&models.CountingProgress{}, "user_id"},
			{&models.DongengPlayHistory{}, "user_id"},
			{&models.UserEntitlement{}, "user_id"},
			{&models.UserSubscription{}, "user_id"},
			{&models.Notification{}, "user_id"},
			{&models.FCMToken{}, "user_id"},
			{&models.UserSession{}, "user_id"},
			{&models.RefreshToken{}, "user_id"},
			// Carries the IP and user agent, so it goes with the account.
			// Not left to a cascade: the parents row is anonymised, not
			// removed.
			{&models.UserConsent{}, "user_id"},
			// Sign-in identities go too, so the same Google account can
			// sign up afresh later.
			{&models.UserIdentity{}, "user_id"},
		} {
			if err := tx.Where(del.col+" = ?", userID).Delete(del.table).Error; err != nil {
				return fmt.Errorf("delete %T: %w", del.table, err)
			}
		}

		// Sign-in history is kept for its 90 days but no longer points at
		// the person.
		if err := tx.Model(&models.AuthEvent{}).Where("user_id = ?", userID).
			Update("user_id", nil).Error; err != nil {
			return fmt.Errorf("anonymise auth events: %w", err)
		}

		// Orders/Payments are intentionally left in place (accounting
		// retention) — anonymized by scrubbing the Parent row below rather
		// than deleted, since their user_id is a NOT NULL foreign key.

		placeholder, err := randomPlaceholderEmail()
		if err != nil {
			return fmt.Errorf("generate placeholder: %w", err)
		}
		invalidHash, err := randomUnusablePasswordHash()
		if err != nil {
			return fmt.Errorf("generate password hash: %w", err)
		}

		return tx.Model(&parent).Updates(map[string]interface{}{
			"name":          "Pengguna Terhapus",
			"phone_number":  "",
			"email_address": placeholder,
			"password":      invalidHash,
			"address":       "",
			"city":          "",
			"is_deleted":    true,
			// Proof of the old address means nothing for the placeholder.
			"email_verified_at": nil,
		}).Error
	})
}

// ppDeletionSQL removes an account's Peta Petualangan data. Recordings are
// queued first; the blob job deletes the objects after the commit. Order
// follows the foreign keys.
var ppDeletionSQL = []string{
	// Waits for uploads and shares in flight, so their files are queued too.
	// Maps before hunts, the order saving and readying lock in.
	`SELECT id FROM pp_maps WHERE account_id = @user ORDER BY id FOR UPDATE`,
	`SELECT id FROM pp_hunts WHERE account_id = @user ORDER BY id FOR UPDATE`,
	`INSERT INTO pp_blob_deletions (store, key)
		SELECT 'private', c.voice_key FROM pp_clues c JOIN pp_hunts h ON h.id = c.hunt_id
		WHERE h.account_id = @user AND c.voice_key IS NOT NULL`,
	`INSERT INTO pp_blob_deletions (store, key)
		SELECT 'private', v.voice_key FROM pp_share_voices v JOIN pp_shares s ON s.id = v.share_id
		WHERE s.owner_account = @user`,
	`DELETE FROM pp_clue_holds WHERE share_id IN (SELECT id FROM pp_shares WHERE owner_account = @user)`,
	`DELETE FROM pp_share_voices WHERE share_id IN (SELECT id FROM pp_shares WHERE owner_account = @user)`,
	`DELETE FROM pp_share_members WHERE share_id IN (SELECT id FROM pp_shares WHERE owner_account = @user)`,
	`DELETE FROM pp_shares WHERE owner_account = @user`,
	`DELETE FROM pp_share_members WHERE guest_account = @user`,
	`DELETE FROM pp_family_links WHERE account_id = @user OR peer_account_id = @user`,
	`DELETE FROM pp_plays WHERE player_account = @user`,
	`DELETE FROM pp_clues WHERE hunt_id IN (SELECT id FROM pp_hunts WHERE account_id = @user)`,
	`DELETE FROM pp_hunts WHERE account_id = @user`,
	`DELETE FROM pp_maps WHERE account_id = @user`,
}

// randomPlaceholderEmail returns a unique, unreachable address so the
// unique email_address constraint is never violated by repeated deletions,
// while making unmistakably clear (via the .invalid TLD, reserved by
// RFC 2606 for exactly this purpose) that the account is gone.
func randomPlaceholderEmail() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("deleted-%s@arunika.invalid", hex.EncodeToString(b[:])), nil
}

// randomUnusablePasswordHash bcrypt-hashes random bytes so the stored hash
// can never match any real password a user could type.
func randomUnusablePasswordHash() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword(b[:], bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}
