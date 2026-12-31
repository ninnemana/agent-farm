package controlplane

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const convStubDriverName = "agentfarm-conv-stub"

var (
	convStubOnce   sync.Once
	convStubMu     sync.Mutex
	convStubStates = map[string]*convStubState{}
	convStubSeq    int
)

type convStubRecord struct {
	id        int64
	kennelUID string
	role      string
	content   string
	createdAt time.Time
}

type convStubState struct {
	mu          sync.Mutex
	nextID      int64
	records     []convStubRecord
	pending     []convStubRecord
	inTx        bool
	txCommits   int
	txRollbacks int
	openErr     error
	beginErr    error
	execErr     error
	execFailOn  int // 1-based exec index within a tx to fail
	execCount   int
	queryErr    error
	iterErr     error
	rowsClosed  bool
}

type convStubDriver struct{}

func (convStubDriver) Open(dsn string) (driver.Conn, error) {
	convStubMu.Lock()
	st := convStubStates[dsn]
	convStubMu.Unlock()
	if st == nil {
		return nil, fmt.Errorf("unknown stub DSN: %s", dsn)
	}
	st.mu.Lock()
	openErr := st.openErr
	st.mu.Unlock()
	if openErr != nil {
		return nil, openErr
	}
	return &convStubConn{state: st}, nil
}

type convStubConn struct {
	state *convStubState
}

func (c *convStubConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare not supported")
}

func (c *convStubConn) Close() error { return nil }

func (c *convStubConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *convStubConn) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	if c.state.beginErr != nil {
		return nil, c.state.beginErr
	}
	c.state.inTx = true
	c.state.pending = nil
	c.state.execCount = 0
	return &convStubTx{state: c.state}, nil
}

type convStubTx struct {
	state *convStubState
}

func (t *convStubTx) Commit() error {
	t.state.mu.Lock()
	defer t.state.mu.Unlock()
	t.state.records = append(t.state.records, t.state.pending...)
	t.state.pending = nil
	t.state.inTx = false
	t.state.txCommits++
	return nil
}

func (t *convStubTx) Rollback() error {
	t.state.mu.Lock()
	defer t.state.mu.Unlock()
	t.state.pending = nil
	t.state.inTx = false
	t.state.txRollbacks++
	return nil
}

func (c *convStubConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.execCount++
	if c.state.execErr != nil && (c.state.execFailOn == 0 || c.state.execCount == c.state.execFailOn) {
		return nil, c.state.execErr
	}

	upper := strings.ToUpper(strings.TrimSpace(query))
	switch {
	case strings.HasPrefix(upper, "INSERT INTO SANDBOX_CONVERSATIONS"):
		if len(args) != 4 {
			return nil, fmt.Errorf("expected 4 insert args, got %d", len(args))
		}
		c.state.nextID++
		rec := convStubRecord{
			id:        c.state.nextID,
			kennelUID: fmt.Sprint(args[0].Value),
			role:      fmt.Sprint(args[1].Value),
			content:   fmt.Sprint(args[2].Value),
		}
		if ts, ok := args[3].Value.(time.Time); ok {
			rec.createdAt = ts
		}
		if c.state.inTx {
			c.state.pending = append(c.state.pending, rec)
		} else {
			c.state.records = append(c.state.records, rec)
		}
		return driver.RowsAffected(1), nil

	case strings.HasPrefix(upper, "DELETE FROM SANDBOX_CONVERSATIONS"):
		deleteSet := make(map[string]struct{}, len(args))
		for _, a := range args {
			deleteSet[fmt.Sprint(a.Value)] = struct{}{}
		}
		kept := c.state.records[:0]
		var removed int64
		for _, rec := range c.state.records {
			if _, drop := deleteSet[rec.kennelUID]; drop {
				removed++
				continue
			}
			kept = append(kept, rec)
		}
		c.state.records = kept
		return driver.RowsAffected(removed), nil

	default:
		return nil, fmt.Errorf("unexpected exec query: %s", query)
	}
}

