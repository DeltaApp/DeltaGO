package store

import (
	"context"
)

// LoadGIFOverride returns the stored GIF settings override, or nil.
func (s *Store) LoadGIFOverride(ctx context.Context) ([]byte, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT settings FROM gif_settings WHERE id = 1`).Scan(&raw)
	if err != nil {
		if noRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return raw, nil
}

// SaveGIFOverride stores the override and who changed it.
func (s *Store) SaveGIFOverride(ctx context.Context, raw []byte, userID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO gif_settings (id, settings, updated_by, updated_at)
		VALUES (1, $1, $2, now())
		ON CONFLICT (id) DO UPDATE
		SET settings = EXCLUDED.settings, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		raw, userID)
	return err
}

// ClearGIFOverride removes the override.
func (s *Store) ClearGIFOverride(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM gif_settings WHERE id = 1`)
	return err
}

// Counts holds table sizes for the metrics exporter.
type Counts struct{ Users, Guilds, Messages int64 }

// Counts returns how many users, guilds and messages exist.
func (s *Store) Counts(ctx context.Context) (Counts, error) {
	var c Counts
	err := s.pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM users WHERE NOT deleted),
		       (SELECT count(*) FROM guilds WHERE NOT deleted),
		       (SELECT count(*) FROM messages)`).Scan(&c.Users, &c.Guilds, &c.Messages)
	return c, err
}
