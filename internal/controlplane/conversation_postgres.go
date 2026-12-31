package controlplane

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultConversationsMaxOpenConns bounds the per-replica Postgres conversation pool.
	DefaultConversationsMaxOpenConns = 10

	defaultConversationsMaxIdleConns    = 2
	defaultConversationsConnMaxLifetime = 5 * time.Minute
)

var (
	convURLCredsPattern    = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+):([^\s/]+)@`)
	convDSNPasswordPattern = regexp.MustCompile(`(?i)(\bpassword\s*=\s*)(?:'((?:\\.|[^'])*)'|(\S+))`)
)

// PostgresConversationStore is a PostgreSQL-backed ConversationStore and RecordPurger
// using Go's stdlib database/sql.
//
// Expected PostgreSQL schema:
//
//	CREATE TABLE sandbox_conversations (
//	    id         BIGSERIAL PRIMARY KEY,
//	    kennel_uid TEXT NOT NULL,
//	    role       TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
//	    content    TEXT NOT NULL,
//	    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
//	);
//	CREATE INDEX idx_sandbox_conversations_kennel_uid_id ON sandbox_conversations (kennel_uid, id);
type PostgresConversationStore struct {
	db      *sql.DB
	secrets []string
}

var (
	_ ConversationStore = (*PostgresConversationStore)(nil)
	_ RecordPurger      = (*PostgresConversationStore)(nil)
)

// OpenPostgresConversationStore opens a bounded SQL connection pool for sandbox conversation history.
// Returned errors never contain dsn or any embedded credentials.
func OpenPostgresConversationStore(driverName, dsn string) (*PostgresConversationStore, error) {
	driverName = strings.TrimSpace(driverName)
	if driverName == "" {
		return nil, errors.New("controlplane: conversations database driver name is empty")
	}
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, errors.New("controlplane: conversations database DSN is empty")
	}
	secrets := extractConversationSecrets(dsn)
	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("controlplane: open conversations database (%s): %s", driverName, redactConversationString(err.Error(), secrets))
	}
	db.SetMaxOpenConns(DefaultConversationsMaxOpenConns)
	db.SetMaxIdleConns(defaultConversationsMaxIdleConns)
	db.SetConnMaxLifetime(defaultConversationsConnMaxLifetime)
	return &PostgresConversationStore{
		db:      db,
		secrets: secrets,
	}, nil
}

// NewPostgresConversationStore wraps an existing *sql.DB handle and bounds its open connection pool.
// Any strings passed in redactSecrets (including DSNs or passwords) are scrubbed from returned errors.
func NewPostgresConversationStore(db *sql.DB, redactSecrets ...string) (*PostgresConversationStore, error) {
	if db == nil {
		return nil, errors.New("controlplane: conversations database handle is nil")
	}
	db.SetMaxOpenConns(DefaultConversationsMaxOpenConns)
	return &PostgresConversationStore{
		db:      db,
		secrets: extractConversationSecrets(redactSecrets...),
	}, nil
}

// Close closes the underlying *sql.DB pool safely.
func (s *PostgresConversationStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	if err := s.db.Close(); err != nil {
		return sanitizeConversationError("controlplane: close conversations database", err, s.secrets)
	}
	return nil
}

