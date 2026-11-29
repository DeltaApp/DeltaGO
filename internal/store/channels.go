package store

import (
	"context"

	"deltaapp.net/server/internal/model"
)

const channelSelect = `SELECT c.id, c.guild_id, c.name, c.type, c.permissions, c.messages, c.sticky_message_id,
	COALESCE((SELECT array_agg(cm.user_id ORDER BY cm.user_id)
	          FROM channel_members cm JOIN users cu ON cu.id = cm.user_id AND NOT cu.deleted
	          WHERE cm.channel_id = c.id), '{}'::text[])
	FROM channels c`

func scanChannel(row scanner) (*model.Channel, error) {
	var c model.Channel
	var typ int
	err := row.Scan(&c.ID, &c.GuildID, &c.Name, &typ, &c.Permissions, &c.Messages, &c.StickyID, &c.Members)
	if err != nil {
		if noRows(err) {
			return nil, nil
		}
		return nil, err
	}
	c.Type = model.ChannelType(typ)
	return &c, nil
}

func (s *Store) channelsWhere(ctx context.Context, where string, args ...any) ([]model.Channel, error) {
	rows, err := s.pool.Query(ctx, channelSelect+` WHERE `+where+` ORDER BY c.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Channel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.attachSticky(ctx, out)
}

// attachSticky loads sticky messages (with authors) for channels that have one.
func (s *Store) attachSticky(ctx context.Context, channels []model.Channel) error {
	var ids []string
	for _, c := range channels {
		if c.StickyID != nil {
			ids = append(ids, *c.StickyID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	msgs, err := s.messagesWhere(ctx, `m.id = ANY($1)`, `m.id`, 0, ids)
	if err != nil {
		return err
	}
	byID := make(map[string]*model.Message, len(msgs))
	for i := range msgs {
		byID[msgs[i].ID] = &msgs[i]
	}
	for i := range channels {
		if channels[i].StickyID != nil {
			channels[i].Sticky = byID[*channels[i].StickyID]
		}
	}
	return nil
}

// ChannelByID returns the channel (with members and sticky message) or nil.
func (s *Store) ChannelByID(ctx context.Context, id string) (*model.Channel, error) {
	chans, err := s.channelsWhere(ctx, `c.id = $1`, id)
	if err != nil || len(chans) == 0 {
		return nil, err
	}
	return &chans[0], nil
}

// ChannelsByIDs returns the channels with the given ids.
func (s *Store) ChannelsByIDs(ctx context.Context, ids []string) ([]model.Channel, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return s.channelsWhere(ctx, `c.id = ANY($1)`, ids)
}

// GuildChannels returns every channel of a guild.
func (s *Store) GuildChannels(ctx context.Context, guildID string) ([]model.Channel, error) {
	return s.channelsWhere(ctx, `c.guild_id = $1`, guildID)
}
