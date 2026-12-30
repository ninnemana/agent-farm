package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agent-farm/agent-farm/internal/presets"
)

func TestPGXDriverRegistered(t *testing.T) {
	drivers := sql.Drivers()
	if !slices.Contains(drivers, "pgx") {
		t.Fatalf("sql.Drivers() = %v, want %q to be registered", drivers, "pgx")
	}
}

func TestOpenPresetsStoreUnconfigured(t *testing.T) {
	t.Setenv("AGENTFARM_DB_URL", "")

	store, err := openPresetsStore("pgx", "")
	if err != nil {
		t.Fatalf("openPresetsStore() error = %v, want nil", err)
	}
	if store != nil {
		t.Fatalf("openPresetsStore() = %v, want nil when unconfigured", store)
	}
}

func TestOpenPresetsStoreFromFile(t *testing.T) {
	t.Setenv("AGENTFARM_DB_URL", "")

	urlPath := filepath.Join(t.TempDir(), "presets-db-url")
	const validURL = "postgres://presets_ro:secret@127.0.0.1:5432/agentfarm?sslmode=require"
	if err := os.WriteFile(urlPath, []byte(validURL+"\n"), 0o600); err != nil {
		t.Fatalf("write url file: %v", err)
	}

	store, err := openPresetsStore("pgx", urlPath)
	if err != nil {
		t.Fatalf("openPresetsStore() error = %v", err)
	}
	if store == nil {
		t.Fatal("openPresetsStore() = nil, want non-nil *presets.PostgresStore")
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("store.Close() error = %v", err)
		}
	})

	if got := store.Stats().MaxOpenConnections; got != presets.DefaultMaxOpenConns {
		t.Fatalf("MaxOpenConnections = %d, want %d", got, presets.DefaultMaxOpenConns)
	}
}

func TestOpenPresetsStoreInvalidDriverRedactsCredentials(t *testing.T) {
	const secretPass = "super-secret-pg-pass-987"
	const secretURL = "postgres://presets_ro:super-secret-pg-pass-987@127.0.0.1:5432/agentfarm?sslmode=require"

	t.Setenv("AGENTFARM_DB_URL", "")
	urlPath := filepath.Join(t.TempDir(), "presets-db-url")
	if err := os.WriteFile(urlPath, []byte(secretURL), 0o600); err != nil {
		t.Fatalf("write url file: %v", err)
	}

	store, err := openPresetsStore("nonexistent-driver", urlPath)
	if err == nil {
		if store != nil {
			_ = store.Close()
		}
		t.Fatal("openPresetsStore() error = nil, want error for invalid driver")
	}
	msg := err.Error()
	if strings.Contains(msg, secretPass) || strings.Contains(msg, secretURL) {
		t.Fatalf("openPresetsStore() error leaked credentials: %q", msg)
	}
}

func TestOpenPresetsStoreFileErrors(t *testing.T) {
	const envSecretPass = "env-secret-must-not-leak-456"
	const envSecretURL = "postgres://presets_ro:env-secret-must-not-leak-456@127.0.0.1:5432/agentfarm?sslmode=require"
	t.Setenv("AGENTFARM_DB_URL", envSecretURL)

	t.Run("missing file returns error without leaking credentials", func(t *testing.T) {
		missingPath := filepath.Join(t.TempDir(), "does-not-exist")
		store, err := openPresetsStore("pgx", missingPath)
		if err == nil {
			if store != nil {
				_ = store.Close()
			}
			t.Fatal("openPresetsStore() error = nil, want error for missing file")
		}
		msg := err.Error()
		if strings.Contains(msg, envSecretPass) || strings.Contains(msg, envSecretURL) {
			t.Fatalf("missing file error leaked credentials: %q", msg)
		}
	})

	t.Run("empty file returns error without leaking credentials", func(t *testing.T) {
		emptyPath := filepath.Join(t.TempDir(), "empty-url")
		if err := os.WriteFile(emptyPath, []byte("   \n\t "), 0o600); err != nil {
			t.Fatalf("write empty file: %v", err)
		}
		store, err := openPresetsStore("pgx", emptyPath)
		if err == nil {
			if store != nil {
				_ = store.Close()
			}
			t.Fatal("openPresetsStore() error = nil, want error for empty file")
		}
		msg := err.Error()
		if strings.Contains(msg, envSecretPass) || strings.Contains(msg, envSecretURL) {
			t.Fatalf("empty file error leaked credentials: %q", msg)
		}
	})
}