func (c *convStubConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	if c.state.queryErr != nil {
		return nil, c.state.queryErr
	}

	upper := strings.ToUpper(strings.TrimSpace(query))
	switch {
	case strings.Contains(upper, "SELECT ROLE, CONTENT, CREATED_AT FROM SANDBOX_CONVERSATIONS"):
		if len(args) != 1 {
			return nil, fmt.Errorf("expected 1 history arg, got %d", len(args))
		}
		uid := fmt.Sprint(args[0].Value)
		var matched []convStubRecord
		for _, rec := range c.state.records {
			if rec.kennelUID == uid {
				matched = append(matched, rec)
			}
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].id < matched[j].id })
		values := make([][]driver.Value, 0, len(matched))
		for _, rec := range matched {
			values = append(values, []driver.Value{rec.role, rec.content, rec.createdAt})
		}
		return &convStubRows{
			state:   c.state,
			cols:    []string{"role", "content", "created_at"},
			values:  values,
			iterErr: c.state.iterErr,
		}, nil

	case strings.Contains(upper, "SELECT DISTINCT KENNEL_UID FROM SANDBOX_CONVERSATIONS"):
		seen := make(map[string]struct{})
		for _, rec := range c.state.records {
			seen[rec.kennelUID] = struct{}{}
		}
		uids := make([]string, 0, len(seen))
		for uid := range seen {
			uids = append(uids, uid)
		}
		sort.Strings(uids)
		values := make([][]driver.Value, 0, len(uids))
		for _, uid := range uids {
			values = append(values, []driver.Value{uid})
		}
		return &convStubRows{
			state:   c.state,
			cols:    []string{"kennel_uid"},
			values:  values,
			iterErr: c.state.iterErr,
		}, nil

	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

type convStubRows struct {
	state   *convStubState
	cols    []string
	values  [][]driver.Value
	idx     int
	iterErr error
}

func (r *convStubRows) Columns() []string { return r.cols }

func (r *convStubRows) Close() error {
	r.state.mu.Lock()
	r.state.rowsClosed = true
	r.state.mu.Unlock()
	return nil
}

func (r *convStubRows) Next(dest []driver.Value) error {
	if r.idx < len(r.values) {
		copy(dest, r.values[r.idx])
		r.idx++
		return nil
	}
	if r.iterErr != nil {
		err := r.iterErr
		r.iterErr = nil
		return err
	}
	return io.EOF
}

func registerConvStub(t *testing.T, customDSN string, st *convStubState) string {
	t.Helper()
	convStubOnce.Do(func() {
		sql.Register(convStubDriverName, convStubDriver{})
	})
	convStubMu.Lock()
	defer convStubMu.Unlock()
	dsn := customDSN
	if dsn == "" {
		convStubSeq++
		dsn = fmt.Sprintf("stub-conv-%d", convStubSeq)
	}
	convStubStates[dsn] = st
	t.Cleanup(func() {
		convStubMu.Lock()
		delete(convStubStates, dsn)
		convStubMu.Unlock()
	})
	return dsn
}

func openConvStubStore(t *testing.T, st *convStubState) *PostgresConversationStore {
	t.Helper()
	dsn := registerConvStub(t, "", st)
	store, err := OpenPostgresConversationStore(convStubDriverName, dsn)
	if err != nil {
		t.Fatalf("OpenPostgresConversationStore: %v", err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})
	return store
}

func TestPostgresConversationStore_RoundTripAndOrdering(t *testing.T) {
	st := &convStubState{}
	store := openConvStubStore(t, st)
	ctx := context.Background()

	// Empty history returns non-nil empty slice.
	empty, err := store.History(ctx, "uid-1")
	if err != nil {
		t.Fatalf("History empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty history, got %#v", empty)
	}

	if err := store.AppendCompletedTurn(ctx, "uid-1", "First question", "First answer"); err != nil {
		t.Fatalf("AppendCompletedTurn #1: %v", err)
	}
	if err := store.AppendCompletedTurn(ctx, "uid-2", "Other sandbox", "Other reply"); err != nil {
		t.Fatalf("AppendCompletedTurn #2: %v", err)
	}
	if err := store.AppendCompletedTurn(ctx, "uid-1", "Second question", "Second answer"); err != nil {
		t.Fatalf("AppendCompletedTurn #3: %v", err)
	}

	turns, err := store.History(ctx, "uid-1")
	if err != nil {
		t.Fatalf("History uid-1: %v", err)
	}
	if len(turns) != 4 {
		t.Fatalf("len(turns) = %d, want 4: %+v", len(turns), turns)
	}
	wantRoles := []string{"user", "assistant", "user", "assistant"}
	wantContents := []string{"First question", "First answer", "Second question", "Second answer"}
	for i := range turns {
		if turns[i].Role != wantRoles[i] || turns[i].Content != wantContents[i] {
			t.Fatalf("turn[%d] = %+v, want role=%q content=%q", i, turns[i], wantRoles[i], wantContents[i])
		}
		if turns[i].Timestamp == "" {
			t.Fatalf("turn[%d] missing RFC3339 timestamp", i)
		}
	}

	st.mu.Lock()
	commits := st.txCommits
	rowsClosed := st.rowsClosed
	st.mu.Unlock()
	if commits != 3 {
		t.Fatalf("txCommits = %d, want 3", commits)
	}
	if !rowsClosed {
		t.Fatal("expected rows.Close() to be called")
	}
}

