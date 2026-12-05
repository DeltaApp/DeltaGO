package store

import (
	"context"
	"time"

	"deltaapp.net/server/internal/cluster"
)

// ClaimWorker gives the instance a free worker slot and records its address.
// With n.Worker >= 0 only that slot is tried. All time comparisons use the
// database clock, so instances with different clocks agree. It returns
// cluster.ErrNoWorker when every candidate slot is held by a live instance.
func (s *Store) ClaimWorker(ctx context.Context, n cluster.Node, ttl time.Duration) (int, error) {
	// an instance holds at most one slot: let go of an old one first
	if _, err := s.pool.Exec(ctx, `DELETE FROM cluster_nodes WHERE instance_id = $1`, n.InstanceID); err != nil {
		return -1, err
	}
	first, last := 0, 31
	if n.Worker >= 0 {
		first, last = n.Worker, n.Worker
	}
	for w := first; w <= last; w++ {
		var got int
		err := s.pool.QueryRow(ctx, `
			INSERT INTO cluster_nodes (worker, instance_id, name, addr, version)
			VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (worker) DO UPDATE
			   SET instance_id = EXCLUDED.instance_id, name = EXCLUDED.name, addr = EXCLUDED.addr,
			       version = EXCLUDED.version, started_at = now(), heartbeat_at = now()
			 WHERE cluster_nodes.heartbeat_at < now() - make_interval(secs => $6)
			RETURNING worker`,
			w, n.InstanceID, n.Name, n.Addr, n.Version, ttl.Seconds()).Scan(&got)
		switch {
		case err == nil:
			return got, nil
		case noRows(err):
			continue // slot held by a live instance
		default:
			return -1, err
		}
	}
	return -1, cluster.ErrNoWorker
}

// HeartbeatNode refreshes the instance's lease. It returns false when the
// slot is no longer the instance's.
func (s *Store) HeartbeatNode(ctx context.Context, n cluster.Node) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE cluster_nodes SET heartbeat_at = now(), addr = $3 WHERE worker = $1 AND instance_id = $2`,
		n.Worker, n.InstanceID, n.Addr)
	return tag.RowsAffected() > 0, err
}

// ReleaseNode frees the instance's slot at once (clean shutdown).
func (s *Store) ReleaseNode(ctx context.Context, instanceID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM cluster_nodes WHERE instance_id = $1`, instanceID)
	return err
}

// ClusterNodes lists the instances, with whether their lease is still alive.
func (s *Store) ClusterNodes(ctx context.Context, ttl time.Duration) ([]cluster.Node, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT worker, instance_id, name, addr, version, started_at, heartbeat_at,
		       heartbeat_at >= now() - make_interval(secs => $1)
		FROM cluster_nodes ORDER BY worker`, ttl.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cluster.Node
	for rows.Next() {
		var n cluster.Node
		if err := rows.Scan(&n.Worker, &n.InstanceID, &n.Name, &n.Addr, &n.Version, &n.StartedAt, &n.HeartbeatAt, &n.Alive); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// TryLock takes a cluster-wide lock without waiting. When ok, call release
// when done. Use it for jobs that only one instance should run at a time.
func (s *Store) TryLock(ctx context.Context, id int64) (release func(), ok bool, err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, id).Scan(&ok); err != nil {
		conn.Release()
		return nil, false, err
	}
	if !ok {
		conn.Release()
		return nil, false, nil
	}
	return func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, id)
		conn.Release()
	}, true, nil
}
