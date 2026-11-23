package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/data"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	"github.com/ifnodoraemon/openDataAnalysis/repository"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
)

func TestBuildProfileFactsRejectsUnknownMode(t *testing.T) {
	t.Parallel()

	_, err := buildProfileFacts(&data.SchemaInfo{}, domain.ProfileMode("unknown"), 0, 0, false)
	if err == nil {
		t.Fatal("expected unknown profile mode to be rejected")
	}
}

func TestNewSourceServiceRejectsMissingDependencies(t *testing.T) {
	t.Parallel()

	defer func() {
		if recover() == nil {
			t.Fatal("expected missing repositories to panic")
		}
	}()
	NewSourceService(nil, nil, nil, nil, nil, nil, nil, nil)
}

func TestBuildProfileFactsRequiresLimitForTruncation(t *testing.T) {
	t.Parallel()

	_, err := buildProfileFacts(&data.SchemaInfo{}, domain.ProfileModeExact, 0, 0, true)
	if err == nil {
		t.Fatal("expected truncated import without a row limit to be rejected")
	}
}

func TestSnapshotImportDoesNotActivateOrDestroyDataBeforeFinalize(t *testing.T) {
	ctx := context.Background()
	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	defer store.DB.Close()
	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_1", "u@example.com", "User", now, now); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_1", "Workspace", "workspace", "u_1", now, now); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, "s_1", "ws_1", "u_1", "", now, now, now); err != nil {
		t.Fatalf("create session: %v", err)
	}
	dsRepo := sqliterepo.NewDataSourceRepository(store.DB)
	if err := dsRepo.Create(ctx, &domain.DataSource{ID: "ds_1", WorkspaceID: "ws_1", Name: "Source", SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive, CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("create source: %v", err)
	}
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
	ingester := data.NewIngester(t.TempDir())
	if err := ingester.InitDB("s_1"); err != nil {
		t.Fatalf("init analysis db: %v", err)
	}
	defer ingester.Destroy()

	finalize := func(snapshot *domain.SourceSnapshot, value string) *SnapshotImportResult {
		if err := ingester.CreateTypedTable(snapshot.AnalysisTableName, []string{"value"}, []data.ColumnType{data.TypeText}); err != nil {
			t.Fatalf("create snapshot table: %v", err)
		}
		if err := ingester.InsertBatchValues(snapshot.AnalysisTableName, []string{"value"}, [][]interface{}{{value}}); err != nil {
			t.Fatalf("insert snapshot value: %v", err)
		}
		result, err := service.FinalizeSnapshotImport(ctx, SnapshotImportCompletion{
			SnapshotID: snapshot.ID, SessionID: "s_1", SourceID: "ds_1", UpstreamKind: "file_upload",
			AnalysisTableName: snapshot.AnalysisTableName, RowCount: 1, ColCount: 1, RowsImported: 1, Ingester: ingester,
		})
		if err != nil {
			t.Fatalf("finalize snapshot: %v", err)
		}
		return result
	}

	first, err := service.BeginSnapshotImport(ctx, "s_1", "ds_1", "file_upload", "", "")
	if err != nil {
		t.Fatalf("begin first snapshot: %v", err)
	}
	firstResult := finalize(first, "old")

	second, err := service.BeginSnapshotImport(ctx, "s_1", "ds_1", "file_upload", "", "")
	if err != nil {
		t.Fatalf("begin replacement snapshot: %v", err)
	}
	fileSourceKey := SourceObjectKey("ds_1", "file_upload", "", "")
	binding, err := service.SessionSourceBindingRepo.GetBySessionSourceObject(ctx, "s_1", "ds_1", fileSourceKey)
	if err != nil || binding == nil || binding.ActiveSnapshotID != first.ID {
		t.Fatalf("creating snapshot changed active binding: binding=%#v err=%v", binding, err)
	}
	queryResult, err := data.ExecuteQueryDetailedContext(ctx, ingester.GetDB(), `SELECT value FROM "`+firstResult.TableName+`"`, 5*time.Second)
	var rows []map[string]interface{}
	if queryResult != nil {
		rows = queryResult.Rows
	}
	if err != nil || len(rows) != 1 || rows[0]["value"] != "old" {
		t.Fatalf("old snapshot stopped being readable: rows=%#v err=%v", rows, err)
	}

	secondResult := finalize(second, "new")
	binding, err = service.SessionSourceBindingRepo.GetBySessionSourceObject(ctx, "s_1", "ds_1", fileSourceKey)
	if err != nil || binding == nil || binding.ActiveSnapshotID != second.ID {
		t.Fatalf("completed snapshot was not activated: binding=%#v err=%v", binding, err)
	}
	if _, err := data.ExecuteQueryDetailedContext(ctx, ingester.GetDB(), `SELECT value FROM "`+firstResult.TableName+`"`, 5*time.Second); err == nil {
		t.Fatal("superseded snapshot table was not cleaned up")
	}
	queryResult, err = data.ExecuteQueryDetailedContext(ctx, ingester.GetDB(), `SELECT value FROM "`+secondResult.TableName+`"`, 5*time.Second)
	if queryResult != nil {
		rows = queryResult.Rows
	}
	if err != nil || len(rows) != 1 || rows[0]["value"] != "new" {
		t.Fatalf("active replacement snapshot is unreadable: rows=%#v err=%v", rows, err)
	}
}

func TestSelectProfileForSnapshotUsesActiveSessionSnapshot(t *testing.T) {
	t.Parallel()

	profiles := []domain.SemanticProfile{
		{ID: "sp_other_session", SessionID: "s_other", SnapshotID: "snap_active"},
		{ID: "sp_old", SessionID: "s_1", SnapshotID: "snap_old"},
		{ID: "sp_active", SessionID: "s_1", SnapshotID: "snap_active"},
	}

	got, err := selectProfileForSnapshot(profiles, "s_1", "snap_active")
	if err != nil {
		t.Fatalf("select profile: %v", err)
	}
	if got == nil || got.ID != "sp_active" {
		t.Fatalf("expected active session snapshot profile, got %#v", got)
	}
}