// AppendCompletedTurn transactionally persists a completed user/assistant turn pair for kennelUID.
// Cancelled contexts and empty inputs are rejected before writing.
func (s *PostgresConversationStore) AppendCompletedTurn(ctx context.Context, kennelUID string, userMsg, assistantMsg string) error {
	if s == nil || s.db == nil {
		return errors.New("controlplane: conversations store is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	kennelUID = strings.TrimSpace(kennelUID)
	if kennelUID == "" || strings.TrimSpace(userMsg) == "" || assistantMsg == "" {
		return fmt.Errorf("%w: kennelUID, userMsg, and assistantMsg are required", ErrInvalidArgument)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sanitizeConversationError("controlplane: begin conversation transaction", err, s.secrets)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	now := time.Now().UTC()
	const insertQuery = `INSERT INTO sandbox_conversations (kennel_uid, role, content, created_at) VALUES ($1, $2, $3, $4)`
	if _, err := tx.ExecContext(ctx, insertQuery, kennelUID, "user", userMsg, now); err != nil {
		return sanitizeConversationError("controlplane: insert user conversation turn", err, s.secrets)
	}
	if _, err := tx.ExecContext(ctx, insertQuery, kennelUID, "assistant", assistantMsg, now); err != nil {
		return sanitizeConversationError("controlplane: insert assistant conversation turn", err, s.secrets)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return sanitizeConversationError("controlplane: commit conversation transaction", err, s.secrets)
	}
	committed = true
	return nil
}

// History returns all persisted turns for kennelUID ordered oldest-first.
func (s *PostgresConversationStore) History(ctx context.Context, kennelUID string) ([]ChatTurn, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("controlplane: conversations store is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	kennelUID = strings.TrimSpace(kennelUID)
	if kennelUID == "" {
		return []ChatTurn{}, nil
	}

	const query = `SELECT role, content, created_at FROM sandbox_conversations WHERE kennel_uid = $1 ORDER BY id ASC`
	rows, err := s.db.QueryContext(ctx, query, kennelUID)
	if err != nil {
		return nil, sanitizeConversationError("controlplane: query conversation history", err, s.secrets)
	}
	defer func() { _ = rows.Close() }()

	turns := []ChatTurn{}
	for rows.Next() {
		var (
			role      string
			content   string
			createdAt time.Time
		)
		if err := rows.Scan(&role, &content, &createdAt); err != nil {
			return nil, sanitizeConversationError("controlplane: scan conversation row", err, s.secrets)
		}
		var ts string
		if !createdAt.IsZero() {
			ts = createdAt.UTC().Format(time.RFC3339)
		}
		turns = append(turns, ChatTurn{
			Role:      role,
			Content:   content,
			Timestamp: ts,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeConversationError("controlplane: iterate conversation rows", err, s.secrets)
	}
	return turns, nil
}

// ListKennelUIDs returns the distinct Kennel UIDs present in sandbox_conversations in sorted order.
func (s *PostgresConversationStore) ListKennelUIDs(ctx context.Context) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("controlplane: conversations store is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	const query = `SELECT DISTINCT kennel_uid FROM sandbox_conversations ORDER BY kennel_uid ASC`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, sanitizeConversationError("controlplane: list conversation kennel UIDs", err, s.secrets)
	}
	defer func() { _ = rows.Close() }()

	uids := []string{}
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, sanitizeConversationError("controlplane: scan conversation kennel UID", err, s.secrets)
		}
		if trimmed := strings.TrimSpace(uid); trimmed != "" {
			uids = append(uids, trimmed)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeConversationError("controlplane: iterate conversation kennel UIDs", err, s.secrets)
	}
	return uids, nil
}

// PurgeKennelUID deletes all persisted conversation rows for a single Kennel UID.
func (s *PostgresConversationStore) PurgeKennelUID(ctx context.Context, uid string) error {
	if s == nil || s.db == nil {
		return errors.New("controlplane: conversations store is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return nil
	}
	const query = `DELETE FROM sandbox_conversations WHERE kennel_uid = $1`
	if _, err := s.db.ExecContext(ctx, query, uid); err != nil {
		return sanitizeConversationError("controlplane: purge conversation kennel UID", err, s.secrets)
	}
	return nil
}

// PurgeKennelUIDs deletes all persisted conversation rows for the given Kennel UIDs.
func (s *PostgresConversationStore) PurgeKennelUIDs(ctx context.Context, uids []string) error {
	if s == nil || s.db == nil {
		return errors.New("controlplane: conversations store is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	unique := make([]string, 0, len(uids))
	seen := make(map[string]struct{}, len(uids))
	for _, raw := range uids {
		uid := strings.TrimSpace(raw)
		if uid == "" {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		seen[uid] = struct{}{}
		unique = append(unique, uid)
	}
	if len(unique) == 0 {
		return nil
	}

	placeholders := make([]string, len(unique))
	args := make([]any, len(unique))
	for i, uid := range unique {
		placeholders[i] = "$" + strconv.Itoa(i+1)
		args[i] = uid
	}
	query := "DELETE FROM sandbox_conversations WHERE kennel_uid IN (" + strings.Join(placeholders, ", ") + ")"
	if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
		return sanitizeConversationError("controlplane: purge conversation kennel UIDs", err, s.secrets)
	}
	return nil
}

func extractConversationSecrets(rawInputs ...string) []string {
	seen := make(map[string]struct{})
	add := func(s string) {
		if s == "" {
			return
		}
		seen[s] = struct{}{}
	}

	for _, raw := range rawInputs {
		add(raw)
		trimmed := strings.TrimSpace(raw)
		add(trimmed)

		if u, err := url.Parse(trimmed); err == nil {
			if u.User != nil {
				if pw, ok := u.User.Password(); ok && pw != "" {
					add(pw)
					add(url.QueryEscape(pw))
				}
			}
			if pw := u.Query().Get("password"); pw != "" {
				add(pw)
				add(url.QueryEscape(pw))
			}
		}

		// Extract password from authority even if url.Parse fails (e.g., unescaped '@').
		if schemeIdx := strings.Index(trimmed, "://"); schemeIdx != -1 {
			authority := trimmed[schemeIdx+3:]
			if cut := strings.IndexAny(authority, "/?"); cut != -1 {
				authority = authority[:cut]
			}
			if atIdx := strings.LastIndex(authority, "@"); atIdx != -1 {
				userinfo := authority[:atIdx]
				if colonIdx := strings.Index(userinfo, ":"); colonIdx != -1 {
					rawPass := userinfo[colonIdx+1:]
					add(rawPass)
					if unescaped, err := url.PathUnescape(rawPass); err == nil {
						add(unescaped)
					}
				}
			}
		}

		// Extract password from libpq key=value DSN strings.
		for _, match := range convDSNPasswordPattern.FindAllStringSubmatch(trimmed, -1) {
			if len(match) >= 4 {
				add(match[2])
				if match[2] != "" {
					unescaped := strings.NewReplacer(`\\`, `\`, `\'`, `'`).Replace(match[2])
					add(unescaped)
				}
				add(match[3])
			}
		}
	}

	secrets := make([]string, 0, len(seen))
	for s := range seen {
		secrets = append(secrets, s)
	}
	sort.Slice(secrets, func(i, j int) bool {
		if len(secrets[i]) != len(secrets[j]) {
			return len(secrets[i]) > len(secrets[j])
		}
		return secrets[i] < secrets[j]
	})
	return secrets
}

func redactConversationString(msg string, secrets []string) string {
	out := msg
	for _, secret := range secrets {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, "[REDACTED]")
		}
	}
	out = convURLCredsPattern.ReplaceAllString(out, "$1:[REDACTED]@")
	out = convDSNPasswordPattern.ReplaceAllString(out, "${1}[REDACTED]")
	return out
}

func sanitizeConversationError(prefix string, err error, secrets []string) error {
	if err == nil {
		return nil
	}
	raw := err.Error()
	redacted := redactConversationString(raw, secrets)
	if redacted != raw {
		return fmt.Errorf("%s: %s", prefix, redacted)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}
