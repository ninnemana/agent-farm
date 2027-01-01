package controlplane

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// PresetKindPersona identifies system-persona presets.
	PresetKindPersona = "persona"
	// PresetKindSkill identifies reusable agent skill presets.
	PresetKindSkill = "skill"
	// PresetKindGuardrail identifies policy/safety guardrail presets.
	PresetKindGuardrail = "guardrail"

	// PresetScopePersonal restricts a preset to its creating owner.
	PresetScopePersonal = "personal"
	// PresetScopeTeam shares a preset across members of a team.
	PresetScopeTeam = "team"
	// PresetScopeBuiltin marks read-only system-provided presets.
	PresetScopeBuiltin = "builtin"

	// BuiltinOpenUIPresetID is the stable UUID of the built-in read-only OpenUI Chat preset.
	BuiltinOpenUIPresetID = "00000000-0000-4000-8000-000000000001"

	maxPresetNameLength        = 64
	maxPresetDescriptionLength = 256
	maxPresetContentBytes      = 64 * 1024

	defaultOpenUIBuiltinPrompt = "You are Agent Farm OpenUI Chat. Respond using concise OpenUI Lang components (Stack, TextBlock, Callout, StatusList, CodeBlock, KeyValueList, ActionRow) grounded in real sandbox outputs."
)

// PresetSummary describes preset metadata without its prompt/content body.
type PresetSummary struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
	Owner       string `json:"owner,omitempty"`
	Team        string `json:"team,omitempty"`
	BuiltIn     bool   `json:"builtIn,omitempty"`
	UpdatedAt   string `json:"updatedAt"`
}

// PresetDetail extends PresetSummary with the full prompt/markdown content body.
type PresetDetail struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
	Owner       string `json:"owner,omitempty"`
	Team        string `json:"team,omitempty"`
	BuiltIn     bool   `json:"builtIn,omitempty"`
	UpdatedAt   string `json:"updatedAt"`
	Content     string `json:"content"`
}

// Summary projects a PresetDetail into its summary representation.
func (p PresetDetail) Summary() PresetSummary {
	return PresetSummary{
		ID:          p.ID,
		Kind:        p.Kind,
		Name:        p.Name,
		Description: p.Description,
		Scope:       p.Scope,
		Owner:       p.Owner,
		Team:        p.Team,
		BuiltIn:     p.BuiltIn,
		UpdatedAt:   p.UpdatedAt,
	}
}

// CreatePresetRequest carries inputs for creating a new personal or team preset.
type CreatePresetRequest struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Scope       string `json:"scope,omitempty"`
	Content     string `json:"content"`
}

// UpdatePresetRequest carries inputs for replacing an existing editable preset.
type UpdatePresetRequest struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Scope       string `json:"scope,omitempty"`
	Content     string `json:"content"`
}

// PresetStore persists presets across in-memory or Postgres-backed implementations.
type PresetStore interface {
	List(ctx context.Context) ([]PresetDetail, error)
	Get(ctx context.Context, id string) (*PresetDetail, error)
	Create(ctx context.Context, preset PresetDetail) (*PresetDetail, error)
	Update(ctx context.Context, preset PresetDetail) (*PresetDetail, error)
	Delete(ctx context.Context, id string) error
}

// BuiltinOpenUIPreset builds the read-only built-in "Agent Farm OpenUI Chat" preset.
func BuiltinOpenUIPreset(openUIPrompt string) PresetDetail {
	content := strings.TrimSpace(openUIPrompt)
	if content == "" {
		content = defaultOpenUIBuiltinPrompt
	}
	return PresetDetail{
		ID:          BuiltinOpenUIPresetID,
		Kind:        PresetKindPersona,
		Name:        "Agent Farm OpenUI Chat",
		Description: "Built-in read-only system prompt for generative OpenUI sandbox chat responses.",
		Scope:       PresetScopeBuiltin,
		BuiltIn:     true,
		UpdatedAt:   "2026-01-01T00:00:00Z",
		Content:     content,
	}
}

// MemoryPresetStore is a thread-safe in-memory PresetStore seeded with the built-in OpenUI preset.
type MemoryPresetStore struct {
	mu      sync.RWMutex
	presets map[string]PresetDetail
}

