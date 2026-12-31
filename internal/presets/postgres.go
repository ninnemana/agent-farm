// Package presets resolves preset bundles from a read-only PostgreSQL database
// into Kubernetes ConfigMap entries mounted at /etc/agentfarm/presets.
//
// Expected PostgreSQL table schema:
//
//	CREATE TABLE presets (
//	    id      UUID PRIMARY KEY, -- queried as id::text
//	    kind    TEXT NOT NULL CHECK (kind IN ('persona', 'skill', 'guardrail')),
//	    slug    TEXT NOT NULL,
//	    content TEXT NOT NULL
//	);
package presets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/agent-farm/agent-farm/internal/controller"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	// DefaultMaxOpenConns bounds the per-replica Postgres connection pool,
	// matching docs/designs/kennel-operator.md.
	DefaultMaxOpenConns = 10

	defaultMaxIdleConns    = 2
	defaultConnMaxLifetime = 5 * time.Minute
)

// ErrDBURLNotConfigured indicates neither a presets DB URL file nor AGENTFARM_DB_URL was configured.
var ErrDBURLNotConfigured = errors.New("presets database URL not configured")

var (
	urlCredsPattern    = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+):([^\s/]+)@`)
	dsnPasswordPattern = regexp.MustCompile(`(?i)(\bpassword\s*=\s*)(?:'((?:\\.|[^'])*)'|(\S+))`)
)

// PostgresStore is a read-only PostgreSQL implementation of controller.PresetsStore.
type PostgresStore struct {
	db      *sql.DB
	secrets []string
}

var _ controller.PresetsStore = (*PostgresStore)(nil)

type presetRow struct {
	id      string
	kind    string
	slug    string
	content string
}

// NewPostgresStore wraps an existing *sql.DB handle and bounds its open connection pool.
func NewPostgresStore(db *sql.DB) (*PostgresStore, error) {
	if db == nil {
		return nil, errors.New("presets database handle is nil")
	}
	db.SetMaxOpenConns(DefaultMaxOpenConns)
	return &PostgresStore{db: db}, nil
}

// OpenReadOnly opens a bounded read-only SQL connection pool using the given driver and connection URL.
// Returned errors never contain dbURL or any embedded credentials.
func OpenReadOnly(driverName, dbURL string) (*PostgresStore, error) {
	driverName = strings.TrimSpace(driverName)
	if driverName == "" {
		return nil, errors.New("presets database driver name is empty")
	}
	dbURL = strings.TrimSpace(dbURL)
	if dbURL == "" {
		return nil, errors.New("presets database URL is empty")
	}
	secrets := extractSecrets(dbURL)
	db, err := sql.Open(driverName, dbURL)
	if err != nil {
		return nil, fmt.Errorf("open presets database (%s): %s", driverName, redactString(err.Error(), secrets))
	}
	db.SetMaxOpenConns(DefaultMaxOpenConns)
	db.SetMaxIdleConns(defaultMaxIdleConns)
	db.SetConnMaxLifetime(defaultConnMaxLifetime)
	return &PostgresStore{
		db:      db,
		secrets: secrets,
	}, nil
}

// Close closes the underlying *sql.DB pool safely.
func (s *PostgresStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	if err := s.db.Close(); err != nil {
		return sanitizeError("close presets database", err, s.secrets)
	}
	return nil
}

// Stats returns connection pool statistics for the underlying *sql.DB handle.
func (s *PostgresStore) Stats() sql.DBStats {
	if s == nil || s.db == nil {
		return sql.DBStats{}
	}
	return s.db.Stats()
}

