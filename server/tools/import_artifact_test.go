package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/data"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	memoryrepo "github.com/ifnodoraemon/openDataAnalysis/repository/memory"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
	"github.com/ifnodoraemon/openDataAnalysis/service"
	localstorage "github.com/ifnodoraemon/openDataAnalysis/storage/local"
	"github.com/xuri/excelize/v2"
)

func newImportArtifactTestFileService(t *testing.T) *service.FileService {
	t.Helper()
	workspaceRepo := memoryrepo.NewWorkspaceRepository()
	if err := workspaceRepo.CreateWorkspace(context.Background(), &domain.Workspace{ID: "ws_1"}); err != nil {
		t.Fatal(err)
	}
	if err := workspaceRepo.AddMember(context.Background(), &domain.WorkspaceMember{WorkspaceID: "ws_1", UserID: "u_1", Role: domain.WorkspaceRoleOwner}); err != nil {
		t.Fatal(err)
	}
	return &service.FileService{Storage: localstorage.New(t.TempDir(), ""), FileRepo: memoryrepo.NewFileRepository(), WorkspaceRepo: workspaceRepo}
}

func TestImportArtifactToolRejectsInvalidArtifactID(t *testing.T) {
	tool := &ImportArtifactTool{}
	result, err := tool.Execute(json.RawMessage(`{"artifact_id":" spaced "}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !strings.Contains(result, "invalid_artifact_id") {
		t.Fatalf("expected invalid_artifact_id failure, got %s", result)
	}
}

func TestImportArtifactToolRequiresExecutionContext(t *testing.T) {
	tool := &ImportArtifactTool{}
	result, err := tool.Execute(json.RawMessage(`{"artifact_id":"file_1"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !strings.Contains(result, "missing_execution_context") {
		t.Fatalf("expected missing_execution_context failure, got %s", result)
	}
}

func TestImportArtifactToolRequiresExecutionIdentity(t *testing.T) {
	tool := &ImportArtifactTool{}
	tool.SetExecutionContext(context.Background())
	result, err := tool.Execute(json.RawMessage(`{"artifact_id":"file_1"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !strings.Contains(result, "missing_execution_identity") {
		t.Fatalf("expected missing_execution_identity failure, got %s", result)
	}
}

func TestImportArtifactToolRejectsNonCSVArtifact(t *testing.T) {
	fileService := newImportArtifactTestFileService(t)
	file, err := fileService.SaveArtifact(context.Background(), service.SaveArtifactInput{
		UserID: "u_1", WorkspaceID: "ws_1", SessionID: "s_1", RunID: "r_1",
		FileName: "summary.txt", ContentType: "text/plain", Body: strings.NewReader("not a csv"), Size: 9,
	})
	if err != nil {
		t.Fatalf("SaveArtifact: %v", err)
	}

	tool := &ImportArtifactTool{FileService: fileService}
	tool.SetExecutionContext(WithExecutionMetadata(context.Background(), ExecutionMetadata{UserID: "u_1", WorkspaceID: "ws_1", SessionID: "s_1", RunID: "r_1"}))
	result, err := tool.Execute(json.RawMessage(`{"artifact_id":"` + file.ID + `"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !strings.Contains(result, "artifact_not_csv") {
		t.Fatalf("expected artifact_not_csv failure, got %s", result)
	}
}

func TestImportArtifactToolRejectsUnknownArtifact(t *testing.T) {
	fileService := newImportArtifactTestFileService(t)
	tool := &ImportArtifactTool{FileService: fileService}
	tool.SetExecutionContext(WithExecutionMetadata(context.Background(), ExecutionMetadata{UserID: "u_1", WorkspaceID: "ws_1", SessionID: "s_1", RunID: "r_1"}))
	result, err := tool.Execute(json.RawMessage(`{"artifact_id":"file_missing"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !strings.Contains(result, "artifact_not_found") {
		t.Fatalf("expected artifact_not_found failure, got %s", result)
	}
}

// artifactFailurePayload decodes one structured artifact failure.
func artifactFailurePayload(t *testing.T, result string) map[string]interface{} {
	t.Helper()
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected JSON failure, got %q: %v", result, err)
	}
	if payload["ok"] != false {
		t.Fatalf("expected a failure payload, got %#v", payload)
	}
	return payload
}

// A lookup that cannot open the requested id must report which artifact ids the
// current session actually mounts, so the caller works from facts.
func TestImportArtifactToolListsAvailableSessionArtifacts(t *testing.T) {
	fileService := newImportArtifactTestFileService(t)
	save := func(sessionID, name string) string {
		t.Helper()
		file, err := fileService.SaveArtifact(context.Background(), service.SaveArtifactInput{
			UserID: "u_1", WorkspaceID: "ws_1", SessionID: sessionID, RunID: "r_1",
			FileName: name, ContentType: "text/csv", Body: strings.NewReader("a,b\n1,2\n"), Size: 8,
		})
		if err != nil {
			t.Fatalf("SaveArtifact: %v", err)
		}
		return file.ID
	}
	first := save("s_1", "first.csv")
	second := save("s_1", "second.csv")
	other := save("s_2", "other.csv")

	tool := &ImportArtifactTool{FileService: fileService}
	tool.SetExecutionContext(WithExecutionMetadata(context.Background(), ExecutionMetadata{UserID: "u_1", WorkspaceID: "ws_1", SessionID: "s_1", RunID: "r_1"}))
	result, err := tool.Execute(json.RawMessage(`{"artifact_id":"art_missing"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	payload := artifactFailurePayload(t, result)
	if payload["error_code"] != "artifact_not_found" {
		t.Fatalf("expected artifact_not_found, got %#v", payload)
	}
	if payload["available_artifact_count"] != float64(2) || payload["available_artifacts_truncated"] != false {
		t.Fatalf("expected the session's two artifacts without truncation, got %#v", payload)
	}
	listed := map[string]bool{}
	entries, ok := payload["available_artifacts"].([]interface{})
	if !ok || len(entries) != 2 {
		t.Fatalf("expected two listed artifacts, got %#v", payload["available_artifacts"])
	}
	for _, entry := range entries {
		fact, ok := entry.(map[string]interface{})
		if !ok {
			t.Fatalf("unexpected artifact fact %#v", entry)
		}
		listed[fact["artifact_id"].(string)] = true
		if fact["filename"] == "" || fact["purpose"] != "artifact" {
			t.Fatalf("an artifact fact must name the file and its purpose: %#v", fact)
		}
	}
	if !listed[first] || !listed[second] {
		t.Fatalf("the session's artifacts must be listed: %#v", listed)
	}
	if listed[other] {
		t.Fatalf("another session's artifact must not be listed: %#v", listed)
	}
}

// The candidate list is bounded: a session with many files reports the total
// count and a truncation fact instead of dumping every id.
func TestImportArtifactToolBoundsAvailableArtifactList(t *testing.T) {
	fileService := newImportArtifactTestFileService(t)
	for i := 0; i < maxListedArtifacts+5; i++ {
		if _, err := fileService.SaveArtifact(context.Background(), service.SaveArtifactInput{
			UserID: "u_1", WorkspaceID: "ws_1", SessionID: "s_1", RunID: "r_1",
			FileName: fmt.Sprintf("artifact_%02d.csv", i), ContentType: "text/csv",
			Body: strings.NewReader("a,b\n1,2\n"), Size: 8,
		}); err != nil {
			t.Fatalf("SaveArtifact: %v", err)
		}
	}

	tool := &ImportArtifactTool{FileService: fileService}
	tool.SetExecutionContext(WithExecutionMetadata(context.Background(), ExecutionMetadata{UserID: "u_1", WorkspaceID: "ws_1", SessionID: "s_1", RunID: "r_1"}))
	result, err := tool.Execute(json.RawMessage(`{"artifact_id":"art_missing"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	payload := artifactFailurePayload(t, result)
	if payload["available_artifact_count"] != float64(maxListedArtifacts+5) {
		t.Fatalf("expected the full count, got %#v", payload["available_artifact_count"])
	}
	if payload["available_artifacts_truncated"] != true {
		t.Fatalf("expected a truncation fact, got %#v", payload)
	}
	entries, ok := payload["available_artifacts"].([]interface{})
	if !ok || len(entries) != maxListedArtifacts {
		t.Fatalf("expected %d listed artifacts, got %#v", maxListedArtifacts, payload["available_artifacts"])
	}
}

func TestImportArtifactToolSupportsXLSXSourceWorksheetResultAndLiveSQL(t *testing.T) {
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
	if _, err := store.DB.Exec(`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?,?)`, "ws_1", "WS", "ws", "u_1", now, now); err != nil {
		t.Fatalf("seed ws: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES (?,?,?,?,?,?,?)`, "s_1", "ws_1", "u_1", "", now, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	workspaceRepo := sqliterepo.NewWorkspaceRepository(store.DB)
	if err := workspaceRepo.AddMember(ctx, &domain.WorkspaceMember{WorkspaceID: "ws_1", UserID: "u_1", Role: domain.WorkspaceRoleOwner, CreatedAt: now}); err != nil {
		t.Fatalf("seed workspace member: %v", err)
	}
	fileRepo := sqliterepo.NewFileRepository(store.DB)
	fileService := &service.FileService{
		Storage:       localstorage.New(t.TempDir(), ""),
		TempDir:       t.TempDir(),
		FileRepo:      fileRepo,
		WorkspaceRepo: workspaceRepo,
	}
	sourceService := service.NewSourceService(
		sqliterepo.NewDataSourceRepository(store.DB),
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
		t.Fatalf("InitDB: %v", err)
	}
	defer ingester.Destroy()

	// Build a multi-sheet XLSX artifact/upload file.
	wb := excelize.NewFile()
	wb.SetSheetName("Sheet1", "Summary")
	_ = wb.SetSheetRow("Summary", "A1", &[]string{"month", "revenue"})
	_ = wb.SetSheetRow("Summary", "A2", &[]interface{}{"2026-01", 500})
	_, _ = wb.NewSheet("Detail")
	_ = wb.SetSheetRow("Detail", "A1", &[]string{"sku", "qty"})
	_ = wb.SetSheetRow("Detail", "A2", &[]interface{}{"sku_a", 3})
	var xlsxBuf bytes.Buffer
	if err := wb.Write(&xlsxBuf); err != nil {
		t.Fatalf("write xlsx: %v", err)
	}
	_ = wb.Close()

	artFile, err := fileService.SaveArtifact(ctx, service.SaveArtifactInput{
		UserID: "u_1", WorkspaceID: "ws_1", SessionID: "s_1", RunID: "r_1",
		FileName: "multi.xlsx", ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		Body: bytes.NewReader(xlsxBuf.Bytes()), Size: int64(xlsxBuf.Len()),
	})
	if err != nil {
		t.Fatalf("SaveArtifact xlsx: %v", err)
	}

	// Create a file_upload source pointing to the same xlsx + a live Postgres source.
	if err := sourceService.DataSourceRepo.Create(ctx, &domain.DataSource{
		ID: "ds_pending", WorkspaceID: "ws_1", SessionID: "s_1", Name: "multi.xlsx",
		SourceType: domain.SourceTypeFileUpload, Status: domain.SourceStatusActive, FileID: &artFile.ID,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create pending source: %v", err)
	}
	if err := sourceService.DataSourceRepo.Create(ctx, &domain.DataSource{
		ID: "ds_pg", WorkspaceID: "ws_1", Name: "Analytics PG",
		SourceType: domain.SourceTypePostgresConnection, Status: domain.SourceStatusActive,
		CreatedBy: "u_1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create pg source: %v", err)
	}

	reportState := &ReportState{
		Results: map[string]AnalysisResult{
			"res_1": {
				ID:        "res_1",
				ToolName:  "data_query_sql",
				Operation: "select",
				Columns:   []string{"channel", "spend"},
				Rows:      []map[string]interface{}{{"channel": "search", "spend": int64(120)}},
				RowCount:  1,
			},
		},
	}

	tool := &ImportArtifactTool{
		SourceService: sourceService,
		FileService:   fileService,
		Ingester:      ingester,
		ReportState:   reportState,
		LiveQuery: func(_ context.Context, req LiveQueryRequest) (*LiveQueryResult, error) {
			if req.SourceID != "ds_pg" || req.MaxRows != maxMaterializeLiveRows {
				return nil, fmt.Errorf("unexpected live query req: %#v", req)
			}
			return &LiveQueryResult{
				SourceID: "ds_pg",
				Dialect:  "postgres",
				Columns:  []string{"id", "total"},
				Rows:     []map[string]interface{}{{"id": int64(42), "total": 99.5}},
				RowCount: 1,
			}, nil
		},
	}
	tool.SetExecutionContext(WithExecutionMetadata(ctx, ExecutionMetadata{UserID: "u_1", WorkspaceID: "ws_1", SessionID: "s_1", RunID: "r_1"}))

	// 1. Multi-sheet xlsx artifact without worksheet -> worksheet_selection_required
	resRaw, err := tool.Execute(json.RawMessage(`{"artifact_id":"` + artFile.ID + `"}`))
	if err != nil {
		t.Fatalf("artifact without worksheet: %v", err)
	}
	if !strings.Contains(resRaw, "worksheet_selection_required") {
		t.Fatalf("expected worksheet_selection_required, got %s", resRaw)
	}

	// 2. source_id + worksheet imports exact sheet
	resRaw, err = tool.Execute(json.RawMessage(`{"source_id":"ds_pending","worksheet":"Detail"}`))
	if err != nil {
		t.Fatalf("source_id + worksheet: %v", err)
	}
	var srcPayload map[string]interface{}
	if err := json.Unmarshal([]byte(resRaw), &srcPayload); err != nil {
		t.Fatalf("decode source import: %v", err)
	}
	if srcPayload["ok"] != true || srcPayload["worksheet"] != "Detail" || srcPayload["row_count"] != float64(1) {
		t.Fatalf("unexpected source import payload: %#v", srcPayload)
	}

	// 3. result_id materialization
	resRaw, err = tool.Execute(json.RawMessage(`{"result_id":"res_1","name":"channel_spend"}`))
	if err != nil {
		t.Fatalf("result_id: %v", err)
	}
	var resPayload map[string]interface{}
	if err := json.Unmarshal([]byte(resRaw), &resPayload); err != nil {
		t.Fatalf("decode result import: %v", err)
	}
	if resPayload["ok"] != true || resPayload["result_id"] != "res_1" || resPayload["row_count"] != float64(1) {
		t.Fatalf("unexpected result import payload: %#v", resPayload)
	}

	// 4. live database source_id + sql materialization (default 10000 max_rows)
	resRaw, err = tool.Execute(json.RawMessage(`{"source_id":"ds_pg","sql":"SELECT id, total FROM orders","timeout_seconds":15,"name":"pg_orders"}`))
	if err != nil {
		t.Fatalf("live sql import: %v", err)
	}
	var livePayload map[string]interface{}
	if err := json.Unmarshal([]byte(resRaw), &livePayload); err != nil {
		t.Fatalf("decode live import: %v", err)
	}
	if livePayload["ok"] != true || livePayload["dialect"] != "postgres" || livePayload["row_limit"] != float64(maxMaterializeLiveRows) {
		t.Fatalf("unexpected live import payload: %#v", livePayload)
	}
	tableName, _ := livePayload["analysis_table_name"].(string)
	var idVal int64
	var totalVal float64
	if err := ingester.GetDB().QueryRow(`SELECT id, total FROM "` + tableName + `"`).Scan(&idVal, &totalVal); err != nil {
		t.Fatalf("query materialized table %q: %v", tableName, err)
	}
	if idVal != 42 || totalVal != 99.5 {
		t.Fatalf("unexpected materialized row values: id=%d total=%v", idVal, totalVal)
	}

	// 5. custom max_rows up to 50000 is forwarded, and > 50000 is rejected
	tool.LiveQuery = func(_ context.Context, req LiveQueryRequest) (*LiveQueryResult, error) {
		if req.MaxRows != 25000 {
			return nil, fmt.Errorf("expected custom max_rows=25000, got %d", req.MaxRows)
		}
		return &LiveQueryResult{
			SourceID: "ds_pg",
			Dialect:  "postgres",
			Columns:  []string{"id"},
			Rows:     []map[string]interface{}{{"id": int64(7)}},
			RowCount: 1,
		}, nil
	}
	resRaw, err = tool.Execute(json.RawMessage(`{"source_id":"ds_pg","sql":"SELECT id FROM orders","max_rows":25000,"name":"pg_orders_25k"}`))
	if err != nil {
		t.Fatalf("live sql custom max_rows import: %v", err)
	}
	var customPayload map[string]interface{}
	if err := json.Unmarshal([]byte(resRaw), &customPayload); err != nil {
		t.Fatalf("decode custom max_rows import: %v", err)
	}
	if customPayload["ok"] != true || customPayload["row_limit"] != float64(25000) {
		t.Fatalf("unexpected custom max_rows payload: %#v", customPayload)
	}

	resRaw, err = tool.Execute(json.RawMessage(`{"source_id":"ds_pg","sql":"SELECT id FROM orders","max_rows":50001}`))
	if err != nil {
		t.Fatalf("excessive max_rows execute error: %v", err)
	}
	if !strings.Contains(resRaw, "invalid_max_rows") {
		t.Fatalf("expected invalid_max_rows failure for max_rows=50001, got %s", resRaw)
	}
}
