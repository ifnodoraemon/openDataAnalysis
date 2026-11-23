package postgres_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	"github.com/ifnodoraemon/openDataAnalysis/repository/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// testPostgresDSN keeps the PostgreSQL contract tests opt-in: they need a live
// server. The test runs the real goose migrations, so it also proves the
// session-scope migration (007) applies on PostgreSQL.
func testPostgresDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not set; skipping PostgreSQL integration test")
	}
	return dsn
}

func TestDataSourceSessionScopeOnPostgres(t *testing.T) {
	dsn := testPostgresDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	store, err := metadata.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres metadata store: %v", err)
	}
	defer store.Close()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres pool: %v", err)
	}
	defer pool.Close()

	const (
		workspaceID = "ws_session_scope_test"
		userID      = "u_session_scope_test"
		sessionA    = "s_session_scope_a"
		sessionB    = "s_session_scope_b"
	)
	seed := []string{
		`INSERT INTO users (id, email, name) VALUES ($1, 'session-scope@example.com', 'Session Scope')
		 ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO workspaces (id, name, slug, owner_user_id) VALUES ($1, 'Session Scope', 'session-scope-test', $2)
		 ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO sessions (id, workspace_id, user_id) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO sessions (id, workspace_id, user_id) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO files (id, workspace_id, uploaded_by, display_name, size_bytes, storage_provider, storage_key)
		 VALUES ('f_session_scope_a', $1, $2, 'a.csv', 1, 'local', 'session-scope/a.csv') ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO files (id, workspace_id, uploaded_by, display_name, size_bytes, storage_provider, storage_key)
		 VALUES ('f_session_scope_b', $1, $2, 'b.csv', 1, 'local', 'session-scope/b.csv') ON CONFLICT (id) DO NOTHING`,
	}
	args := [][]any{
		{userID},
		{workspaceID, userID},
		{sessionA, workspaceID, userID},
		{sessionB, workspaceID, userID},
		{workspaceID, userID},
		{workspaceID, userID},
	}
	for i, stmt := range seed {
		if _, err := pool.Exec(ctx, stmt, args[i]...); err != nil {
			t.Fatalf("seed statement %d: %v", i, err)
		}
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		for _, stmt := range []string{
			`DELETE FROM data_sources WHERE id LIKE 'ds_session_scope_%'`,
			`DELETE FROM sessions WHERE id IN ('` + sessionA + `', '` + sessionB + `')`,
			`DELETE FROM files WHERE id LIKE 'f_session_scope_%'`,
			`DELETE FROM workspaces WHERE id = '` + workspaceID + `'`,
			`DELETE FROM users WHERE id = '` + userID + `'`,
		} {
			_, _ = pool.Exec(cleanupCtx, stmt)
		}
	})

	repo := postgres.NewDataSourceRepository(pool)
	now := time.Now()
	fileA := "f_session_scope_a"
	fileB := "f_session_scope_b"
	uploadA := &domain.DataSource{
		ID: "ds_session_scope_a", WorkspaceID: workspaceID, SessionID: sessionA,
		Name: "a.csv", SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive,
		FileID: &fileA, CreatedBy: userID, CreatedAt: now, UpdatedAt: now,
	}
	uploadB := &domain.DataSource{
		ID: "ds_session_scope_b", WorkspaceID: workspaceID, SessionID: sessionB,
		Name: "b.csv", SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive,
		FileID: &fileB, CreatedBy: userID, CreatedAt: now, UpdatedAt: now,
	}
	connection := &domain.DataSource{
		ID: "ds_session_scope_connection", WorkspaceID: workspaceID,
		Name: "pg", SourceType: domain.SourceTypePostgresConnection, Status: domain.SourceStatusActive,
		CreatedBy: userID, CreatedAt: now, UpdatedAt: now,
	}
	legacy := &domain.DataSource{
		ID: "ds_session_scope_legacy", WorkspaceID: workspaceID,
		Name: "legacy.csv", SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive,
		FileID: &fileA, CreatedBy: userID, CreatedAt: now, UpdatedAt: now,
	}
	for _, source := range []*domain.DataSource{uploadA, uploadB, connection, legacy} {
		if err := repo.Create(ctx, source); err != nil {
			t.Fatalf("create data source %s: %v", source.ID, err)
		}
	}

	stored, err := repo.GetByID(ctx, uploadA.ID)
	if err != nil {
		t.Fatalf("get data source: %v", err)
	}
	if stored.SessionID != sessionA {
		t.Fatalf("expected session_id %q, got %q", sessionA, stored.SessionID)
	}

	scoped, err := repo.GetByFileIDForSession(ctx, fileA, sessionA)
	if err != nil {
		t.Fatalf("get file source for session a: %v", err)
	}
	if scoped.ID != uploadA.ID {
		t.Fatalf("expected %s, got %s", uploadA.ID, scoped.ID)
	}
	if _, err := repo.GetByFileIDForSession(ctx, fileB, sessionA); err == nil {
		t.Fatal("expected session a not to resolve session b's file source")
	}

	visibleToA, err := repo.ListForSession(ctx, workspaceID, sessionA)
	if err != nil {
		t.Fatalf("list for session a: %v", err)
	}
	visibleIDs := make(map[string]struct{}, len(visibleToA))
	for _, source := range visibleToA {
		visibleIDs[source.ID] = struct{}{}
	}
	if _, ok := visibleIDs[uploadA.ID]; !ok {
		t.Error("session a cannot see its own upload")
	}
	if _, ok := visibleIDs[connection.ID]; !ok {
		t.Error("session a cannot see the workspace connection source")
	}
	if _, ok := visibleIDs[legacy.ID]; !ok {
		t.Error("session a cannot see the legacy workspace upload")
	}
	for _, forbidden := range []string{uploadB.ID} {
		if _, ok := visibleIDs[forbidden]; ok {
			t.Errorf("session a sees another session's upload %s", forbidden)
		}
	}

	visibleToB, err := repo.ListForSession(ctx, workspaceID, sessionB)
	if err != nil {
		t.Fatalf("list for session b: %v", err)
	}
	for _, source := range visibleToB {
		if source.ID == uploadA.ID {
			t.Error("session b sees session a's upload")
		}
	}

	snapRepo := postgres.NewSourceSnapshotRepository(pool)
	liveSnap := &domain.SourceSnapshot{
		ID:             "snap_session_scope_live",
		SessionID:      sessionA,
		SourceID:       connection.ID,
		UpstreamKind:   "postgres_connection",
		UpstreamSchema: "public",
		UpstreamObject: "orders",
		RowCount:       42,
		ColumnCount:    5,
		Status:         domain.SnapshotStatusReady,
		Mode:           domain.SnapshotModeLive,
		ProfileMode:    domain.ProfileModeLive,
		ImportedAt:     now,
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM source_snapshots WHERE id = $1`, liveSnap.ID)
	})
	if err := snapRepo.Create(ctx, liveSnap); err != nil {
		t.Fatalf("create live snapshot: %v", err)
	}
	gotSnap, err := snapRepo.GetByID(ctx, liveSnap.ID)
	if err != nil {
		t.Fatalf("get snapshot by id: %v", err)
	}
	if gotSnap.Mode != domain.SnapshotModeLive || gotSnap.ProfileMode != domain.ProfileModeLive {
		t.Fatalf("snapshot mode round-trip mismatch: got mode=%q profile_mode=%q", gotSnap.Mode, gotSnap.ProfileMode)
	}
	sessionSnaps, err := snapRepo.ListBySession(ctx, sessionA)
	if err != nil {
		t.Fatalf("list snapshots by session: %v", err)
	}
	if len(sessionSnaps) == 0 || sessionSnaps[0].Mode != domain.SnapshotModeLive || sessionSnaps[0].ProfileMode != domain.ProfileModeLive {
		t.Fatalf("ListBySession mode round-trip mismatch: %+v", sessionSnaps)
	}
	sourceSnaps, err := snapRepo.ListBySource(ctx, connection.ID)
	if err != nil {
		t.Fatalf("list snapshots by source: %v", err)
	}
	if len(sourceSnaps) == 0 || sourceSnaps[0].Mode != domain.SnapshotModeLive || sourceSnaps[0].ProfileMode != domain.ProfileModeLive {
		t.Fatalf("ListBySource mode round-trip mismatch: %+v", sourceSnaps)
	}
}
