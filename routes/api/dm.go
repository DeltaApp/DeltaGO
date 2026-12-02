package api

import (
	"net/http"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/e2ee"
	"deltaapp.net/server/internal/format"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/metrics"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/snowflake"
	"deltaapp.net/server/internal/store"
	"deltaapp.net/server/internal/ws"
)

const (
	dmDefaultLimit = 50
	dmMaxLimit     = 100
)

// Direct messages are end-to-end encrypted: the server stores one ciphertext
// "envelope" per receiving device and cannot read any of them. There is no
// plaintext fallback, no read receipt and no per-channel message counter.
func addDMRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.GET("", httpx.RateLimit(30), listDMs(d))
	g.POST("", httpx.RateLimit(20), openDM(d))
	g.GET("/:channelId", httpx.RateLimit(40), getDM(d))
	g.GET("/:channelId/messages", httpx.RateLimit(60), getDMMessages(d))
	g.POST("/:channelId/messages", httpx.RateLimit(120), postDMMessage(d))
	g.DELETE("/:channelId/messages/:messageId", httpx.RateLimit(30), deleteDMMessage(d))
}

// loadDM resolves the DM channel and checks the caller is one of its
// parties. It writes the error response itself and returns ok=false then.
func loadDM(d *app.Deps, c *gin.Context) (*model.Channel, *model.User, bool) {
	user := httpx.CurrentUser(c)
	if user == nil {
		httpx.Fail(c, http.StatusUnauthorized)
		return nil, nil, false
	}
	channel, err := d.Store.ChannelByID(c.Request.Context(), c.Param("channelId"))
	if err != nil {
		httpx.ServerError(c, err)
		return nil, nil, false
	}
	if channel == nil || channel.Type != model.ChannelDM {
		httpx.Fail(c, http.StatusNotFound)
		return nil, nil, false
	}
	// not one of the two parties
	if !channel.HasMember(user.ID) {
		httpx.Fail(c, http.StatusUnauthorized)
		return nil, nil, false
	}
	return channel, user, true
}

// callerDevice reads X-Delta-Device. required=false allows it to be absent
// (returns ""). A device that is not the caller's is a 400.
func callerDevice(d *app.Deps, c *gin.Context, user *model.User, required bool) (string, bool) {
	id := c.GetHeader(httpx.DeviceHeader)
	if id == "" {
		if required {
			httpx.FailMsg(c, http.StatusBadRequest, "Missing "+httpx.DeviceHeader+" header")
			return "", false
		}
		return "", true
	}
	owner, err := d.Store.DeviceOwner(c.Request.Context(), id)
	if err != nil {
		httpx.ServerError(c, err)
		return "", false
	}
	if owner != user.ID {
		httpx.FailMsg(c, http.StatusBadRequest, "Unknown device")
		return "", false
	}
	return id, true
}

func otherParty(ch *model.Channel, self string) string {
	for _, m := range ch.Members {
		if m != self {
			return m
		}
	}
	return ""
}

func listDMs(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		chans, err := d.Store.UserDMChannels(c.Request.Context(), user.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"channels": format.Channels(chans)})
	}
}

