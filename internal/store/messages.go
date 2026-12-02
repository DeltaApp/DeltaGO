package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/snowflake"
)

const messageSelect = `SELECT m.id, m.content, m.embeds, m.system, m.channel_id, m.guild_id, m.ephemeral,
	-- mentioned users who were deleted are shown under the anonymous name
	COALESCE((SELECT jsonb_object_agg(e.key, CASE WHEN du.deleted THEN to_jsonb('deleted'::text) ELSE e.value END)
	          FROM jsonb_each(m.mentions) e LEFT JOIN users du ON du.id = e.key), '{}'::jsonb),
	m.created_at, m.encrypted, m.expires_at, m.franking_tag,
	u.id, u.username, u.handle, u.avatar, u.roles, u.disabled, u.deleted, u.bot, u.system
	FROM messages m
	JOIN users u ON u.id = m.author_id AND (m.expires_at IS NULL OR m.expires_at > now())`

// Order clauses are constants: they are concatenated into SQL, never user input.
const (
	orderAsc  = `m.created_at ASC, m.id ASC`
	orderDesc = `m.created_at DESC, m.id DESC`
)

func scanMessage(row scanner) (*model.Message, error) {
	var m model.Message
	var a model.User
	err := row.Scan(&m.ID, &m.Content, &m.Embeds, &m.System, &m.ChannelID, &m.GuildID, &m.Ephemeral,
		&m.Mentions, &m.CreatedAt, &m.Encrypted, &m.ExpiresAt, &m.FrankingTag,
		&a.ID, &a.Username, &a.Handle, &a.Avatar, &a.Roles, &a.Disabled, &a.Deleted, &a.Bot, &a.System)
	if err != nil {
		if noRows(err) {
			return nil, nil
		}
		return nil, err
	}
	m.Author = &a
	return &m, nil
}

// messagesWhere runs the shared message query. limit <= 0 means no limit.
func (s *Store) messagesWhere(ctx context.Context, where, order string, limit int, args ...any) ([]model.Message, error) {
	q := messageSelect + ` WHERE ` + where + ` ORDER BY ` + order
	if limit > 0 {
		q += fmt.Sprintf(` LIMIT %d`, limit)
	}
	return s.queryMessages(ctx, q, args...)
}