func TestSelectProfileForSnapshotRejectsMultipleMatches(t *testing.T) {
	t.Parallel()

	profiles := []domain.SemanticProfile{
		{ID: "sp_1", SessionID: "s_1", SnapshotID: "snap_1"},
		{ID: "sp_2", SessionID: "s_1", SnapshotID: "snap_1"},
	}
	if _, err := selectProfileForSnapshot(profiles, "s_1", "snap_1"); err == nil {
		t.Fatal("expected duplicate matching profiles to be rejected")
	}
}

func TestConfirmProfileRejectsInvalidPatchJSON(t *testing.T) {
	t.Parallel()

	profile := &domain.SemanticProfile{
		ID:          "sp_1",
		SessionID:   "s_1",
		SourceID:    "ds_1",
		ProfileJSON: `{}`,
	}
	service := &SourceService{
		DataSourceRepo:           &fakeDataSourceRepo{sources: map[string]*domain.DataSource{"ds_1": {ID: "ds_1", WorkspaceID: "ws_1"}}},
		SemanticProfileRepo:      &fakeSemanticProfileRepo{profile: profile},
		SemanticConfirmationRepo: &fakeSemanticConfirmationRepo{},
	}

	_, _, err := service.ConfirmProfile(context.Background(), "sp_1", "ws_1", "s_1", "u_1", "session", `{"bad"`, "", domain.ConfirmationProvenanceAuthenticatedRequest)
	if err == nil || !strings.Contains(err.Error(), "invalid overrides_json") {
		t.Fatalf("expected invalid overrides_json error, got %v", err)
	}
}

func TestWorkspaceConfirmationPersistsReusableSemanticAssets(t *testing.T) {
	t.Parallel()

	profile := &domain.SemanticProfile{
		ID:                "sp_1",
		SessionID:         "s_1",
		SourceID:          "ds_1",
		SchemaSignature:   "sig_1",
		AnalysisTableName: "records",
		ProfileJSON:       `{"schema":{"table_name":"records"}}`,
	}
	assetRepo := &fakeSemanticAssetRepo{}
	auditRepo := &fakeAuditEventRepo{}
	service := &SourceService{
		DataSourceRepo:           &fakeDataSourceRepo{sources: map[string]*domain.DataSource{"ds_1": {ID: "ds_1", WorkspaceID: "ws_1"}}},
		SemanticProfileRepo:      &fakeSemanticProfileRepo{profile: profile},
		SemanticConfirmationRepo: &fakeSemanticConfirmationRepo{},
		SemanticAssetRepo:        assetRepo,
		AuditEventRepo:           auditRepo,
	}

	confirmed, auditErrors, err := service.ConfirmProfile(context.Background(), "sp_1", "ws_1", "s_1", "u_1", "workspace", `{
		"annotations":{"field_a":"user value"},
		"display":{"precision":3},
		"notes":["user supplied"]
	}`, "", domain.ConfirmationProvenanceAuthenticatedRequest)
	if err != nil {
		t.Fatalf("ConfirmProfile returned error: %v", err)
	}
	if len(auditErrors) != 0 {
		t.Fatalf("unexpected audit errors: %v", auditErrors)
	}
	if confirmed.ProfileJSON != `{"schema":{"table_name":"records"}}` {
		t.Fatalf("observed profile facts were rewritten by a confirmation: %s", confirmed.ProfileJSON)
	}
	if len(assetRepo.assets) != 1 {
		t.Fatalf("expected one exact confirmation patch asset, got %#v", assetRepo.assets)
	}
	for _, asset := range assetRepo.assets {
		if asset.AssetKey != asset.CreatedFromConfirmationID || !strings.Contains(asset.AssetValueJSON, `"annotations"`) || !strings.Contains(asset.AssetValueJSON, `"display"`) || !strings.Contains(asset.AssetValueJSON, `"notes"`) {
			t.Fatalf("expected the complete authorized patch under an opaque confirmation identity, got %#v", asset)
		}
	}
	if len(auditRepo.events) == 0 {
		t.Fatalf("expected semantic confirmation/asset audit events")
	}
}

func TestSemanticAssetIDIsStableForConfirmationIdentity(t *testing.T) {
	t.Parallel()

	first := semanticAssetID("ws_1", "sig_1", domain.SemanticAssetKindPatch, "sc_1")
	second := semanticAssetID("ws_1", "sig_1", domain.SemanticAssetKindPatch, "sc_1")
	different := semanticAssetID("ws_1", "sig_1", domain.SemanticAssetKindPatch, "sc_2")

	if first == "" || !strings.HasPrefix(first, "sa_") {
		t.Fatalf("expected stable semantic asset id, got %q", first)
	}
	if first != second {
		t.Fatalf("expected same upsert key to produce same id, got %q and %q", first, second)
	}
	if first == different {
		t.Fatalf("expected different asset key to produce different id")
	}
}

func TestGetSemanticAssetsRequiresRepositoryAndExactIdentity(t *testing.T) {
	t.Parallel()

	service := &SourceService{}
	if _, err := service.GetSemanticAssets(context.Background(), "ws_1", "sig_1"); err == nil {
		t.Fatal("expected missing semantic asset repository error")
	}

	service.SemanticAssetRepo = &fakeSemanticAssetRepo{}
	if _, err := service.GetSemanticAssets(context.Background(), " ws_1", "sig_1"); err == nil {
		t.Fatal("expected non-exact workspace identity error")
	}
}

