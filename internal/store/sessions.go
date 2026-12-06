package store

import (
	"bytes"
	"context"
	"time"
)

// Session is one signed-in client (a browser profile or an app install).
type Session struct {
	ID         string
	UserID     string
	Mode       string // "cookie" or "token"
	UserAgent  string
	CreatedAt  time.Time
	LastUsedAt time.Time
	ExpiresAt  time.Time // idle expiry; moves forward on every refresh
	// Sealed is set by RotateRefresh on RotateGrace: the current refresh token,
	// encrypted, to hand out again. It is nil when it is no longer available.
	Sealed []byte
}

// maxLiveSessions caps how many live sessions one user can hold; creating one
// more ends the least recently used. It keeps a leaked password from filling
// the table.
const maxLiveSessions = 25

// RotateOutcome says what RotateRefresh did.
type RotateOutcome int

const (
	// RotateInvalid: unknown, expired or revoked session, or wrong mode.
	RotateInvalid RotateOutcome = iota
	// RotateOK: the token was current and has been replaced by the new one.
	RotateOK
	// RotateGrace: the token was the one just replaced, presented again within
	// the grace period (a retry after a lost answer, or a second tab). Nothing
	// was replaced; the caller hands out the same new refresh token again
	// (Session.Sealed) so the retry ends in the same state as the first try.
	RotateGrace
	// RotateReuse: an old token came back after the grace period. The session
	// has been revoked, because the token has most likely been stolen.
	RotateReuse
)

// CreateSession stores a new session holding the hash of its first refresh
// token. idle is how long it lives without use, max how long in total; both
// are counted on the database clock. It fills in the time fields of sess.
func (s *Store) CreateSession(ctx context.Context, sess *Session, refreshHash []byte, idle time.Duration, max time.Duration) error {
	if max < idle {
		idle = max
	}
	err := s.pool.QueryRow(ctx, `
		INSERT INTO sessions (id, user_id, mode, refresh_hash, user_agent, expires_at, max_expires_at)
		VALUES ($1, $2, $3, $4, $5, now() + make_interval(secs => $6), now() + make_interval(secs => $7))
		RETURNING created_at, last_used_at, expires_at`,
		sess.ID, sess.UserID, sess.Mode, refreshHash, sess.UserAgent, idle.Seconds(), max.Seconds(),
	).Scan(&sess.CreatedAt, &sess.LastUsedAt, &sess.ExpiresAt)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE sessions SET revoked_at = now()
		 WHERE user_id = $1 AND revoked_at IS NULL
		   AND id NOT IN (SELECT id FROM sessions
		                   WHERE user_id = $1 AND revoked_at IS NULL
		                   ORDER BY last_used_at DESC, created_at DESC LIMIT $2)`,
		sess.UserID, maxLiveSessions)
	return err
}

// RotateRefresh checks a presented refresh token and, when it is the current
// one, replaces it with next (sealed is next encrypted, kept for a retry). mode is where the token came from ("cookie" or
// "token"); a token presented through the other channel is refused without
// touching the session. The row is locked, so two simultaneous refreshes with
// the same token cannot both rotate it.
func (s *Store) RotateRefresh(ctx context.Context, presented, next, sealed []byte, mode string, idle, grace time.Duration) (*Session, RotateOutcome, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, RotateInvalid, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	var (
		sess        Session
		current     []byte
		replay      []byte
		dead        bool
		withinGrace bool
	)
	err = tx.QueryRow(ctx, `
		SELECT id, user_id, mode, user_agent, created_at, last_used_at, expires_at, refresh_hash, replay,
		       revoked_at IS NOT NULL OR expires_at <= now() OR max_expires_at <= now(),
		       rotated_at IS NOT NULL AND rotated_at > now() - make_interval(secs => $2)
		  FROM sessions
		 WHERE refresh_hash = $1 OR prev_hash = $1
		   FOR UPDATE`, presented, grace.Seconds(),
	).Scan(&sess.ID, &sess.UserID, &sess.Mode, &sess.UserAgent, &sess.CreatedAt, &sess.LastUsedAt,
		&sess.ExpiresAt, &current, &replay, &dead, &withinGrace)
	if noRows(err) {
		return nil, RotateInvalid, nil
	}
	if err != nil {
		return nil, RotateInvalid, err
	}
	if dead || sess.Mode != mode {
		return nil, RotateInvalid, nil
	}

	switch {
	case bytes.Equal(current, presented):
		err = tx.QueryRow(ctx, `
			UPDATE sessions
			   SET prev_hash = refresh_hash, refresh_hash = $2, replay = $3, rotated_at = now(), last_used_at = now(),
			       expires_at = LEAST(now() + make_interval(secs => $4), max_expires_at)
			 WHERE id = $1
			RETURNING last_used_at, expires_at`, sess.ID, next, sealed, idle.Seconds(),
		).Scan(&sess.LastUsedAt, &sess.ExpiresAt)
		if err != nil {
			return nil, RotateInvalid, err
		}
		return &sess, RotateOK, tx.Commit(ctx)

	case withinGrace:
		err = tx.QueryRow(ctx, `
			UPDATE sessions
			   SET last_used_at = now(),
			       expires_at = LEAST(now() + make_interval(secs => $2), max_expires_at)
			 WHERE id = $1
			RETURNING last_used_at, expires_at`, sess.ID, idle.Seconds(),
		).Scan(&sess.LastUsedAt, &sess.ExpiresAt)
		if err != nil {
			return nil, RotateInvalid, err
		}
		sess.Sealed = replay
		return &sess, RotateGrace, tx.Commit(ctx)

	default:
		// An old token again: treat it as stolen and end the session. The
		// revocation must be committed even though the caller gets a refusal.
		if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE id = $1`, sess.ID); err != nil {
			return nil, RotateInvalid, err
		}
		return &sess, RotateReuse, tx.Commit(ctx)
	}
}

