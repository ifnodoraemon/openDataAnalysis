package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ifnodoraemon/openDataAnalysis/data"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/repository"
	"github.com/ifnodoraemon/openDataAnalysis/service"
)

const (
	// maxListedArtifacts bounds how many candidate artifact ids a failed lookup
	// reports, so the failure stays a fact instead of a file dump.
	maxListedArtifacts           = 20
	maxMaterializeLiveRows       = 10000
	maxAllowedMaterializeLiveRows = 50000
	defaultLiveTimeoutSec        = 30
)

// ImportArtifactTool imports structured tabular data into the session SQLite
// analysis database through the snapshot/profile/binding pipeline. It accepts:
// 1. artifact_id (.csv or .xlsx workspace file / code_run_python output)
// 2. source_id + optional worksheet (pending or uploaded file_upload source)
// 3. result_id (structured result already stored in ReportState)
// 4. source_id + sql (live Postgres/MySQL query result, up to 10,000 rows)
type ImportArtifactTool struct {
	SourceService *service.SourceService
	FileService   *service.FileService
	Ingester      *data.Ingester
	UploadLocker  UploadLocker
	ReportState   *ReportState
	LiveQuery     LiveQueryProvider
	parentCtx     context.Context
}

func init() {
	RegisterGlobalTool(func(ctx ToolContext) Tool {
		// ctx.SessionID is the session-level gate: the tool only registers
		// inside a session runtime. Execute derives the actual import
		// identity exclusively from ExecutionMetadata, so no duplicate
		// identity fields are captured here.
		if ctx.SourceService == nil || ctx.FileService == nil || ctx.Ingester == nil || ctx.SessionID == "" {
			return nil
		}
		return &ImportArtifactTool{
			SourceService: ctx.SourceService,
			FileService:   ctx.FileService,
			Ingester:      ctx.Ingester,
			UploadLocker:  ctx.UploadLocker,
			ReportState:   ctx.ReportState,
			LiveQuery:     ctx.LiveQueryProvider,
		}
	})
}

func (t *ImportArtifactTool) SetExecutionContext(ctx context.Context) { t.parentCtx = ctx }

func (t *ImportArtifactTool) CloneForRun() Tool {
	if t == nil {
		return nil
	}
	clone := *t
	clone.parentCtx = nil
	return &clone
}

