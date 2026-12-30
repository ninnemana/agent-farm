package controlplane

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type fakeRecordPurger struct {
	uids   []string
	purged []string
	err    error
	onList func(ctx context.Context)
}

func (f *fakeRecordPurger) ListKennelUIDs(ctx context.Context) ([]string, error) {
	if f.onList != nil {
		f.onList(ctx)
	}
	if f.err != nil {
		return nil, f.err
	}
	return append([]string(nil), f.uids...), nil
}

func (f *fakeRecordPurger) PurgeKennelUID(_ context.Context, uid string) error {
	f.purged = append(f.purged, uid)
	return nil
}

func newSweeperTestClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme v1alpha1: %v", err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func TestSweepOrphanNamespaces(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	oldTime := metav1.NewTime(now.Add(-48 * time.Hour))
	youngTime := metav1.NewTime(now.Add(-2 * time.Hour))
	delTime := metav1.NewTime(now.Add(-1 * time.Hour))

	orphanLabels := map[string]string{
		ManagedByLabel:       ManagedByValue,
		OrphanCandidateLabel: "true",
	}

	objs := []client.Object{
		// Qualifies: orphan-candidate, managed-by, no User, older than 24h.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-orphan-b", UID: "uid-ob", Labels: orphanLabels, CreationTimestamp: oldTime},
		},
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-orphan-a", UID: "uid-oa", Labels: orphanLabels, CreationTimestamp: oldTime},
		},
		// Skipped: younger than minAge.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-too-young", UID: "uid-y", Labels: orphanLabels, CreationTimestamp: youngTime},
		},
		// Skipped: matching User exists by Name.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-has-user", UID: "uid-hu", Labels: orphanLabels, CreationTimestamp: oldTime},
		},
		&agentfarmv1alpha1.User{
			ObjectMeta: metav1.ObjectMeta{Name: "u-has-user"},
			Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|u1", Email: "u1@example.com"},
		},
		// Skipped: matching User exists by Status.Namespace.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-has-status-user", UID: "uid-hsu", Labels: orphanLabels, CreationTimestamp: oldTime},
		},
		&agentfarmv1alpha1.User{
			ObjectMeta: metav1.ObjectMeta{Name: "user-other"},
			Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|u2", Email: "u2@example.com"},
			Status:     agentfarmv1alpha1.UserStatus{Namespace: "u-has-status-user"},
		},
		// Skipped: already terminating.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-terminating", UID: "uid-term", Labels: orphanLabels, CreationTimestamp: oldTime, DeletionTimestamp: &delTime, Finalizers: []string{"test/fin"}},
		},
		// Skipped: missing orphan-candidate label.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-not-candidate", UID: "uid-nc", Labels: map[string]string{ManagedByLabel: ManagedByValue}, CreationTimestamp: oldTime},
		},
		// Skipped: not managed by kennel-operator.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-unmanaged", UID: "uid-unm", Labels: map[string]string{OrphanCandidateLabel: "true"}, CreationTimestamp: oldTime},
		},
	}

	var seenPreconditionUIDs []types.UID
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme v1alpha1: %v", err)
	}
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				var delOpts client.DeleteOptions
				delOpts.ApplyOptions(opts)
				if delOpts.Preconditions == nil || delOpts.Preconditions.UID == nil || *delOpts.Preconditions.UID == "" {
					t.Errorf("Delete for %s missing UID precondition", obj.GetName())
				} else {
					seenPreconditionUIDs = append(seenPreconditionUIDs, *delOpts.Preconditions.UID)
				}
				return c.Delete(ctx, obj, opts...)
			},
		}).
		Build()

	deleted, err := SweepOrphanNamespaces(context.Background(), cl, now, DefaultOrphanGracePeriod)
	if err != nil {
		t.Fatalf("SweepOrphanNamespaces failed: %v", err)
	}
	want := []string{"u-orphan-a", "u-orphan-b"}
	if !reflect.DeepEqual(deleted, want) {
		t.Fatalf("deleted = %v, want %v", deleted, want)
	}
	if len(seenPreconditionUIDs) != 2 {
		t.Fatalf("expected 2 UID-preconditioned deletes, got %d", len(seenPreconditionUIDs))
	}

	// Verify deleted namespaces are gone and preserved ones still exist.
	for _, name := range want {
		var ns corev1.Namespace
		err := cl.Get(context.Background(), types.NamespacedName{Name: name}, &ns)
		if !apierrors.IsNotFound(err) {
			t.Fatalf("expected %q to be deleted, Get err = %v", name, err)
		}
	}
	for _, preserved := range []string{"u-too-young", "u-has-user", "u-has-status-user", "u-terminating", "u-not-candidate", "u-unmanaged"} {
		var ns corev1.Namespace
		if err := cl.Get(context.Background(), types.NamespacedName{Name: preserved}, &ns); err != nil {
			t.Fatalf("expected %q to be preserved, Get err = %v", preserved, err)
		}
	}
}