func TestPostgresConversationStore_ValidationCancellationAndRollback(t *testing.T) {
	st := &convStubState{}
	store := openConvStubStore(t, st)

	// Cancelled context is rejected before DB writes.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.AppendCompletedTurn(cancelCtx, "uid-1", "hi", "hello"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled AppendCompletedTurn err = %v, want context.Canceled", err)
	}
	if _, err := store.History(cancelCtx, "uid-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled History err = %v, want context.Canceled", err)
	}
	if _, err := store.ListKennelUIDs(cancelCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ListKennelUIDs err = %v, want context.Canceled", err)
	}
	if err := store.PurgeKennelUID(cancelCtx, "uid-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled PurgeKennelUID err = %v, want context.Canceled", err)
	}
	if err := store.PurgeKennelUIDs(cancelCtx, []string{"uid-1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled PurgeKennelUIDs err = %v, want context.Canceled", err)
	}

	// Empty inputs rejected with ErrInvalidArgument.
	ctx := context.Background()
	for _, tc := range []struct {
		uid, user, assistant string
	}{
		{"", "hi", "hello"},
		{"   ", "hi", "hello"},
		{"uid-1", "   ", "hello"},
		{"uid-1", "hi", ""},
	} {
		if err := store.AppendCompletedTurn(ctx, tc.uid, tc.user, tc.assistant); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("AppendCompletedTurn(%q,%q,%q) err = %v, want ErrInvalidArgument", tc.uid, tc.user, tc.assistant, err)
		}
	}

	// Failure on second insert rolls back transaction cleanly (no orphan user row).
	st.mu.Lock()
	st.execErr = errors.New("disk full")
	st.execFailOn = 2
	st.mu.Unlock()

	if err := store.AppendCompletedTurn(ctx, "uid-rollback", "question", "answer"); err == nil {
		t.Fatal("expected error when second insert fails")
	}

	st.mu.Lock()
	st.execErr = nil
	st.execFailOn = 0
	rollbacks := st.txRollbacks
	st.mu.Unlock()
	if rollbacks != 1 {
		t.Fatalf("txRollbacks = %d, want 1", rollbacks)
	}
	turns, err := store.History(ctx, "uid-rollback")
	if err != nil {
		t.Fatalf("History after rollback: %v", err)
	}
	if len(turns) != 0 {
		t.Fatalf("expected 0 turns after rolled-back tx, got %+v", turns)
	}
}