func TestRecordAuditEventFillsRequiredFields(t *testing.T) {
	t.Parallel()

	auditRepo := &fakeAuditEventRepo{}
	service := &SourceService{AuditEventRepo: auditRepo}

	err := service.RecordAuditEvent(context.Background(), domain.AuditEvent{
		WorkspaceID:  "ws_1",
		EventType:    "data_source_imported",
		ResourceType: "source_snapshot",
		ResourceID:   "snap_1",
		PayloadJSON:  "{}",
	})
	if err != nil {
		t.Fatalf("RecordAuditEvent returned error: %v", err)
	}

	if len(auditRepo.events) != 1 {
		t.Fatalf("expected one audit event, got %#v", auditRepo.events)
	}
	event := auditRepo.events[0]
	if !strings.HasPrefix(event.ID, "ae_") {
		t.Fatalf("expected generated audit event id, got %q", event.ID)
	}
	if event.PayloadJSON != "{}" {
		t.Fatalf("expected exact payload json, got %q", event.PayloadJSON)
	}
	if event.CreatedAt.IsZero() {
		t.Fatal("expected generated created_at")
	}
}

func TestGetSessionProfileDetailRejectsCrossSessionProfile(t *testing.T) {
	t.Parallel()

	service := &SourceService{
		SemanticProfileRepo: &fakeSemanticProfileRepo{profile: &domain.SemanticProfile{
			ID:        "sp_1",
			SessionID: "other_session",
		}},
		SemanticConfirmationRepo: &fakeSemanticConfirmationRepo{},
	}

	_, _, err := service.GetSessionProfileDetail(context.Background(), "current_session", "sp_1")
	if err == nil || !strings.Contains(err.Error(), "does not belong to session") {
		t.Fatalf("expected cross-session profile to be rejected, got %v", err)
	}
}

func TestCreateSemanticProfileDoesNotSelfConfirmFacts(t *testing.T) {
	t.Parallel()

	repo := &fakeSemanticProfileRepo{}
	service := &SourceService{
		SemanticProfileRepo: repo,
	}

	profile, err := service.CreateSemanticProfile(context.Background(), "s_1", "ds_1", "snap_1", "records", "sig_1", ProfiledFacts{})
	if err != nil {
		t.Fatalf("CreateSemanticProfile returned error: %v", err)
	}
	if profile.ProfileStatus != domain.ProfileStatusProfiled {
		t.Fatalf("expected model-profiled facts to remain unconfirmed, got %q", profile.ProfileStatus)
	}
	if repo.profile == nil || repo.profile.ProfileStatus != domain.ProfileStatusProfiled {
		t.Fatalf("expected persisted profile status to remain unconfirmed, got %#v", repo.profile)
	}
}

func TestSourceObjectKeyUsesObjectLevelIdentity(t *testing.T) {
	t.Parallel()

	fileKey := SourceObjectKey("ds_file", "file_upload", "", "")
	if !strings.HasPrefix(fileKey, "source_object_") || len(fileKey) != len("source_object_")+64 {
		t.Fatalf("expected canonical opaque file source key, got %q", fileKey)
	}

	first := SourceObjectKey("ds_pg", "postgres_connection", "public", "orders")
	second := SourceObjectKey("ds_pg", "postgres_connection", "sales", "orders")
	if first == second {
		t.Fatalf("expected structured source identities to produce distinct keys, got %q %q", first, second)
	}
	if first != SourceObjectKey("ds_pg", "postgres_connection", "public", "orders") {
		t.Fatal("expected source object identity to be deterministic")
	}
}

func TestQuotePGIdentifierEscapesQuotes(t *testing.T) {
	t.Parallel()

	got, err := quotePGIdentifier(`Sales "Archive"`)
	if err != nil {
		t.Fatalf("quotePGIdentifier returned error: %v", err)
	}
	if got != `"Sales ""Archive"""` {
		t.Fatalf("unexpected quoted identifier: %s", got)
	}

	if _, err := quotePGIdentifier(""); err == nil {
		t.Fatalf("expected empty identifier error")
	}
}

type fakeSemanticProfileRepo struct {
	profile *domain.SemanticProfile
}

func (r *fakeSemanticProfileRepo) Create(ctx context.Context, profile *domain.SemanticProfile) error {
	cp := *profile
	r.profile = &cp
	return nil
}

func (r *fakeSemanticProfileRepo) GetByID(ctx context.Context, id string) (*domain.SemanticProfile, error) {
	if r.profile != nil && r.profile.ID == id {
		return r.profile, nil
	}
	return nil, errors.New("profile not found")
}

func (r *fakeSemanticProfileRepo) ListBySession(ctx context.Context, sessionID string) ([]domain.SemanticProfile, error) {
	return nil, errors.New("not implemented")
}

func (r *fakeSemanticProfileRepo) ListBySource(ctx context.Context, sourceID string) ([]domain.SemanticProfile, error) {
	return nil, errors.New("not implemented")
}

func (r *fakeSemanticProfileRepo) UpdateStatus(ctx context.Context, id string, status domain.ProfileStatus) error {
	if r.profile == nil || r.profile.ID != id {
		return errors.New("profile not found")
	}
	r.profile.ProfileStatus = status
	return nil
}

func (r *fakeSemanticProfileRepo) UpdateProfileJSON(ctx context.Context, id string, profileJSON string) error {
	return errors.New("not implemented")
}

func (r *fakeSemanticProfileRepo) Delete(ctx context.Context, id string) error {
	return errors.New("not implemented")
}

type fakeSemanticConfirmationRepo struct{}

func (r *fakeSemanticConfirmationRepo) Create(ctx context.Context, confirmation *domain.SemanticConfirmation) error {
	return nil
}

func (r *fakeSemanticConfirmationRepo) ListByProfile(ctx context.Context, profileID string) ([]domain.SemanticConfirmation, error) {
	return nil, nil
}

func (r *fakeSemanticConfirmationRepo) ListBySession(ctx context.Context, sessionID string) ([]domain.SemanticConfirmation, error) {
	return nil, nil
}

func (r *fakeSemanticConfirmationRepo) ListByWorkspace(ctx context.Context, workspaceID string) ([]domain.SemanticConfirmation, error) {
	return nil, nil
}

func (r *fakeSemanticConfirmationRepo) DeleteByProfile(ctx context.Context, profileID string) error {
	return nil
}

type fakeSemanticAssetRepo struct {
	assets map[string]domain.SemanticAsset
}

