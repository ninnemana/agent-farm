package controlplane

import (
	"context"
	"errors"
	"time"

	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// DefaultOrphanSweepInterval is the default period between background orphan namespace sweeps.
const DefaultOrphanSweepInterval = 15 * time.Minute

// OrphanSweeperRunner periodically invokes SweepOrphanNamespaces in the background.
type OrphanSweeperRunner struct {
	Client         client.Client
	Interval       time.Duration
	GracePeriod    time.Duration
	Now            func() time.Time
	Logger         logr.Logger
	RunImmediately bool
}

// RunOnce executes a single orphan namespace sweep and logs deleted namespaces or errors.
func (r *OrphanSweeperRunner) RunOnce(ctx context.Context) ([]string, error) {
	if r == nil || r.Client == nil {
		return nil, errors.New("controlplane: orphan sweeper client is nil")
	}

	now := time.Now().UTC()
	if r.Now != nil {
		now = r.Now()
	}

	grace := r.GracePeriod
	if grace == 0 {
		grace = DefaultOrphanGracePeriod
	}

	deleted, err := SweepOrphanNamespaces(ctx, r.Client, now, grace)
	if err != nil {
		r.Logger.Error(err, "Orphan namespace sweep failed")
		return nil, err
	}
	if len(deleted) > 0 {
		r.Logger.Info("Deleted orphan namespaces", "count", len(deleted), "namespaces", deleted)
	}
	return deleted, nil
}

// Start runs the periodic orphan namespace sweeper until ctx is canceled.
// Transient sweep errors are logged without terminating the loop; Start returns nil on ctx.Done().
func (r *OrphanSweeperRunner) Start(ctx context.Context) error {
	if r == nil || r.Client == nil {
		return errors.New("controlplane: orphan sweeper client is nil")
	}

	interval := r.Interval
	if interval == 0 {
		interval = DefaultOrphanSweepInterval
	}
	if interval <= 0 {
		return errors.New("controlplane: orphan sweep interval must be positive")
	}
	if r.GracePeriod < 0 {
		return errors.New("controlplane: orphan grace period must be non-negative")
	}

	if ctx.Err() != nil {
		return nil
	}

	if r.RunImmediately {
		_, _ = r.RunOnce(ctx)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if ctx.Err() != nil {
				return nil
			}
			_, _ = r.RunOnce(ctx)
		}
	}
}