func TestPostgresConversationStore_RecordPurgerAndBatchPurge(t *testing.T) {
	st := &convStubState{}
	store := openConvStubStore(t, st)
	ctx := context.Background()

	for _, uid := range []string{"uid-live", "uid-stale-b", "uid-stale-a", "uid-batch-1", "uid-batch-2"} {
		if err := store.AppendCompletedTurn(ctx, uid, "q", "a"); err != nil {
			t.Fatalf("AppendCompletedTurn(%s): %v", uid, err)
		}
	}

	uids, err := store.ListKennelUIDs(ctx)
	if err != nil {
		t.Fatalf("ListKennelUIDs: %v", err)
	}
	wantAll := []string{"uid-batch-1", "uid-batch-2", "uid-live", "uid-stale-a", "uid-stale-b"}
	if !reflect.DeepEqual(uids, wantAll) {
		t.Fatalf("ListKennelUIDs = %v, want %v", uids, wantAll)
	}

	// Batch purge removes specified UIDs only.
	if err := store.PurgeKennelUIDs(ctx, []string{"uid-batch-1", "uid-batch-2", "uid-batch-1", ""}); err != nil {
		t.Fatalf("PurgeKennelUIDs: %v", err)
	}
	afterBatch, err := store.ListKennelUIDs(ctx)
	if err != nil {
		t.Fatalf("ListKennelUIDs after batch: %v", err)
	}
	wantAfterBatch := []string{"uid-live", "uid-stale-a", "uid-stale-b"}
	if !reflect.DeepEqual(afterBatch, wantAfterBatch) {
		t.Fatalf("ListKennelUIDs after batch = %v, want %v", afterBatch, wantAfterBatch)
	}

	// Integrate directly with SweepStaleRecords via RecordPurger interface.
	cl := newSweeperTestClient(t, &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "live-box", Namespace: "u-a", UID: "uid-live"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: "okta|a"},
	})
	purged, err := SweepStaleRecords(ctx, cl, store)
	if err != nil {
		t.Fatalf("SweepStaleRecords: %v", err)
	}
	if !reflect.DeepEqual(purged, []string{"uid-stale-a", "uid-stale-b"}) {
		t.Fatalf("SweepStaleRecords purged = %v, want [uid-stale-a uid-stale-b]", purged)
	}
	remaining, err := store.ListKennelUIDs(ctx)
	if err != nil {
		t.Fatalf("ListKennelUIDs remaining: %v", err)
	}
	if !reflect.DeepEqual(remaining, []string{"uid-live"}) {
		t.Fatalf("remaining UIDs = %v, want [uid-live]", remaining)
	}
}

func TestPostgresConversationStore_DSNRedactionAndConstructors(t *testing.T) {
	// Constructor validation.
	if _, err := OpenPostgresConversationStore("", "postgres://u:p@host/db"); err == nil {
		t.Fatal("expected error for empty driver name")
	}
	if _, err := OpenPostgresConversationStore(convStubDriverName, "   "); err == nil {
		t.Fatal("expected error for empty DSN")
	}
	if _, err := NewPostgresConversationStore(nil); err == nil {
		t.Fatal("expected error for nil *sql.DB")
	}

	const (
		secretPass = "S3cr3t!Conv#Pass"
		secretURL  = "postgres://agentfarm:" + secretPass + "@db.internal:5432/agentfarm?sslmode=require"
	)

	st := &convStubState{
		queryErr: fmt.Errorf("dial failed for %s (password=%s)", secretURL, secretPass),
		execErr:  fmt.Errorf("exec failed on %s", secretURL),
	}
	registerConvStub(t, secretURL, st)

	store, err := OpenPostgresConversationStore(convStubDriverName, secretURL)
	if err != nil {
		t.Fatalf("OpenPostgresConversationStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	_, qErr := store.History(context.Background(), "uid-1")
	if qErr == nil {
		t.Fatal("expected query error")
	}
	if strings.Contains(qErr.Error(), secretPass) || strings.Contains(qErr.Error(), secretURL) {
		t.Fatalf("CRITICAL: DSN/password leaked in History error: %v", qErr)
	}
	if !strings.Contains(qErr.Error(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in error: %v", qErr)
	}

	aErr := store.AppendCompletedTurn(context.Background(), "uid-1", "hi", "there")
	if aErr == nil {
		t.Fatal("expected append error")
	}
	if strings.Contains(aErr.Error(), secretPass) || strings.Contains(aErr.Error(), secretURL) {
		t.Fatalf("CRITICAL: DSN/password leaked in AppendCompletedTurn error: %v", aErr)
	}

	// NewPostgresConversationStore with explicit redactSecrets also scrubs errors.
	const kvPass = "KV_Secret_999"
	const kvDSN = "host=db.internal user=af password=" + kvPass + " dbname=af"
	st2 := &convStubState{
		queryErr: fmt.Errorf("connect error: %s", kvDSN),
	}
	dsn2 := registerConvStub(t, "", st2)
	rawDB, err := sql.Open(convStubDriverName, dsn2)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	wrapped, err := NewPostgresConversationStore(rawDB, kvDSN)
	if err != nil {
		t.Fatalf("NewPostgresConversationStore: %v", err)
	}
	defer func() { _ = wrapped.Close() }()

	_, wErr := wrapped.ListKennelUIDs(context.Background())
	if wErr == nil {
		t.Fatal("expected ListKennelUIDs error")
	}
	if strings.Contains(wErr.Error(), kvPass) {
		t.Fatalf("CRITICAL: libpq password leaked in NewPostgresConversationStore error: %v", wErr)
	}
}
