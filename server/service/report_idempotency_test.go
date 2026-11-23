package service

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
	"github.com/ifnodoraemon/openDataAnalysis/storage"
	"github.com/ifnodoraemon/openDataAnalysis/storage/local"
)

// Re-finalizing the same run must replace the previous report instead of
// colliding with reports.run_id and the files primary key, because the artifact
// identifiers are derived from the run id.
func TestSaveReportHTMLIsIdempotentForOneRun(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	store, err := metadata.Open(filepath.Join(root, "metadata.db"))
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	now := time.Now()
	if _, err := store.DB.Exec(
		`INSERT INTO users (id, email, password_hash, name, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"user_1", "u@example.com", "hash", "User", "active", now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.DB.Exec(
		`INSERT INTO workspaces (id, name, slug, owner_user_id, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"ws_1", "WS", "ws", "user_1", "active", now, now); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := store.DB.Exec(
		`INSERT INTO workspace_members (workspace_id, user_id, role, created_at) VALUES (?, ?, ?, ?)`,
		"ws_1", "user_1", "owner", now); err != nil {
		t.Fatalf("seed member: %v", err)
	}

	if _, err := store.DB.Exec(
		`INSERT INTO sessions (id, workspace_id, user_id, title, status, created_at, updated_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"s_1", "ws_1", "user_1", "Session", "active", now, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.DB.Exec(
		`INSERT INTO analysis_runs (id, session_id, workspace_id, user_id, run_kind, status, input_message, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"r_1", "s_1", "ws_1", "user_1", "root", "completed", "task", now, now); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	fileService := &FileService{
		Storage:       local.New(filepath.Join(root, "objects"), ""),
		FileRepo:      sqliterepo.NewFileRepository(store.DB),
		ReportRepo:    sqliterepo.NewReportRepository(store.DB),
		WorkspaceRepo: sqliterepo.NewWorkspaceRepository(store.DB),
		TxManager:     sqliterepo.NewTxManager(store.DB),
		TempDir:       filepath.Join(root, "tmp"),
	}

	input := SaveReportInput{
		RunID:       "r_1",
		SessionID:   "s_1",
		WorkspaceID: "ws_1",
		UserID:      "user_1",
		HTML:        "<p>first</p>",
		Snapshot:    domain.ReportSnapshot{Version: "v3", Title: "T", NeedsFinalize: false},
	}
	firstFile, err := fileService.SaveReportHTML(ctx, input)
	if err != nil {
		t.Fatalf("first save: %v", err)
	}

	input.HTML = "<p>second</p>"
	input.Snapshot.Title = "T2"
	file, err := fileService.SaveReportHTML(ctx, input)
	if err != nil {
		t.Fatalf("re-saving the same run must replace, not collide: %v", err)
	}
	if file == nil || file.ID != "rep_r_1" {
		t.Fatalf("unexpected artifact: %#v", file)
	}
	if file.StorageKey == firstFile.StorageKey {
		t.Fatalf("expected replacement save to write a new object key, got same %q", file.StorageKey)
	}
	if exists, err := fileService.Storage.Exists(ctx, firstFile.StorageKey); err != nil || exists {
		t.Fatalf("expected superseded object %q to be deleted after metadata switch, exists=%t err=%v", firstFile.StorageKey, exists, err)
	}
	if exists, err := fileService.Storage.Exists(ctx, file.StorageKey); err != nil || !exists {
		t.Fatalf("expected new object %q to exist, exists=%t err=%v", file.StorageKey, exists, err)
	}

	report, err := fileService.ReportRepo.GetByRunID(ctx, "r_1")
	if err != nil {
		t.Fatalf("read back report: %v", err)
	}
	if report.Title != "T2" || report.HTMLStorageKey != file.StorageKey {
		t.Fatalf("expected the replacement report, got %#v", report)
	}

	var count int
	if err := store.DB.QueryRow(`SELECT COUNT(1) FROM reports WHERE run_id = ?`, "r_1").Scan(&count); err != nil {
		t.Fatalf("count reports: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected exactly one report row per run, got %d", count)
	}
}

func TestSaveReportHTMLPreservesPreviousReportOnDBFailure(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	store, err := metadata.Open(filepath.Join(root, "metadata.db"))
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	now := time.Now()
	if _, err := store.DB.Exec(
		`INSERT INTO users (id, email, password_hash, name, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"user_1", "u@example.com", "hash", "User", "active", now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.DB.Exec(
		`INSERT INTO workspaces (id, name, slug, owner_user_id, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"ws_1", "WS", "ws", "user_1", "active", now, now); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := store.DB.Exec(
		`INSERT INTO workspace_members (workspace_id, user_id, role, created_at) VALUES (?, ?, ?, ?)`,
		"ws_1", "user_1", "owner", now); err != nil {
		t.Fatalf("seed member: %v", err)
	}
	if _, err := store.DB.Exec(
		`INSERT INTO sessions (id, workspace_id, user_id, title, status, created_at, updated_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"s_1", "ws_1", "user_1", "Session", "active", now, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.DB.Exec(
		`INSERT INTO analysis_runs (id, session_id, workspace_id, user_id, run_kind, status, input_message, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"r_1", "s_1", "ws_1", "user_1", "root", "completed", "task", now, now); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	fileService := &FileService{
		Storage:       local.New(filepath.Join(root, "objects"), ""),
		FileRepo:      sqliterepo.NewFileRepository(store.DB),
		ReportRepo:    sqliterepo.NewReportRepository(store.DB),
		WorkspaceRepo: sqliterepo.NewWorkspaceRepository(store.DB),
		TxManager:     sqliterepo.NewTxManager(store.DB),
		TempDir:       filepath.Join(root, "tmp"),
	}

	firstFile, err := fileService.SaveReportHTML(ctx, SaveReportInput{
		RunID:       "r_1",
		SessionID:   "s_1",
		WorkspaceID: "ws_1",
		UserID:      "user_1",
		HTML:        "<p>first</p>",
		Snapshot:    domain.ReportSnapshot{Version: "v3", Title: "First"},
	})
	if err != nil {
		t.Fatalf("first save: %v", err)
	}

	if _, err := store.DB.Exec(`CREATE TRIGGER fail_report_insert BEFORE INSERT ON reports BEGIN SELECT RAISE(ABORT, 'report insert failed'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	if _, err := fileService.SaveReportHTML(ctx, SaveReportInput{
		RunID:       "r_1",
		SessionID:   "s_1",
		WorkspaceID: "ws_1",
		UserID:      "user_1",
		HTML:        "<p>second</p>",
		Snapshot:    domain.ReportSnapshot{Version: "v3", Title: "Second"},
	}); err == nil {
		t.Fatal("expected SaveReportHTML to fail when report insert fails")
	}

	// Old report metadata and object must remain intact after rollback.
	report, err := fileService.ReportRepo.GetByRunID(ctx, "r_1")
	if err != nil {
		t.Fatalf("expected old report metadata to survive rollback: %v", err)
	}
	if report.Title != "First" || report.HTMLStorageKey != firstFile.StorageKey {
		t.Fatalf("unexpected report after rollback: %#v", report)
	}
	if exists, err := fileService.Storage.Exists(ctx, firstFile.StorageKey); err != nil || !exists {
		t.Fatalf("expected old report object to remain intact, exists=%t err=%v", exists, err)
	}
}

func TestOpenStoredObjectRejectsCrossWorkspaceKey(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := metadata.Open(filepath.Join(root, "metadata.db"))
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	now := time.Now()
	_, _ = store.DB.Exec(`INSERT INTO users (id, email, password_hash, name, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"user_1", "u@example.com", "hash", "User", "active", now, now)
	_, _ = store.DB.Exec(`INSERT INTO workspaces (id, name, slug, owner_user_id, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"ws_1", "WS1", "ws1", "user_1", "active", now, now)
	_, _ = store.DB.Exec(`INSERT INTO workspace_members (workspace_id, user_id, role, created_at) VALUES (?, ?, ?, ?)`,
		"ws_1", "user_1", "owner", now)

	objStore := local.New(filepath.Join(root, "objects"), "")
	if _, err := objStore.Put(ctx, storage.PutObjectRequest{
		Key:  "workspaces/ws_1/files/f1/source/ok.csv",
		Body: strings.NewReader("a,b\n1,2\n"),
	}); err != nil {
		t.Fatalf("put ws_1 object: %v", err)
	}
	if _, err := objStore.Put(ctx, storage.PutObjectRequest{
		Key:  "workspaces/ws_2/files/f2/source/secret.csv",
		Body: strings.NewReader("secret\n"),
	}); err != nil {
		t.Fatalf("put ws_2 object: %v", err)
	}

	fs := &FileService{
		Storage:       objStore,
		WorkspaceRepo: sqliterepo.NewWorkspaceRepository(store.DB),
	}

	reader, err := fs.OpenStoredObject(ctx, "user_1", "ws_1", "workspaces/ws_1/files/f1/source/ok.csv")
	if err != nil {
		t.Fatalf("expected own workspace key to open: %v", err)
	}
	data, _ := io.ReadAll(reader)
	_ = reader.Close()
	if string(data) != "a,b\n1,2\n" {
		t.Fatalf("unexpected content: %q", string(data))
	}

	for _, badKey := range []string{
		"workspaces/ws_2/files/f2/source/secret.csv",
		"workspaces/ws_1/../ws_2/files/f2/source/secret.csv",
		"/workspaces/ws_1/files/f1/source/ok.csv",
		"workspaces/ws_10/files/f1/source/ok.csv",
	} {
		if _, err := fs.OpenStoredObject(ctx, "user_1", "ws_1", badKey); err == nil {
			t.Fatalf("expected key %q to be rejected", badKey)
		}
	}
}
