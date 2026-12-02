package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/e2ee"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/store"
)

// addKeyRoutes registers device registration, prekey upload, the key
// directory and the encrypted key backup. The server only stores public keys
// and an opaque backup blob: it never interprets them.
func addKeyRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.POST("/devices", httpx.RateLimit(10), registerDevice(d))
	g.GET("/devices", httpx.RateLimit(30), listDevices(d))
	g.PUT("/devices/:deviceId/keys", httpx.RateLimit(30), refreshKeys(d))
	g.DELETE("/devices/:deviceId", httpx.RateLimit(10), removeDevice(d))
	g.GET("/users/:userId/keys", httpx.RateLimit(60), userKeys(d))

	g.PUT("/keys/backup", httpx.RateLimit(10), putBackup(d))
	g.GET("/keys/backup", httpx.RateLimit(10), getBackup(d))
	g.DELETE("/keys/backup", httpx.RateLimit(10), deleteBackup(d))
}

type signedKeyJSON struct {
	ID        int32  `json:"id"`
	PublicKey string `json:"publicKey"`
	Signature string `json:"signature"`
}

type oneTimeKeyJSON struct {
	ID        int32  `json:"id"`
	PublicKey string `json:"publicKey"`
}

type deviceBody struct {
	Name           string           `json:"name"`
	RegistrationID int32            `json:"registrationId"`
	IdentityKey    string           `json:"identityKey"`
	SignedPreKey   *signedKeyJSON   `json:"signedPreKey"`
	KyberPreKey    *signedKeyJSON   `json:"kyberPreKey"`
	OneTimePreKeys []oneTimeKeyJSON `json:"oneTimePreKeys"`
}

func (k *signedKeyJSON) decode() (*store.SignedKey, bool) {
	if k == nil {
		return nil, false
	}
	pub, err1 := e2ee.DecodeB64(k.PublicKey, e2ee.MaxKeyBytes)
	sig, err2 := e2ee.DecodeB64(k.Signature, e2ee.MaxKeyBytes)
	if err1 != nil || err2 != nil || k.ID < 0 {
		return nil, false
	}
	return &store.SignedKey{ID: k.ID, PublicKey: pub, Signature: sig}, true
}

func decodeOneTime(in []oneTimeKeyJSON) ([]store.OneTimeKey, bool) {
	if len(in) > e2ee.MaxOneTimePreKeys {
		return nil, false
	}
	out := make([]store.OneTimeKey, 0, len(in))
	for _, k := range in {
		pub, err := e2ee.DecodeB64(k.PublicKey, e2ee.MaxKeyBytes)
		if err != nil || k.ID < 0 {
			return nil, false
		}
		out = append(out, store.OneTimeKey{ID: k.ID, PublicKey: pub})
	}
	return out, true
}

func deviceView(dv *store.Device, otkCount int) gin.H {
	h := gin.H{
		"id": dv.ID, "name": dv.Name, "registrationId": dv.RegistrationID,
		"identityKey": e2ee.EncodeB64(dv.IdentityKey),
		"signedPreKey": signedKeyJSON{ID: dv.SignedPreKey.ID,
			PublicKey: e2ee.EncodeB64(dv.SignedPreKey.PublicKey), Signature: e2ee.EncodeB64(dv.SignedPreKey.Signature)},
		"createdAt": dv.CreatedAt, "lastSeenAt": dv.LastSeenAt,
	}
	if dv.KyberPreKey != nil {
		h["kyberPreKey"] = signedKeyJSON{ID: dv.KyberPreKey.ID,
			PublicKey: e2ee.EncodeB64(dv.KyberPreKey.PublicKey), Signature: e2ee.EncodeB64(dv.KyberPreKey.Signature)}
	}
	if otkCount >= 0 {
		h["oneTimePreKeyCount"] = otkCount
	}
	return h
}

