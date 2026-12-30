package controlplane

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestOrphanSweeperRunner_RunOnce(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	oldTime := metav1.NewTime(now.Add(-48 * time.Hour))
	youngTime := metav1.NewTime(now.Add(-2 * time.Hour))

	orphanLabels := map[string]string{
		ManagedByLabel:       ManagedByValue,
		OrphanCandidateLabel: "true",
	}

	objs := []client.Object{
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-orphan", UID: "uid-orphan", Labels: orphanLabels, CreationTimestamp: oldTime},
		},
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-young", UID: "uid-young", Labels: orphanLabels, CreationTimestamp: youngTime},
		},
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-live", UID: "uid-live", Labels: orphanLabels, CreationTimestamp: oldTime},
		},
		&agentfarmv1alpha1.User{
			ObjectMeta: metav1.ObjectMeta{Name: "u-live"},
			Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|live", Email: "live@example.com"},
		},
	}

	cl := newSweeperTestClient(t, objs...)
	runner := &OrphanSweeperRunner{
		Client: cl,
		Now:    func() time.Time { return now },
	}

	deleted, err := runner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce failed: %v", err)
	}
	want := []string{"u-orphan"}
	if !reflect.DeepEqual(deleted, want) {
		t.Fatalf("deleted = %v, want %v", deleted, want)
	}

	var ns corev1.Namespace
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "u-orphan"}, &ns); !apierrors.IsNotFound(err) {
		t.Fatalf("expected u-orphan deleted, Get err = %v", err)
	}
	for _, preserved := range []string{"u-young", "u-live"} {
		if err := cl.Get(context.Background(), types.NamespacedName{Name: preserved}, &ns); err != nil {
			t.Fatalf("expected %q preserved, Get err = %v", preserved, err)
		}
	}

	// Nil client rejected.
	if _, err := (&OrphanSweeperRunner{}).RunOnce(context.Background()); err == nil {
		t.Fatal("expected error for nil Client")
	}
}

func TestOrphanSweeperRunner_StartValidation(t *testing.T) {
	cl := newSweeperTestClient(t)

	if err := (&OrphanSweeperRunner{Interval: time.Second}).Start(context.Background()); err == nil {
		t.Fatal("expected error when Client is nil")
	}
	if err := (&OrphanSweeperRunner{Client: cl, Interval: -time.Second}).Start(context.Background()); err == nil {
		t.Fatal("expected error when Interval is negative")
	}
	if err := (&OrphanSweeperRunner{Client: cl, Interval: time.Second, GracePeriod: -time.Second}).Start(context.Background()); err == nil {
		t.Fatal("expected error when GracePeriod is negative")
	}
}

func TestOrphanSweeperRunner_StartTicksSurvivesTransientErrorAndCancelsCleanly(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	oldTime := metav1.NewTime(now.Add(-48 * time.Hour))
	orphanLabels := map[string]string{
		ManagedByLabel:       ManagedByValue,
		OrphanCandidateLabel: "true",
	}

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme v1alpha1: %v", err)
	}

	var listAttempts atomic.Int32
	deletedCh := make(chan struct{}, 1)

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-orphan-tick", UID: "uid-tick", Labels: orphanLabels, CreationTimestamp: oldTime},
		}).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, ok := list.(*corev1.NamespaceList); ok {
					attempt := listAttempts.Add(1)
					if attempt == 1 {
						return errors.New("transient apiserver error")
					}
				}
				return c.List(ctx, list, opts...)
			},
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				err := c.Delete(ctx, obj, opts...)
				if err == nil && obj.GetName() == "u-orphan-tick" {
					select {
					case deletedCh <- struct{}{}:
					default:
					}
				}
				return err
			},
		}).
		Build()

	runner := &OrphanSweeperRunner{
		Client:         cl,
		Interval:       15 * time.Millisecond,
		GracePeriod:    DefaultOrphanGracePeriod,
		Now:            func() time.Time { return now },
		RunImmediately: true,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- runner.Start(ctx)
	}()

	// Attempt 1 (immediate sweep) fails transiently; subsequent tick succeeds and deletes u-orphan-tick.
	select {
	case <-deletedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for sweeper to recover after transient error (attempts=%d)", listAttempts.Load())
	}

	if listAttempts.Load() < 2 {
		t.Fatalf("expected at least 2 list attempts, got %d", listAttempts.Load())
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start returned error on context cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Start to exit after context cancel")
	}

	var ns corev1.Namespace
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "u-orphan-tick"}, &ns); !apierrors.IsNotFound(err) {
		t.Fatalf("expected u-orphan-tick deleted, Get err = %v", err)
	}
}