// Resolve fetches the requested preset IDs via a parameterized read-only SELECT
// and renders them into valid Kubernetes ConfigMap data keys in deterministic request order.
func (s *PostgresStore) Resolve(ctx context.Context, ids []string) (map[string]string, error) {
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	if s == nil || s.db == nil {
		return nil, errors.New("presets store is not initialized")
	}

	uniqueIDs := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for i, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return nil, fmt.Errorf("preset ID at index %d is empty", i)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}

	placeholders := make([]string, len(uniqueIDs))
	args := make([]any, len(uniqueIDs))
	for i, id := range uniqueIDs {
		placeholders[i] = "$" + strconv.Itoa(i+1)
		args[i] = id
	}
	query := "SELECT id::text, kind, slug, content FROM presets WHERE id::text IN (" + strings.Join(placeholders, ", ") + ")"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sanitizeError("query presets", err, s.secrets)
	}
	defer func() { _ = rows.Close() }()

	byID := make(map[string]presetRow, len(uniqueIDs))
	for rows.Next() {
		var row presetRow
		if err := rows.Scan(&row.id, &row.kind, &row.slug, &row.content); err != nil {
			return nil, sanitizeError("scan preset row", err, s.secrets)
		}
		byID[row.id] = row
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeError("iterate preset rows", err, s.secrets)
	}

	var missing []string
	for _, id := range uniqueIDs {
		if _, ok := byID[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("presets not found: %s", strings.Join(missing, ", "))
	}

	result := make(map[string]string, len(uniqueIDs))
	var personas []string
	var guardrails []string

	for _, id := range uniqueIDs {
		row := byID[id]
		switch row.kind {
		case "persona":
			personas = append(personas, row.content)
		case "guardrail":
			guardrails = append(guardrails, row.content)
		case "skill":
			if strings.TrimSpace(row.slug) == "" || row.slug != strings.TrimSpace(row.slug) {
				return nil, fmt.Errorf("preset %q has empty or whitespace skill slug", row.id)
			}
			if errs := validation.IsConfigMapKey(row.slug); len(errs) > 0 {
				return nil, fmt.Errorf("preset %q has invalid skill slug %q: %s", row.id, row.slug, strings.Join(errs, "; "))
			}
			key := "skill-" + row.slug + ".md"
			if errs := validation.IsConfigMapKey(key); len(errs) > 0 {
				return nil, fmt.Errorf("preset %q produces invalid ConfigMap key %q: %s", row.id, key, strings.Join(errs, "; "))
			}
			if _, exists := result[key]; exists {
				return nil, fmt.Errorf("duplicate skill preset key %q (preset %q)", key, row.id)
			}
			result[key] = row.content
		default:
			return nil, fmt.Errorf("preset %q has invalid kind %q", row.id, row.kind)
		}
	}

	if len(personas) > 0 {
		result["persona.md"] = strings.Join(personas, "\n\n")
	}
	if len(guardrails) > 0 {
		result["guardrails.md"] = strings.Join(guardrails, "\n\n")
	}

	for key := range result {
		if errs := validation.IsConfigMapKey(key); len(errs) > 0 {
			return nil, fmt.Errorf("invalid ConfigMap key %q: %s", key, strings.Join(errs, "; "))
		}
	}

	return result, nil
}

// LoadDBURLFromFileOrEnv loads the read-only presets database URL from filePath if non-empty,
// otherwise falling back to the AGENTFARM_DB_URL environment variable.
// Returned errors never include any database URL or credential values.
func LoadDBURLFromFileOrEnv(filePath string) (string, error) {
	if trimmedPath := strings.TrimSpace(filePath); trimmedPath != "" {
		cleanPath := filepath.Clean(trimmedPath)
		raw, err := os.ReadFile(cleanPath)
		if err != nil {
			return "", fmt.Errorf("read presets database URL file %q: %w", cleanPath, err)
		}
		dbURL := strings.TrimSpace(string(raw))
		if dbURL == "" {
			return "", fmt.Errorf("presets database URL file %q is empty", cleanPath)
		}
		return dbURL, nil
	}
	dbURL := strings.TrimSpace(os.Getenv("AGENTFARM_DB_URL"))
	if dbURL == "" {
		return "", ErrDBURLNotConfigured
	}
	return dbURL, nil
}

func extractSecrets(dbURL string) []string {
	seen := make(map[string]struct{})
	add := func(s string) {
		if s == "" {
			return
		}
		seen[s] = struct{}{}
	}

	add(dbURL)
	trimmed := strings.TrimSpace(dbURL)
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

	// Also extract password from authority even if url.Parse failed (e.g., unescaped '@' in password).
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

	// Also extract password from libpq key=value DSN strings.
	for _, match := range dsnPasswordPattern.FindAllStringSubmatch(trimmed, -1) {
		if len(match) >= 4 {
			add(match[2])
			if match[2] != "" {
				unescaped := strings.NewReplacer(`\\`, `\`, `\'`, `'`).Replace(match[2])
				add(unescaped)
			}
			add(match[3])
		}
	}

	secrets := make([]string, 0, len(seen))
	for s := range seen {
		secrets = append(secrets, s)
	}
	// Replace longest values first so full URLs are scrubbed before shorter substrings.
	sort.Slice(secrets, func(i, j int) bool {
		if len(secrets[i]) != len(secrets[j]) {
			return len(secrets[i]) > len(secrets[j])
		}
		return secrets[i] < secrets[j]
	})
	return secrets
}

func redactString(msg string, secrets []string) string {
	out := msg
	for _, secret := range secrets {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, "[REDACTED]")
		}
	}
	out = urlCredsPattern.ReplaceAllString(out, "$1:[REDACTED]@")
	out = dsnPasswordPattern.ReplaceAllString(out, "${1}[REDACTED]")
	return out
}

func sanitizeError(prefix string, err error, secrets []string) error {
	if err == nil {
		return nil
	}
	raw := err.Error()
	redacted := redactString(raw, secrets)
	if redacted != raw {
		return fmt.Errorf("%s: %s", prefix, redacted)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}
