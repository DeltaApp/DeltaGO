package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"deltaapp.net/server/internal/e2ee"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/snowflake"
)

// ErrTooManyDevices is returned when a user already has the maximum number of devices.
var ErrTooManyDevices = errors.New("store: too many devices")

// ---- devices and keys ----------------------------------------------------

// SignedKey is a public key with an id and a signature, as the client made it.
type SignedKey struct {
	ID        int32
	PublicKey []byte
	Signature []byte
}

// OneTimeKey is a single-use public prekey.
type OneTimeKey struct {
	ID        int32
	PublicKey []byte
}

// Device is one registered client installation.
type Device struct {
	ID             string
	UserID         string
	Name           string
	RegistrationID int32
	IdentityKey    []byte
	SignedPreKey   SignedKey
	KyberPreKey    *SignedKey
	CreatedAt      time.Time
	LastSeenAt     time.Time
}

// NewDevice is the input for CreateDevice.
type NewDevice struct {
	UserID         string
	Name           string
	RegistrationID int32
	IdentityKey    []byte
	SignedPreKey   SignedKey
	KyberPreKey    *SignedKey
	OneTimePreKeys []OneTimeKey
}

const deviceCols = `id, user_id, name, registration_id, identity_key, signed_prekey_id, signed_prekey, signed_prekey_sig,
	kyber_prekey_id, kyber_prekey, kyber_prekey_sig, created_at, last_seen_at`

func scanDevice(row scanner) (*Device, error) {
	var d Device
	var kid *int32
	var kkey, ksig []byte
	err := row.Scan(&d.ID, &d.UserID, &d.Name, &d.RegistrationID, &d.IdentityKey,
		&d.SignedPreKey.ID, &d.SignedPreKey.PublicKey, &d.SignedPreKey.Signature,
		&kid, &kkey, &ksig, &d.CreatedAt, &d.LastSeenAt)
	if err != nil {
		if noRows(err) {
			return nil, nil
		}
		return nil, err
	}
	if kid != nil {
		d.KyberPreKey = &SignedKey{ID: *kid, PublicKey: kkey, Signature: ksig}
	}
	return &d, nil
}

func insertOneTimeKeys(ctx context.Context, tx pgx.Tx, deviceID string, keys []OneTimeKey) error {
	for _, k := range keys {
		if _, err := tx.Exec(ctx,
			`INSERT INTO one_time_prekeys (device_id, key_id, public_key) VALUES ($1,$2,$3)
			 ON CONFLICT (device_id, key_id) DO UPDATE SET public_key = EXCLUDED.public_key`,
			deviceID, k.ID, k.PublicKey); err != nil {
			return err
		}
	}
	// keep only the newest MaxStoredPreKeys
	_, err := tx.Exec(ctx, `
		DELETE FROM one_time_prekeys WHERE device_id = $1 AND key_id NOT IN (
			SELECT key_id FROM one_time_prekeys WHERE device_id = $1 ORDER BY key_id DESC LIMIT $2)`,
		deviceID, e2ee.MaxStoredPreKeys)
	return err
}