// NewMemoryPresetStore constructs an initialized MemoryPresetStore seeded with the built-in OpenUI preset.
func NewMemoryPresetStore(openUIPrompt string) *MemoryPresetStore {
	builtin := BuiltinOpenUIPreset(openUIPrompt)
	return &MemoryPresetStore{
		presets: map[string]PresetDetail{
			builtin.ID: builtin,
		},
	}
}

// List returns defensive copies of all stored presets.
func (m *MemoryPresetStore) List(ctx context.Context) ([]PresetDetail, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PresetDetail, 0, len(m.presets))
	for _, p := range m.presets {
		out = append(out, p)
	}
	return out, nil
}

// Get returns a defensive copy of the preset identified by id, or ErrNotFound.
func (m *MemoryPresetStore) Get(ctx context.Context, id string) (*PresetDetail, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.presets[id]
	if !ok {
		return nil, fmt.Errorf("%w: preset %q not found", ErrNotFound, id)
	}
	cp := p
	return &cp, nil
}

// Create stores a new preset, returning ErrAlreadyExists if the ID is already taken.
func (m *MemoryPresetStore) Create(ctx context.Context, preset PresetDetail) (*PresetDetail, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.presets == nil {
		m.presets = make(map[string]PresetDetail)
	}
	if _, exists := m.presets[preset.ID]; exists {
		return nil, fmt.Errorf("%w: preset %q already exists", ErrAlreadyExists, preset.ID)
	}
	m.presets[preset.ID] = preset
	cp := preset
	return &cp, nil
}

// Update replaces an existing preset, returning ErrNotFound if it does not exist.
func (m *MemoryPresetStore) Update(ctx context.Context, preset PresetDetail) (*PresetDetail, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.presets[preset.ID]; !exists {
		return nil, fmt.Errorf("%w: preset %q not found", ErrNotFound, preset.ID)
	}
	m.presets[preset.ID] = preset
	cp := preset
	return &cp, nil
}

// Delete removes a preset by id, returning ErrNotFound if it does not exist.
func (m *MemoryPresetStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.presets[id]; !exists {
		return fmt.Errorf("%w: preset %q not found", ErrNotFound, id)
	}
	delete(m.presets, id)
	return nil
}

// PostgresPresetStore persists presets in PostgreSQL using stdlib database/sql (zero extra deps).
type PostgresPresetStore struct {
	db      *sql.DB
	builtin PresetDetail
}

// NewPostgresPresetStore wraps an existing *sql.DB handle and seeds the read-only built-in OpenUI preset.
func NewPostgresPresetStore(db *sql.DB, openUIPrompt string) (*PostgresPresetStore, error) {
	if db == nil {
		return nil, errors.New("controlplane: postgres preset store db must not be nil")
	}
	return &PostgresPresetStore{
		db:      db,
		builtin: BuiltinOpenUIPreset(openUIPrompt),
	}, nil
}

// EnsureSchema creates the agentfarm_presets table if it does not already exist.
func (p *PostgresPresetStore) EnsureSchema(ctx context.Context) error {
	const ddl = `CREATE TABLE IF NOT EXISTS agentfarm_presets (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		scope TEXT NOT NULL,
		owner TEXT NOT NULL DEFAULT '',
		team TEXT NOT NULL DEFAULT '',
		built_in BOOLEAN NOT NULL DEFAULT FALSE,
		updated_at TEXT NOT NULL,
		content TEXT NOT NULL
	)`
	if _, err := p.db.ExecContext(ctx, ddl); err != nil {
		return fmt.Errorf("controlplane: ensure presets schema: %w", err)
	}
	return nil
}

