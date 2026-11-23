package service

import (
	"context"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
)

func newSessionScopedSourceService(t *testing.T) (*SourceService, *sqliterepo.DataSourceRepository) {
	t.Helper()
	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_1", "u@example.com", "User", now, now); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_1", "Workspace", "workspace", "u_1", now, now); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	for _, sessionID := range []string{"s_1", "s_2"} {
		if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, sessionID, "ws_1", "u_1", "", now, now, now); err != nil {
			t.Fatalf("create session %s: %v", sessionID, err)
		}
	}

	dsRepo := sqliterepo.NewDataSourceRepository(store.DB)
	service := NewSourceService(
		dsRepo,
		sqliterepo.NewSourceConfigRepository(store.DB),
		sqliterepo.NewSourceSnapshotRepository(store.DB),
		sqliterepo.NewSessionSourceBindingRepository(store.DB),
		sqliterepo.NewSemanticProfileRepository(store.DB),
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		sqliterepo.NewSemanticAssetRepository(store.DB),
		sqliterepo.NewAuditEventRepository(store.DB),
	)
	return service, dsRepo
}

func TestEnsureFileSourceScopesUploadsToSession(t *testing.T) {
	ctx := context.Background()
	service, _ := newSessionScopedSourceService(t)

	first, err := service.EnsureFileSource(ctx, "ws_1", "s_1", "f_1", "data.csv", "u_1")
	if err != nil {
		t.Fatalf("ensure source for session 1: %v", err)
	}
	if first.SessionID != "s_1" || first.WorkspaceID != "ws_1" {
		t.Fatalf("expected session-scoped source, got session=%q workspace=%q", first.SessionID, first.WorkspaceID)
	}

	// The same session and file resolve to the same source.
	again, err := service.EnsureFileSource(ctx, "ws_1", "s_1", "f_1", "data.csv", "u_1")
	if err != nil {
		t.Fatalf("ensure existing source: %v", err)
	}
	if again.ID != first.ID {
		t.Fatalf("expected the same source for the same session and file, got %s and %s", first.ID, again.ID)
	}

	// Another session uploading its own file gets its own source.
	second, err := service.EnsureFileSource(ctx, "ws_1", "s_2", "f_2", "other.csv", "u_1")
	if err != nil {
		t.Fatalf("ensure source for session 2: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("expected distinct sources per session, got shared %s", second.ID)
	}
	if second.SessionID != "s_2" {
		t.Fatalf("expected session 2 owner, got %q", second.SessionID)
	}

	// A file already backing another session's upload does not leak that
	// source: the second session gets a source of its own.
	shared, err := service.EnsureFileSource(ctx, "ws_1", "s_2", "f_1", "data.csv", "u_1")
	if err != nil {
		t.Fatalf("ensure shared file for session 2: %v", err)
	}
	if shared.ID == first.ID {
		t.Fatalf("session 2 reused session 1's source %s", first.ID)
	}
	if shared.SessionID != "s_2" {
		t.Fatalf("expected session 2 owner for the shared file, got %q", shared.SessionID)
	}

	// File uploads cannot be workspace level.
	if _, err := service.EnsureFileSource(ctx, "ws_1", "", "f_3", "orphan.csv", "u_1"); err == nil {
		t.Fatal("expected an empty session_id to be rejected")
	}
}

func TestListPendingFileSourcesIsSessionScoped(t *testing.T) {
	ctx := context.Background()
	service, dsRepo := newSessionScopedSourceService(t)

	uploadA, err := service.EnsureFileSource(ctx, "ws_1", "s_1", "f_a", "a.csv", "u_1")
	if err != nil {
		t.Fatalf("ensure session 1 upload: %v", err)
	}
	uploadB, err := service.EnsureFileSource(ctx, "ws_1", "s_2", "f_b", "b.csv", "u_1")
	if err != nil {
		t.Fatalf("ensure session 2 upload: %v", err)
	}

	now := time.Now()
	// A legacy upload written before session scoping keeps the empty session_id
	// and stays visible to every session.
	legacyFileID := "f_legacy"
	legacy := &domain.DataSource{
		ID: "ds_legacy", WorkspaceID: "ws_1", Name: "legacy.csv",
		SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive,
		FileID: &legacyFileID, CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}
	if err := dsRepo.Create(ctx, legacy); err != nil {
		t.Fatalf("create legacy upload: %v", err)
	}
	// Connection sources are workspace shared but are not pending uploads.
	connection := &domain.DataSource{
		ID: "ds_connection", WorkspaceID: "ws_1", Name: "pg",
		SourceType: domain.SourceTypePostgresConnection, Status: domain.SourceStatusActive,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}
	if err := dsRepo.Create(ctx, connection); err != nil {
		t.Fatalf("create connection source: %v", err)
	}

	pendingIDs := func(sessionID string) map[string]struct{} {
		t.Helper()
		pending, err := service.ListPendingFileSources(ctx, "ws_1", sessionID)
		if err != nil {
			t.Fatalf("list pending for %s: %v", sessionID, err)
		}
		ids := make(map[string]struct{}, len(pending))
		for _, source := range pending {
			ids[source.SourceID] = struct{}{}
		}
		return ids
	}

	sessionOnePending := pendingIDs("s_1")
	if _, ok := sessionOnePending[uploadA.ID]; !ok {
		t.Errorf("session 1: expected its own upload to be pending, got %v", sessionOnePending)
	}
	if _, ok := sessionOnePending[uploadB.ID]; ok {
		t.Errorf("session 1: another session's upload leaked into pending, got %v", sessionOnePending)
	}
	if _, ok := sessionOnePending["ds_legacy"]; !ok {
		t.Errorf("session 1: expected the legacy workspace upload to stay visible, got %v", sessionOnePending)
	}
	if _, ok := sessionOnePending["ds_connection"]; ok {
		t.Errorf("session 1: connection sources must not be reported as pending uploads, got %v", sessionOnePending)
	}

	sessionTwoPending := pendingIDs("s_2")
	if _, ok := sessionTwoPending[uploadB.ID]; !ok {
		t.Errorf("session 2: expected its own upload to be pending, got %v", sessionTwoPending)
	}
	if _, ok := sessionTwoPending[uploadA.ID]; ok {
		t.Errorf("session 2: another session's upload leaked into pending, got %v", sessionTwoPending)
	}

	// A bound upload stops being pending, for its session only.
	if err := service.SessionSourceBindingRepo.Upsert(ctx, &domain.SessionSourceBinding{
		SessionID: "s_1", SourceID: uploadA.ID, SourceObjectKey: "source_object_a",
		ActiveSnapshotID: "snap_a", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("bind session 1 upload: %v", err)
	}
	if _, ok := pendingIDs("s_1")[uploadA.ID]; ok {
		t.Error("session 1: bound upload must not stay pending")
	}

	// Connection sources stay visible to both sessions through the shared
	// workspace visibility rule.
	for _, sessionID := range []string{"s_1", "s_2"} {
		sources, err := dsRepo.ListForSession(ctx, "ws_1", sessionID)
		if err != nil {
			t.Fatalf("list visible sources for %s: %v", sessionID, err)
		}
		foundConnection := false
		for _, source := range sources {
			if source.ID == connection.ID {
				foundConnection = true
			}
		}
		if !foundConnection {
			t.Errorf("session %s: expected the connection source to be visible", sessionID)
		}
	}
}
