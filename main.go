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
	"runtime"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/auth"
	"deltaapp.net/server/internal/cluster"
	"deltaapp.net/server/internal/config"
	"deltaapp.net/server/internal/e2ee"
	"deltaapp.net/server/internal/gif"
	"deltaapp.net/server/internal/metrics"
	"deltaapp.net/server/internal/nsfw"
	"deltaapp.net/server/internal/ratelimit"
	"deltaapp.net/server/internal/rediscache"
	"deltaapp.net/server/internal/store"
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

	// Redis (GIF response cache)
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

	// Cluster: claim a worker slot for snowflake ids and share realtime events
	// and rate limits with the other instances.
	cl, err := cluster.Join(ctx, st, cluster.Options{
		Port: cfg.Port, Name: cfg.NodeName, Addr: cfg.AdvertiseAddr, Worker: cfg.WorkerID, Version: version,
	})
	if err != nil {
		return err
	}
	defer cl.Close(ctx)
	ns := cluster.Namespace(cfg.DatabaseURL)
	ratelimit.SetShared(cluster.NewRedisLimiter(rdb, ns))

	tokens, err := auth.NewManager(cfg.JWTSecret)
	if err != nil {
		return err
	}
	reg := metrics.New(version)
	hub := ws.NewHub()
	hub.Metrics = reg
	bus := cluster.NewBus(rdb, cl.InstanceID(), ns)
	hub.Relay = bus
	go bus.Run(ctx, hub.DeliverRemote)
	gifSvc := gif.New(cfg.GIF, rediscache.New(rdb), st, reg)
	if err := gifSvc.Reload(ctx); err != nil {
		return fmt.Errorf("loading GIF settings: %w", err)
	}
	go gifSvc.Run(ctx, 30*time.Second)
	deps := &app.Deps{
		Cfg:     cfg,
		Store:   st,
		Tokens:  tokens,
		Auth:    &auth.Service{Tokens: tokens, Users: st},
		Hub:     hub,
		Redis:   rdb,
		Cluster: cl,
		Gif:     gifSvc,
		Franker: e2ee.NewFranker(cfg.JWTSecret),
		Metrics: reg,
		NSFW:    nsfw.New(cfg.NSFWScannerURL, 20*time.Second),
	}

	go sweepMessages(ctx, st, cfg.DMRetentionDays)

	registerMetrics(reg, st, rdb)
	var metricsSrv *http.Server
	if cfg.MetricsAddr != "" {
		// A bad address must never stop the chat server: log it and carry on.
		metricsSrv, err = metrics.Serve(cfg.MetricsAddr, cfg.MetricsAllowRemote, cfg.MetricsToken, reg)
		if err != nil {
			slog.Error("metrics exporter disabled", "err", err)
		} else {
			slog.Info("metrics exporter listening", "addr", cfg.MetricsAddr, "token", cfg.MetricsToken != "")
		}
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
		Handler:           routes.Handler(r),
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
	if metricsSrv != nil {
		_ = metricsSrv.Shutdown(shutdownCtx)
	}
	return srv.Shutdown(shutdownCtx)
}

// version is the build version shown in delta_server_info; set with
// -ldflags "-X main.version=1.2.3".
var version = "dev"

// registerMetrics adds the gauges that are read at scrape time.
func registerMetrics(reg *metrics.Registry, st *store.Store, rdb *redis.Client) {
	reg.OnScrape(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		up := func(err error) float64 {
			if err == nil {
				return 1
			}
			return 0
		}
		reg.SetGauge(metrics.DependencyUp, up(st.Ping(ctx)), "dependency", "postgres")
		reg.SetGauge(metrics.DependencyUp, up(rdb.Ping(ctx).Err()), "dependency", "redis")

		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		reg.SetGauge(metrics.Goroutines, float64(runtime.NumGoroutine()))
		reg.SetGauge(metrics.HeapBytes, float64(ms.HeapAlloc))
	})

	// Table counts can be slow on a big database: refresh at most once a minute.
	var (
		last   time.Time
		counts store.Counts
		have   bool
	)
	reg.OnScrape(func() {
		if time.Since(last) >= time.Minute {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, err := st.Counts(ctx)
			last = time.Now() // also after a failure, so a broken database is not hammered
			if err != nil {
				slog.Warn("metrics: counting rows failed", "err", err)
			} else {
				counts, have = c, true
			}
		}
		if have {
			reg.SetGauge(metrics.RegisteredUsers, float64(counts.Users))
			reg.SetGauge(metrics.Guilds, float64(counts.Guilds))
			reg.SetGauge(metrics.MessagesStored, float64(counts.Messages))
		}
	})
}

// sweepLockID is the cluster-wide lock of the message sweeper.
const sweepLockID = 727275

// sweepMessages deletes expired (disappearing) messages, and encrypted
// messages past DM_RETENTION_DAYS, once a minute until ctx ends.
func sweepMessages(ctx context.Context, st *store.Store, retentionDays int) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// only one instance of a cluster sweeps at a time
			release, ok, err := st.TryLock(ctx, sweepLockID)
			if err != nil {
				slog.Error("sweeping expired messages", "err", err)
				continue
			}
			if !ok {
				continue
			}
			n, err := st.DeleteExpiredMessages(ctx, retentionDays)
			sessions, serr := st.SweepSessions(ctx)
			release()
			if err != nil {
				slog.Error("sweeping expired messages", "err", err)
			} else if n > 0 {
				slog.Info("expired messages deleted", "count", n)
			}
			if serr != nil {
				slog.Error("sweeping ended sessions", "err", serr)
			} else if sessions > 0 {
				slog.Info("ended sessions deleted", "count", sessions)
			}
		}
	}
}