func (t *ImportArtifactTool) Name() string { return "data_import_artifact" }
func (t *ImportArtifactTool) Capability() ToolCapability {
	return ToolCapability{Mode: "action", RuntimeEnabled: true, Delegable: false}
}
func (t *ImportArtifactTool) Description() string {
	return "Import tabular data into the session analysis database as a queryable SQLite table through the snapshot/profile/binding pipeline. Supports four modes: (1) artifact_id for a clean CSV or XLSX workspace/python artifact (with optional worksheet), (2) source_id (plus optional worksheet) for a file_upload source awaiting worksheet choice or import, (3) result_id to materialize an existing structured query result from ReportState, or (4) live database source_id with read-only sql (default max_rows 10000, configurable up to 50000, optional timeout_seconds 1-60). CSV/XLSX imports remain deterministic and require first-row headers with rectangular data; structural errors fail with row/cell diagnostics. Returns the analysis table name, row/column counts, snapshot_id, and source_id."
}
func (t *ImportArtifactTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"artifact_id":{"type":"string","description":"Exact artifact id returned by code_run_python or a workspace CSV/XLSX file id."},"source_id":{"type":"string","description":"Exact source id of a file_upload source or live database source (when combined with sql)."},"worksheet":{"type":"string","description":"Optional exact worksheet name when importing an .xlsx file or multi-sheet file_upload source."},"result_id":{"type":"string","description":"Exact result id from ReportState to materialize into an analysis table."},"sql":{"type":"string","description":"Read-only SQL query to run on a connected live database source_id and materialize into the session database (default max 10000 rows, up to 50000 via max_rows)."},"timeout_seconds":{"type":"integer","description":"Optional query timeout in seconds (1-60, default 30) when materializing live database sql."},"max_rows":{"type":"integer","description":"Optional row limit (1-50000, default 10000) when materializing live database sql."},"name":{"type":"string","description":"Optional exact label for this import, shown in session source facts."}}}`)
}

func (t *ImportArtifactTool) Execute(args json.RawMessage) (string, error) {
	var params struct {
		ArtifactID     string `json:"artifact_id"`
		SourceID       string `json:"source_id"`
		Worksheet      string `json:"worksheet"`
		ResultID       string `json:"result_id"`
		SQL            string `json:"sql"`
		TimeoutSeconds int    `json:"timeout_seconds"`
		MaxRows        int    `json:"max_rows"`
		Name           string `json:"name"`
	}
	if err := decodeToolArgs(args, &params); err != nil {
		return "", fmt.Errorf("failed to parse parameters: %w", err)
	}
	if params.ArtifactID != strings.TrimSpace(params.ArtifactID) {
		return toolFailure("data_import_artifact", "invalid_artifact_id", "artifact_id must be a non-empty exact value", nil), nil
	}
	if params.SourceID != strings.TrimSpace(params.SourceID) {
		return toolFailure("data_import_artifact", "invalid_source_id", "source_id must be an exact value without leading or trailing whitespace", nil), nil
	}
	if params.ResultID != strings.TrimSpace(params.ResultID) {
		return toolFailure("data_import_artifact", "invalid_result_id", "result_id must be an exact value without leading or trailing whitespace", nil), nil
	}
	if params.Worksheet != strings.TrimSpace(params.Worksheet) {
		return toolFailure("data_import_artifact", "invalid_worksheet", "worksheet must be an exact value without leading or trailing whitespace", nil), nil
	}
	if params.Name != strings.TrimSpace(params.Name) {
		return toolFailure("data_import_artifact", "invalid_name", "name must be an exact value without leading or trailing whitespace", nil), nil
	}

	modeCount := 0
	if params.ArtifactID != "" {
		modeCount++
	}
	if params.SourceID != "" {
		modeCount++
	}
	if params.ResultID != "" {
		modeCount++
	}
	if modeCount == 0 {
		if strings.TrimSpace(params.SQL) != "" {
			return toolFailure("data_import_artifact", "missing_source_id", "source_id is required when sql is provided", nil), nil
		}
		var rawMap map[string]json.RawMessage
		if json.Unmarshal(args, &rawMap) == nil {
			if _, hasArt := rawMap["artifact_id"]; hasArt {
				return toolFailure("data_import_artifact", "invalid_artifact_id", "artifact_id must be a non-empty exact value", nil), nil
			}
		}
		return toolFailure("data_import_artifact", "missing_import_source", "specify exactly one of artifact_id, source_id, or result_id", nil), nil
	}
	if modeCount > 1 {
		return toolFailure("data_import_artifact", "conflicting_import_sources", "specify only one of artifact_id, source_id, or result_id", nil), nil
	}
	if strings.TrimSpace(params.SQL) != "" && params.SourceID == "" {
		return toolFailure("data_import_artifact", "invalid_sql_mode", "sql can only be provided together with a live database source_id", nil), nil
	}
	if params.Worksheet != "" && (params.ResultID != "" || strings.TrimSpace(params.SQL) != "") {
		return toolFailure("data_import_artifact", "invalid_worksheet_mode", "worksheet can only be specified for file or Excel imports", nil), nil
	}

	execCtx := t.parentCtx
	if execCtx == nil {
		return toolFailure("data_import_artifact", "missing_execution_context", "tool execution context is not initialized", nil), nil
	}
	meta := ExecutionMetadataFromContext(execCtx)
	if meta.UserID == "" || meta.WorkspaceID == "" || meta.SessionID == "" {
		return toolFailure("data_import_artifact", "missing_execution_identity", "authenticated user, workspace, and session identities are required", nil), nil
	}
	if t.UploadLocker != nil {
		t.UploadLocker.LockUpload()
		defer t.UploadLocker.UnlockUpload()
	}

	switch {
	case params.ArtifactID != "":
		return t.executeArtifactImport(execCtx, meta, params.ArtifactID, params.Worksheet, params.Name)
	case params.SourceID != "":
		return t.executeSourceImport(execCtx, meta, params.SourceID, params.Worksheet, params.SQL, params.TimeoutSeconds, params.MaxRows, params.Name)
	default:
		return t.executeResultImport(execCtx, meta, params.ResultID, params.Name)
	}
}

func (t *ImportArtifactTool) executeArtifactImport(ctx context.Context, meta ExecutionMetadata, artifactID, worksheet, name string) (string, error) {
	if t.FileService == nil {
		return toolFailure("data_import_artifact", "file_service_unavailable", "file service is not configured", nil), nil
	}
	reader, file, err := t.FileService.OpenForDownload(ctx, meta.UserID, meta.WorkspaceID, artifactID)
	if err != nil {
		payload := map[string]interface{}{"artifact_id": artifactID}
		if candidates, total, listed := t.sessionArtifacts(ctx, meta.SessionID); listed {
			payload["available_artifacts"] = candidates
			payload["available_artifact_count"] = total
			payload["available_artifacts_truncated"] = total > len(candidates)
		}
		return toolFailure("data_import_artifact", "artifact_not_found", "artifact could not be opened: "+err.Error(), payload), nil
	}
	content, readErr := io.ReadAll(io.LimitReader(reader, 50*1024*1024+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil {
		return toolFailure("data_import_artifact", "artifact_read_failed", "artifact could not be read", nil), nil
	}
	if len(content) > 50*1024*1024 {
		return toolFailure("data_import_artifact", "artifact_too_large", "artifact exceeds the 50 MiB limit", nil), nil
	}
	ext := strings.ToLower(filepath.Ext(file.DisplayName))
	if ext != ".csv" && ext != ".xlsx" {
		return toolFailure("data_import_artifact", "artifact_not_csv", fmt.Sprintf("artifact %q is not a CSV or XLSX file; write cleaned data with pandas to_csv (or XLSX) and import that output", file.DisplayName), map[string]interface{}{"artifact_id": artifactID, "filename": file.DisplayName}), nil
	}
	if t.SourceService == nil || t.Ingester == nil {
		return toolFailure("data_import_artifact", "import_unavailable", "source service or ingester is not configured", nil), nil
	}

	tmp, err := os.CreateTemp("", "oda-agent-import-*"+ext)
	if err != nil {
		return toolFailure("data_import_artifact", "temp_file_failed", "temporary file could not be created", nil), nil
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return toolFailure("data_import_artifact", "temp_file_failed", "temporary file could not be written", nil), nil
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return toolFailure("data_import_artifact", "temp_file_failed", "temporary file could not be closed", nil), nil
	}
	defer os.Remove(tmpPath)

	objectName := name
	if objectName == "" {
		objectName = strings.TrimSuffix(file.DisplayName, filepath.Ext(file.DisplayName))
		if ext == ".xlsx" && worksheet != "" {
			objectName = worksheet
		}
	}

	ds, err := t.SourceService.EnsureFileSource(ctx, meta.WorkspaceID, meta.SessionID, file.ID, file.DisplayName, meta.UserID)
	if err != nil {
		return toolFailure("data_import_artifact", "source_ensure_failed", "data source could not be created: "+err.Error(), nil), nil
	}

	extra := map[string]interface{}{"artifact_id": artifactID}
	if worksheet != "" {
		extra["worksheet"] = worksheet
	}
	return t.importTempFileIntoSource(ctx, meta, ds, tmpPath, worksheet, objectName, file.SizeBytes, extra), nil
}

func (t *ImportArtifactTool) executeSourceImport(ctx context.Context, meta ExecutionMetadata, sourceID, worksheet, sqlText string, timeoutSeconds, maxRows int, name string) (string, error) {
	if t.SourceService == nil || t.Ingester == nil {
		return toolFailure("data_import_artifact", "import_unavailable", "source service or ingester is not configured", nil), nil
	}
	ds, err := t.SourceService.DataSourceRepo.GetByID(ctx, sourceID)
	if err != nil {
		return toolFailure("data_import_artifact", "source_not_found", "data source could not be found: "+err.Error(), map[string]interface{}{"source_id": sourceID}), nil
	}
	if ds.WorkspaceID != meta.WorkspaceID || (ds.SessionID != "" && ds.SessionID != meta.SessionID) {
		return toolFailure("data_import_artifact", "source_not_accessible", "data source does not belong to the active workspace or session", map[string]interface{}{"source_id": sourceID}), nil
	}

	if ds.SourceType == domain.SourceTypeFileUpload {
		if strings.TrimSpace(sqlText) != "" {
			return toolFailure("data_import_artifact", "live_query_unsupported_for_file", "sql cannot be executed directly against a file_upload source before it is imported", map[string]interface{}{"source_id": sourceID}), nil
		}
		if t.FileService == nil {
			return toolFailure("data_import_artifact", "file_service_unavailable", "file service is not configured", nil), nil
		}
		if ds.FileID == nil || strings.TrimSpace(*ds.FileID) == "" {
			return toolFailure("data_import_artifact", "source_file_missing", "file_upload source has no backing file_id", map[string]interface{}{"source_id": sourceID}), nil
		}
		tmpPath, file, err := t.FileService.MaterializeToTemp(ctx, meta.SessionID, meta.WorkspaceID, strings.TrimSpace(*ds.FileID))
		if err != nil {
			return toolFailure("data_import_artifact", "source_file_unavailable", "source file could not be materialized: "+err.Error(), map[string]interface{}{"source_id": sourceID}), nil
		}
		defer os.Remove(tmpPath)

		upstreamObject := worksheet
		if upstreamObject == "" && name != "" {
			upstreamObject = name
		}
		sizeBytes := int64(0)
		if file != nil {
			sizeBytes = file.SizeBytes
		}
		extra := map[string]interface{}{"source_id": ds.ID}
		if worksheet != "" {
			extra["worksheet"] = worksheet
		}
		return t.importTempFileIntoSource(ctx, meta, ds, tmpPath, worksheet, upstreamObject, sizeBytes, extra), nil
	}

	if strings.TrimSpace(sqlText) == "" {
		return toolFailure("data_import_artifact", "missing_sql", "sql is required when materializing a live database source", map[string]interface{}{"source_id": sourceID, "source_type": string(ds.SourceType)}), nil
	}
	if t.LiveQuery == nil {
		return toolFailure("data_import_artifact", "live_query_unavailable", "live database query provider is not configured", map[string]interface{}{"source_id": sourceID}), nil
	}
	if timeoutSeconds < 0 || timeoutSeconds > 60 {
		return toolFailure("data_import_artifact", "invalid_timeout", "timeout_seconds must be between 1 and 60", nil), nil
	}
	if maxRows < 0 || maxRows > maxAllowedMaterializeLiveRows {
		return toolFailure("data_import_artifact", "invalid_max_rows", fmt.Sprintf("max_rows must be between 1 and %d", maxAllowedMaterializeLiveRows), nil), nil
	}
	timeout := defaultLiveTimeoutSec
	if timeoutSeconds > 0 {
		timeout = timeoutSeconds
	}
	rowLimit := maxMaterializeLiveRows
	if maxRows > 0 {
		rowLimit = maxRows
	}

	liveResult, err := t.LiveQuery(ctx, LiveQueryRequest{
		SourceID:       ds.ID,
		SQL:            sqlText,
		TimeoutSeconds: timeout,
		MaxRows:        rowLimit,
	})
	if err != nil {
		return toolFailure("data_import_artifact", "live_query_failed", "live database query failed: "+err.Error(), map[string]interface{}{"source_id": ds.ID}), nil
	}
	if liveResult == nil || len(liveResult.Columns) == 0 {
		return toolFailure("data_import_artifact", "live_query_empty_schema", "live database query returned no columns", map[string]interface{}{"source_id": ds.ID}), nil
	}

	objectName := name
	if objectName == "" {
		sum := sha256.Sum256([]byte(sqlText))
		objectName = "live_query_" + hex.EncodeToString(sum[:4])
	}
	extra := map[string]interface{}{
		"source_id": ds.ID,
		"dialect":   liveResult.Dialect,
		"row_limit": rowLimit,
		"truncated": liveResult.RowCount >= rowLimit,
	}
	return t.materializeRowsIntoSource(ctx, meta, ds, string(ds.SourceType), objectName, liveResult.Columns, liveResult.Rows, rowLimit, liveResult.RowCount >= rowLimit, extra), nil
}

func (t *ImportArtifactTool) executeResultImport(ctx context.Context, meta ExecutionMetadata, resultID, name string) (string, error) {
	if t.SourceService == nil || t.Ingester == nil {
		return toolFailure("data_import_artifact", "import_unavailable", "source service or ingester is not configured", nil), nil
	}
	if t.ReportState == nil {
		return toolFailure("data_import_artifact", "report_state_unavailable", "report result store is not configured", nil), nil
	}
	t.ReportState.RLock()
	res, ok := t.ReportState.Results[resultID]
	t.ReportState.RUnlock()
	if !ok {
		return toolFailure("data_import_artifact", "result_not_found", fmt.Sprintf("result %q was not found in report state", resultID), map[string]interface{}{"result_id": resultID}), nil
	}
	if len(res.Columns) == 0 {
		return toolFailure("data_import_artifact", "result_empty_schema", fmt.Sprintf("result %q has no columns to materialize", resultID), map[string]interface{}{"result_id": resultID}), nil
	}

	objectName := name
	if objectName == "" {
		objectName = "result_" + resultID
	}
	ds, err := t.ensureDerivedResultSource(ctx, meta, objectName)
	if err != nil {
		return toolFailure("data_import_artifact", "source_ensure_failed", "derived data source could not be created: "+err.Error(), nil), nil
	}
	extra := map[string]interface{}{"result_id": resultID}
	return t.materializeRowsIntoSource(ctx, meta, ds, "derived_result", objectName, res.Columns, res.Rows, 0, false, extra), nil
}

func (t *ImportArtifactTool) importTempFileIntoSource(ctx context.Context, meta ExecutionMetadata, ds *domain.DataSource, tmpPath, worksheet, upstreamObject string, sizeBytes int64, extra map[string]interface{}) string {
	if worksheet == "" && strings.EqualFold(filepath.Ext(tmpPath), ".xlsx") {
		sheets, sheetErr := data.ExcelSheetNames(tmpPath)
		if sheetErr != nil {
			return toolFailure("data_import_artifact", "excel_probe_failed", "Excel workbook could not be read: "+sheetErr.Error(), map[string]interface{}{"source_id": ds.ID})
		}
		if len(sheets) > 1 {
			return toolFailure("data_import_artifact", "worksheet_selection_required", fmt.Sprintf("workbook has %d visible worksheets; pass exact worksheet", len(sheets)), map[string]interface{}{
				"source_id":  ds.ID,
				"worksheets": sheets,
			})
		}
	}

	preSnapshot, err := t.SourceService.BeginSnapshotImport(ctx, meta.SessionID, ds.ID, string(domain.SourceTypeFileUpload), "", upstreamObject)
	if err != nil {
		return toolFailure("data_import_artifact", "snapshot_begin_failed", "import could not be started: "+err.Error(), nil)
	}

	importStart := time.Now()
	tableName, rowCount, colCount, importErr := t.Ingester.ImportFileRawAs(tmpPath, preSnapshot.AnalysisTableName, worksheet)
	importDuration := time.Since(importStart)
	if importErr != nil {
		t.failSnapshot(ctx, preSnapshot.ID, importErr.Error())
		return toolFailure("data_import_artifact", "csv_import_failed", "clean CSV/XLSX import failed: "+importErr.Error(), map[string]interface{}{
			"snapshot_id": preSnapshot.ID, "expected_shape": "first row header, rectangular data, no title rows",
		})
	}

	return t.finalizeImportedSnapshot(ctx, meta.SessionID, ds.ID, preSnapshot.ID, string(domain.SourceTypeFileUpload), upstreamObject, tableName, rowCount, colCount, importDuration, sizeBytes, 0, false, extra)
}

func (t *ImportArtifactTool) materializeRowsIntoSource(ctx context.Context, meta ExecutionMetadata, ds *domain.DataSource, upstreamKind, upstreamObject string, columns []string, rows []map[string]interface{}, rowLimit int, truncated bool, extra map[string]interface{}) string {
	preSnapshot, err := t.SourceService.BeginSnapshotImport(ctx, meta.SessionID, ds.ID, upstreamKind, "", upstreamObject)
	if err != nil {
		return toolFailure("data_import_artifact", "snapshot_begin_failed", "materialization could not be started: "+err.Error(), nil)
	}

	importStart := time.Now()
	tableName, importErr := t.Ingester.ImportRowsAs(preSnapshot.AnalysisTableName, columns, rows)
	importDuration := time.Since(importStart)
	if importErr != nil {
		t.failSnapshot(ctx, preSnapshot.ID, importErr.Error())
		return toolFailure("data_import_artifact", "rows_import_failed", "tabular materialization failed: "+importErr.Error(), map[string]interface{}{
			"snapshot_id": preSnapshot.ID,
		})
	}

	return t.finalizeImportedSnapshot(ctx, meta.SessionID, ds.ID, preSnapshot.ID, upstreamKind, upstreamObject, tableName, len(rows), len(columns), importDuration, 0, rowLimit, truncated, extra)
}

func (t *ImportArtifactTool) finalizeImportedSnapshot(ctx context.Context, sessionID, sourceID, snapshotID, upstreamKind, upstreamObject, tableName string, rowCount, colCount int, importDuration time.Duration, sizeBytes int64, rowLimit int, truncated bool, extra map[string]interface{}) string {
	result, err := t.SourceService.FinalizeSnapshotImport(ctx, service.SnapshotImportCompletion{
		SnapshotID:        snapshotID,
		SessionID:         sessionID,
		SourceID:          sourceID,
		UpstreamKind:      upstreamKind,
		UpstreamSchema:    "",
		UpstreamObject:    upstreamObject,
		AnalysisTableName: tableName,
		RowCount:          rowCount,
		ColCount:          colCount,
		RowsImported:      rowCount,
		RowsSkipped:       0,
		ImportRowLimit:    rowLimit,
		ImportTruncated:   truncated,
		ImportDuration:    importDuration,
		SnapshotSizeBytes: sizeBytes,
		Ingester:          t.Ingester,
	})
	if err != nil {
		t.failSnapshot(ctx, snapshotID, "snapshot finalize failed: "+err.Error())
		return toolFailure("data_import_artifact", "snapshot_finalize_failed", "import could not be completed: "+err.Error(), nil)
	}

	label := upstreamObject
	if label == "" {
		label = result.TableName
	}
	payload := map[string]interface{}{
		"analysis_table_name": result.TableName,
		"row_count":           result.RowCount,
		"column_count":        result.ColCount,
		"snapshot_id":         result.SnapshotID,
		"source_id":           sourceID,
		"name":                label,
		"ui_summary":          fmt.Sprintf("已导入数据「%s」：%d 行 × %d 列。", label, result.RowCount, result.ColCount),
	}
	for k, v := range extra {
		payload[k] = v
	}
	if len(result.CleanupErrors) > 0 {
		payload["cleanup_warnings"] = result.CleanupErrors
	}
	return toolSuccess("data_import_artifact", payload)
}

func (t *ImportArtifactTool) ensureDerivedResultSource(ctx context.Context, meta ExecutionMetadata, displayName string) (*domain.DataSource, error) {
	existing, err := t.SourceService.DataSourceRepo.ListForSession(ctx, meta.WorkspaceID, meta.SessionID)
	if err == nil {
		for i := range existing {
			ds := existing[i]
			if ds.SessionID == meta.SessionID && ds.SourceType == domain.SourceTypeFileUpload && ds.FileID == nil && ds.Name == displayName {
				return &ds, nil
			}
		}
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}
	now := time.Now()
	ds := &domain.DataSource{
		ID:          "ds_" + uuid.New().String()[:12],
		WorkspaceID: meta.WorkspaceID,
		SessionID:   meta.SessionID,
		Name:        displayName,
		SourceType:  domain.SourceTypeFileUpload,
		Status:      domain.SourceStatusActive,
		FileID:      nil,
		CreatedBy:   meta.UserID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := t.SourceService.DataSourceRepo.Create(ctx, ds); err != nil {
		return nil, err
	}
	return ds, nil
}

func (t *ImportArtifactTool) failSnapshot(ctx context.Context, snapshotID, message string) {
	if t.SourceService == nil {
		return
	}
	if err := t.SourceService.SnapshotRepo.UpdateStatus(ctx, snapshotID, domain.SnapshotStatusFailed, &message); err != nil {
		fmt.Printf("import_artifact: failed to mark snapshot %s as failed: %v\n", snapshotID, err)
	}
}

// sessionArtifactFact is one candidate file the current session can reference.
type sessionArtifactFact struct {
	ArtifactID  string `json:"artifact_id"`
	Filename    string `json:"filename"`
	Purpose     string `json:"purpose"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   int64  `json:"size_bytes"`
	CreatedAt   string `json:"created_at"`
}

