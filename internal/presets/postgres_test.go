package presets

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/agent-farm/agent-farm/internal/controller"
	"k8s.io/apimachinery/pkg/util/validation"
)

const stubDriverName = "presets-readonly-stub"

var (
	registerStubOnce sync.Once
	stubMu           sync.Mutex
	stubStates       = map[string]*stubState{}
	stubSeq          int
)

type stubRow struct {
	id      string
	kind    string
	slug    string
	content string
}

type recordedQuery struct {
	query string
	args  []driver.NamedValue
}

type stubState struct {
	mu         sync.Mutex
	rows       []stubRow
	openErr    error
	queryErr   error
	iterErr    error
	queries    []recordedQuery
	rowsClosed bool
}

func (s *stubState) recordQuery(query string, args []driver.NamedValue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := make([]driver.NamedValue, len(args))
	copy(copied, args)
	s.queries = append(s.queries, recordedQuery{query: query, args: copied})
}

func (s *stubState) recordedQueries() []recordedQuery {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedQuery, len(s.queries))
	copy(out, s.queries)
	return out
}

func (s *stubState) wasRowsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rowsClosed
}

type stubDriver struct{}

func (stubDriver) Open(dsn string) (driver.Conn, error) {
	stubMu.Lock()
	state, ok := stubStates[dsn]
	stubMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("stub DSN not registered: %s", dsn)
	}
	if state.openErr != nil {
		return nil, state.openErr
	}
	return &stubConn{state: state}, nil
}

type stubConn struct {
	state *stubState
}

func (c *stubConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("read-only stub: Prepare not supported")
}

func (c *stubConn) Close() error { return nil }

func (c *stubConn) Begin() (driver.Tx, error) {
	return nil, errors.New("read-only stub: transactions not supported")
}

func (c *stubConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, errors.New("read-only stub: writes are forbidden")
}

func (c *stubConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	trimmed := strings.TrimSpace(query)
	if !strings.HasPrefix(strings.ToUpper(trimmed), "SELECT ") {
		return nil, fmt.Errorf("read-only stub: non-SELECT query rejected: %s", trimmed)
	}
	c.state.recordQuery(query, args)
	if c.state.queryErr != nil {
		return nil, c.state.queryErr
	}
	rowsCopy := make([]stubRow, len(c.state.rows))
	copy(rowsCopy, c.state.rows)
	return &stubRows{
		state:   c.state,
		rows:    rowsCopy,
		iterErr: c.state.iterErr,
	}, nil
}

type stubRows struct {
	state   *stubState
	rows    []stubRow
	idx     int
	iterErr error
}

func (r *stubRows) Columns() []string {
	return []string{"id", "kind", "slug", "content"}
}

func (r *stubRows) Close() error {
	r.state.mu.Lock()
	r.state.rowsClosed = true
	r.state.mu.Unlock()
	return nil
}

func (r *stubRows) Next(dest []driver.Value) error {
	if r.idx < len(r.rows) {
		row := r.rows[r.idx]
		r.idx++
		dest[0] = row.id
		dest[1] = row.kind
		dest[2] = row.slug
		dest[3] = row.content
		return nil
	}
	if r.iterErr != nil {
		err := r.iterErr
		r.iterErr = nil
		return err
	}
	return io.EOF
}

func registerStub(t *testing.T, dsn string, state *stubState) string {
	t.Helper()
	registerStubOnce.Do(func() {
		sql.Register(stubDriverName, stubDriver{})
	})
	stubMu.Lock()
	if dsn == "" {
		stubSeq++
		dsn = fmt.Sprintf("postgres://ro:stub-pass@stub.local:5432/presets?case=%d", stubSeq)
	}
	stubStates[dsn] = state
	stubMu.Unlock()
	t.Cleanup(func() {
		stubMu.Lock()
		delete(stubStates, dsn)
		stubMu.Unlock()
	})
	return dsn
}

