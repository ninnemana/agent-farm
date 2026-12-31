package controlplane

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

func TestPresetService_CRUDAndAccessControl(t *testing.T) {
	svc := &Service{
		PresetStore: NewMemoryPresetStore("Custom OpenUI prompt"),
		AdminGroups: []string{"platform-admins"},
	}
	ctx := context.Background()

	alice := Caller{Subject: "okta|alice", Email: "alice@example.com", Team: "platform"}
	bob := Caller{Subject: "okta|bob", Email: "bob@example.com", Team: "platform"}
	carol := Caller{Subject: "okta|carol", Email: "carol@example.com", Team: "ml"}

	// Built-in OpenUI preset is visible to everyone and read-only.
	initial, err := svc.ListPresets(ctx, alice, "", "")
	if err != nil {
		t.Fatalf("ListPresets failed: %v", err)
	}
	if len(initial) != 1 || initial[0].ID != BuiltinOpenUIPresetID || !initial[0].BuiltIn || initial[0].Name != "Agent Farm OpenUI Chat" {
		t.Fatalf("unexpected initial presets: %+v", initial)
	}
	builtinDetail, err := svc.GetPreset(ctx, alice, BuiltinOpenUIPresetID)
	if err != nil || builtinDetail.Content != "Custom OpenUI prompt" {
		t.Fatalf("GetPreset builtin = %+v, err = %v", builtinDetail, err)
	}
	if _, err := svc.UpdatePreset(ctx, alice, BuiltinOpenUIPresetID, UpdatePresetRequest{
		Kind: PresetKindPersona, Name: "Hacked", Content: "nope",
	}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("UpdatePreset builtin err = %v, want ErrPermissionDenied", err)
	}
	if err := svc.DeletePreset(ctx, alice, BuiltinOpenUIPresetID); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("DeletePreset builtin err = %v, want ErrPermissionDenied", err)
	}

	// Validation checks.
	if _, err := svc.CreatePreset(ctx, alice, CreatePresetRequest{
		Kind: "invalid", Name: "x", Content: "y",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid kind err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.CreatePreset(ctx, alice, CreatePresetRequest{
		Kind: PresetKindSkill, Name: strings.Repeat("a", 65), Content: "y",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("long name err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.CreatePreset(ctx, alice, CreatePresetRequest{
		Kind: PresetKindSkill, Name: "ok", Content: "",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty content err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.CreatePreset(ctx, alice, CreatePresetRequest{
		Kind: PresetKindSkill, Name: "too-big", Content: strings.Repeat("x", maxPresetContentBytes+1),
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("oversized content err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.CreatePreset(ctx, alice, CreatePresetRequest{
		Kind: PresetKindSkill, Name: "no-builtin", Scope: PresetScopeBuiltin, Content: "x",
	}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("create builtin scope err = %v, want ErrPermissionDenied", err)
	}

	// Create personal preset (alice only).
	personal, err := svc.CreatePreset(ctx, alice, CreatePresetRequest{
		Kind:        PresetKindSkill,
		Name:        "Go Refactor",
		Description: "Idiomatic Go refactoring checklist",
		Scope:       PresetScopePersonal,
		Content:     "Always run go test -race.",
	})
	if err != nil {
		t.Fatalf("CreatePreset personal failed: %v", err)
	}
	if personal.ID == "" || personal.Owner != alice.Subject || personal.Scope != PresetScopePersonal {
		t.Fatalf("unexpected personal preset: %+v", personal)
	}

	// Create team preset (shared with bob on platform, hidden from carol on ml).
	teamPreset, err := svc.CreatePreset(ctx, alice, CreatePresetRequest{
		Kind:        PresetKindGuardrail,
		Name:        "No Production Secrets",
		Description: "Block secret echoing",
		Scope:       PresetScopeTeam,
		Content:     "Never print credentials.",
	})
	if err != nil {
		t.Fatalf("CreatePreset team failed: %v", err)
	}
	if teamPreset.Team != "platform" {
		t.Fatalf("teamPreset.Team = %q, want platform", teamPreset.Team)
	}

	// Bob sees builtin + teamPreset (not alice's personal preset).
	bobList, err := svc.ListPresets(ctx, bob, "", "")
	if err != nil {
		t.Fatalf("ListPresets bob failed: %v", err)
	}
	if len(bobList) != 2 {
		t.Fatalf("bob sees %d presets, want 2: %+v", len(bobList), bobList)
	}
	if _, err := svc.GetPreset(ctx, bob, personal.ID); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("bob GetPreset personal err = %v, want ErrPermissionDenied", err)
	}

	// Carol (different team) sees only builtin, cannot read or modify teamPreset.
	carolList, err := svc.ListPresets(ctx, carol, "", "")
	if err != nil {
		t.Fatalf("ListPresets carol failed: %v", err)
	}
	if len(carolList) != 1 || carolList[0].ID != BuiltinOpenUIPresetID {
		t.Fatalf("carol sees unexpected presets: %+v", carolList)
	}
	if _, err := svc.UpdatePreset(ctx, carol, teamPreset.ID, UpdatePresetRequest{
		Kind: PresetKindGuardrail, Name: "Stolen", Scope: PresetScopeTeam, Content: "bad",
	}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("carol UpdatePreset team err = %v, want ErrPermissionDenied", err)
	}

	// Filter by kind and scope.
	guardrails, err := svc.ListPresets(ctx, bob, PresetKindGuardrail, PresetScopeTeam)
	if err != nil || len(guardrails) != 1 || guardrails[0].ID != teamPreset.ID {
		t.Fatalf("filtered guardrails = %+v, err = %v", guardrails, err)
	}

	// Bob on same team can update teamPreset; Alice can update & delete personal.
	updatedTeam, err := svc.UpdatePreset(ctx, bob, teamPreset.ID, UpdatePresetRequest{
		Kind:        PresetKindGuardrail,
		Name:        "No Production Secrets v2",
		Description: "Updated policy",
		Scope:       PresetScopeTeam,
		Content:     "Never print credentials or DSNs.",
	})
	if err != nil || updatedTeam.Name != "No Production Secrets v2" {
		t.Fatalf("UpdatePreset team = %+v, err = %v", updatedTeam, err)
	}

	if err := svc.DeletePreset(ctx, bob, personal.ID); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("bob DeletePreset personal err = %v, want ErrPermissionDenied", err)
	}
	if err := svc.DeletePreset(ctx, alice, personal.ID); err != nil {
		t.Fatalf("alice DeletePreset personal failed: %v", err)
	}
	if _, err := svc.GetPreset(ctx, alice, personal.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPreset after delete err = %v, want ErrNotFound", err)
	}

	// Non-owner teammate (bob) cannot downgrade teamPreset from team -> personal.
	if _, err := svc.UpdatePreset(ctx, bob, teamPreset.ID, UpdatePresetRequest{
		Kind:    PresetKindGuardrail,
		Name:    "Hijacked Personal",
		Scope:   PresetScopePersonal,
		Content: "mine now",
	}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("non-owner team->personal downgrade err = %v, want ErrPermissionDenied", err)
	}

	// Former owner (alice) who left the platform team can no longer read/modify/delete platform's teamPreset.
	aliceLeftTeam := Caller{Subject: alice.Subject, Email: alice.Email, Team: "other-team"}
	if _, err := svc.GetPreset(ctx, aliceLeftTeam, teamPreset.ID); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("former owner left team GetPreset err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.UpdatePreset(ctx, aliceLeftTeam, teamPreset.ID, UpdatePresetRequest{
		Kind:    PresetKindGuardrail,
		Name:    "Stale Owner Edit",
		Scope:   PresetScopeTeam,
		Content: "should fail",
	}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("former owner left team UpdatePreset err = %v, want ErrPermissionDenied", err)
	}

	// Original owner still on team (alice) MAY downgrade teamPreset from team -> personal.
	downgraded, err := svc.UpdatePreset(ctx, alice, teamPreset.ID, UpdatePresetRequest{
		Kind:    PresetKindGuardrail,
		Name:    "Moved Personal",
		Scope:   PresetScopePersonal,
		Content: "owner personal copy",
	})
	if err != nil || downgraded.Scope != PresetScopePersonal || downgraded.Team != "" {
		t.Fatalf("owner team->personal downgrade = %+v, err = %v", downgraded, err)
	}
}

// --- Minimal stdlib database/sql/driver stub for testing PostgresPresetStore with zero external deps ---

type stubPresetDBState struct {
	mu          sync.Mutex
	schemaReady bool
	rows        map[string]PresetDetail
}

type stubPresetDriver struct {
	mu     sync.Mutex
	states map[string]*stubPresetDBState
}

func (d *stubPresetDriver) state(dsn string) *stubPresetDBState {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.states == nil {
		d.states = make(map[string]*stubPresetDBState)
	}
	st, ok := d.states[dsn]
	if !ok {
		st = &stubPresetDBState{rows: make(map[string]PresetDetail)}
		d.states[dsn] = st
	}
	return st
}

func (d *stubPresetDriver) Open(name string) (driver.Conn, error) {
	return &stubPresetConn{st: d.state(name)}, nil
}

type stubPresetConn struct {
	st *stubPresetDBState
}

func (c *stubPresetConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("not implemented")
}
func (c *stubPresetConn) Close() error              { return nil }
func (c *stubPresetConn) Begin() (driver.Tx, error) { return nil, errors.New("not implemented") }

func (c *stubPresetConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	q := strings.TrimSpace(query)
	c.st.mu.Lock()
	defer c.st.mu.Unlock()

	switch {
	case strings.HasPrefix(q, "CREATE TABLE"):
		c.st.schemaReady = true
		return driver.RowsAffected(0), nil
	case strings.HasPrefix(q, "INSERT INTO agentfarm_presets"):
		item := PresetDetail{
			ID:          args[0].Value.(string),
			Kind:        args[1].Value.(string),
			Name:        args[2].Value.(string),
			Description: args[3].Value.(string),
			Scope:       args[4].Value.(string),
			Owner:       args[5].Value.(string),
			Team:        args[6].Value.(string),
			BuiltIn:     args[7].Value.(bool),
			UpdatedAt:   args[8].Value.(string),
			Content:     args[9].Value.(string),
		}
		c.st.rows[item.ID] = item
		return driver.RowsAffected(1), nil
	case strings.HasPrefix(q, "UPDATE agentfarm_presets"):
		id := args[0].Value.(string)
		if _, ok := c.st.rows[id]; !ok {
			return driver.RowsAffected(0), nil
		}
		c.st.rows[id] = PresetDetail{
			ID:          id,
			Kind:        args[1].Value.(string),
			Name:        args[2].Value.(string),
			Description: args[3].Value.(string),
			Scope:       args[4].Value.(string),
			Owner:       args[5].Value.(string),
			Team:        args[6].Value.(string),
			BuiltIn:     args[7].Value.(bool),
			UpdatedAt:   args[8].Value.(string),
			Content:     args[9].Value.(string),
		}
		return driver.RowsAffected(1), nil
	case strings.HasPrefix(q, "DELETE FROM agentfarm_presets"):
		id := args[0].Value.(string)
		if _, ok := c.st.rows[id]; !ok {
			return driver.RowsAffected(0), nil
		}
		delete(c.st.rows, id)
		return driver.RowsAffected(1), nil
	default:
		return nil, errors.New("unsupported exec query: " + q)
	}
}

func (c *stubPresetConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q := strings.TrimSpace(query)
	c.st.mu.Lock()
	defer c.st.mu.Unlock()

	var items []PresetDetail
	if strings.Contains(q, "WHERE id = $1") {
		id := args[0].Value.(string)
		if item, ok := c.st.rows[id]; ok {
			items = append(items, item)
		}
	} else {
		for _, item := range c.st.rows {
			items = append(items, item)
		}
	}
	return &stubPresetRows{items: items}, nil
}

type stubPresetRows struct {
	items []PresetDetail
	idx   int
}

func (r *stubPresetRows) Columns() []string {
	return []string{"id", "kind", "name", "description", "scope", "owner", "team", "built_in", "updated_at", "content"}
}

func (r *stubPresetRows) Close() error { return nil }

func (r *stubPresetRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.items) {
		return io.EOF
	}
	it := r.items[r.idx]
	r.idx++
	dest[0] = it.ID
	dest[1] = it.Kind
	dest[2] = it.Name
	dest[3] = it.Description
	dest[4] = it.Scope
	dest[5] = it.Owner
	dest[6] = it.Team
	dest[7] = it.BuiltIn
	dest[8] = it.UpdatedAt
	dest[9] = it.Content
	return nil
}

var (
	registerStubDriverOnce sync.Once
	globalStubPresetDriver = &stubPresetDriver{}
)

func TestPostgresPresetStore_WithStubDriver(t *testing.T) {
	registerStubDriverOnce.Do(func() {
		sql.Register("agentfarm-preset-stub", globalStubPresetDriver)
	})

	db, err := sql.Open("agentfarm-preset-stub", "dsn-test-1")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := NewPostgresPresetStore(db, "OpenUI SQL prompt")
	if err != nil {
		t.Fatalf("NewPostgresPresetStore: %v", err)
	}
	ctx := context.Background()
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	svc := &Service{PresetStore: store}
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com", Team: "platform"}

	created, err := svc.CreatePreset(ctx, alice, CreatePresetRequest{
		Kind:        PresetKindPersona,
		Name:        "Staff SRE",
		Description: "Production incident triage persona",
		Scope:       PresetScopePersonal,
		Content:     "Check metrics before mutating state.",
	})
	if err != nil {
		t.Fatalf("CreatePreset via PostgresPresetStore: %v", err)
	}

	got, err := svc.GetPreset(ctx, alice, created.ID)
	if err != nil || got.Content != "Check metrics before mutating state." {
		t.Fatalf("GetPreset = %+v, err = %v", got, err)
	}

	list, err := svc.ListPresets(ctx, alice, "", "")
	if err != nil || len(list) != 2 {
		t.Fatalf("ListPresets = %+v, err = %v (want 2 including built-in)", list, err)
	}

	updated, err := svc.UpdatePreset(ctx, alice, created.ID, UpdatePresetRequest{
		Kind:        PresetKindPersona,
		Name:        "Staff SRE v2",
		Description: "Updated description",
		Scope:       PresetScopePersonal,
		Content:     "Check logs and metrics.",
	})
	if err != nil || updated.Name != "Staff SRE v2" {
		t.Fatalf("UpdatePreset = %+v, err = %v", updated, err)
	}

	if err := svc.DeletePreset(ctx, alice, created.ID); err != nil {
		t.Fatalf("DeletePreset: %v", err)
	}
	if _, err := svc.GetPreset(ctx, alice, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPreset after delete err = %v, want ErrNotFound", err)
	}
}