// sessionArtifacts lists the files mounted in one session, newest first,
// bounded by maxListedArtifacts. The total count is returned separately so the
// caller can tell a complete list from a truncated one. A failed listing is
// reported as "no facts", never as a second error: the primary failure is the
// one that matters.
func (t *ImportArtifactTool) sessionArtifacts(ctx context.Context, sessionID string) ([]sessionArtifactFact, int, bool) {
	if t.FileService == nil || strings.TrimSpace(sessionID) == "" {
		return nil, 0, false
	}
	files, err := t.FileService.GetSessionFiles(ctx, sessionID)
	if err != nil {
		return nil, 0, false
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].CreatedAt.Equal(files[j].CreatedAt) {
			return files[i].ID > files[j].ID
		}
		return files[i].CreatedAt.After(files[j].CreatedAt)
	})
	total := len(files)
	if len(files) > maxListedArtifacts {
		files = files[:maxListedArtifacts]
	}
	candidates := make([]sessionArtifactFact, 0, len(files))
	for _, file := range files {
		candidates = append(candidates, sessionArtifactFact{
			ArtifactID:  file.ID,
			Filename:    file.DisplayName,
			Purpose:     string(file.Purpose),
			ContentType: file.ContentType,
			SizeBytes:   file.SizeBytes,
			CreatedAt:   file.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return candidates, total, true
}