// RevokeSessionByRefresh ends the session a refresh token (current or just
// replaced) belongs to. It reports whether a live session was found.
func (s *Store) RevokeSessionByRefresh(ctx context.Context, hash []byte) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE sessions SET revoked_at = now()
		 WHERE (refresh_hash = $1 OR prev_hash = $1) AND revoked_at IS NULL`, hash)
	return tag.RowsAffected() > 0, err
}

// RevokeSession ends one of a user's sessions. It reports whether a live
// session of that user was found.
func (s *Store) RevokeSession(ctx context.Context, userID, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE sessions SET revoked_at = now()
		 WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, id, userID)
	return tag.RowsAffected() > 0, err
}

// UserSessions lists a user's live sessions, most recently used first.
func (s *Store) UserSessions(ctx context.Context, userID string) ([]Session, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, mode, user_agent, created_at, last_used_at, expires_at
		  FROM sessions
		 WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now() AND max_expires_at > now()
		 ORDER BY last_used_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var x Session
		if err := rows.Scan(&x.ID, &x.UserID, &x.Mode, &x.UserAgent, &x.CreatedAt, &x.LastUsedAt, &x.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// SweepSessions clears the encrypted retry copies that are past their grace
// period and removes sessions that were revoked or expired more than a week
// ago (kept that week so staff can look at recent sign-ins; they can no longer
// be used). It returns how many sessions it removed.
func (s *Store) SweepSessions(ctx context.Context) (int64, error) {
	if _, err := s.pool.Exec(ctx, `
		UPDATE sessions SET replay = NULL
		 WHERE replay IS NOT NULL AND rotated_at < now() - interval '1 minute'`); err != nil {
		return 0, err
	}
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM sessions
		 WHERE revoked_at < now() - interval '7 days'
		    OR expires_at < now() - interval '7 days'
		    OR max_expires_at < now() - interval '7 days'`)
	return tag.RowsAffected(), err
}
