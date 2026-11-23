package sqlite_test

import (
	"context"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	"github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
)

func openDataSourceRepo(t *testing.T) *sqlite.DataSourceRepository {
	t.Helper()
	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })
	return sqlite.NewDataSourceRepository(store.DB)
}

func newSource(t *testing.T, repo *sqlite.DataSourceRepository, id, workspaceID, sessionID, sourceType, fileID string) *domain.DataSource {
	t.Helper()
	now := time.Now()
	ds := &domain.DataSource{
		ID:          id,
		WorkspaceID: workspaceID,
		SessionID:   sessionID,
		Name:        id,
		SourceType:  domain.SourceType(sourceType),
		Status:      domain.SourceStatusActive,
		CreatedBy:   "u_1",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if fileID != "" {
		ds.FileID = &fileID
	}
	if err := repo.Create(context.Background(), ds); err != nil {
		t.Fatalf("create data source %s: %v", id, err)
	}
	return ds
}

func sourceIDs(sources []domain.DataSource) map[string]struct{} {
	ids := make(map[string]struct{}, len(sources))
	for _, ds := range sources {
		ids[ds.ID] = struct{}{}
	}
	return ids
}

func TestDataSourceSessionIDRoundTrips(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := openDataSourceRepo(t)

	created := newSource(t, repo, "ds_upload", "ws_1", "s_1", "file_upload", "f_1")
	stored, err := repo.GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("get data source: %v", err)
	}
	if stored.SessionID != "s_1" {
		t.Fatalf("expected session_id s_1, got %q", stored.SessionID)
	}
	if stored.FileID == nil || *stored.FileID != "f_1" {
		t.Fatalf("expected file_id f_1, got %#v", stored.FileID)
	}

	workspaceSource := newSource(t, repo, "ds_pg", "ws_1", "", "postgres_connection", "")
	stored, err = repo.GetByID(ctx, workspaceSource.ID)
	if err != nil {
		t.Fatalf("get workspace data source: %v", err)
	}
	if stored.SessionID != "" {
		t.Fatalf("expected empty session_id for a connection source, got %q", stored.SessionID)
	}
}

func TestListForSessionIsolatesUploadsButSharesConnectionSources(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := openDataSourceRepo(t)

	newSource(t, repo, "ds_a_upload", "ws_1", "s_a", "file_upload", "f_a")
	newSource(t, repo, "ds_b_upload", "ws_1", "s_b", "file_upload", "f_b")
	newSource(t, repo, "ds_connection", "ws_1", "", "postgres_connection", "")
	newSource(t, repo, "ds_legacy_upload", "ws_1", "", "file_upload", "f_legacy")
	newSource(t, repo, "ds_other_workspace", "ws_2", "s_a", "file_upload", "f_other")

	sessionA, err := repo.ListForSession(ctx, "ws_1", "s_a")
	if err != nil {
		t.Fatalf("list for session a: %v", err)
	}
	idsA := sourceIDs(sessionA)
	for _, want := range []string{"ds_a_upload", "ds_connection", "ds_legacy_upload"} {
		if _, ok := idsA[want]; !ok {
			t.Errorf("session a: expected %s to be visible, got %v", want, idsA)
		}
	}
	for _, forbidden := range []string{"ds_b_upload", "ds_other_workspace"} {
		if _, ok := idsA[forbidden]; ok {
			t.Errorf("session a: %s must not be visible, got %v", forbidden, idsA)
		}
	}

	sessionB, err := repo.ListForSession(ctx, "ws_1", "s_b")
	if err != nil {
		t.Fatalf("list for session b: %v", err)
	}
	idsB := sourceIDs(sessionB)
	if _, ok := idsB["ds_b_upload"]; !ok {
		t.Errorf("session b: expected its own upload to be visible, got %v", idsB)
	}
	if _, ok := idsB["ds_a_upload"]; ok {
		t.Errorf("session b: another session's upload must not be visible, got %v", idsB)
	}
	// Workspace-level rows stay visible to every session.
	if _, ok := idsB["ds_connection"]; !ok {
		t.Errorf("session b: expected the connection source to be visible, got %v", idsB)
	}

	// The workspace listing still contains every row; the handler filters it.
	all, err := repo.ListByWorkspace(ctx, "ws_1")
	if err != nil {
		t.Fatalf("list by workspace: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("expected 4 workspace rows, got %d (%v)", len(all), sourceIDs(all))
	}
}

func TestGetByFileIDForSessionReturnsOnlyMatchingSession(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := openDataSourceRepo(t)

	// Two sessions may legitimately reference the same backing file (an
	// artifact produced in one session and imported in another); each session
	// keeps its own source row.
	first := newSource(t, repo, "ds_a_same_file", "ws_1", "s_a", "file_upload", "f_shared")
	second := newSource(t, repo, "ds_b_same_file", "ws_1", "s_b", "file_upload", "f_shared")

	gotA, err := repo.GetByFileIDForSession(ctx, "f_shared", "s_a")
	if err != nil {
		t.Fatalf("get for session a: %v", err)
	}
	if gotA.ID != first.ID {
		t.Fatalf("session a: expected %s, got %s", first.ID, gotA.ID)
	}
	gotB, err := repo.GetByFileIDForSession(ctx, "f_shared", "s_b")
	if err != nil {
		t.Fatalf("get for session b: %v", err)
	}
	if gotB.ID != second.ID {
		t.Fatalf("session b: expected %s, got %s", second.ID, gotB.ID)
	}
	if _, err := repo.GetByFileIDForSession(ctx, "f_shared", "s_c"); err == nil {
		t.Fatal("expected a session without an source for the file to miss")
	}
}
