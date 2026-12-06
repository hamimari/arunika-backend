package services

import (
	"errors"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MomenDeviceService registers Momen devices and relays wrapped keys. It
// never sees an unwrapped key.
type MomenDeviceService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewMomenDeviceService(db *gorm.DB) *MomenDeviceService {
	return &MomenDeviceService{db: db, now: time.Now}
}

// SetClock replaces the clock (tests).
func (s *MomenDeviceService) SetClock(f func() time.Time) { s.now = momenNowOrDefault(f) }

// RegisterDeviceInput is the body of POST /momen/devices.
type RegisterDeviceInput struct {
	ID          string `json:"id"`
	AuthorLabel string `json:"author_label"`
	DeviceKind  string `json:"device_kind"`
	PublicKey   []byte `json:"public_key"`
}

// DeviceBrief is the device in a register response.
type DeviceBrief struct {
	ID          uuid.UUID `json:"id"`
	AuthorLabel string    `json:"author_label"`
	DeviceKind  string    `json:"device_kind"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

// RegisterResult is the response of Register.
type RegisterResult struct {
	Device         DeviceBrief `json:"device"`
	NeedsFamilyKey bool        `json:"needs_family_key"`
	Created        bool        `json:"-"`
}

// Register adds a device, or returns it again when the same install repeats
// the call. The first device of an account without a family key is trusted.
func (s *MomenDeviceService) Register(userID uuid.UUID, in RegisterDeviceInput) (*RegisterResult, error) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, momenInvalid("id", "must be a UUID")
	}
	if in.AuthorLabel != models.MomenAuthorBunda && in.AuthorLabel != models.MomenAuthorAyah {
		return nil, momenInvalid("author_label", "must be bunda or ayah")
	}
	if in.DeviceKind != models.MomenKindPhone && in.DeviceKind != models.MomenKindTablet {
		return nil, momenInvalid("device_kind", "must be phone or tablet")
	}
	if len(in.PublicKey) != 32 {
		return nil, momenInvalid("public_key", "must be 32 bytes")
	}
	var out *RegisterResult
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// Serialise registrations of one account.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Model(&models.Parent{}).Select("id").Where("id = ?", userID).Take(&models.Parent{}).Error; err != nil {
			return err
		}
		var existing models.MomenDevice
		err := tx.Where("id = ?", id).First(&existing).Error
		switch {
		case err == nil:
			if existing.UserID != userID || string(existing.PublicKey) != string(in.PublicKey) {
				return ErrMomenDeviceExists
			}
			if existing.Status == models.MomenDeviceRevoked {
				return ErrMomenDeviceExists
			}
			need, err := s.needsFamilyKey(tx, userID, existing.Status)
			if err != nil {
				return err
			}
			out = &RegisterResult{Device: briefOf(&existing), NeedsFamilyKey: need}
			return nil
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		}
		var keys, trusted int64
		if err := tx.Model(&models.MomenFamilyKey{}).Where("user_id = ?", userID).Count(&keys).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.MomenDevice{}).Where("user_id = ? AND status = ?", userID, models.MomenDeviceTrusted).Count(&trusted).Error; err != nil {
			return err
		}
		status := models.MomenDevicePending
		if keys == 0 && trusted == 0 {
			status = models.MomenDeviceTrusted
		}
		d := models.MomenDevice{
			ID: id, UserID: userID, AuthorLabel: in.AuthorLabel, DeviceKind: in.DeviceKind,
			PublicKey: in.PublicKey, Status: status, DriveState: models.MomenDriveNone, LastSeenAt: s.now(),
		}
		if err := tx.Create(&d).Error; err != nil {
			return err
		}
		out = &RegisterResult{Device: briefOf(&d), NeedsFamilyKey: status == models.MomenDeviceTrusted && keys == 0, Created: true}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func briefOf(d *models.MomenDevice) DeviceBrief {
	return DeviceBrief{ID: d.ID, AuthorLabel: d.AuthorLabel, DeviceKind: d.DeviceKind, Status: d.Status, CreatedAt: d.CreatedAt}
}

func (s *MomenDeviceService) needsFamilyKey(tx *gorm.DB, userID uuid.UUID, status string) (bool, error) {
	if status != models.MomenDeviceTrusted {
		return false, nil
	}
	var n int64
	if err := tx.Model(&models.MomenFamilyKey{}).Where("user_id = ?", userID).Count(&n).Error; err != nil {
		return false, err
	}
	return n == 0, nil
}

// DeviceView is a device in GET /momen/devices.
type DeviceView struct {
	ID             uuid.UUID  `json:"id"`
	AuthorLabel    string     `json:"author_label"`
	DeviceKind     string     `json:"device_kind"`
	Status         string     `json:"status"`
	LastSyncAt     *time.Time `json:"last_sync_at"`
	DriveState     string     `json:"drive_state"`
	PendingUploads int        `json:"pending_uploads"`
	LastError      *string    `json:"last_error"`
	CreatedAt      time.Time  `json:"created_at"`
	PublicKey      []byte     `json:"public_key"`
	DriveAccountCT []byte     `json:"drive_account_ct,omitempty"`
}

// List returns live devices plus those revoked in the last 30 days. Trusted
// callers also get each device's public key (to wrap the family key) and
// encrypted Drive account.
func (s *MomenDeviceService) List(userID uuid.UUID, caller *models.MomenDevice) ([]DeviceView, error) {
	var rows []models.MomenDevice
	cut := s.now().Add(-30 * 24 * time.Hour)
	if err := s.db.Where("user_id = ? AND (status <> ? OR updated_at >= ?)", userID, models.MomenDeviceRevoked, cut).
		Order("created_at, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	trusted := caller != nil && caller.Status == models.MomenDeviceTrusted
	out := make([]DeviceView, 0, len(rows))
	for _, d := range rows {
		v := DeviceView{
			ID: d.ID, AuthorLabel: d.AuthorLabel, DeviceKind: d.DeviceKind, Status: d.Status,
			LastSyncAt: d.LastSyncAt, DriveState: d.DriveState, PendingUploads: d.PendingUploads,
			LastError: d.LastError, CreatedAt: d.CreatedAt,
		}
		if trusted {
			v.PublicKey = d.PublicKey
			v.DriveAccountCT = d.DriveAccountCT
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *MomenDeviceService) currentKeyVersion(tx *gorm.DB, userID uuid.UUID) (int, error) {
	var v *int
	if err := tx.Model(&models.MomenFamilyKey{}).Where("user_id = ?", userID).Select("MAX(key_version)").Scan(&v).Error; err != nil {
		return 0, err
	}
	if v == nil {
		return 0, nil
	}
	return *v, nil
}

// Approve wraps the family key for a pending device.
func (s *MomenDeviceService) Approve(userID uuid.UUID, approver *models.MomenDevice, targetID uuid.UUID, keyVersion int, wrapped []byte) error {
	if approver.Status != models.MomenDeviceTrusted {
		return ErrMomenNotTrusted
	}
	if len(wrapped) != momenKeyBytes {
		return momenInvalid("wrapped_key", "must be 105 bytes")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var target models.MomenDevice
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND status = ?", targetID, userID, models.MomenDevicePending).First(&target).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrMomenDeviceNotFound
		}
		if err != nil {
			return err
		}
		cur, err := s.currentKeyVersion(tx, userID)
		if err != nil {
			return err
		}
		if cur == 0 || keyVersion != cur {
			return momenInvalid("key_version", "must be the current key version")
		}
		by := approver.ID
		key := models.MomenFamilyKey{UserID: userID, KeyVersion: keyVersion, DeviceID: targetID, WrappedKey: wrapped, WrappedBy: &by}
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&key).Error; err != nil {
			return err
		}
		return tx.Model(&models.MomenDevice{}).Where("id = ?", targetID).
			Updates(map[string]interface{}{"status": models.MomenDeviceTrusted, "updated_at": s.now()}).Error
	})
}

// Reject refuses a pending device.
func (s *MomenDeviceService) Reject(userID uuid.UUID, approver *models.MomenDevice, targetID uuid.UUID) error {
	if approver.Status != models.MomenDeviceTrusted {
		return ErrMomenNotTrusted
	}
	return s.revoke(userID, targetID, models.MomenDevicePending)
}

// Revoke removes a device. A device may remove itself; another needs a
// trusted caller.
func (s *MomenDeviceService) Revoke(userID uuid.UUID, actor *models.MomenDevice, targetID uuid.UUID) error {
	if actor.ID != targetID && actor.Status != models.MomenDeviceTrusted {
		return ErrMomenNotTrusted
	}
	return s.revoke(userID, targetID, "")
}

func (s *MomenDeviceService) revoke(userID, targetID uuid.UUID, onlyStatus string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&models.MomenDevice{}).Where("id = ? AND user_id = ? AND status <> ?", targetID, userID, models.MomenDeviceRevoked)
		if onlyStatus != "" {
			q = q.Where("status = ?", onlyStatus)
		}
		res := q.Updates(map[string]interface{}{"status": models.MomenDeviceRevoked, "updated_at": s.now()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrMomenDeviceNotFound
		}
		return tx.Where("device_id = ?", targetID).Delete(&models.MomenFamilyKey{}).Error
	})
}

// KeyEntry is one wrapped family key of a device.
type KeyEntry struct {
	KeyVersion int    `json:"key_version"`
	WrappedKey []byte `json:"wrapped_key"`
}

// Keys returns the device's own wrapped keys.
func (s *MomenDeviceService) Keys(device *models.MomenDevice) ([]KeyEntry, error) {
	var rows []models.MomenFamilyKey
	if err := s.db.Where("device_id = ?", device.ID).Order("key_version").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]KeyEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, KeyEntry{KeyVersion: r.KeyVersion, WrappedKey: r.WrappedKey})
	}
	return out, nil
}

// PutKeysEntry is one device's copy in PUT /momen/keys.
type PutKeysEntry struct {
	DeviceID   string `json:"device_id"`
	WrappedKey []byte `json:"wrapped_key"`
}

// PutKeys stores wrapped copies of the family key. Allowed for (a) the first
// trusted device creating version 1, (b) a trusted device adding copies for
// the current version, (c) a pending device uploading its own copy after it
// recovered the key with the recovery code (it then becomes trusted).
func (s *MomenDeviceService) PutKeys(userID uuid.UUID, actor *models.MomenDevice, keyVersion int, entries []PutKeysEntry) error {
	if keyVersion < 1 {
		return momenInvalid("key_version", "must be at least 1")
	}
	if len(entries) == 0 || len(entries) > 50 {
		return momenInvalid("keys", "give 1 to 50 keys")
	}
	type parsed struct {
		id  uuid.UUID
		key []byte
	}
	list := make([]parsed, 0, len(entries))
	for _, e := range entries {
		id, err := uuid.Parse(e.DeviceID)
		if err != nil {
			return momenInvalid("keys.device_id", "must be a UUID")
		}
		if len(e.WrappedKey) != momenKeyBytes {
			return momenInvalid("keys.wrapped_key", "must be 105 bytes")
		}
		list = append(list, parsed{id, e.WrappedKey})
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Model(&models.Parent{}).Select("id").Where("id = ?", userID).Take(&models.Parent{}).Error; err != nil {
			return err
		}
		cur, err := s.currentKeyVersion(tx, userID)
		if err != nil {
			return err
		}
		becomesTrusted := false
		switch {
		case cur == 0:
			if actor.Status != models.MomenDeviceTrusted {
				return ErrMomenNotTrusted
			}
			if keyVersion != 1 {
				return momenInvalid("key_version", "the first key version is 1")
			}
		case actor.Status == models.MomenDeviceTrusted:
			if keyVersion != cur {
				return momenInvalid("key_version", "must be the current key version")
			}
		case actor.Status == models.MomenDevicePending:
			if keyVersion != cur || len(list) != 1 || list[0].id != actor.ID {
				return ErrMomenNotTrusted
			}
			becomesTrusted = true
		default:
			return ErrMomenNotTrusted
		}
		for _, p := range list {
			var n int64
			if err := tx.Model(&models.MomenDevice{}).
				Where("id = ? AND user_id = ? AND status <> ?", p.id, userID, models.MomenDeviceRevoked).Count(&n).Error; err != nil {
				return err
			}
			if n == 0 {
				return ErrMomenDeviceNotFound
			}
			by := actor.ID
			key := models.MomenFamilyKey{UserID: userID, KeyVersion: keyVersion, DeviceID: p.id, WrappedKey: p.key, WrappedBy: &by}
			if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&key).Error; err != nil {
				return err
			}
		}
		if becomesTrusted {
			return tx.Model(&models.MomenDevice{}).Where("id = ?", actor.ID).
				Updates(map[string]interface{}{"status": models.MomenDeviceTrusted, "updated_at": s.now()}).Error
		}
		return nil
	})
}

// RecoveryView is the recovery-wrapped family key.
type RecoveryView struct {
	KeyVersion int    `json:"key_version"`
	WrappedKey []byte `json:"wrapped_key"`
}

// PutRecovery stores or replaces the recovery copy of a key version.
func (s *MomenDeviceService) PutRecovery(userID uuid.UUID, actor *models.MomenDevice, keyVersion int, wrapped []byte) error {
	if actor.Status != models.MomenDeviceTrusted {
		return ErrMomenNotTrusted
	}
	if keyVersion < 1 {
		return momenInvalid("key_version", "must be at least 1")
	}
	if len(wrapped) < 40 || len(wrapped) > 200 {
		return momenInvalid("wrapped_key", "must be 40 to 200 bytes")
	}
	row := models.MomenRecoveryKey{UserID: userID, KeyVersion: keyVersion, WrappedKey: wrapped}
	return s.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error
}

// GetRecovery returns the latest recovery copy.
func (s *MomenDeviceService) GetRecovery(userID uuid.UUID) (*RecoveryView, error) {
	var row models.MomenRecoveryKey
	err := s.db.Where("user_id = ?", userID).Order("key_version DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrMomenRecoveryNotSet
	}
	if err != nil {
		return nil, err
	}
	return &RecoveryView{KeyVersion: row.KeyVersion, WrappedKey: row.WrappedKey}, nil
}

// SetDriveAccount stores the device's Google account, encrypted by the app.
func (s *MomenDeviceService) SetDriveAccount(device *models.MomenDevice, ct []byte) error {
	if len(ct) == 0 || len(ct) > 512 {
		return momenInvalid("ct", "must be 1 to 512 bytes")
	}
	return s.db.Model(&models.MomenDevice{}).Where("id = ?", device.ID).
		Updates(map[string]interface{}{"drive_account_ct": ct, "updated_at": s.now()}).Error
}

// HeartbeatInput is the body of POST /momen/heartbeat.
type HeartbeatInput struct {
	Result         string     `json:"result"`
	PendingUploads int        `json:"pending_uploads"`
	DriveState     string     `json:"drive_state"`
	SyncedAt       *time.Time `json:"synced_at"`
}

// Heartbeat records a device's sync result and returns whether support asked
// for a full re-sync (the flag is cleared).
func (s *MomenDeviceService) Heartbeat(device *models.MomenDevice, in HeartbeatInput) (bool, error) {
	ok := in.Result == "ok"
	if !ok {
		valid := false
		for _, c := range models.MomenErrorCodes {
			valid = valid || c == in.Result
		}
		if !valid {
			return false, momenInvalid("result", "must be ok or a known error code")
		}
	}
	if in.PendingUploads < 0 || in.PendingUploads > 1_000_000 {
		return false, momenInvalid("pending_uploads", "out of range")
	}
	switch in.DriveState {
	case "", models.MomenDriveNone, models.MomenDriveConnected, models.MomenDriveError:
	default:
		return false, momenInvalid("drive_state", "must be none, connected or error")
	}
	now := s.now()
	upd := map[string]interface{}{"pending_uploads": in.PendingUploads, "updated_at": now}
	if in.DriveState != "" {
		upd["drive_state"] = in.DriveState
	}
	if ok {
		at := now
		if in.SyncedAt != nil && !in.SyncedAt.After(now.Add(5*time.Minute)) {
			at = *in.SyncedAt
		}
		upd["last_sync_at"], upd["sync_failures"], upd["last_error"] = at, 0, nil
	} else {
		upd["sync_failures"] = gorm.Expr("sync_failures + 1")
		upd["last_error"] = in.Result
	}
	var resync bool
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var d models.MomenDevice
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", device.ID).First(&d).Error; err != nil {
			return err
		}
		resync = d.ResyncRequestedAt != nil
		if resync {
			upd["resync_requested_at"] = nil
		}
		return tx.Model(&models.MomenDevice{}).Where("id = ?", device.ID).Updates(upd).Error
	})
	return resync, err
}