// List returns all presets from Postgres plus the read-only built-in OpenUI preset.
func (p *PostgresPresetStore) List(ctx context.Context) ([]PresetDetail, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, kind, name, description, scope, owner, team, built_in, updated_at, content FROM agentfarm_presets ORDER BY updated_at DESC, name ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("controlplane: list presets from postgres: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]PresetDetail, 0)
	hasBuiltin := false
	for rows.Next() {
		var item PresetDetail
		if err := rows.Scan(
			&item.ID,
			&item.Kind,
			&item.Name,
			&item.Description,
			&item.Scope,
			&item.Owner,
			&item.Team,
			&item.BuiltIn,
			&item.UpdatedAt,
			&item.Content,
		); err != nil {
			return nil, fmt.Errorf("controlplane: scan preset row: %w", err)
		}
		if item.ID == p.builtin.ID {
			hasBuiltin = true
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("controlplane: iterate preset rows: %w", err)
	}
	if !hasBuiltin {
		out = append(out, p.builtin)
	}
	return out, nil
}

// Get fetches a single preset by id from Postgres (or returns the read-only built-in preset).
func (p *PostgresPresetStore) Get(ctx context.Context, id string) (*PresetDetail, error) {
	if id == p.builtin.ID {
		cp := p.builtin
		return &cp, nil
	}
	var item PresetDetail
	err := p.db.QueryRowContext(ctx,
		`SELECT id, kind, name, description, scope, owner, team, built_in, updated_at, content FROM agentfarm_presets WHERE id = $1`,
		id,
	).Scan(
		&item.ID,
		&item.Kind,
		&item.Name,
		&item.Description,
		&item.Scope,
		&item.Owner,
		&item.Team,
		&item.BuiltIn,
		&item.UpdatedAt,
		&item.Content,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: preset %q not found", ErrNotFound, id)
		}
		return nil, fmt.Errorf("controlplane: get preset from postgres: %w", err)
	}
	return &item, nil
}

// Create inserts a new preset row into Postgres.
func (p *PostgresPresetStore) Create(ctx context.Context, preset PresetDetail) (*PresetDetail, error) {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO agentfarm_presets (id, kind, name, description, scope, owner, team, built_in, updated_at, content) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		preset.ID,
		preset.Kind,
		preset.Name,
		preset.Description,
		preset.Scope,
		preset.Owner,
		preset.Team,
		preset.BuiltIn,
		preset.UpdatedAt,
		preset.Content,
	)
	if err != nil {
		return nil, fmt.Errorf("controlplane: insert preset into postgres: %w", err)
	}
	cp := preset
	return &cp, nil
}

