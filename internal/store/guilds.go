package store

import (
	"context"
	"fmt"

	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/snowflake"
)

const guildSelect = `SELECT g.id, g.name, g.icon, g.owner_id, g.deleted,
	(SELECT count(*) FROM guild_members gm JOIN users gu ON gu.id = gm.user_id AND NOT gu.deleted WHERE gm.guild_id = g.id)
	FROM guilds g`

func scanGuild(row scanner) (*model.Guild, error) {
	var g model.Guild
	err := row.Scan(&g.ID, &g.Name, &g.Icon, &g.OwnerID, &g.Deleted, &g.MemberCount)
	if err != nil {
		if noRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return &g, nil
}

// GuildByID returns the guild with its member count, or nil. Members and
// channels are not loaded; see GuildFull.
func (s *Store) GuildByID(ctx context.Context, id string) (*model.Guild, error) {
	return scanGuild(s.pool.QueryRow(ctx, guildSelect+` WHERE g.id = $1`, id))
}

// GuildFull returns the guild with its member ids and channels, or nil.
func (s *Store) GuildFull(ctx context.Context, id string) (*model.Guild, error) {
	g, err := s.GuildByID(ctx, id)
	if err != nil || g == nil {
		return nil, err
	}
	guilds := []model.Guild{*g}
	if err := s.loadGuildDetails(ctx, guilds); err != nil {
		return nil, err
	}
	return &guilds[0], nil
}

// GuildsForUser returns every guild the user belongs to, fully loaded.
func (s *Store) GuildsForUser(ctx context.Context, userID string) ([]model.Guild, error) {
	rows, err := s.pool.Query(ctx, guildSelect+
		` WHERE g.id IN (SELECT guild_id FROM guild_members WHERE user_id = $1) ORDER BY g.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var guilds []model.Guild
	for rows.Next() {
		g, err := scanGuild(rows)
		if err != nil {
			return nil, err
		}
		guilds = append(guilds, *g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return guilds, s.loadGuildDetails(ctx, guilds)
}

// loadGuildDetails fills Members and Channels for the given guilds.
func (s *Store) loadGuildDetails(ctx context.Context, guilds []model.Guild) error {
	if len(guilds) == 0 {
		return nil
	}
	ids := make([]string, len(guilds))
	index := make(map[string]int, len(guilds))
	for i, g := range guilds {
		ids[i] = g.ID
		index[g.ID] = i
	}

	rows, err := s.pool.Query(ctx,
		`SELECT gm.guild_id, gm.user_id FROM guild_members gm JOIN users u ON u.id = gm.user_id AND NOT u.deleted
		 WHERE gm.guild_id = ANY($1) ORDER BY gm.user_id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var gid, uid string
		if err := rows.Scan(&gid, &uid); err != nil {
			return err
		}
		guilds[index[gid]].Members = append(guilds[index[gid]].Members, uid)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()

	chans, err := s.channelsWhere(ctx, `c.guild_id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	for _, c := range chans {
		if c.GuildID != nil {
			i := index[*c.GuildID]
			guilds[i].Channels = append(guilds[i].Channels, c)
		}
	}
	return nil
}

// IsGuildMember reports whether the user belongs to the guild.
func (s *Store) IsGuildMember(ctx context.Context, guildID, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM guild_members WHERE guild_id = $1 AND user_id = $2)`,
		guildID, userID).Scan(&ok)
	return ok, err
}

// GuildMemberIDs returns the ids of every member of the guild, except deleted users.
func (s *Store) GuildMemberIDs(ctx context.Context, guildID string) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT gm.user_id FROM guild_members gm JOIN users u ON u.id = gm.user_id AND NOT u.deleted
		 WHERE gm.guild_id = $1 ORDER BY gm.user_id`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// AddGuildMember adds the user to the guild. It is idempotent.
func (s *Store) AddGuildMember(ctx context.Context, guildID, userID string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO guild_members (guild_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		guildID, userID)
	return err
}

// RemoveGuildMember removes the user from the guild and from the private
// channels of that guild. It is idempotent and reports whether the user was a member.
func (s *Store) RemoveGuildMember(ctx context.Context, guildID, userID string) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `DELETE FROM guild_members WHERE guild_id = $1 AND user_id = $2`, guildID, userID)
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM channel_members WHERE user_id = $2 AND channel_id IN (SELECT id FROM channels WHERE guild_id = $1)`,
		guildID, userID); err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, tx.Commit(ctx)
}

// CountOwnedGuilds counts the guilds the user owns that are not deleted.
func (s *Store) CountOwnedGuilds(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM guilds WHERE owner_id = $1 AND NOT deleted`, userID).Scan(&n)
	return n, err
}

// CreateGuild creates a guild owned by ownerID with the owner as its first
// member and a public "general" text channel, atomically.
func (s *Store) CreateGuild(ctx context.Context, name string, icon *string, ownerID string) (*model.Guild, error) {
	guildID := snowflake.New('g')
	channelID := snowflake.New('c')

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	steps := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO guilds (id, name, icon, owner_id) VALUES ($1,$2,$3,$4)`,
			[]any{guildID, name, icon, ownerID}},
		{`INSERT INTO guild_members (guild_id, user_id) VALUES ($1,$2)`,
			[]any{guildID, ownerID}},
		{`INSERT INTO channels (id, guild_id, name, type, permissions, messages) VALUES ($1,$2,'general',$3,$4,0)`,
			[]any{channelID, guildID, int(model.ChannelText), model.ChannelPermPublic}},
		{`INSERT INTO channel_members (channel_id, user_id) VALUES ($1,$2)`,
			[]any{channelID, ownerID}},
	}
	for _, st := range steps {
		if _, err := tx.Exec(ctx, st.sql, st.args...); err != nil {
			return nil, fmt.Errorf("store: creating guild: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GuildFull(ctx, guildID)
}

// MarkGuildDeleted soft-deletes a guild.
func (s *Store) MarkGuildDeleted(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE guilds SET deleted = true WHERE id = $1`, id)
	return err
}