// CreateDevice registers a device for the user.
func (s *Store) CreateDevice(ctx context.Context, in NewDevice) (*Device, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// serialise concurrent registrations of the same user so the cap holds
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, in.UserID); err != nil {
		return nil, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM devices WHERE user_id = $1`, in.UserID).Scan(&n); err != nil {
		return nil, err
	}
	if n >= e2ee.MaxDevicesPerUser {
		return nil, ErrTooManyDevices
	}

	id := snowflake.New('d')
	var kid *int32
	var kkey, ksig []byte
	if in.KyberPreKey != nil {
		kid, kkey, ksig = &in.KyberPreKey.ID, in.KyberPreKey.PublicKey, in.KyberPreKey.Signature
	}
	d, err := scanDevice(tx.QueryRow(ctx, `
		INSERT INTO devices (id, user_id, name, registration_id, identity_key, signed_prekey_id, signed_prekey,
		                     signed_prekey_sig, kyber_prekey_id, kyber_prekey, kyber_prekey_sig)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING `+deviceCols,
		id, in.UserID, in.Name, in.RegistrationID, in.IdentityKey,
		in.SignedPreKey.ID, in.SignedPreKey.PublicKey, in.SignedPreKey.Signature, kid, kkey, ksig))
	if err != nil {
		return nil, fmt.Errorf("store: inserting device: %w", err)
	}
	if err := insertOneTimeKeys(ctx, tx, id, in.OneTimePreKeys); err != nil {
		return nil, err
	}
	return d, tx.Commit(ctx)
}

// UserDevices lists a user's devices, oldest first.
func (s *Store) UserDevices(ctx context.Context, userID string) ([]Device, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+deviceCols+` FROM devices WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// DeviceByID returns the device or nil.
func (s *Store) DeviceByID(ctx context.Context, id string) (*Device, error) {
	return scanDevice(s.pool.QueryRow(ctx, `SELECT `+deviceCols+` FROM devices WHERE id = $1`, id))
}

// OneTimePreKeyCount returns how many one-time prekeys the device has left.
func (s *Store) OneTimePreKeyCount(ctx context.Context, deviceID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM one_time_prekeys WHERE device_id = $1`, deviceID).Scan(&n)
	return n, err
}

// DeleteDevice removes the user's device (and, by cascade, its keys and envelopes).
func (s *Store) DeleteDevice(ctx context.Context, userID, deviceID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM devices WHERE id = $1 AND user_id = $2`, deviceID, userID)
	return tag.RowsAffected() > 0, err
}

// RefreshDeviceKeys replaces the signed (and optionally Kyber) prekey and adds one-time prekeys.
func (s *Store) RefreshDeviceKeys(ctx context.Context, deviceID string, signed *SignedKey, kyber *SignedKey, otks []OneTimeKey) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if signed != nil {
		if _, err := tx.Exec(ctx,
			`UPDATE devices SET signed_prekey_id=$2, signed_prekey=$3, signed_prekey_sig=$4 WHERE id=$1`,
			deviceID, signed.ID, signed.PublicKey, signed.Signature); err != nil {
			return err
		}
	}
	if kyber != nil {
		if _, err := tx.Exec(ctx,
			`UPDATE devices SET kyber_prekey_id=$2, kyber_prekey=$3, kyber_prekey_sig=$4 WHERE id=$1`,
			deviceID, kyber.ID, kyber.PublicKey, kyber.Signature); err != nil {
			return err
		}
	}
	if err := insertOneTimeKeys(ctx, tx, deviceID, otks); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// TouchDevice records that the device was seen.
func (s *Store) TouchDevice(ctx context.Context, deviceID string) {
	_, _ = s.pool.Exec(ctx, `UPDATE devices SET last_seen_at = now() WHERE id = $1`, deviceID)
}

// DeviceOwner returns the user id that owns the device, or "".
func (s *Store) DeviceOwner(ctx context.Context, deviceID string) (string, error) {
	var u string
	err := s.pool.QueryRow(ctx, `SELECT user_id FROM devices WHERE id = $1`, deviceID).Scan(&u)
	if noRows(err) {
		return "", nil
	}
	return u, err
}

// Bundle is what a sender needs to start a session with one device.
type Bundle struct {
	Device     Device
	OneTimeKey *OneTimeKey // nil when the device ran out of one-time prekeys
}