// openDM returns the direct-message channel with another user, creating it
// when needed. Both people must share at least one guild.
func openDM(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		var b struct {
			UserID string `json:"userId"`
		}
		if err := c.ShouldBindJSON(&b); err != nil || b.UserID == "" || b.UserID == user.ID {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		ctx := c.Request.Context()
		target, err := d.Store.UserByID(ctx, b.UserID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if target == nil || target.Deleted || target.Disabled {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		share, err := d.Store.SharesGuild(ctx, user.ID, target.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if !share {
			httpx.Fail(c, http.StatusForbidden)
			return
		}
		ch, err := d.Store.DMChannel(ctx, user.ID, target.ID)
		if err != nil || ch == nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, format.ChannelOf(ch))
	}
}

func getDM(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		channel, _, ok := loadDM(d, c)
		if !ok {
			return
		}
		c.JSON(http.StatusOK, format.ChannelOf(channel))
	}
}

// getDMMessages returns the newest messages (oldest first), or the page
// before ?before=<messageId>. ?limit= is 1 to 100 (default 50). Send
// X-Delta-Device to get your device's ciphertext with each message.
func getDMMessages(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		channel, user, ok := loadDM(d, c)
		if !ok {
			return
		}
		deviceID, ok := callerDevice(d, c, user, false)
		if !ok {
			return
		}
		limit := dmDefaultLimit
		if v := c.Query("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > dmMaxLimit {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			limit = n
		}
		ctx := c.Request.Context()
		var msgs []model.Message
		var err error
		if before := c.Query("before"); before != "" {
			if before[0] != 'm' {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			msgs, err = d.Store.MessagesBefore(ctx, channel.ID, nil, before, limit)
		} else {
			msgs, err = d.Store.ChannelMessages(ctx, channel.ID, nil, limit, 0)
		}
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		sort.SliceStable(msgs, func(i, j int) bool {
			if msgs[i].CreatedAt.Equal(msgs[j].CreatedAt) {
				return msgs[i].ID < msgs[j].ID
			}
			return msgs[i].CreatedAt.Before(msgs[j].CreatedAt)
		})
		if deviceID != "" {
			if err := d.Store.AttachCiphertext(ctx, deviceID, msgs); err != nil {
				httpx.ServerError(c, err)
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"messages": format.Messages(msgs), "hasMore": len(msgs) == limit})
	}
}

type envelopeJSON struct {
	DeviceID string `json:"deviceId"`
	Type     int    `json:"type"`
	Body     string `json:"body"`
}

type dmBody struct {
	Envelopes  []envelopeJSON `json:"envelopes"`
	Commitment string         `json:"commitment"`
	ExpiresIn  int64          `json:"expiresIn"` // seconds, 0 = never
}

// postDMMessage stores one ciphertext envelope per device of both people,
// except the sending device. When the list of devices does not match what the
// server has, nothing is stored and the answer is 409 with the missing and
// unexpected device ids so the client can fetch keys and try again.
func postDMMessage(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		channel, user, ok := loadDM(d, c)
		if !ok {
			return
		}
		sender, ok := callerDevice(d, c, user, true)
		if !ok {
			return
		}
		var b dmBody
		// at most one envelope per device of two people
		if err := c.ShouldBindJSON(&b); err != nil || len(b.Envelopes) == 0 || len(b.Envelopes) > 2*e2ee.MaxDevicesPerUser {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		commitment, err := e2ee.DecodeB64(b.Commitment, e2ee.CommitmentBytes)
		if err != nil || len(commitment) != e2ee.CommitmentBytes {
			httpx.FailMsg(c, http.StatusBadRequest, "Invalid commitment")
			return
		}
		var expires *time.Time
		if b.ExpiresIn != 0 {
			if b.ExpiresIn < e2ee.MinDisappearSeconds || b.ExpiresIn > e2ee.MaxDisappearSeconds {
				httpx.FailMsg(c, http.StatusBadRequest, "Invalid expiresIn")
				return
			}
			t := time.Now().Add(time.Duration(b.ExpiresIn) * time.Second).UTC()
			expires = &t
		}

		ctx := c.Request.Context()
		peer := otherParty(channel, user.ID)
		peerUser, err := d.Store.UserByID(ctx, peer)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if peerUser == nil || peerUser.Deleted || peerUser.Disabled {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		devs, err := d.Store.DevicesOfUsers(ctx, []string{user.ID, peer})
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if len(devs[peer]) == 0 {
			c.JSON(http.StatusConflict, gin.H{"message": "Recipient has no registered devices", "missing": []string{}, "extra": []string{}})
			return
		}
		var expected []string
		for _, id := range append(slices.Clone(devs[user.ID]), devs[peer]...) {
			if id != sender {
				expected = append(expected, id)
			}
		}

		envs := make([]store.Envelope, 0, len(b.Envelopes))
		got := make([]string, 0, len(b.Envelopes))
		for _, e := range b.Envelopes {
			body, err := e2ee.DecodeB64(e.Body, e2ee.MaxEnvelopeBytes)
			if err != nil || e.Type < 0 || e.Type > 255 || slices.Contains(got, e.DeviceID) {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			got = append(got, e.DeviceID)
			envs = append(envs, store.Envelope{DeviceID: e.DeviceID, Type: e.Type, Body: body})
		}
		missing, extra := diff(expected, got)
		if len(missing) > 0 || len(extra) > 0 {
			c.JSON(http.StatusConflict, gin.H{"message": "Device list is out of date", "missing": missing, "extra": extra})
			return
		}

		id := snowflake.New('m')
		tag := d.Franker.Tag(commitment, id, channel.ID, user.ID)
		msg, err := d.Store.CreateEncryptedMessage(ctx, store.NewEncryptedMessage{
			ID: id, ChannelID: channel.ID, Author: user, Envelopes: envs,
			Commitment: commitment, Tag: tag, ExpiresAt: expires,
		})
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusCreated, format.MessageOf(msg))
		d.Metrics.Inc(metrics.Messages, "event", "created")

		// each device receives only its own ciphertext
		for _, e := range envs {
			m := *msg
			m.Ciphertext = &model.Ciphertext{DeviceID: e.DeviceID, Type: e.Type, Body: e.Body}
			d.Hub.Emit(e.DeviceID, ws.Event{Op: ws.OpMessageCreate, D: format.MessageOf(&m)})
		}
	}
}

// diff returns the ids in want that are not in got, and those in got that are not in want.
func diff(want, got []string) (missing, extra []string) {
	missing, extra = []string{}, []string{}
	for _, w := range want {
		if !slices.Contains(got, w) {
			missing = append(missing, w)
		}
	}
	for _, g := range got {
		if !slices.Contains(want, g) {
			extra = append(extra, g)
		}
	}
	return
}

// deleteDMMessage lets the author delete a message for both people.
func deleteDMMessage(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		channel, user, ok := loadDM(d, c)
		if !ok {
			return
		}
		ctx := c.Request.Context()
		msg, err := d.Store.MessageByID(ctx, nil, channel.ID, c.Param("messageId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if msg == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		if msg.Author.ID != user.ID {
			httpx.Fail(c, http.StatusForbidden)
			return
		}
		if err := d.Store.DeleteMessage(ctx, msg); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
		d.Metrics.Inc(metrics.Messages, "event", "deleted")
		d.Hub.EmitMany(channel.Members, ws.Event{Op: ws.OpMessageDelete, D: gin.H{"id": msg.ID, "channelId": channel.ID}})
	}
}
