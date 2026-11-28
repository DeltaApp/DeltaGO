package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/auth"
	"deltaapp.net/server/internal/config"
	"deltaapp.net/server/internal/rediscache"
	"deltaapp.net/server/internal/store"
	"deltaapp.net/server/internal/tenor"
	"deltaapp.net/server/internal/ws"
	"deltaapp.net/server/routes"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("server failed: %v", err)
	}
}

func run() error {
	// A .env file is optional; real environment variables always win.
	if err := config.LoadDotEnv(".env"); err != nil {
		return fmt.Errorf("loading .env: %w", err)
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("invalid configuration:\n%w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// PostgreSQL
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	slog.Info("connected to database")

	// Redis (Tenor response cache)
	redisOpts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return fmt.Errorf("parsing REDIS_URL: %w", err)
	}
	rdb := redis.NewClient(redisOpts)
	defer rdb.Close()
	if err := rdb.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("connecting to redis: %w", err)
	}
	slog.Info("connected to redis")

	tokens, err := auth.NewManager(cfg.JWTSecret)
	if err != nil {
		return err
	}
	hub := ws.NewHub()
	deps := &app.Deps{
		Cfg:    cfg,
		Store:  st,
		Tokens: tokens,
		Auth:   &auth.Service{Tokens: tokens, Users: st},
		Hub:    hub,
		Redis:  rdb,
		Tenor:  tenor.New(cfg.TenorAPIKey, rediscache.New(rdb)),
	}

	// Create a Gin router with default middleware (logger and recovery)
	r := gin.Default()
	if err := r.SetTrustedProxies(nil); err != nil {
		return err
	}
	r.TrustedPlatform = gin.PlatformCloudflare

	// Setup application routes
	routes.GetRoutes(r, deps)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	slog.Info("server is running", "port", cfg.Port)

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	// Graceful shutdown: tell websocket clients first (hijacked connections
	// are not tracked by http.Server), then drain in-flight requests.
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	hub.CloseAll()
	return srv.Shutdown(shutdownCtx)
}
