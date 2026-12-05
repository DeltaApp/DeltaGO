// Package cluster lets several instances of the server run as one.
//
// All coordination goes through the shared PostgreSQL and Redis, so it works
// the same whether the instances share a host, sit on different hosts of one
// network, or run as containers with private addresses; no multicast or
// instance-to-instance connection is needed.
//
//   - Each instance picks a free worker slot (0-31) from the registry and puts
//     it into every snowflake id it makes (see package snowflake), so ids from
//     different instances never collide. The slot is a lease that the instance
//     renews; if an instance dies its slot becomes free after LeaseTTL.
//   - Instances publish their address, found automatically (see DetectAddr),
//     so every instance can list the others.
//   - Realtime events and rate limits are shared through Redis (Bus, RedisLimiter).
package cluster

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"deltaapp.net/server/internal/snowflake"
)

// Lease timing. A slot is free once its heartbeat is older than LeaseTTL.
const (
	LeaseTTL          = 30 * time.Second
	HeartbeatInterval = 10 * time.Second
)

// ErrNoWorker means every worker slot is held by a live instance.
var ErrNoWorker = errors.New("cluster: no free worker slot (a cluster has at most 32 instances)")

// Node is one running server instance.
type Node struct {
	Worker      int       `json:"worker"`
	InstanceID  string    `json:"instanceId"`
	Name        string    `json:"name"`
	Addr        string    `json:"addr"`
	Version     string    `json:"version"`
	StartedAt   time.Time `json:"startedAt"`
	HeartbeatAt time.Time `json:"heartbeatAt"`
	Alive       bool      `json:"alive"`
	Self        bool      `json:"self"`
}

// Registry stores the nodes (implemented by store.Store).
type Registry interface {
	// ClaimWorker takes a free slot (only n.Worker when it is >= 0).
	ClaimWorker(ctx context.Context, n Node, ttl time.Duration) (int, error)
	// HeartbeatNode renews the lease; false means the slot was lost.
	HeartbeatNode(ctx context.Context, n Node) (bool, error)
	ReleaseNode(ctx context.Context, instanceID string) error
	ClusterNodes(ctx context.Context, ttl time.Duration) ([]Node, error)
}

// Options describes this instance.
type Options struct {
	Port    string // the port the API listens on, used to build the address
	Name    string // display name, default: host name
	Addr    string // address other people can reach this instance at; default: detected
	Worker  int    // pin to this worker slot, or -1 to take any free one
	Version string
}

// Cluster is this instance's membership.
type Cluster struct {
	reg  Registry
	opts Options

	mu   sync.RWMutex
	self Node

	cancel context.CancelFunc
	done   chan struct{}
}

// NewInstanceID makes a random id for this process. It does not depend on the
// address, so instances that share an IP address are still told apart.
func NewInstanceID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Join claims a worker slot, applies it to the id generator and keeps the
// lease alive until Close is called or ctx ends.
func Join(ctx context.Context, reg Registry, opts Options) (*Cluster, error) {
	if opts.Name == "" {
		opts.Name, _ = os.Hostname()
		if opts.Name == "" {
			opts.Name = "delta"
		}
	}
	if opts.Addr == "" {
		opts.Addr = DetectAddr(opts.Port)
	}
	c := &Cluster{reg: reg, opts: opts, done: make(chan struct{})}
	c.self = Node{Worker: opts.Worker, InstanceID: NewInstanceID(), Name: opts.Name,
		Addr: opts.Addr, Version: opts.Version, StartedAt: time.Now()}

	if err := c.claim(ctx); err != nil {
		if opts.Worker >= 0 && errors.Is(err, ErrNoWorker) {
			return nil, fmt.Errorf("cluster: worker slot %d is held by another running instance: %w", opts.Worker, err)
		}
		return nil, err
	}
	slog.Info("joined cluster", "worker", c.Worker(), "instance", c.self.InstanceID, "addr", c.self.Addr)

	runCtx, cancel := context.WithCancel(ctx)
	c.cancel = cancel
	go c.run(runCtx)
	return c, nil
}

// claim takes a slot and applies it to the id generator.
func (c *Cluster) claim(ctx context.Context) error {
	n := c.snapshot()
	n.Worker = c.opts.Worker // -1 means any
	w, err := c.reg.ClaimWorker(ctx, n, LeaseTTL)
	if err != nil {
		return err
	}
	if err := snowflake.SetWorker(w); err != nil {
		return err
	}
	c.mu.Lock()
	c.self.Worker = w
	c.mu.Unlock()
	return nil
}

func (c *Cluster) snapshot() Node {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.self
}

// Worker is this instance's slot.
func (c *Cluster) Worker() int { return c.snapshot().Worker }

// InstanceID identifies this process.
func (c *Cluster) InstanceID() string { return c.snapshot().InstanceID }

// Self describes this instance.
func (c *Cluster) Self() Node { n := c.snapshot(); n.Self, n.Alive = true, true; return n }

// Nodes lists the instances known to the registry; Self marks this one.
func (c *Cluster) Nodes(ctx context.Context) ([]Node, error) {
	nodes, err := c.reg.ClusterNodes(ctx, LeaseTTL)
	if err != nil {
		return nil, err
	}
	id := c.InstanceID()
	for i := range nodes {
		nodes[i].Self = nodes[i].InstanceID == id
	}
	return nodes, nil
}

func (c *Cluster) run(ctx context.Context) {
	defer close(c.done)
	t := time.NewTicker(HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.beat(ctx)
		}
	}
}

// beat renews the lease. If the slot was lost (for example the instance was
// frozen for longer than LeaseTTL and another one took the slot) it claims a
// new slot right away so ids stay distinct.
func (c *Cluster) beat(ctx context.Context) {
	n := c.snapshot()
	n.Addr = c.opts.Addr
	ok, err := c.reg.HeartbeatNode(ctx, n)
	if err != nil {
		slog.Warn("cluster heartbeat failed", "err", err)
		return
	}
	if ok {
		return
	}
	slog.Error("cluster slot was lost, claiming a new one", "worker", n.Worker)
	if err := c.claim(ctx); err != nil {
		slog.Error("cluster: cannot re-join", "err", err)
		return
	}
	slog.Info("re-joined cluster", "worker", c.Worker())
}

// Close frees the slot so another instance can use it at once.
func (c *Cluster) Close(ctx context.Context) {
	if c.cancel != nil {
		c.cancel()
		<-c.done
	}
	if err := c.reg.ReleaseNode(context.WithoutCancel(ctx), c.InstanceID()); err != nil {
		slog.Warn("cluster: releasing slot", "err", err)
	}
}