func registerDevice(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		var b deviceBody
		if err := c.ShouldBindJSON(&b); err != nil || len(b.Name) > 64 || b.RegistrationID < 0 {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		ik, err := e2ee.DecodeB64(b.IdentityKey, e2ee.MaxKeyBytes)
		spk, ok := b.SignedPreKey.decode()
		otks, ok2 := decodeOneTime(b.OneTimePreKeys)
		if err != nil || !ok || !ok2 {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		in := store.NewDevice{UserID: user.ID, Name: b.Name, RegistrationID: b.RegistrationID,
			IdentityKey: ik, SignedPreKey: *spk, OneTimePreKeys: otks}
		if b.KyberPreKey != nil {
			kpk, ok := b.KyberPreKey.decode()
			if !ok {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			in.KyberPreKey = kpk
		}
		dv, err := d.Store.CreateDevice(c.Request.Context(), in)
		switch {
		case errors.Is(err, store.ErrTooManyDevices):
			httpx.FailMsg(c, http.StatusConflict, "Too many devices")
		case err != nil:
			httpx.ServerError(c, err)
		default:
			c.JSON(http.StatusCreated, deviceView(dv, len(otks)))
		}
	}
}

func listDevices(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		devs, err := d.Store.UserDevices(ctx, user.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		out := make([]gin.H, 0, len(devs))
		for i := range devs {
			n, err := d.Store.OneTimePreKeyCount(ctx, devs[i].ID)
			if err != nil {
				httpx.ServerError(c, err)
				return
			}
			out = append(out, deviceView(&devs[i], n))
		}
		c.JSON(http.StatusOK, gin.H{"devices": out})
	}
}

// ownDevice loads the device in the URL and checks it belongs to the caller.
// Someone else's device is reported as not found.
func ownDevice(d *app.Deps, c *gin.Context) (*store.Device, bool) {
	user := httpx.CurrentUser(c)
	if user == nil {
		httpx.Fail(c, http.StatusUnauthorized)
		return nil, false
	}
	dv, err := d.Store.DeviceByID(c.Request.Context(), c.Param("deviceId"))
	if err != nil {
		httpx.ServerError(c, err)
		return nil, false
	}
	if dv == nil || dv.UserID != user.ID {
		httpx.Fail(c, http.StatusNotFound)
		return nil, false
	}
	return dv, true
}

type refreshBody struct {
	SignedPreKey   *signedKeyJSON   `json:"signedPreKey"`
	KyberPreKey    *signedKeyJSON   `json:"kyberPreKey"`
	OneTimePreKeys []oneTimeKeyJSON `json:"oneTimePreKeys"`
}

func refreshKeys(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		dv, ok := ownDevice(d, c)
		if !ok {
			return
		}
		var b refreshBody
		if err := c.ShouldBindJSON(&b); err != nil {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		var spk, kpk *store.SignedKey
		if b.SignedPreKey != nil {
			if spk, ok = b.SignedPreKey.decode(); !ok {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
		}
		if b.KyberPreKey != nil {
			if kpk, ok = b.KyberPreKey.decode(); !ok {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
		}
		otks, ok := decodeOneTime(b.OneTimePreKeys)
		if !ok {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		ctx := c.Request.Context()
		if err := d.Store.RefreshDeviceKeys(ctx, dv.ID, spk, kpk, otks); err != nil {
			httpx.ServerError(c, err)
			return
		}
		n, err := d.Store.OneTimePreKeyCount(ctx, dv.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"oneTimePreKeyCount": n})
	}
}

func removeDevice(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		dv, ok := ownDevice(d, c)
		if !ok {
			return
		}
		if _, err := d.Store.DeleteDevice(c.Request.Context(), dv.UserID, dv.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// userKeys returns one prekey bundle per device of the user. Each call uses
// up one one-time prekey per device, so callers should cache the session.
// Only people who share a guild (or the user themself) may ask.
func userKeys(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		target, err := d.Store.UserByID(ctx, c.Param("userId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if target == nil || target.Disabled || target.Deleted {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		if target.ID != user.ID {
			share, err := d.Store.SharesGuild(ctx, user.ID, target.ID)
			if err != nil {
				httpx.ServerError(c, err)
				return
			}
			if !share {
				httpx.Fail(c, http.StatusForbidden)
				return
			}
		}
		bundles, err := d.Store.DeviceBundles(ctx, target.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		out := make([]gin.H, 0, len(bundles))
		for i := range bundles {
			dv := bundles[i].Device
			h := gin.H{
				"deviceId": dv.ID, "registrationId": dv.RegistrationID,
				"identityKey": e2ee.EncodeB64(dv.IdentityKey),
				"signedPreKey": signedKeyJSON{ID: dv.SignedPreKey.ID,
					PublicKey: e2ee.EncodeB64(dv.SignedPreKey.PublicKey), Signature: e2ee.EncodeB64(dv.SignedPreKey.Signature)},
			}
			if dv.KyberPreKey != nil {
				h["kyberPreKey"] = signedKeyJSON{ID: dv.KyberPreKey.ID,
					PublicKey: e2ee.EncodeB64(dv.KyberPreKey.PublicKey), Signature: e2ee.EncodeB64(dv.KyberPreKey.Signature)}
			}
			if k := bundles[i].OneTimeKey; k != nil {
				h["oneTimePreKey"] = oneTimeKeyJSON{ID: k.ID, PublicKey: e2ee.EncodeB64(k.PublicKey)}
			}
			out = append(out, h)
		}
		c.JSON(http.StatusOK, gin.H{"userId": target.ID, "devices": out})
	}
}

type backupBody struct {
	Version int32  `json:"version"`
	Blob    string `json:"blob"`
}

func putBackup(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		var b backupBody
		if err := c.ShouldBindJSON(&b); err != nil || b.Version < 1 {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		blob, err := e2ee.DecodeB64(b.Blob, e2ee.MaxBackupBytes)
		if err != nil {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		if err := d.Store.PutKeyBackup(c.Request.Context(), user.ID, b.Version, blob); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func getBackup(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		b, err := d.Store.GetKeyBackup(c.Request.Context(), user.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if b == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		c.JSON(http.StatusOK, gin.H{"version": b.Version, "blob": e2ee.EncodeB64(b.Blob),
			"updatedAt": b.UpdatedAt.Format(time.RFC3339)})
	}
}

func deleteBackup(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		if err := d.Store.DeleteKeyBackup(c.Request.Context(), user.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}