func (r *fakeSemanticAssetRepo) Upsert(ctx context.Context, asset *domain.SemanticAsset) error {
	if r.assets == nil {
		r.assets = map[string]domain.SemanticAsset{}
	}
	key := string(asset.AssetKind) + ":" + asset.AssetKey
	r.assets[key] = *asset
	return nil
}

func (r *fakeSemanticAssetRepo) ListByWorkspace(ctx context.Context, workspaceID string) ([]domain.SemanticAsset, error) {
	var out []domain.SemanticAsset
	for _, asset := range r.assets {
		if asset.WorkspaceID == workspaceID {
			out = append(out, asset)
		}
	}
	return out, nil
}

func (r *fakeSemanticAssetRepo) ListBySchema(ctx context.Context, workspaceID, schemaSignature string) ([]domain.SemanticAsset, error) {
	var out []domain.SemanticAsset
	for _, asset := range r.assets {
		if asset.WorkspaceID == workspaceID && asset.SchemaSignature == schemaSignature {
			out = append(out, asset)
		}
	}
	return out, nil
}

func (r *fakeSemanticAssetRepo) GetByID(ctx context.Context, assetID string) (*domain.SemanticAsset, error) {
	for _, asset := range r.assets {
		if asset.ID == assetID {
			copyAsset := asset
			return &copyAsset, nil
		}
	}
	return nil, repository.ErrNotFound
}

func (r *fakeSemanticAssetRepo) Delete(ctx context.Context, workspaceID, assetID string) error {
	for key, asset := range r.assets {
		if asset.WorkspaceID == workspaceID && asset.ID == assetID {
			delete(r.assets, key)
			return nil
		}
	}
	return repository.ErrNotFound
}

type fakeAuditEventRepo struct {
	events []domain.AuditEvent
}

func (r *fakeAuditEventRepo) Create(ctx context.Context, event *domain.AuditEvent) error {
	r.events = append(r.events, *event)
	return nil
}

func (r *fakeAuditEventRepo) ListByWorkspace(ctx context.Context, workspaceID string, limit int) ([]domain.AuditEvent, error) {
	var out []domain.AuditEvent
	for _, event := range r.events {
		if event.WorkspaceID == workspaceID {
			out = append(out, event)
		}
	}
	return out, nil
}

type fakeDataSourceRepo struct {
	sources map[string]*domain.DataSource
}

func (r *fakeDataSourceRepo) Create(ctx context.Context, ds *domain.DataSource) error {
	if r.sources == nil {
		r.sources = map[string]*domain.DataSource{}
	}
	cp := *ds
	r.sources[ds.ID] = &cp
	return nil
}

func (r *fakeDataSourceRepo) GetByID(ctx context.Context, id string) (*domain.DataSource, error) {
	if ds, ok := r.sources[id]; ok {
		cp := *ds
		return &cp, nil
	}
	return nil, errors.New("data source not found")
}

func (r *fakeDataSourceRepo) GetByFileID(ctx context.Context, fileID string) (*domain.DataSource, error) {
	return nil, errors.New("not implemented")
}

func (r *fakeDataSourceRepo) GetByFileIDForSession(ctx context.Context, fileID, sessionID string) (*domain.DataSource, error) {
	return nil, errors.New("not implemented")
}

func (r *fakeDataSourceRepo) ListByWorkspace(ctx context.Context, workspaceID string) ([]domain.DataSource, error) {
	return nil, errors.New("not implemented")
}

func (r *fakeDataSourceRepo) ListForSession(ctx context.Context, workspaceID, sessionID string) ([]domain.DataSource, error) {
	return nil, errors.New("not implemented")
}

func (r *fakeDataSourceRepo) Update(ctx context.Context, ds *domain.DataSource) error {
	return errors.New("not implemented")
}

func (r *fakeDataSourceRepo) UpdateStatus(ctx context.Context, id string, status domain.SourceStatus) error {
	return errors.New("not implemented")
}

func (r *fakeDataSourceRepo) Delete(ctx context.Context, id string) error {
	delete(r.sources, id)
	return nil
}