func openStubStore(t *testing.T, state *stubState) *PostgresStore {
	t.Helper()
	dsn := registerStub(t, "", state)
	store, err := OpenReadOnly(stubDriverName, dsn)
	if err != nil {
		t.Fatalf("OpenReadOnly failed: %v", err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})
	return store
}

func TestPostgresStoreImplementsPresetsStore(t *testing.T) {
	var _ controller.PresetsStore = (*PostgresStore)(nil)
}

func TestResolveHappyPathAndParameterizedQuery(t *testing.T) {
	// Return rows out of order from the DB to verify deterministic requested ordering.
	state := &stubState{
		rows: []stubRow{
			{id: "id-guardrail", kind: "guardrail", slug: "safety", content: "Never leak secrets."},
			{id: "id-skill", kind: "skill", slug: "go-testing", content: "Write table-driven tests."},
			{id: "id-persona", kind: "persona", slug: "architect", content: "You are a systems architect."},
		},
	}
	store := openStubStore(t, state)

	got, err := store.Resolve(context.Background(), []string{"id-persona", "id-skill", "id-guardrail"})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}

	want := map[string]string{
		"persona.md":          "You are a systems architect.",
		"skill-go-testing.md": "Write table-driven tests.",
		"guardrails.md":       "Never leak secrets.",
	}
	if len(got) != len(want) {
		t.Fatalf("len(got) = %d, want %d; got = %#v", len(got), len(want), got)
	}
	for k, v := range want {
		if errs := validation.IsConfigMapKey(k); len(errs) > 0 {
			t.Fatalf("key %q is not a valid ConfigMap key: %v", k, errs)
		}
		if got[k] != v {
			t.Errorf("got[%q] = %q, want %q", k, got[k], v)
		}
	}

	if !state.wasRowsClosed() {
		t.Error("expected sql.Rows to be closed")
	}

	queries := state.recordedQueries()
	if len(queries) != 1 {
		t.Fatalf("expected 1 query, got %d", len(queries))
	}
	q := queries[0]
	wantSQL := "SELECT id::text, kind, slug, content FROM presets WHERE id::text IN ($1, $2, $3)"
	if q.query != wantSQL {
		t.Errorf("query = %q, want %q", q.query, wantSQL)
	}
	for _, id := range []string{"id-persona", "id-skill", "id-guardrail"} {
		if strings.Contains(q.query, id) {
			t.Errorf("query %q must not interpolate ID %q", q.query, id)
		}
	}
	if len(q.args) != 3 {
		t.Fatalf("len(args) = %d, want 3", len(q.args))
	}
	wantArgs := []string{"id-persona", "id-skill", "id-guardrail"}
	for i, wantArg := range wantArgs {
		if q.args[i].Value != wantArg {
			t.Errorf("arg[%d] = %v, want %q", i, q.args[i].Value, wantArg)
		}
	}
}

func TestResolveMultiplePersonasGuardrailsAndDeduplication(t *testing.T) {
	// Return rows in reverse order to verify concatenation follows requested order.
	state := &stubState{
		rows: []stubRow{
			{id: "g2", kind: "guardrail", slug: "g2", content: "Guardrail Two"},
			{id: "g1", kind: "guardrail", slug: "g1", content: "Guardrail One"},
			{id: "p2", kind: "persona", slug: "p2", content: "Persona Two"},
			{id: "p1", kind: "persona", slug: "p1", content: "Persona One"},
		},
	}
	store := openStubStore(t, state)

	got, err := store.Resolve(context.Background(), []string{"p1", "g1", "p2", "p1", "g2", "g1"})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}

	if got["persona.md"] != "Persona One\n\nPersona Two" {
		t.Errorf("persona.md = %q, want %q", got["persona.md"], "Persona One\n\nPersona Two")
	}
	if got["guardrails.md"] != "Guardrail One\n\nGuardrail Two" {
		t.Errorf("guardrails.md = %q, want %q", got["guardrails.md"], "Guardrail One\n\nGuardrail Two")
	}

	queries := state.recordedQueries()
	if len(queries) != 1 {
		t.Fatalf("expected 1 query, got %d", len(queries))
	}
	if len(queries[0].args) != 4 {
		t.Fatalf("expected 4 deduplicated args, got %d: %#v", len(queries[0].args), queries[0].args)
	}
	wantArgs := []string{"p1", "g1", "p2", "g2"}
	for i, wantArg := range wantArgs {
		if queries[0].args[i].Value != wantArg {
			t.Errorf("arg[%d] = %v, want %q", i, queries[0].args[i].Value, wantArg)
		}
	}
}