// DeviceBundles returns a bundle for every device of the user and consumes
// one one-time prekey per device (each one is handed out only once).
func (s *Store) DeviceBundles(ctx context.Context, userID string) ([]Bundle, error) {
	devices, err := s.UserDevices(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Bundle, 0, len(devices))
	for _, d := range devices {
		b := Bundle{Device: d}
		var k OneTimeKey
		err := s.pool.QueryRow(ctx, `
			DELETE FROM one_time_prekeys WHERE (device_id, key_id) = (
				SELECT device_id, key_id FROM one_time_prekeys WHERE device_id = $1
				ORDER BY key_id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING key_id, public_key`, d.ID).Scan(&k.ID, &k.PublicKey)
		switch {
		case err == nil:
			b.OneTimeKey = &k
		case !noRows(err):
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// DevicesOfUsers returns device ids grouped by user.
func (s *Store) DevicesOfUsers(ctx context.Context, userIDs []string) (map[string][]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT user_id, id FROM devices WHERE user_id = ANY($1) ORDER BY id`, userIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var u, d string
		if err := rows.Scan(&u, &d); err != nil {
			return nil, err
		}
		out[u] = append(out[u], d)
	}
	return out, rows.Err()
}

// ---- key backup ----------------------------------------------------------

// KeyBackup is an opaque, client-encrypted blob.
type KeyBackup struct {
	Version   int32
	Blob      []byte
	UpdatedAt time.Time
}

// PutKeyBackup stores the user's backup, replacing any earlier one.
func (s *Store) PutKeyBackup(ctx context.Context, userID string, version int32, blob []byte) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO key_backups (user_id, version, blob, updated_at) VALUES ($1,$2,$3,now())
		ON CONFLICT (user_id) DO UPDATE SET version = EXCLUDED.version, blob = EXCLUDED.blob, updated_at = now()`,
		userID, version, blob)
	return err
}

// GetKeyBackup returns the backup or nil.
func (s *Store) GetKeyBackup(ctx context.Context, userID string) (*KeyBackup, error) {
	var b KeyBackup
	err := s.pool.QueryRow(ctx, `SELECT version, blob, updated_at FROM key_backups WHERE user_id = $1`, userID).
		Scan(&b.Version, &b.Blob, &b.UpdatedAt)
	if noRows(err) {
		return nil, nil
	}
	return &b, err
}

// DeleteKeyBackup removes the backup.
func (s *Store) DeleteKeyBackup(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM key_backups WHERE user_id = $1`, userID)
	return err
}

// ---- direct-message channels ---------------------------------------------

// SharesGuild reports whether two users are in at least one common guild.
func (s *Store) SharesGuild(ctx context.Context, a, b string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM guild_members x JOIN guild_members y ON y.guild_id = x.guild_id
		               WHERE x.user_id = $1 AND y.user_id = $2)`, a, b).Scan(&ok)
	return ok, err
}

func dmKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + ":" + b
}