func TestSweepStaleRecords(t *testing.T) {
	objs := []client.Object{
		&agentfarmv1alpha1.Kennel{
			ObjectMeta: metav1.ObjectMeta{Name: "k1", Namespace: "u-a", UID: "uid-live-1"},
			Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: "okta|a"},
		},
		&agentfarmv1alpha1.Kennel{
			ObjectMeta: metav1.ObjectMeta{Name: "k2", Namespace: "u-b", UID: "uid-live-2"},
			Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: "okta|b"},
		},
	}
	cl := newSweeperTestClient(t, objs...)

	if _, err := SweepStaleRecords(context.Background(), cl, nil); err == nil {
		t.Fatal("expected error when store is nil")
	}

	store := &fakeRecordPurger{
		uids: []string{"uid-stale-z", "uid-live-1", "uid-stale-a", "uid-live-2", "uid-stale-a"},
	}
	purged, err := SweepStaleRecords(context.Background(), cl, store)
	if err != nil {
		t.Fatalf("SweepStaleRecords failed: %v", err)
	}
	want := []string{"uid-stale-a", "uid-stale-z"}
	if !reflect.DeepEqual(purged, want) {
		t.Fatalf("purged = %v, want %v", purged, want)
	}
	if !reflect.DeepEqual(store.purged, want) {
		t.Fatalf("store.purged = %v, want %v", store.purged, want)
	}
}

func TestSweepOrphanNamespaces_EmptyUIDAndConflictSkipped(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	oldTime := metav1.NewTime(now.Add(-48 * time.Hour))
	orphanLabels := map[string]string{
		ManagedByLabel:       ManagedByValue,
		OrphanCandidateLabel: "true",
	}

	objs := []client.Object{
		// Skipped: empty UID must not be passed to Delete.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-empty-uid", UID: "", Labels: orphanLabels, CreationTimestamp: oldTime},
		},
		// Skipped cleanly on 409 Conflict from UID precondition mismatch.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-conflict", UID: "uid-conflict", Labels: orphanLabels, CreationTimestamp: oldTime},
		},
		// Still deleted after empty-UID and 409-Conflict skips.
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "u-qualifies", UID: "uid-qualifies", Labels: orphanLabels, CreationTimestamp: oldTime},
		},
	}

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme v1alpha1: %v", err)
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if obj.GetName() == "u-empty-uid" {
					t.Errorf("Delete should not be called for namespace with empty UID")
				}
				if obj.GetName() == "u-conflict" {
					return apierrors.NewConflict(
						schema.GroupResource{Resource: "namespaces"},
						obj.GetName(),
						errors.New("UID precondition failed"),
					)
				}
				return c.Delete(ctx, obj, opts...)
			},
		}).
		Build()

	deleted, err := SweepOrphanNamespaces(context.Background(), cl, now, DefaultOrphanGracePeriod)
	if err != nil {
		t.Fatalf("SweepOrphanNamespaces failed: %v", err)
	}
	want := []string{"u-qualifies"}
	if !reflect.DeepEqual(deleted, want) {
		t.Fatalf("deleted = %v, want %v", deleted, want)
	}

	// Verify u-empty-uid and u-conflict still exist, while u-qualifies was deleted.
	for _, preserved := range []string{"u-empty-uid", "u-conflict"} {
		var ns corev1.Namespace
		if err := cl.Get(context.Background(), types.NamespacedName{Name: preserved}, &ns); err != nil {
			t.Fatalf("expected %q to remain after skip, Get err = %v", preserved, err)
		}
	}
	var gone corev1.Namespace
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "u-qualifies"}, &gone); !apierrors.IsNotFound(err) {
		t.Fatalf("expected u-qualifies to be deleted, Get err = %v", err)
	}
}

func TestSweepStaleRecords_ListsStoredUIDsBeforeLiveKennels(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme v1alpha1: %v", err)
	}

	var order []string
	var cl client.Client
	cl = fake.NewClientBuilder().
		WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, ok := list.(*agentfarmv1alpha1.KennelList); ok {
					order = append(order, "list-k8s")
				}
				return c.List(ctx, list, opts...)
			},
		}).
		Build()

	store := &fakeRecordPurger{
		uids: []string{"uid-stale", "uid-created-concurrently"},
		onList: func(ctx context.Context) {
			order = append(order, "list-store")
			// Simulate a Kennel that exists by the time k8s is listed (created right around ListKennelUIDs).
			if err := cl.Create(ctx, &agentfarmv1alpha1.Kennel{
				ObjectMeta: metav1.ObjectMeta{Name: "k-new", Namespace: "u-a", UID: "uid-created-concurrently"},
				Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: "okta|a"},
			}); err != nil {
				t.Errorf("concurrent Kennel create failed: %v", err)
			}
		},
	}

	purged, err := SweepStaleRecords(context.Background(), cl, store)
	if err != nil {
		t.Fatalf("SweepStaleRecords failed: %v", err)
	}
	wantOrder := []string{"list-store", "list-k8s"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("call order = %v, want %v", order, wantOrder)
	}
	wantPurged := []string{"uid-stale"}
	if !reflect.DeepEqual(purged, wantPurged) {
		t.Fatalf("purged = %v, want %v", purged, wantPurged)
	}
}