func (s *Store) queryMessages(ctx context.Context, q string, args ...any) ([]model.Message, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// MessageByID returns one message, scoped to its guild (nil for DMs) and
// channel, or nil when there is no match.
func (s *Store) MessageByID(ctx context.Context, guildID *string, channelID, id string) (*model.Message, error) {
	return scanMessage(s.pool.QueryRow(ctx,
		messageSelect+` WHERE m.id = $1 AND m.channel_id = $2 AND m.guild_id IS NOT DISTINCT FROM $3`,
		id, channelID, guildID))
}

// NewMessage is the input for CreateMessage.
type NewMessage struct {
	Content   string
	Embeds    []model.Embed
	Author    *model.User
	ChannelID string
	GuildID   *string
	Ephemeral bool // honoured only for bot authors
	Mentions  map[string]string
}

// CreateMessage stores a message, marks it read by its author and bumps the
// channel's message counter, all in one transaction.
func (s *Store) CreateMessage(ctx context.Context, in NewMessage) (*model.Message, error) {
	embeds := in.Embeds
	if embeds == nil {
		embeds = []model.Embed{}
	}
	mentions := in.Mentions
	if mentions == nil {
		mentions = map[string]string{}
	}
	m := &model.Message{
		ID:        snowflake.New('m'),
		Content:   in.Content,
		Embeds:    embeds,
		System:    in.Author.System,
		Author:    in.Author,
		ChannelID: in.ChannelID,
		GuildID:   in.GuildID,
		Ephemeral: in.Author.Bot && in.Ephemeral,
		Mentions:  mentions,
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if err := tx.QueryRow(ctx,
		`INSERT INTO messages (id, channel_id, guild_id, author_id, content, embeds, system, ephemeral, mentions)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING created_at`,
		m.ID, m.ChannelID, m.GuildID, in.Author.ID, m.Content, m.Embeds, m.System, m.Ephemeral, m.Mentions,
	).Scan(&m.CreatedAt); err != nil {
		return nil, fmt.Errorf("store: inserting message: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO message_reads (message_id, user_id) VALUES ($1,$2)`, m.ID, in.Author.ID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE channels SET messages = messages + 1 WHERE id = $1`, m.ChannelID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return m, nil
}

// DeleteMessage removes the message and decrements the channel counter.
func (s *Store) DeleteMessage(ctx context.Context, m *model.Message) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	tag, err := tx.Exec(ctx, `DELETE FROM messages WHERE id = $1`, m.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		if _, err := tx.Exec(ctx,
			`UPDATE channels SET messages = GREATEST(messages - 1, 0) WHERE id = $1`, m.ChannelID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ChannelMessages returns one page of a channel's history in ascending
// order. offset counts messages back from the newest, so offset 0 with
// limit 100 is the latest 100 messages.
func (s *Store) ChannelMessages(ctx context.Context, channelID string, guildID *string, limit, offset int) ([]model.Message, error) {
	q := messageSelect +
		` WHERE m.channel_id = $1 AND m.guild_id IS NOT DISTINCT FROM $2
		  ORDER BY ` + orderDesc + fmt.Sprintf(` LIMIT %d OFFSET %d`, limit, offset)
	msgs, err := s.queryMessages(ctx, q, channelID, guildID)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

// anchorTime returns the creation time of the message used as a pagination
// cursor. If that message no longer exists (e.g. it was deleted), the time
// embedded in its snowflake id is used instead, so cursors keep working.
func (s *Store) anchorTime(ctx context.Context, channelID, id string) (time.Time, error) {
	var t time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT created_at FROM messages WHERE id = $1 AND channel_id = $2`, id, channelID).Scan(&t)
	if err == nil {
		return t, nil
	}
	if !noRows(err) {
		return time.Time{}, err
	}
	return time.Unix(snowflake.Timestamp(id), 0), nil
}

// idRange selects messages positioned relative to a cursor message.
//
// Snowflake ids are NOT chronological within one second (their low 12 bits
// are random), so ordering and comparison use (created_at, id) like the
// ORDER BY clauses do. Comparing ids alone returns wrong pages.
func (s *Store) idRange(ctx context.Context, op, order, channelID string, guildID *string, id string, limit int) ([]model.Message, error) {
	at, err := s.anchorTime(ctx, channelID, id)
	if err != nil {
		return nil, err
	}
	return s.messagesWhere(ctx,
		`m.channel_id = $1 AND m.guild_id IS NOT DISTINCT FROM $2 AND (m.created_at, m.id) `+op+` ($3, $4)`,
		order, limit, channelID, guildID, at, id)
}

// MessagesAfter returns up to limit messages after the afterID message, oldest first.
func (s *Store) MessagesAfter(ctx context.Context, channelID string, guildID *string, afterID string, limit int) ([]model.Message, error) {
	return s.idRange(ctx, ">", orderAsc, channelID, guildID, afterID, limit)
}

// MessagesFrom returns up to limit messages from the fromID message (inclusive), oldest first.
func (s *Store) MessagesFrom(ctx context.Context, channelID string, guildID *string, fromID string, limit int) ([]model.Message, error) {
	return s.idRange(ctx, ">=", orderAsc, channelID, guildID, fromID, limit)
}

// MessagesBefore returns up to limit messages before the beforeID message, newest first.
func (s *Store) MessagesBefore(ctx context.Context, channelID string, guildID *string, beforeID string, limit int) ([]model.Message, error) {
	return s.idRange(ctx, "<", orderDesc, channelID, guildID, beforeID, limit)
}

// UnreadCounts returns the number of unread messages per channel for the
// channels the user is an explicit member of, within guilds they belong to.
func (s *Store) UnreadCounts(ctx context.Context, userID string) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, strings.TrimSpace(`
		SELECT m.channel_id, count(*)
		FROM messages m
		JOIN channels c ON c.id = m.channel_id
		JOIN channel_members cm ON cm.channel_id = c.id AND cm.user_id = $1
		WHERE NOT m.encrypted AND c.guild_id IN (SELECT guild_id FROM guild_members WHERE user_id = $1)
		  AND NOT EXISTS (SELECT 1 FROM message_reads r WHERE r.message_id = m.id AND r.user_id = $1)
		GROUP BY m.channel_id`), userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var ch string
		var n int
		if err := rows.Scan(&ch, &n); err != nil {
			return nil, err
		}
		out[ch] = n
	}
	return out, rows.Err()
}