// DMChannel returns the direct-message channel between two users, creating it if needed.
func (s *Store) DMChannel(ctx context.Context, a, b string) (*model.Channel, error) {
	key := dmKey(a, b)
	find := func() (*model.Channel, error) {
		chans, err := s.channelsWhere(ctx, `c.dm_key = $1`, key)
		if err != nil || len(chans) == 0 {
			return nil, err
		}
		return &chans[0], nil
	}
	if c, err := find(); err != nil || c != nil {
		return c, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	id := snowflake.New('c')
	_, err = tx.Exec(ctx,
		`INSERT INTO channels (id, guild_id, name, type, permissions, messages, dm_key) VALUES ($1, NULL, 'dm', 0, 0, 0, $2)`,
		id, key)
	if err != nil {
		if isUniqueViolation(err) { // lost a race with the other party
			return find()
		}
		return nil, err
	}
	for _, u := range []string{a, b} {
		if _, err := tx.Exec(ctx, `INSERT INTO channel_members (channel_id, user_id) VALUES ($1,$2)`, id, u); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return find()
}

// UserDMChannels lists the direct-message channels the user is in.
func (s *Store) UserDMChannels(ctx context.Context, userID string) ([]model.Channel, error) {
	return s.channelsWhere(ctx,
		`c.type = 0 AND c.guild_id IS NULL AND EXISTS (SELECT 1 FROM channel_members m WHERE m.channel_id = c.id AND m.user_id = $1)`,
		userID)
}

// CountChannelMessages counts the visible messages of a channel.
func (s *Store) CountChannelMessages(ctx context.Context, channelID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM messages WHERE channel_id = $1 AND (expires_at IS NULL OR expires_at > now())`,
		channelID).Scan(&n)
	return n, err
}

// ---- encrypted messages --------------------------------------------------

// Envelope is the ciphertext for one device.
type Envelope struct {
	DeviceID string
	Type     int
	Body     []byte
}

// NewEncryptedMessage is the input for CreateEncryptedMessage.
type NewEncryptedMessage struct {
	ID         string // chosen by the caller so the franking tag can cover it
	ChannelID  string
	Author     *model.User
	Envelopes  []Envelope
	Commitment []byte
	Tag        []byte
	ExpiresAt  *time.Time
}

// CreateEncryptedMessage stores a direct message and its envelopes. It
// deliberately records no read receipt and does not touch the channel counter.
func (s *Store) CreateEncryptedMessage(ctx context.Context, in NewEncryptedMessage) (*model.Message, error) {
	m := &model.Message{
		ID: in.ID, Embeds: []model.Embed{}, Author: in.Author, ChannelID: in.ChannelID,
		Mentions: map[string]string{}, Encrypted: true, ExpiresAt: in.ExpiresAt, FrankingTag: in.Tag,
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := tx.QueryRow(ctx, `
		INSERT INTO messages (id, channel_id, guild_id, author_id, content, embeds, system, ephemeral, mentions,
		                      encrypted, expires_at, franking_commitment, franking_tag)
		VALUES ($1,$2,NULL,$3,'','[]',false,false,'{}',true,$4,$5,$6) RETURNING created_at`,
		m.ID, m.ChannelID, in.Author.ID, in.ExpiresAt, in.Commitment, in.Tag).Scan(&m.CreatedAt); err != nil {
		return nil, fmt.Errorf("store: inserting encrypted message: %w", err)
	}
	for _, e := range in.Envelopes {
		if _, err := tx.Exec(ctx,
			`INSERT INTO message_envelopes (message_id, device_id, type, body) VALUES ($1,$2,$3,$4)`,
			m.ID, e.DeviceID, e.Type, e.Body); err != nil {
			return nil, fmt.Errorf("store: inserting envelope: %w", err)
		}
	}
	return m, tx.Commit(ctx)
}

// AttachCiphertext fills in Ciphertext on the messages for the given device.
// Messages without an envelope for that device are left without one.
func (s *Store) AttachCiphertext(ctx context.Context, deviceID string, msgs []model.Message) error {
	var ids []string
	idx := map[string]int{}
	for i := range msgs {
		if msgs[i].Encrypted {
			ids = append(ids, msgs[i].ID)
			idx[msgs[i].ID] = i
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT message_id, type, body FROM message_envelopes WHERE device_id = $1 AND message_id = ANY($2)`,
		deviceID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		c := model.Ciphertext{DeviceID: deviceID}
		if err := rows.Scan(&id, &c.Type, &c.Body); err != nil {
			return err
		}
		cc := c
		msgs[idx[id]].Ciphertext = &cc
	}
	return rows.Err()
}

// DeleteExpiredMessages removes messages past their expiry and, when
// retentionDays > 0, encrypted messages older than that. It returns the count.
func (s *Store) DeleteExpiredMessages(ctx context.Context, retentionDays int) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM messages
		WHERE (expires_at IS NOT NULL AND expires_at <= now())
		   OR ($1 > 0 AND encrypted AND created_at < now() - make_interval(days => $1))`, retentionDays)
	return tag.RowsAffected(), err
}

// MessageEvidence is what a report needs to know about a stored message.
type MessageEvidence struct {
	Message    *model.Message
	Commitment []byte
}

// MessageForReport loads a message of any channel, with its franking commitment.
func (s *Store) MessageForReport(ctx context.Context, channelID, id string) (*MessageEvidence, error) {
	m, err := scanMessage(s.pool.QueryRow(ctx,
		messageSelect+` WHERE m.id = $1 AND m.channel_id = $2`, id, channelID))
	if err != nil || m == nil {
		return nil, err
	}
	ev := &MessageEvidence{Message: m}
	err = s.pool.QueryRow(ctx, `SELECT franking_commitment FROM messages WHERE id = $1`, id).Scan(&ev.Commitment)
	return ev, err
}

// ---- reports -------------------------------------------------------------

// Report is an abuse report with its own copy of the evidence.
type Report struct {
	ID         string
	MessageID  string
	ChannelID  string
	GuildID    *string
	Reporter   model.User
	Accused    model.User
	Category   string
	Reason     string
	Context    string
	Encrypted  bool
	Verified   bool
	Evidence   []byte
	Status     string
	Note       string
	ResolvedBy *string
	ResolvedAt *time.Time
	CreatedAt  time.Time
}

// NewReport is the input for CreateReport.
type NewReport struct {
	MessageID, ChannelID string
	GuildID              *string
	ReporterID           string
	AccusedID            string
	Category             string
	Reason, Context      string
	Encrypted, Verified  bool
	Evidence             []byte
}

// CreateReport stores a report. ErrConflict means this user already reported the message.
func (s *Store) CreateReport(ctx context.Context, in NewReport) (string, error) {
	id := snowflake.New('r')
	_, err := s.pool.Exec(ctx, `
		INSERT INTO message_reports (id, message_id, channel_id, guild_id, reporter_id, accused_id, category, reason,
		                             context, encrypted, verified, evidence)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		id, in.MessageID, in.ChannelID, in.GuildID, in.ReporterID, in.AccusedID, in.Category, in.Reason,
		in.Context, in.Encrypted, in.Verified, in.Evidence)
	if isUniqueViolation(err) {
		return "", ErrConflict
	}
	return id, err
}

