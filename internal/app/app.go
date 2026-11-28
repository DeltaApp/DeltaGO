// Package app defines the dependencies shared by every route handler.
package app

import (
	"github.com/redis/go-redis/v9"

	"deltaapp.net/server/internal/auth"
	"deltaapp.net/server/internal/config"
	"deltaapp.net/server/internal/gif"
	"deltaapp.net/server/internal/metrics"
	"deltaapp.net/server/internal/store"
	"deltaapp.net/server/internal/ws"
)

// Deps bundles the services handlers need. It is built once in main.
type Deps struct {
	Cfg     *config.Config
	Store   *store.Store
	Auth    *auth.Service
	Tokens  *auth.Manager
	Hub     *ws.Hub
	Redis   *redis.Client
	Gif     *gif.Service
	Metrics *metrics.Registry // nil-safe: recording is a no-op when nil
}