// Update modifies an existing preset row in Postgres, returning ErrNotFound when no row matches.
func (p *PostgresPresetStore) Update(ctx context.Context, preset PresetDetail) (*PresetDetail, error) {
	res, err := p.db.ExecContext(ctx,
		`UPDATE agentfarm_presets SET kind = $2, name = $3, description = $4, scope = $5, owner = $6, team = $7, built_in = $8, updated_at = $9, content = $10 WHERE id = $1`,
		preset.ID,
		preset.Kind,
		preset.Name,
		preset.Description,
		preset.Scope,
		preset.Owner,
		preset.Team,
		preset.BuiltIn,
		preset.UpdatedAt,
		preset.Content,
	)
	if err != nil {
		return nil, fmt.Errorf("controlplane: update preset in postgres: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("controlplane: check updated preset rows: %w", err)
	}
	if affected == 0 {
		return nil, fmt.Errorf("%w: preset %q not found", ErrNotFound, preset.ID)
	}
	cp := preset
	return &cp, nil
}

// Delete removes a preset row by id from Postgres, returning ErrNotFound when no row matches.
func (p *PostgresPresetStore) Delete(ctx context.Context, id string) error {
	res, err := p.db.ExecContext(ctx, `DELETE FROM agentfarm_presets WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("controlplane: delete preset from postgres: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("controlplane: check deleted preset rows: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: preset %q not found", ErrNotFound, id)
	}
	return nil
}

func isValidPresetKind(kind string) bool {
	switch kind {
	case PresetKindPersona, PresetKindSkill, PresetKindGuardrail:
		return true
	default:
		return false
	}
}

func isValidPresetScope(scope string) bool {
	switch scope {
	case PresetScopePersonal, PresetScopeTeam, PresetScopeBuiltin:
		return true
	default:
		return false
	}
}

func generatePresetUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("controlplane: generate preset uuid: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // RFC 4122 version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant 10
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func callerMatchesTeam(caller Caller, team string) bool {
	team = strings.TrimSpace(team)
	if team == "" {
		return false
	}
	if strings.TrimSpace(caller.Team) == team {
		return true
	}
	for _, g := range caller.Groups {
		g = strings.TrimSpace(g)
		if g == team || g == "team:"+team || g == "team-leads:"+team {
			return true
		}
	}
	return false
}

func (s *Service) canReadPreset(caller Caller, preset PresetDetail) bool {
	if preset.BuiltIn || preset.Scope == PresetScopeBuiltin {
		return true
	}
	if preset.Scope == PresetScopeTeam {
		return callerMatchesTeam(caller, preset.Team) || s.IsAdmin(caller)
	}
	return preset.Owner != "" && preset.Owner == caller.Subject
}

func (s *Service) canWritePreset(caller Caller, preset PresetDetail) bool {
	if preset.BuiltIn || preset.Scope == PresetScopeBuiltin {
		return false
	}
	if preset.Scope == PresetScopeTeam {
		return callerMatchesTeam(caller, preset.Team) || s.IsAdmin(caller)
	}
	return preset.Owner != "" && preset.Owner == caller.Subject
}

func validatePresetFields(kind, name, description, scope, content string) (string, string, string, string, string, error) {
	kind = strings.TrimSpace(kind)
	if !isValidPresetKind(kind) {
		return "", "", "", "", "", fmt.Errorf("%w: kind must be persona, skill, or guardrail", ErrInvalidArgument)
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxPresetNameLength {
		return "", "", "", "", "", fmt.Errorf("%w: name must be between 1 and %d characters", ErrInvalidArgument, maxPresetNameLength)
	}
	description = strings.TrimSpace(description)
	if len(description) > maxPresetDescriptionLength {
		return "", "", "", "", "", fmt.Errorf("%w: description must be at most %d characters", ErrInvalidArgument, maxPresetDescriptionLength)
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = PresetScopePersonal
	}
	if scope == PresetScopeBuiltin {
		return "", "", "", "", "", fmt.Errorf("%w: builtin presets are read-only and cannot be created or modified", ErrPermissionDenied)
	}
	if scope != PresetScopePersonal && scope != PresetScopeTeam {
		return "", "", "", "", "", fmt.Errorf("%w: scope must be personal or team", ErrInvalidArgument)
	}
	if strings.TrimSpace(content) == "" {
		return "", "", "", "", "", fmt.Errorf("%w: content must not be empty", ErrInvalidArgument)
	}
	if len(content) > maxPresetContentBytes {
		return "", "", "", "", "", fmt.Errorf("%w: content must be at most %d bytes", ErrInvalidArgument, maxPresetContentBytes)
	}
	return kind, name, description, scope, content, nil
}

func (s *Service) requirePresetStore() (PresetStore, error) {
	if s == nil {
		return nil, errors.New("controlplane: service is not initialized")
	}
	if s.PresetStore == nil {
		return nil, fmt.Errorf("%w: preset store is not configured", ErrFailedPrecondition)
	}
	return s.PresetStore, nil
}

// ListPresets returns summaries of presets visible to caller, optionally filtered by kind and scope.
func (s *Service) ListPresets(ctx context.Context, caller Caller, kindFilter, scopeFilter string) ([]PresetSummary, error) {
	store, err := s.requirePresetStore()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	kindFilter = strings.TrimSpace(kindFilter)
	if kindFilter != "" && !isValidPresetKind(kindFilter) {
		return nil, fmt.Errorf("%w: invalid preset kind filter %q", ErrInvalidArgument, kindFilter)
	}
	scopeFilter = strings.TrimSpace(scopeFilter)
	if scopeFilter != "" && !isValidPresetScope(scopeFilter) {
		return nil, fmt.Errorf("%w: invalid preset scope filter %q", ErrInvalidArgument, scopeFilter)
	}

	all, err := store.List(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]PresetSummary, 0, len(all))
	for _, p := range all {
		if !s.canReadPreset(caller, p) {
			continue
		}
		if kindFilter != "" && p.Kind != kindFilter {
			continue
		}
		if scopeFilter != "" && p.Scope != scopeFilter {
			continue
		}
		out = append(out, p.Summary())
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].BuiltIn != out[j].BuiltIn {
			return out[i].BuiltIn
		}
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// GetPreset returns the full PresetDetail for id if visible to caller.
func (s *Service) GetPreset(ctx context.Context, caller Caller, id string) (*PresetDetail, error) {
	store, err := s.requirePresetStore()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: preset id is required", ErrInvalidArgument)
	}
	item, err := store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.canReadPreset(caller, *item) {
		return nil, fmt.Errorf("%w: caller cannot access preset %q", ErrPermissionDenied, id)
	}
	return item, nil
}

// CreatePreset validates and stores a new personal or team preset owned by caller.
func (s *Service) CreatePreset(ctx context.Context, caller Caller, req CreatePresetRequest) (*PresetDetail, error) {
	store, err := s.requirePresetStore()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	kind, name, desc, scope, content, err := validatePresetFields(req.Kind, req.Name, req.Description, req.Scope, req.Content)
	if err != nil {
		return nil, err
	}

	var team string
	if scope == PresetScopeTeam {
		team = strings.TrimSpace(caller.Team)
		if team == "" {
			return nil, fmt.Errorf("%w: caller team is required for team-scoped presets", ErrInvalidArgument)
		}
	}

	id, err := generatePresetUUID()
	if err != nil {
		return nil, err
	}

	detail := PresetDetail{
		ID:          id,
		Kind:        kind,
		Name:        name,
		Description: desc,
		Scope:       scope,
		Owner:       caller.Subject,
		Team:        team,
		BuiltIn:     false,
		UpdatedAt:   time.Now().UTC().Format(time.RFC3339),
		Content:     content,
	}
	return store.Create(ctx, detail)
}

// UpdatePreset validates and updates an existing editable preset. Built-in presets are rejected with ErrPermissionDenied.
func (s *Service) UpdatePreset(ctx context.Context, caller Caller, id string, req UpdatePresetRequest) (*PresetDetail, error) {
	store, err := s.requirePresetStore()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: preset id is required", ErrInvalidArgument)
	}
	existing, err := store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing.BuiltIn || existing.Scope == PresetScopeBuiltin {
		return nil, fmt.Errorf("%w: built-in preset %q is read-only", ErrPermissionDenied, id)
	}
	if !s.canWritePreset(caller, *existing) {
		return nil, fmt.Errorf("%w: caller cannot modify preset %q", ErrPermissionDenied, id)
	}

	kind, name, desc, scope, content, err := validatePresetFields(req.Kind, req.Name, req.Description, req.Scope, req.Content)
	if err != nil {
		return nil, err
	}

	if existing.Scope == PresetScopeTeam && scope == PresetScopePersonal {
		isOwner := existing.Owner != "" && existing.Owner == caller.Subject
		if !isOwner && !s.IsAdmin(caller) {
			return nil, fmt.Errorf("%w: only the preset owner or a platform admin may downgrade a team preset to personal", ErrPermissionDenied)
		}
	}

	var team string
	if scope == PresetScopeTeam {
		team = existing.Team
		if team == "" {
			team = strings.TrimSpace(caller.Team)
		}
		if team == "" {
			return nil, fmt.Errorf("%w: team is required for team-scoped presets", ErrInvalidArgument)
		}
	}

	updated := PresetDetail{
		ID:          existing.ID,
		Kind:        kind,
		Name:        name,
		Description: desc,
		Scope:       scope,
		Owner:       existing.Owner,
		Team:        team,
		BuiltIn:     false,
		UpdatedAt:   time.Now().UTC().Format(time.RFC3339),
		Content:     content,
	}
	return store.Update(ctx, updated)
}

// DeletePreset removes an editable preset. Built-in presets are rejected with ErrPermissionDenied.
func (s *Service) DeletePreset(ctx context.Context, caller Caller, id string) error {
	store, err := s.requirePresetStore()
	if err != nil {
		return err
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: preset id is required", ErrInvalidArgument)
	}
	existing, err := store.Get(ctx, id)
	if err != nil {
		return err
	}
	if existing.BuiltIn || existing.Scope == PresetScopeBuiltin {
		return fmt.Errorf("%w: built-in preset %q cannot be deleted", ErrPermissionDenied, id)
	}
	if !s.canWritePreset(caller, *existing) {
		return fmt.Errorf("%w: caller cannot delete preset %q", ErrPermissionDenied, id)
	}
	return store.Delete(ctx, id)
}
