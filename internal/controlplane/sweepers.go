package controlplane

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// OrphanCandidateLabel marks namespaces eligible for orphan reclamation.
	OrphanCandidateLabel = "agentfarm.dev/orphan-candidate"
	// ManagedByLabel identifies resources managed by kennel-operator.
	ManagedByLabel = "agentfarm.dev/managed-by"
	// ManagedByValue is the canonical ManagedByLabel value for kennel-operator.
	ManagedByValue = "kennel-operator"
	// DefaultOrphanGracePeriod is the minimum age before an orphan namespace is deleted.
	DefaultOrphanGracePeriod = 24 * time.Hour
)

// RecordPurger enumerates and deletes control-plane records keyed by Kennel UID.
type RecordPurger interface {
	ListKennelUIDs(ctx context.Context) ([]string, error)
	PurgeKennelUID(ctx context.Context, uid string) error
}

// SweepOrphanNamespaces deletes namespaces labeled agentfarm.dev/managed-by=kennel-operator
// and agentfarm.dev/orphan-candidate=true that have no corresponding User CR and are at least
// minAge old. Deleted namespace names are returned in sorted order.
func SweepOrphanNamespaces(ctx context.Context, c client.Client, now time.Time, minAge time.Duration) ([]string, error) {
	if c == nil {
		return nil, errors.New("controlplane: kubernetes client is nil")
	}
	if minAge < 0 {
		return nil, errors.New("controlplane: minimum orphan age must be non-negative")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var candidates corev1.NamespaceList
	if err := c.List(ctx, &candidates, client.MatchingLabels{
		ManagedByLabel:       ManagedByValue,
		OrphanCandidateLabel: "true",
	}); err != nil {
		return nil, fmt.Errorf("controlplane: list orphan candidate namespaces: %w", err)
	}

	var users agentfarmv1alpha1.UserList
	if err := c.List(ctx, &users); err != nil {
		return nil, fmt.Errorf("controlplane: list users: %w", err)
	}

	liveUsers := make(map[string]struct{}, len(users.Items)*2)
	for _, u := range users.Items {
		liveUsers[u.Name] = struct{}{}
		if u.Status.Namespace != "" {
			liveUsers[u.Status.Namespace] = struct{}{}
		}
	}

	var deleted []string
	for i := range candidates.Items {
		ns := &candidates.Items[i]
		if !ns.DeletionTimestamp.IsZero() {
			continue
		}
		if _, exists := liveUsers[ns.Name]; exists {
			continue
		}
		if ns.CreationTimestamp.IsZero() || now.Sub(ns.CreationTimestamp.Time) < minAge {
			continue
		}
		if ns.UID == "" {
			continue
		}

		uid := ns.UID
		if err := c.Delete(ctx, ns, client.Preconditions{UID: &uid}); err != nil {
			if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
				continue
			}
			return nil, fmt.Errorf("controlplane: delete orphan namespace %q: %w", ns.Name, err)
		}
		deleted = append(deleted, ns.Name)
	}

	sort.Strings(deleted)
	return deleted, nil
}

// SweepStaleRecords purges control-plane records for Kennel UIDs that no longer exist in Kubernetes.
// Purged UIDs are returned in sorted order.
func SweepStaleRecords(ctx context.Context, c client.Client, store RecordPurger) ([]string, error) {
	if c == nil {
		return nil, errors.New("controlplane: kubernetes client is nil")
	}
	if store == nil {
		return nil, errors.New("controlplane: record purger is nil")
	}

	// Snapshot stored UIDs before listing live Kennels so a Kennel created
	// concurrently after ListKennelUIDs cannot be misclassified as stale.
	storedUIDs, err := store.ListKennelUIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("controlplane: list stored kennel UIDs: %w", err)
	}

	var kennels agentfarmv1alpha1.KennelList
	if err := c.List(ctx, &kennels); err != nil {
		return nil, fmt.Errorf("controlplane: list kennels: %w", err)
	}

	liveUIDs := make(map[string]struct{}, len(kennels.Items))
	for i := range kennels.Items {
		if uid := string(kennels.Items[i].UID); uid != "" {
			liveUIDs[uid] = struct{}{}
		}
	}

	staleSet := make(map[string]struct{})
	for _, uid := range storedUIDs {
		if uid == "" {
			continue
		}
		if _, live := liveUIDs[uid]; !live {
			staleSet[uid] = struct{}{}
		}
	}

	staleUIDs := make([]string, 0, len(staleSet))
	for uid := range staleSet {
		staleUIDs = append(staleUIDs, uid)
	}
	sort.Strings(staleUIDs)

	purged := make([]string, 0, len(staleUIDs))
	for _, uid := range staleUIDs {
		if err := store.PurgeKennelUID(ctx, uid); err != nil {
			return nil, fmt.Errorf("controlplane: purge stale kennel UID %q: %w", uid, err)
		}
		purged = append(purged, uid)
	}

	return purged, nil
}