func TestResolveEmptyIDsSkipsDatabase(t *testing.T) {
	state := &stubState{
		queryErr: errors.New("database should not be queried for empty IDs"),
	}
	store := openStubStore(t, state)

	for _, ids := range [][]string{nil, {}} {
		got, err := store.Resolve(context.Background(), ids)
		if err != nil {
			t.Fatalf("Resolve(%#v) error = %v", ids, err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("Resolve(%#v) = %#v, want empty non-nil map", ids, got)
		}
	}
	if queries := state.recordedQueries(); len(queries) != 0 {
		t.Fatalf("expected 0 DB queries, got %d", len(queries))
	}
}

func TestResolveRejectsEmptyID(t *testing.T) {
	state := &stubState{}
	store := openStubStore(t, state)

	if _, err := store.Resolve(context.Background(), []string{"p1", "   "}); err == nil {
		t.Fatal("expected error for whitespace-only preset ID, got nil")
	}
	if queries := state.recordedQueries(); len(queries) != 0 {
		t.Fatalf("expected 0 DB queries on invalid ID, got %d", len(queries))
	}
}

func TestResolveMissingIDsDeterministicOrder(t *testing.T) {
	state := &stubState{
		rows: []stubRow{
			{id: "p1", kind: "persona", slug: "p1", content: "Persona One"},
		},
	}
	store := openStubStore(t, state)

	_, err := store.Resolve(context.Background(), []string{"p1", "missing-zeta", "missing-alpha"})
	if err == nil {
		t.Fatal("expected error for missing IDs, got nil")
	}
	msg := err.Error()
	idxZeta := strings.Index(msg, "missing-zeta")
	idxAlpha := strings.Index(msg, "missing-alpha")
	if idxZeta == -1 || idxAlpha == -1 {
		t.Fatalf("error %q should name both missing IDs", msg)
	}
	if idxZeta > idxAlpha {
		t.Errorf("error %q should list missing IDs in deterministic requested order (missing-zeta before missing-alpha)", msg)
	}
}

func TestResolveInvalidKindSlugAndDuplicateSkill(t *testing.T) {
	tests := []struct {
		name    string
		ids     []string
		rows    []stubRow
		wantSub string
	}{
		{
			name: "invalid kind",
			ids:  []string{"bad-kind"},
			rows: []stubRow{
				{id: "bad-kind", kind: "prompt", slug: "foo", content: "bar"},
			},
			wantSub: "prompt",
		},
		{
			name: "empty skill slug",
			ids:  []string{"s1"},
			rows: []stubRow{
				{id: "s1", kind: "skill", slug: "", content: "body"},
			},
		},
		{
			name: "path traversal slug",
			ids:  []string{"s1"},
			rows: []stubRow{
				{id: "s1", kind: "skill", slug: "../escape", content: "body"},
			},
		},
		{
			name: "slash in slug",
			ids:  []string{"s1"},
			rows: []stubRow{
				{id: "s1", kind: "skill", slug: "foo/bar", content: "body"},
			},
		},
		{
			name: "dotdot slug",
			ids:  []string{"s1"},
			rows: []stubRow{
				{id: "s1", kind: "skill", slug: "..", content: "body"},
			},
		},
		{
			name: "overly long skill slug",
			ids:  []string{"s1"},
			rows: []stubRow{
				{id: "s1", kind: "skill", slug: strings.Repeat("a", 250), content: "body"},
			},
		},
		{
			name: "duplicate skill slug from distinct IDs",
			ids:  []string{"s1", "s2"},
			rows: []stubRow{
				{id: "s1", kind: "skill", slug: "shared", content: "first"},
				{id: "s2", kind: "skill", slug: "shared", content: "second"},
			},
			wantSub: "skill-shared.md",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := openStubStore(t, &stubState{rows: tc.rows})
			_, err := store.Resolve(context.Background(), tc.ids)
			if err == nil {
				t.Fatalf("Resolve() succeeded unexpectedly, want error")
			}
			if tc.wantSub != "" && !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}

func TestResolvePropagatesQueryAndRowsErrors(t *testing.T) {
	t.Run("query error", func(t *testing.T) {
		queryErr := errors.New("connection reset by peer")
		store := openStubStore(t, &stubState{queryErr: queryErr})
		_, err := store.Resolve(context.Background(), []string{"p1"})
		if err == nil {
			t.Fatal("expected query error, got nil")
		}
		if !errors.Is(err, queryErr) {
			t.Errorf("expected error to wrap %v, got %v", queryErr, err)
		}
	})

	t.Run("rows.Err error", func(t *testing.T) {
		iterErr := errors.New("stream truncated")
		state := &stubState{
			rows:    []stubRow{{id: "p1", kind: "persona", slug: "p1", content: "hello"}},
			iterErr: iterErr,
		}
		store := openStubStore(t, state)
		_, err := store.Resolve(context.Background(), []string{"p1"})
		if err == nil {
			t.Fatal("expected rows iteration error, got nil")
		}
		if !errors.Is(err, iterErr) {
			t.Errorf("expected error to wrap %v, got %v", iterErr, err)
		}
		if !state.wasRowsClosed() {
			t.Error("expected rows to be closed after iteration error")
		}
	})
}

func TestLoadDBURLFromFileOrEnv(t *testing.T) {
	const envSecret = "postgres://ro:env-super-secret@db.internal:5432/presets"
	const fileSecret = "postgres://ro:file-super-secret@db.internal:5432/presets"

	t.Run("file takes precedence over env", func(t *testing.T) {
		t.Setenv("AGENTFARM_DB_URL", envSecret)
		dir := t.TempDir()
		p := filepath.Join(dir, "db-url")
		if err := os.WriteFile(p, []byte("  "+fileSecret+"\n"), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		got, err := LoadDBURLFromFileOrEnv(p)
		if err != nil {
			t.Fatalf("LoadDBURLFromFileOrEnv() error = %v", err)
		}
		if got != fileSecret {
			t.Errorf("got %q, want %q", got, fileSecret)
		}
	})

	t.Run("env fallback", func(t *testing.T) {
		t.Setenv("AGENTFARM_DB_URL", "  "+envSecret+"\n")
		got, err := LoadDBURLFromFileOrEnv("")
		if err != nil {
			t.Fatalf("LoadDBURLFromFileOrEnv() error = %v", err)
		}
		if got != envSecret {
			t.Errorf("got %q, want %q", got, envSecret)
		}
	})

	t.Run("both empty returns ErrDBURLNotConfigured", func(t *testing.T) {
		t.Setenv("AGENTFARM_DB_URL", "   ")
		got, err := LoadDBURLFromFileOrEnv("")
		if !errors.Is(err, ErrDBURLNotConfigured) {
			t.Fatalf("err = %v, want ErrDBURLNotConfigured", err)
		}
		if got != "" {
			t.Errorf("got %q, want empty string", got)
		}
	})

	t.Run("empty file returns error", func(t *testing.T) {
		t.Setenv("AGENTFARM_DB_URL", envSecret)
		dir := t.TempDir()
		p := filepath.Join(dir, "empty-url")
		if err := os.WriteFile(p, []byte(" \n\t "), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		_, err := LoadDBURLFromFileOrEnv(p)
		if err == nil {
			t.Fatal("expected error for empty file, got nil")
		}
		if errors.Is(err, ErrDBURLNotConfigured) {
			t.Fatalf("empty file error should not be ErrDBURLNotConfigured")
		}
		if strings.Contains(err.Error(), envSecret) || strings.Contains(err.Error(), "env-super-secret") {
			t.Fatalf("error leaked secret: %q", err.Error())
		}
	})

	t.Run("unreadable file error does not leak secret", func(t *testing.T) {
		t.Setenv("AGENTFARM_DB_URL", envSecret)
		missingPath := filepath.Join(t.TempDir(), "does-not-exist")
		_, err := LoadDBURLFromFileOrEnv(missingPath)
		if err == nil {
			t.Fatal("expected error for missing file, got nil")
		}
		if strings.Contains(err.Error(), envSecret) || strings.Contains(err.Error(), "env-super-secret") {
			t.Fatalf("error leaked secret: %q", err.Error())
		}
	})
}

func TestOpenReadOnlyAndQueryErrorRedaction(t *testing.T) {
	const secretPass = "s3cr3t-P@ssword-999"
	const secretURL = "postgres://presets_ro:s3cr3t-P@ssword-999@pg.internal:5432/agentfarm?sslmode=require"

	t.Run("unknown driver error does not leak URL or password", func(t *testing.T) {
		_, err := OpenReadOnly("nonexistent-driver", secretURL)
		if err == nil {
			t.Fatal("expected error for unknown driver, got nil")
		}
		msg := err.Error()
		if strings.Contains(msg, secretURL) || strings.Contains(msg, secretPass) {
			t.Fatalf("OpenReadOnly error leaked credentials: %q", msg)
		}
	})

	t.Run("empty driver or URL rejected without leaking", func(t *testing.T) {
		if _, err := OpenReadOnly("", secretURL); err == nil {
			t.Fatal("expected error for empty driverName")
		} else if strings.Contains(err.Error(), secretURL) || strings.Contains(err.Error(), secretPass) {
			t.Fatalf("empty driver error leaked credentials: %q", err.Error())
		}
		if _, err := OpenReadOnly(stubDriverName, "   "); err == nil {
			t.Fatal("expected error for empty dbURL")
		}
	})

	t.Run("query and connect errors redact URL and password", func(t *testing.T) {
		dsn := registerStub(t, secretURL, &stubState{
			queryErr: fmt.Errorf("failed query on %s (password %s)", secretURL, secretPass),
		})
		store, err := OpenReadOnly(stubDriverName, dsn)
		if err != nil {
			t.Fatalf("OpenReadOnly() error = %v", err)
		}
		defer func() { _ = store.Close() }()

		if got := store.db.Stats().MaxOpenConnections; got != DefaultMaxOpenConns {
			t.Errorf("MaxOpenConnections = %d, want %d", got, DefaultMaxOpenConns)
		}

		_, err = store.Resolve(context.Background(), []string{"p1"})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		msg := err.Error()
		if strings.Contains(msg, secretURL) || strings.Contains(msg, secretPass) {
			t.Fatalf("Resolve error leaked credentials: %q", msg)
		}
		if errors.Unwrap(err) != nil {
			t.Fatalf("redacted Resolve error must not wrap raw error: %v", errors.Unwrap(err))
		}
	})

	t.Run("connect error with DSN password redacted", func(t *testing.T) {
		const dsnPass = "dsn-only-secret-42"
		const kvDSN = "host=pg.internal port=5432 user=presets_ro password=dsn-only-secret-42 dbname=agentfarm"
		registerStub(t, kvDSN, &stubState{
			openErr: fmt.Errorf("dial failed for %s", kvDSN),
		})
		store, err := OpenReadOnly(stubDriverName, kvDSN)
		if err != nil {
			t.Fatalf("OpenReadOnly() error = %v", err)
		}
		defer func() { _ = store.Close() }()

		_, err = store.Resolve(context.Background(), []string{"p1"})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		msg := err.Error()
		if strings.Contains(msg, kvDSN) || strings.Contains(msg, dsnPass) {
			t.Fatalf("Resolve error leaked DSN credentials: %q", msg)
		}
		if errors.Unwrap(err) != nil {
			t.Fatalf("redacted connect error must not wrap raw error: %v", errors.Unwrap(err))
		}
	})

	t.Run("single-quoted libpq password and literal plus in URL userinfo", func(t *testing.T) {
		const quotedDSN = `host=pg.internal user=ro password='p\'w\\s' dbname=agentfarm`
		registerStub(t, quotedDSN, &stubState{
			queryErr: errors.New(`auth failed for secret p'w\s`),
		})
		store, err := OpenReadOnly(stubDriverName, quotedDSN)
		if err != nil {
			t.Fatalf("OpenReadOnly() error = %v", err)
		}
		defer func() { _ = store.Close() }()

		_, err = store.Resolve(context.Background(), []string{"p1"})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if strings.Contains(err.Error(), `p'w\s`) || errors.Unwrap(err) != nil {
			t.Fatalf("single-quoted libpq password leaked or wrapped: %q (unwrap=%v)", err.Error(), errors.Unwrap(err))
		}

		// Authority password "+" must not turn into a space and redact spaces in errors.
		const plusURL = "postgres://ro:+@pg.internal:5432/presets"
		registerStub(t, plusURL, &stubState{
			queryErr: errors.New("connection refused by upstream"),
		})
		plusStore, err := OpenReadOnly(stubDriverName, plusURL)
		if err != nil {
			t.Fatalf("OpenReadOnly() error = %v", err)
		}
		defer func() { _ = plusStore.Close() }()

		_, err = plusStore.Resolve(context.Background(), []string{"p1"})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !strings.Contains(err.Error(), "connection refused by upstream") {
			t.Fatalf("literal '+' password unexpectedly redacted spaces: %q", err.Error())
		}
	})

	t.Run("query error with standard URL password redacted even via NewPostgresStore", func(t *testing.T) {
		const rawPass = "plainSecret123"
		const rawURL = "postgres://ro:plainSecret123@pg.internal:5432/presets?sslmode=require"
		dsn := registerStub(t, "", &stubState{
			queryErr: fmt.Errorf("connect %s failed", rawURL),
		})
		db, err := sql.Open(stubDriverName, dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		store, err := NewPostgresStore(db)
		if err != nil {
			t.Fatalf("NewPostgresStore: %v", err)
		}
		defer func() { _ = store.Close() }()

		_, err = store.Resolve(context.Background(), []string{"p1"})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if strings.Contains(err.Error(), rawPass) || strings.Contains(err.Error(), rawURL) {
			t.Fatalf("Resolve error leaked credentials: %q", err.Error())
		}
	})
}

func TestNewPostgresStoreAndClose(t *testing.T) {
	if _, err := NewPostgresStore(nil); err == nil {
		t.Fatal("NewPostgresStore(nil) = nil error, want error")
	}

	dsn := registerStub(t, "", &stubState{})
	db, err := sql.Open(stubDriverName, dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatalf("NewPostgresStore(db) error = %v", err)
	}
	if got := db.Stats().MaxOpenConnections; got != DefaultMaxOpenConns {
		t.Errorf("MaxOpenConnections = %d, want %d", got, DefaultMaxOpenConns)
	}
	if got := store.Stats().MaxOpenConnections; got != DefaultMaxOpenConns {
		t.Errorf("store.Stats().MaxOpenConnections = %d, want %d", got, DefaultMaxOpenConns)
	}
	var nilStore *PostgresStore
	if got := nilStore.Stats().MaxOpenConnections; got != 0 {
		t.Errorf("nilStore.Stats().MaxOpenConnections = %d, want 0", got)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close() error = %v", err)
	}
}