const reportSelect = `SELECT r.id, r.message_id, r.channel_id, r.guild_id, r.category, r.reason, r.context, r.encrypted,
	r.verified, r.evidence, r.status, r.note, r.resolved_by, r.resolved_at, r.created_at,
	rp.id, rp.username, rp.handle, rp.avatar, rp.roles, rp.disabled, rp.deleted, rp.bot, rp.system,
	ac.id, ac.username, ac.handle, ac.avatar, ac.roles, ac.disabled, ac.deleted, ac.bot, ac.system
	FROM message_reports r JOIN users rp ON rp.id = r.reporter_id JOIN users ac ON ac.id = r.accused_id`

func scanReport(row scanner) (*Report, error) {
	var r Report
	err := row.Scan(&r.ID, &r.MessageID, &r.ChannelID, &r.GuildID, &r.Category, &r.Reason, &r.Context, &r.Encrypted,
		&r.Verified, &r.Evidence, &r.Status, &r.Note, &r.ResolvedBy, &r.ResolvedAt, &r.CreatedAt,
		&r.Reporter.ID, &r.Reporter.Username, &r.Reporter.Handle, &r.Reporter.Avatar, &r.Reporter.Roles,
		&r.Reporter.Disabled, &r.Reporter.Deleted, &r.Reporter.Bot, &r.Reporter.System,
		&r.Accused.ID, &r.Accused.Username, &r.Accused.Handle, &r.Accused.Avatar, &r.Accused.Roles,
		&r.Accused.Disabled, &r.Accused.Deleted, &r.Accused.Bot, &r.Accused.System)
	if err != nil {
		if noRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return &r, nil
}

// ListReports returns one page of reports (newest first), optionally filtered
// by status, plus the total count.
func (s *Store) ListReports(ctx context.Context, status string, limit, offset int) ([]Report, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM message_reports WHERE $1 = '' OR status = $1`, status).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, reportSelect+
		` WHERE $1 = '' OR r.status = $1 ORDER BY r.created_at DESC, r.id DESC LIMIT $2 OFFSET $3`,
		status, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Report
	for rows.Next() {
		r, err := scanReport(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *r)
	}
	return out, total, rows.Err()
}

// ReportByID returns the report or nil.
func (s *Store) ReportByID(ctx context.Context, id string) (*Report, error) {
	return scanReport(s.pool.QueryRow(ctx, reportSelect+` WHERE r.id = $1`, id))
}

// ResolveReport sets the status and note. It returns false when the report does not exist.
func (s *Store) ResolveReport(ctx context.Context, id, status, note, staffID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE message_reports
		SET status = $2, note = $3,
		    resolved_by = CASE WHEN $2 = 'open' THEN NULL ELSE $4 END,
		    resolved_at = CASE WHEN $2 = 'open' THEN NULL ELSE now() END
		WHERE id = $1`, id, status, note, staffID)
	return tag.RowsAffected() > 0, err
}

// SortedUnique returns the ids sorted without duplicates.
func SortedUnique(ids []string) []string {
	m := map[string]bool{}
	for _, i := range ids {
		m[i] = true
	}
	out := make([]string, 0, len(m))
	for i := range m {
		out = append(out, i)
	}
	sort.Strings(out)
	return out
}