func TestConfirmProfileRejectsCrossWorkspaceProfile(t *testing.T) {
	t.Parallel()

	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	ctx := context.Background()
	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_1", "u@example.com", "User", now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_owner", "Owner WS", "ws-owner", "u_1", now, now); err != nil {
		t.Fatalf("seed workspace 1: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_attacker", "Attacker WS", "ws-attacker", "u_1", now, now); err != nil {
		t.Fatalf("seed workspace 2: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, "s_owner", "ws_owner", "u_1", "", now, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	dsRepo := sqliterepo.NewDataSourceRepository(store.DB)
	if err := dsRepo.Create(ctx, &domain.DataSource{
		ID: "ds_owner", WorkspaceID: "ws_owner", Name: "Owner Source",
		SourceType: domain.SourceTypePostgresConnection, Status: domain.SourceStatusActive,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed data source: %v", err)
	}
	snapRepo := sqliterepo.NewSourceSnapshotRepository(store.DB)
	if err := snapRepo.Create(ctx, &domain.SourceSnapshot{
		ID: "snap_1", SessionID: "s_owner", SourceID: "ds_owner",
		UpstreamKind: "postgres_connection", AnalysisTableName: "tbl_1",
		Status: domain.SnapshotStatusReady, ImportedAt: now, ProfileMode: domain.ProfileModeExact,
		Mode: domain.SnapshotModeLive,
	}); err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
	svc := NewSourceService(
		dsRepo,
		sqliterepo.NewSourceConfigRepository(store.DB),
		snapRepo,
		sqliterepo.NewSessionSourceBindingRepository(store.DB),
		sqliterepo.NewSemanticProfileRepository(store.DB),
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		sqliterepo.NewSemanticAssetRepository(store.DB),
		sqliterepo.NewAuditEventRepository(store.DB),
	)
	svc.SetTxManager(sqliterepo.NewTxManager(store.DB))

	profile, err := svc.CreateSemanticProfile(ctx, "s_owner", "ds_owner", "snap_1", "tbl_1", "sig_1", ProfiledFacts{
		Schema:      &data.SchemaInfo{TableName: "tbl_1"},
		ProfileMode: string(domain.ProfileModeExact),
	})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}

	// Cross-workspace confirmation with empty sessionID (workspace-level attempt) must be rejected.
	if _, _, err := svc.ConfirmProfile(ctx, profile.ID, "ws_attacker", "", "u_1", "workspace", `{"annotations":{"k":"v"}}`, "", domain.ConfirmationProvenanceAuthenticatedRequest); err == nil || !strings.Contains(err.Error(), "does not belong to workspace") {
		t.Fatalf("expected cross-workspace IDOR error, got %v", err)
	}

	reloaded, err := svc.SemanticProfileRepo.GetByID(ctx, profile.ID)
	if err != nil {
		t.Fatalf("reload profile: %v", err)
	}
	if reloaded.ProfileStatus != domain.ProfileStatusProfiled {
		t.Fatalf("expected profile status unchanged, got %q", reloaded.ProfileStatus)
	}
	assets, err := svc.SemanticAssetRepo.ListByWorkspace(ctx, "ws_attacker")
	if err != nil {
		t.Fatalf("list attacker assets: %v", err)
	}
	if len(assets) != 0 {
		t.Fatalf("expected zero assets in attacker workspace, got %#v", assets)
	}
}

func TestConfirmProfileRollsBackOnAuditFailure(t *testing.T) {
	t.Parallel()

	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	ctx := context.Background()
	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_1", "u@example.com", "User", now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_1", "WS", "ws", "u_1", now, now); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, "s_1", "ws_1", "u_1", "", now, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	dsRepo := sqliterepo.NewDataSourceRepository(store.DB)
	if err := dsRepo.Create(ctx, &domain.DataSource{
		ID: "ds_1", WorkspaceID: "ws_1", Name: "Source",
		SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed data source: %v", err)
	}
	snapRepo := sqliterepo.NewSourceSnapshotRepository(store.DB)
	if err := snapRepo.Create(ctx, &domain.SourceSnapshot{
		ID: "snap_1", SessionID: "s_1", SourceID: "ds_1",
		UpstreamKind: "file_upload", AnalysisTableName: "tbl_1",
		Status: domain.SnapshotStatusReady, ImportedAt: now, ProfileMode: domain.ProfileModeExact,
		Mode: domain.SnapshotModeImported,
	}); err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
	svc := NewSourceService(
		dsRepo,
		sqliterepo.NewSourceConfigRepository(store.DB),
		snapRepo,
		sqliterepo.NewSessionSourceBindingRepository(store.DB),
		sqliterepo.NewSemanticProfileRepository(store.DB),
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		sqliterepo.NewSemanticAssetRepository(store.DB),
		sqliterepo.NewAuditEventRepository(store.DB),
	)
	svc.SetTxManager(sqliterepo.NewTxManager(store.DB))

	profile, err := svc.CreateSemanticProfile(ctx, "s_1", "ds_1", "snap_1", "tbl_1", "sig_1", ProfiledFacts{
		Schema:      &data.SchemaInfo{TableName: "tbl_1"},
		ProfileMode: string(domain.ProfileModeExact),
	})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}

	// Inject a trigger to fail audit_events insertion inside the transaction.
	if _, err := store.DB.Exec(`CREATE TRIGGER fail_audit_insert BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'audit failure'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	if _, _, err := svc.ConfirmProfile(ctx, profile.ID, "ws_1", "s_1", "u_1", "workspace", `{"annotations":{"k":"v"}}`, "", domain.ConfirmationProvenanceAuthenticatedRequest); err == nil {
		t.Fatal("expected audit failure to fail ConfirmProfile")
	}

	reloaded, err := svc.SemanticProfileRepo.GetByID(ctx, profile.ID)
	if err != nil {
		t.Fatalf("reload profile: %v", err)
	}
	if reloaded.ProfileStatus != domain.ProfileStatusProfiled {
		t.Fatalf("expected profile status rolled back to profiled, got %q", reloaded.ProfileStatus)
	}
	confs, err := svc.SemanticConfirmationRepo.ListByProfile(ctx, profile.ID)
	if err != nil {
		t.Fatalf("list confirmations: %v", err)
	}
	if len(confs) != 0 {
		t.Fatalf("expected confirmations rolled back, got %#v", confs)
	}
	assets, err := svc.SemanticAssetRepo.ListByWorkspace(ctx, "ws_1")
	if err != nil {
		t.Fatalf("list assets: %v", err)
	}
	if len(assets) != 0 {
		t.Fatalf("expected semantic assets rolled back, got %#v", assets)
	}
}

func TestGetSessionSourcesDoesNotReturnPartialResultsOnError(t *testing.T) {
	t.Parallel()

	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	ctx := context.Background()
	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_1", "u@example.com", "User", now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_1", "WS", "ws", "u_1", now, now); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, "s_1", "ws_1", "u_1", "", now, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	dsRepo := sqliterepo.NewDataSourceRepository(store.DB)
	if err := dsRepo.Create(ctx, &domain.DataSource{
		ID: "ds_1", WorkspaceID: "ws_1", Name: "Good",
		SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed ds_1: %v", err)
	}
	if err := dsRepo.Create(ctx, &domain.DataSource{
		ID: "ds_2", WorkspaceID: "ws_1", Name: "Broken",
		SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed ds_2: %v", err)
	}
	snapRepo := sqliterepo.NewSourceSnapshotRepository(store.DB)
	if err := snapRepo.Create(ctx, &domain.SourceSnapshot{
		ID: "snap_1", SessionID: "s_1", SourceID: "ds_1",
		UpstreamKind: "file_upload", AnalysisTableName: "tbl_1",
		Status: domain.SnapshotStatusReady, ImportedAt: now, ProfileMode: domain.ProfileModeExact,
		Mode: domain.SnapshotModeImported,
	}); err != nil {
		t.Fatalf("seed snap_1: %v", err)
	}
	bindingRepo := sqliterepo.NewSessionSourceBindingRepository(store.DB)
	if err := bindingRepo.Upsert(ctx, &domain.SessionSourceBinding{
		SessionID: "s_1", SourceID: "ds_1", SourceObjectKey: "k_1", ActiveSnapshotID: "snap_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed binding 1: %v", err)
	}
	if err := bindingRepo.Upsert(ctx, &domain.SessionSourceBinding{
		SessionID: "s_1", SourceID: "ds_2", SourceObjectKey: "k_2", ActiveSnapshotID: "snap_missing", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed binding 2: %v", err)
	}

	svc := NewSourceService(
		dsRepo,
		sqliterepo.NewSourceConfigRepository(store.DB),
		snapRepo,
		bindingRepo,
		sqliterepo.NewSemanticProfileRepository(store.DB),
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		sqliterepo.NewSemanticAssetRepository(store.DB),
		sqliterepo.NewAuditEventRepository(store.DB),
	)
	summaries, err := svc.GetSessionSources(ctx, "s_1")
	if err == nil {
		t.Fatal("expected GetSessionSources to fail on missing snapshot")
	}
	if summaries != nil {
		t.Fatalf("expected nil summaries on error, got %#v", summaries)
	}
}

func TestRemoveSessionSourceCommitsMetadataBeforeDroppingTable(t *testing.T) {
	t.Parallel()

	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	ctx := context.Background()
	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_1", "u@example.com", "User", now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_1", "WS", "ws", "u_1", now, now); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, "s_1", "ws_1", "u_1", "", now, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	dsRepo := sqliterepo.NewDataSourceRepository(store.DB)
	if err := dsRepo.Create(ctx, &domain.DataSource{
		ID: "ds_1", WorkspaceID: "ws_1", Name: "Source",
		SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed ds: %v", err)
	}
	snapRepo := sqliterepo.NewSourceSnapshotRepository(store.DB)
	if err := snapRepo.Create(ctx, &domain.SourceSnapshot{
		ID: "snap_1", SessionID: "s_1", SourceID: "ds_1",
		UpstreamKind: "file_upload", AnalysisTableName: "tbl_1",
		Status: domain.SnapshotStatusReady, ImportedAt: now, ProfileMode: domain.ProfileModeExact,
		Mode: domain.SnapshotModeImported,
	}); err != nil {
		t.Fatalf("seed snap: %v", err)
	}
	objKey := SourceObjectKey("ds_1", "file_upload", "", "")
	bindingRepo := sqliterepo.NewSessionSourceBindingRepository(store.DB)
	if err := bindingRepo.Upsert(ctx, &domain.SessionSourceBinding{
		SessionID: "s_1", SourceID: "ds_1", SourceObjectKey: objKey, ActiveSnapshotID: "snap_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed binding: %v", err)
	}

	svc := NewSourceService(
		dsRepo,
		sqliterepo.NewSourceConfigRepository(store.DB),
		snapRepo,
		bindingRepo,
		sqliterepo.NewSemanticProfileRepository(store.DB),
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		sqliterepo.NewSemanticAssetRepository(store.DB),
		sqliterepo.NewAuditEventRepository(store.DB),
	)
	svc.SetTxManager(sqliterepo.NewTxManager(store.DB))

	dropped := false
	err = svc.RemoveSessionSource(ctx, "s_1", "ds_1", objKey, func(table SourceRuntimeTable) error {
		dropped = true
		if _, lookupErr := bindingRepo.GetBySessionSourceObject(ctx, "s_1", "ds_1", objKey); !errors.Is(lookupErr, repository.ErrNotFound) {
			t.Fatalf("expected metadata deleted and committed before dropping table, got lookupErr=%v", lookupErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RemoveSessionSource failed: %v", err)
	}
	if !dropped {
		t.Fatal("expected dropRuntimeTable to be called")
	}
}

func TestCreateConfiguredSourceRollsBackOnConfigFailure(t *testing.T) {
	t.Parallel()

	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	ctx := context.Background()
	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_1", "u@example.com", "User", now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_1", "WS", "ws", "u_1", now, now); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER fail_source_config_insert BEFORE INSERT ON source_configs BEGIN SELECT RAISE(ABORT, 'config failure'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	dsRepo := sqliterepo.NewDataSourceRepository(store.DB)
	svc := NewSourceService(
		dsRepo,
		sqliterepo.NewSourceConfigRepository(store.DB),
		sqliterepo.NewSourceSnapshotRepository(store.DB),
		sqliterepo.NewSessionSourceBindingRepository(store.DB),
		sqliterepo.NewSemanticProfileRepository(store.DB),
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		sqliterepo.NewSemanticAssetRepository(store.DB),
		sqliterepo.NewAuditEventRepository(store.DB),
	)
	svc.SetTxManager(sqliterepo.NewTxManager(store.DB))

	_, err = svc.CreateConfiguredSource(ctx, "ws_1", "PG", "u_1", domain.SourceTypePostgresConnection, &domain.SourceConfig{
		ConfigJSON:           "{}",
		CredentialCiphertext: []byte("cipher"),
	})
	if err == nil {
		t.Fatal("expected CreateConfiguredSource to fail")
	}
	all, err := dsRepo.ListByWorkspace(ctx, "ws_1")
	if err != nil {
		t.Fatalf("list workspace sources: %v", err)
	}
	if len(all) != 0 {
		t.Fatalf("expected data source rolled back on config failure, got %#v", all)
	}
}

func TestListPendingFileSourcesPopulatesStructureErrorAndProbe(t *testing.T) {
	ctx := context.Background()
	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	defer store.DB.Close()

	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_1", "u@example.com", "User", now, now); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_1", "Workspace", "workspace", "u_1", now, now); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, "s_1", "ws_1", "u_1", "", now, now, now); err != nil {
		t.Fatalf("create session: %v", err)
	}
	fileRepo := sqliterepo.NewFileRepository(store.DB)
	for _, f := range []domain.File{
		{ID: "file_xlsx", WorkspaceID: "ws_1", UploadedBy: "u_1", DisplayName: "report.xlsx", Purpose: domain.FilePurposeSource, ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", SizeBytes: 2048, StorageProvider: "local", StorageKey: "k1", Checksum: "sha1", Status: domain.FileStatusReady, Visibility: domain.FileVisibilityWorkspace, CreatedAt: now, UpdatedAt: now},
		{ID: "file_dirty", WorkspaceID: "ws_1", UploadedBy: "u_1", DisplayName: "dirty.csv", Purpose: domain.FilePurposeSource, ContentType: "text/csv", SizeBytes: 128, StorageProvider: "local", StorageKey: "k2", Checksum: "sha2", Status: domain.FileStatusReady, Visibility: domain.FileVisibilityWorkspace, CreatedAt: now, UpdatedAt: now},
	} {
		fileCopy := f
		if err := fileRepo.Create(ctx, &fileCopy); err != nil {
			t.Fatalf("create %s: %v", f.ID, err)
		}
	}

	dsRepo := sqliterepo.NewDataSourceRepository(store.DB)
	fileXlsxID := "file_xlsx"
	fileDirtyID := "file_dirty"
	if err := dsRepo.Create(ctx, &domain.DataSource{
		ID: "ds_xlsx", WorkspaceID: "ws_1", SessionID: "s_1", Name: "report.xlsx",
		SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive, FileID: &fileXlsxID,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create ds_xlsx: %v", err)
	}
	if err := dsRepo.Create(ctx, &domain.DataSource{
		ID: "ds_dirty", WorkspaceID: "ws_1", SessionID: "s_1", Name: "dirty.csv",
		SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive, FileID: &fileDirtyID,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create ds_dirty: %v", err)
	}

	snapRepo := sqliterepo.NewSourceSnapshotRepository(store.DB)
	errMsg := "CSV row 4 has 7 fields; header has 3"
	if err := snapRepo.Create(ctx, &domain.SourceSnapshot{
		ID: "snap_fail", SessionID: "s_1", SourceID: "ds_dirty",
		UpstreamKind: "file_upload", AnalysisTableName: "tbl_fail",
		Status: domain.SnapshotStatusFailed, ErrorMessage: &errMsg,
		ImportedAt: now, ProfileMode: domain.ProfileModePending, Mode: domain.SnapshotModeImported,
	}); err != nil {
		t.Fatalf("create failed snapshot: %v", err)
	}

	svc := NewSourceService(
		dsRepo,
		sqliterepo.NewSourceConfigRepository(store.DB),
		snapRepo,
		sqliterepo.NewSessionSourceBindingRepository(store.DB),
		sqliterepo.NewSemanticProfileRepository(store.DB),
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		sqliterepo.NewSemanticAssetRepository(store.DB),
		sqliterepo.NewAuditEventRepository(store.DB),
	)
	svc.SetFileProber(func(_ context.Context, _sessionID, _workspaceID, fileID string) (*data.FileStructureProbe, error) {
		if fileID == "file_xlsx" {
			return &data.FileStructureProbe{
				Format:                     "xlsx",
				SizeBytes:                  2048,
				Worksheets:                 []string{"Summary", "Detail"},
				WorksheetSelectionRequired: true,
				WorksheetPreviews: []data.WorksheetPreview{
					{Name: "Summary", Columns: []string{"month", "rev"}, RowEstimate: 12},
				},
			}, nil
		}
		return &data.FileStructureProbe{
			Format:      "csv",
			SizeBytes:   128,
			PreviewRows: [][]string{{"title row"}, {"a", "b", "c"}},
		}, nil
	})

	pending, err := svc.ListPendingFileSources(ctx, "ws_1", "s_1")
	if err != nil {
		t.Fatalf("ListPendingFileSources: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("expected 2 pending file sources, got %#v", pending)
	}
	byID := map[string]PendingFileSource{}
	for _, p := range pending {
		byID[p.SourceID] = p
	}
	xlsx := byID["ds_xlsx"]
	if !xlsx.WorksheetSelectionRequired || xlsx.Format != "xlsx" || len(xlsx.Worksheets) != 2 || xlsx.SizeBytes != 2048 {
		t.Fatalf("unexpected xlsx pending entry: %#v", xlsx)
	}
	dirty := byID["ds_dirty"]
	if dirty.StructureError != errMsg || dirty.Format != "csv" || len(dirty.PreviewRows) != 2 {
		t.Fatalf("unexpected dirty pending entry: %#v", dirty)
	}
}

func TestMatchSemanticAssetsAndDeleteLifecycle(t *testing.T) {
	ctx := context.Background()
	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	defer store.DB.Close()

	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_1", "u@example.com", "User", now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_1", "Workspace", "workspace", "u_1", now, now); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, "s_1", "ws_1", "u_1", "", now, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	dsRepo := sqliterepo.NewDataSourceRepository(store.DB)
	for _, ds := range []domain.DataSource{
		{ID: "ds_1", WorkspaceID: "ws_1", SessionID: "s_1", Name: "orders_jan.csv", SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive, CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now},
		{ID: "ds_2", WorkspaceID: "ws_1", SessionID: "s_1", Name: "orders_feb.csv", SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive, CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now},
	} {
		copyDS := ds
		if err := dsRepo.Create(ctx, &copyDS); err != nil {
			t.Fatalf("seed ds %s: %v", ds.ID, err)
		}
	}
	snapRepo := sqliterepo.NewSourceSnapshotRepository(store.DB)
	for _, snap := range []domain.SourceSnapshot{
		{ID: "snap_1", SessionID: "s_1", SourceID: "ds_1", UpstreamKind: "file_upload", AnalysisTableName: "tbl_jan", Status: domain.SnapshotStatusReady, ImportedAt: now, ProfileMode: domain.ProfileModeExact, Mode: domain.SnapshotModeImported},
		{ID: "snap_2", SessionID: "s_1", SourceID: "ds_2", UpstreamKind: "file_upload", AnalysisTableName: "tbl_feb", Status: domain.SnapshotStatusReady, ImportedAt: now, ProfileMode: domain.ProfileModeExact, Mode: domain.SnapshotModeImported},
	} {
		copySnap := snap
		if err := snapRepo.Create(ctx, &copySnap); err != nil {
			t.Fatalf("seed snap %s: %v", snap.ID, err)
		}
	}
	profRepo := sqliterepo.NewSemanticProfileRepository(store.DB)
	prof1 := &domain.SemanticProfile{
		ID: "sp_jan", SessionID: "s_1", SourceID: "ds_1", SnapshotID: "snap_1",
		AnalysisTableName: "tbl_jan", SchemaSignature: "sig_jan", ProfileStatus: domain.ProfileStatusConfirmed,
		ProfileJSON: `{"schema":{"columns":[{"name":"channel"},{"name":"spend"},{"name":"month"}]}}`,
		CreatedAt: now, UpdatedAt: now,
	}
	prof2 := &domain.SemanticProfile{
		ID: "sp_feb", SessionID: "s_1", SourceID: "ds_2", SnapshotID: "snap_2",
		AnalysisTableName: "tbl_feb", SchemaSignature: "sig_feb", ProfileStatus: domain.ProfileStatusProfiled,
		ProfileJSON: `{"schema":{"columns":[{"name":"Channel"},{"name":"Spend"},{"name":"month"},{"name":"region"}]}}`,
		CreatedAt: now, UpdatedAt: now,
	}
	profLowOverlap := &domain.SemanticProfile{
		ID: "sp_wide", SessionID: "s_1", SourceID: "ds_2", SnapshotID: "snap_2",
		AnalysisTableName: "tbl_wide", SchemaSignature: "sig_wide", ProfileStatus: domain.ProfileStatusProfiled,
		ProfileJSON: `{"schema":{"columns":[{"name":"a"},{"name":"b"},{"name":"c"},{"name":"d"},{"name":"e"},{"name":"f"},{"name":"g"},{"name":"h"},{"name":"channel"}]}}`,
		CreatedAt: now, UpdatedAt: now,
	}
	for _, p := range []*domain.SemanticProfile{prof1, prof2, profLowOverlap} {
		if err := profRepo.Create(ctx, p); err != nil {
			t.Fatalf("seed profile %s: %v", p.ID, err)
		}
	}

	assetRepo := sqliterepo.NewSemanticAssetRepository(store.DB)
	auditRepo := sqliterepo.NewAuditEventRepository(store.DB)
	svc := NewSourceService(
		dsRepo,
		sqliterepo.NewSourceConfigRepository(store.DB),
		snapRepo,
		sqliterepo.NewSessionSourceBindingRepository(store.DB),
		profRepo,
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		assetRepo,
		auditRepo,
	)
	svc.SetTxManager(sqliterepo.NewTxManager(store.DB))

	asset := &domain.SemanticAsset{
		ID: "sa_overlap_1", WorkspaceID: "ws_1", SourceID: "ds_1", SchemaSignature: "sig_jan",
		AssetKind: domain.SemanticAssetKindPatch, AssetKey: "sc_1", AssetValueJSON: `{"note":"含税花费"}`,
		CreatedFromProfileID: "sp_jan", CreatedFromConfirmationID: "sc_1", CreatedBy: "u_1",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := assetRepo.Upsert(ctx, asset); err != nil {
		t.Fatalf("upsert asset: %v", err)
	}

	// Cross-table overlap: 3 shared out of 4 union = 0.75
	matches, err := svc.MatchSemanticAssetsForProfile(ctx, "ws_1", prof2)
	if err != nil {
		t.Fatalf("MatchSemanticAssetsForProfile: %v", err)
	}
	if len(matches) != 1 || matches[0].MatchType != "column_overlap" || len(matches[0].SharedColumns) != 3 || matches[0].OverlapRatio != 0.75 {
		t.Fatalf("expected column_overlap match (3 shared, 0.75), got %#v", matches)
	}

	// Exact schema match sorts first with overlap_ratio 1.0
	exactMatches, err := svc.MatchSemanticAssetsForProfile(ctx, "ws_1", prof1)
	if err != nil || len(exactMatches) != 1 || exactMatches[0].MatchType != "exact_schema" || exactMatches[0].OverlapRatio != 1.0 {
		t.Fatalf("expected exact_schema match, got %#v (err=%v)", exactMatches, err)
	}

	// Insufficient overlap (<2 shared columns) must not match
	lowMatches, err := svc.MatchSemanticAssetsForProfile(ctx, "ws_1", profLowOverlap)
	if err != nil || len(lowMatches) != 0 {
		t.Fatalf("expected no overlap match for low-overlap schema, got %#v (err=%v)", lowMatches, err)
	}

	listed, err := svc.ListWorkspaceSemanticAssets(ctx, "ws_1")
	if err != nil || len(listed) != 1 {
		t.Fatalf("expected 1 listed workspace asset, got %#v (err=%v)", listed, err)
	}

	if err := svc.DeleteWorkspaceSemanticAsset(ctx, "ws_1", "s_1", "u_1", "sa_overlap_1"); err != nil {
		t.Fatalf("DeleteWorkspaceSemanticAsset: %v", err)
	}
	listedAfter, err := svc.ListWorkspaceSemanticAssets(ctx, "ws_1")
	if err != nil || len(listedAfter) != 0 {
		t.Fatalf("expected 0 assets after deletion, got %#v (err=%v)", listedAfter, err)
	}
	events, err := auditRepo.ListByWorkspace(ctx, "ws_1", 10)
	if err != nil || len(events) != 1 || events[0].EventType != "semantic_asset_deleted" {
		t.Fatalf("expected semantic_asset_deleted audit event, got %#v (err=%v)", events, err)
	}
}
