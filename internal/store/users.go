package store

import (
	"context"
	"fmt"

	"deltaapp.net/server/internal/model"
)

const userCols = `id, username, handle, avatar, roles, password, disabled, deleted, bot, system, token`

func scanUser(row scanner) (*model.User, error) {
	var u model.User
	err := row.Scan(&u.ID, &u.Username, &u.Handle, &u.Avatar, &u.Roles, &u.Password,
		&u.Disabled, &u.Deleted, &u.Bot, &u.System, &u.Token)
	if err != nil {
		if noRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return &u, nil
}

func (s *Store) usersWhere(ctx context.Context, where string, arg any) ([]model.User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userCols+` FROM users WHERE `+where+` ORDER BY id`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// UserByID returns the user or nil.
func (s *Store) UserByID(ctx context.Context, id string) (*model.User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, id))
}

// UserByUsernameOrHandle returns the first user matching either value.
// Empty arguments are ignored; with both empty the result is nil.
func (s *Store) UserByUsernameOrHandle(ctx context.Context, username, handle string) (*model.User, error) {
	if username == "" && handle == "" {
		return nil, nil
	}
	return scanUser(s.pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users
		 WHERE ($1 <> '' AND username = $1) OR ($2 <> '' AND handle = $2)
		 LIMIT 1`, username, handle))
}

// UsersByIDs returns the users with the given ids. Deleted users are never returned.
func (s *Store) UsersByIDs(ctx context.Context, ids []string) ([]model.User, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return s.usersWhere(ctx, `NOT deleted AND id = ANY($1)`, ids)
}

// UsersByUsernames returns the users with the given usernames. Deleted users are never returned.
func (s *Store) UsersByUsernames(ctx context.Context, names []string) ([]model.User, error) {
	if len(names) == 0 {
		return nil, nil
	}
	return s.usersWhere(ctx, `NOT deleted AND username = ANY($1)`, names)
}

// CreateUser inserts the user and, when defaultGuildID is set and exists,
// adds them to that guild in the same transaction.
func (s *Store) CreateUser(ctx context.Context, u *model.User, defaultGuildID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	_, err = tx.Exec(ctx,
		`INSERT INTO users (`+userCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		u.ID, u.Username, u.Handle, u.Avatar, u.Roles, u.Password,
		u.Disabled, u.Deleted, u.Bot, u.System, u.Token)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrConflict
		}
		return fmt.Errorf("store: inserting user: %w", err)
	}

	if defaultGuildID != "" {
		if _, err := tx.Exec(ctx,
			`INSERT INTO guild_members (guild_id, user_id)
			 SELECT id, $2 FROM guilds WHERE id = $1
			 ON CONFLICT DO NOTHING`, defaultGuildID, u.ID); err != nil {
			return fmt.Errorf("store: joining default guild: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// SetUserToken stores the user's current auth token.
func (s *Store) SetUserToken(ctx context.Context, id, token string) error {
	_, err := s.pool.Exec(ctx, `UPDATE users SET token = $2 WHERE id = $1`, id, token)
	return err
}

// SoftDeleteUser marks the account deleted and disabled but keeps the row so
// existing messages still resolve their author.
func (s *Store) SoftDeleteUser(ctx context.Context, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `UPDATE users SET deleted = true, disabled = true WHERE id = $1`, id); err != nil {
		return err
	}
	// a deleted account keeps no encryption keys and no backup
	if _, err := tx.Exec(ctx, `DELETE FROM devices WHERE user_id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM key_backups WHERE user_id = $1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UpdateUserProfile changes the username and/or avatar (nil keeps the value).
// ErrConflict means the username is taken.
func (s *Store) UpdateUserProfile(ctx context.Context, id string, username, avatar *string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE users SET username = COALESCE($2, username), avatar = COALESCE($3, avatar) WHERE id = $1`,
		id, username, avatar)
	if isUniqueViolation(err) {
		return ErrConflict
	}
	return err
}
