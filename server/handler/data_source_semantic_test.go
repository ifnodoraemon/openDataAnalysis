package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/ifnodoraemon/openDataAnalysis/auth"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
)

func TestSemanticAssetsHandlersAndProfileDetailMatching(t *testing.T) {
	store := wireUploadTestGlobals(t)
	now := time.Now()
	if _, err := store.DB.Exec(`INSERT INTO users (id,email,name,created_at,updated_at) VALUES (?,?,?,?,?)`, "u_sem", "semantic@example.com", "SemanticUser", now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_sem", "WS Sem", "ws-sem", "u_sem", now, now); err != nil {
		t.Fatalf("seed ws: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO workspace_members (workspace_id,user_id,role,created_at) VALUES (?,?,?,?)`, "ws_sem", "u_sem", "owner", now); err != nil {
		t.Fatalf("seed member: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, "s_sem", "ws_sem", "u_sem", "", now, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	prevWorkspaceRepo := workspaceRepo
	prevDataSourceRepo := dataSourceRepo
	prevSemanticAssetRepo := semanticAssetRepo
	prevSemanticProfileRepo := semanticProfileRepo
	prevAuditRepo := auditEventRepo
	workspaceRepo = sqliterepo.NewWorkspaceRepository(store.DB)
	dataSourceRepo = sqliterepo.NewDataSourceRepository(store.DB)
	semanticAssetRepo = sqliterepo.NewSemanticAssetRepository(store.DB)
	semanticProfileRepo = sqliterepo.NewSemanticProfileRepository(store.DB)
	auditEventRepo = sqliterepo.NewAuditEventRepository(store.DB)
	t.Cleanup(func() {
		workspaceRepo = prevWorkspaceRepo
		dataSourceRepo = prevDataSourceRepo
		semanticAssetRepo = prevSemanticAssetRepo
		semanticProfileRepo = prevSemanticProfileRepo
		auditEventRepo = prevAuditRepo
	})

	ctx := context.Background()
	if err := dataSourceRepo.Create(ctx, &domain.DataSource{
		ID: "ds_1", WorkspaceID: "ws_sem", SessionID: "s_sem", Name: "sales_a.csv",
		SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive,
		CreatedBy: "u_sem", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed ds: %v", err)
	}
	if err := snapshotRepo.Create(ctx, &domain.SourceSnapshot{
		ID: "snap_1", SessionID: "s_sem", SourceID: "ds_1", UpstreamKind: "file_upload",
		AnalysisTableName: "tbl_1", Status: domain.SnapshotStatusReady, ImportedAt: now,
		ProfileMode: domain.ProfileModeExact, Mode: domain.SnapshotModeImported,
	}); err != nil {
		t.Fatalf("seed snap_1: %v", err)
	}
	if err := snapshotRepo.Create(ctx, &domain.SourceSnapshot{
		ID: "snap_2", SessionID: "s_sem", SourceID: "ds_1", UpstreamKind: "file_upload",
		AnalysisTableName: "tbl_2", Status: domain.SnapshotStatusReady, ImportedAt: now,
		ProfileMode: domain.ProfileModeExact, Mode: domain.SnapshotModeImported,
	}); err != nil {
		t.Fatalf("seed snap_2: %v", err)
	}
	if err := semanticProfileRepo.Create(ctx, &domain.SemanticProfile{
		ID: "sp_1", SessionID: "s_sem", SourceID: "ds_1", SnapshotID: "snap_1",
		AnalysisTableName: "tbl_1", SchemaSignature: "sig_1", ProfileStatus: domain.ProfileStatusConfirmed,
		ProfileJSON: `{"schema":{"columns":[{"name":"channel"},{"name":"spend"},{"name":"month"}]}}`,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed sp_1: %v", err)
	}
	if err := semanticProfileRepo.Create(ctx, &domain.SemanticProfile{
		ID: "sp_2", SessionID: "s_sem", SourceID: "ds_1", SnapshotID: "snap_2",
		AnalysisTableName: "tbl_2", SchemaSignature: "sig_2", ProfileStatus: domain.ProfileStatusProfiled,
		ProfileJSON: `{"schema":{"columns":[{"name":"channel"},{"name":"spend"},{"name":"month"},{"name":"region"}]}}`,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed sp_2: %v", err)
	}
	if err := semanticAssetRepo.Upsert(ctx, &domain.SemanticAsset{
		ID: "sa_1", WorkspaceID: "ws_sem", SourceID: "ds_1", SchemaSignature: "sig_1",
		AssetKind: domain.SemanticAssetKindPatch, AssetKey: "sc_1", AssetValueJSON: `{"note":"测试口径"}`,
		CreatedFromProfileID: "sp_1", CreatedFromConfirmationID: "sc_1", CreatedBy: "u_sem",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed sa_1: %v", err)
	}

	router := chi.NewRouter()
	router.Get("/api/semantic-profiles/{profileID}", SemanticProfileDetailHandler)
	router.Get("/api/semantic-assets", ListSemanticAssetsHandler)
	router.Delete("/api/semantic-assets/{assetID}", DeleteSemanticAssetHandler)

	withIdentity := func(req *http.Request) *http.Request {
		return req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{
			UserID: "u_sem", WorkspaceID: "ws_sem",
		}))
	}

	// 1. SemanticProfileDetailHandler returns matched_semantic_assets with column_overlap
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodGet, "/api/semantic-profiles/sp_2", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for profile detail, got %d: %s", rec.Code, rec.Body.String())
	}
	var detail map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	matched, ok := detail["matched_semantic_assets"].([]interface{})
	if !ok || len(matched) != 1 {
		t.Fatalf("expected 1 matched_semantic_asset, got %#v", detail["matched_semantic_assets"])
	}
	firstMatch := matched[0].(map[string]interface{})
	if firstMatch["match_type"] != "column_overlap" {
		t.Fatalf("expected column_overlap match_type, got %#v", firstMatch)
	}
	matchedAsset, ok := firstMatch["asset"].(map[string]interface{})
	if !ok || matchedAsset["id"] != "sa_1" || matchedAsset["asset_key"] != "sc_1" {
		t.Fatalf("expected snake_case asset id and asset_key, got %#v", firstMatch["asset"])
	}

	// 2. ListSemanticAssetsHandler lists workspace assets
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodGet, "/api/semantic-assets", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for list semantic assets, got %d: %s", rec.Code, rec.Body.String())
	}
	var listed struct {
		Assets []map[string]interface{} `json:"assets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || len(listed.Assets) != 1 || listed.Assets[0]["id"] != "sa_1" || listed.Assets[0]["asset_key"] != "sc_1" {
		t.Fatalf("unexpected listed assets wire JSON: %#v err=%v", listed, err)
	}

	// 3. DeleteSemanticAssetHandler removes asset and returns 204
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodDelete, "/api/semantic-assets/sa_1?session_id=s_sem", nil)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on delete semantic asset, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Subsequent delete returns 404
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodDelete, "/api/semantic-assets/sa_1", nil)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting already removed asset, got %d: %s", rec.Code, rec.Body.String())
	}
}
