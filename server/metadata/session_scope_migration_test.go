package metadata

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// A database written by the previous binary has a data_sources table without
// session_id and records schema version 6. Opening it must apply the v7
// migration in place, preserve existing rows as workspace-level (empty
// session_id), and record the new generation.
func TestOpenUpgradesVersion6DatabaseWithDataSourceSessionID(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "metadata.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	legacyStatements := []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL)`,
		`CREATE TABLE data_sources (
			id TEXT PRIMARY KEY,
			workspace_id TEXT NOT NULL,
			name TEXT NOT NULL,
			source_type TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			file_id TEXT,
			created_by TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE INDEX idx_data_sources_workspace ON data_sources(workspace_id)`,
		`INSERT INTO schema_migrations (version, applied_at) VALUES (6, datetime('now'))`,
		`INSERT INTO data_sources (id, workspace_id, name, source_type, status, file_id, created_by, created_at, updated_at)
		 VALUES ('ds_legacy', 'ws_1', 'legacy.csv', 'file_upload', 'active', 'f_legacy', 'u_1', datetime('now'), datetime('now'))`,
	}
	for _, stmt := range legacyStatements {
		if _, err := raw.Exec(stmt); err != nil {
			raw.Close()
			t.Fatalf("prepare legacy database (%s): %v", stmt, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw sqlite: %v", err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatalf("open upgraded metadata store: %v", err)
	}
	defer store.DB.Close()

	version, err := store.SchemaVersion()
	if err != nil {
		t.Fatalf("read schema version: %v", err)
	}
	if version != SQLiteSchemaVersion {
		t.Fatalf("expected schema version %d after upgrade, got %d", SQLiteSchemaVersion, version)
	}

	exists, err := columnExists(store.DB, "data_sources", "session_id")
	if err != nil {
		t.Fatalf("inspect upgraded schema: %v", err)
	}
	if !exists {
		t.Fatal("expected the upgrade to add data_sources.session_id")
	}

	var sessionID string
	if err := store.DB.QueryRow(`SELECT session_id FROM data_sources WHERE id = 'ds_legacy'`).Scan(&sessionID); err != nil {
		t.Fatalf("read legacy row: %v", err)
	}
	if sessionID != "" {
		t.Fatalf("expected the legacy row to stay workspace level (empty session_id), got %q", sessionID)
	}

	// Reopening an already upgraded database is a no-op.
	second, err := Open(path)
	if err != nil {
		t.Fatalf("reopen upgraded metadata store: %v", err)
	}
	secondVersion, err := second.SchemaVersion()
	if err != nil {
		second.DB.Close()
		t.Fatalf("read schema version after reopen: %v", err)
	}
	second.DB.Close()
	if secondVersion != SQLiteSchemaVersion {
		t.Fatalf("expected schema version %d after reopen, got %d", SQLiteSchemaVersion, secondVersion)
	}
}
