package service

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/ifnodoraemon/openDataAnalysis/data"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/repository"
)

const (
	liveQueryRowLimit           = 200
	liveQueryProbeRows          = liveQueryRowLimit + 1
	liveMaxMaterializeProbeRows = 50001
	liveMaxResultBytes          = 32 * 1024 * 1024
	liveMaxTimeoutSeconds       = 60
	liveLargeTableRowThreshold  = 1000000
)

// scanLiveQueryRows streams up to maxRows rows; maxRows is the probe bound
// (enforced row limit + 1) so the caller-declared limit is the limit actually
// enforced, not a global constant.
func scanLiveQueryRows(ctx context.Context, rows *sql.Rows, dialect string, maxRows int) (*LiveQueryRows, error) {
	if maxRows < 1 {
		return nil, fmt.Errorf("max_rows must be positive")
	}
	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("failed to read live query columns: %w", err)
	}
	seenColumns := make(map[string]struct{}, len(columns))
	for _, column := range columns {
		if _, exists := seenColumns[column]; exists {
			return nil, fmt.Errorf("live query result contains duplicate column name %q; use explicit aliases", column)
		}
		seenColumns[column] = struct{}{}
	}
	colTypes, _ := rows.ColumnTypes()
	result := make([]map[string]interface{}, 0, 16)
	totalBytes := 0
	for rows.Next() {
		values := make([]interface{}, len(columns))
		valuePtrs := make([]interface{}, len(columns))
		for i := range values {
			valuePtrs[i] = &values[i]
		}
		if err := rows.Scan(valuePtrs...); err != nil {
			return nil, fmt.Errorf("failed to scan live query row: %w", err)
		}
		row := make(map[string]interface{}, len(columns))
		totalBytes += len(columns) * 32
		for i, column := range columns {
			var dbTypeName string
			if i < len(colTypes) && colTypes[i] != nil {
				dbTypeName = colTypes[i].DatabaseTypeName()
			}
			normalizedVal := normalizeLiveScannedValue(values[i], dbTypeName)
			row[column] = normalizedVal
			totalBytes += estimateLiveValueBytes(normalizedVal)
		}
		if totalBytes > liveMaxResultBytes {
			return nil, fmt.Errorf("live query result exceeds %d MiB memory limit", liveMaxResultBytes/(1024*1024))
		}
		result = append(result, row)
		if len(result) >= maxRows {
			return nil, fmt.Errorf("query exceeds the %d row limit", maxRows-1)
		}
	}
	if err := rows.Err(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("live query timeout")
		}
		return nil, fmt.Errorf("failed while reading live query results: %w", err)
	}
	return &LiveQueryRows{Columns: append([]string(nil), columns...), Rows: result, Dialect: dialect}, nil
}

type LiveColumn struct {
	Name         string `json:"name"`
	DeclaredType string `json:"declared_type"`
}

type LiveObjectMetadata struct {
	Columns          []LiveColumn `json:"columns"`
	RowCountEstimate int64        `json:"row_count_estimate"`
	PrimaryKeys      []string     `json:"primary_keys,omitempty"`
	IndexedColumns   []string     `json:"indexed_columns,omitempty"`
	PartitionKeys    []string     `json:"partition_keys,omitempty"`
}

type LiveQueryRows struct {
	Columns []string                 `json:"columns"`
	Rows    []map[string]interface{} `json:"rows"`
	Dialect string                   `json:"dialect"`
}

type LiveQueryConnector interface {
	FetchLiveObjectMetadata(ctx context.Context, sourceID, authSecret string, object SourceObjectRef) (*LiveObjectMetadata, error)
	ExecuteLiveQuery(ctx context.Context, sourceID, authSecret, sql string, timeoutSeconds, maxRows int) (*LiveQueryRows, error)
	Dialect() string
}

type LiveBindRequest struct {
	SourceID    string
	WorkspaceID string
	SessionID   string
	Object      SourceObjectRef
}

type LiveQueryCall struct {
	SourceID       string
	SessionID      string
	WorkspaceID    string
	SQL            string
	TimeoutSeconds int
	// MaxRows is the probe bound (enforced row limit + 1). Zero falls back to
	// the default live query probe bound.
	MaxRows int
}

type LiveDescribeCall struct {
	SourceID    string
	SessionID   string
	WorkspaceID string
	Schema      string
	Name        string
	SampleRows  int
}

type LiveTableFact struct {
	Schema           string `json:"schema"`
	Name             string `json:"name"`
	QualifiedName    string `json:"qualified_name"`
	Kind             string `json:"kind"`
	RowCountEstimate int64  `json:"row_count_estimate"`
	Estimated        bool   `json:"estimated"`
	ProfileID        string `json:"profile_id"`
	SnapshotID       string `json:"snapshot_id"`
	Dialect          string `json:"dialect"`
}

type LiveTableDescription struct {
	SourceID         string         `json:"source_id"`
	Schema           string         `json:"schema"`
	Name             string         `json:"name"`
	QualifiedName    string         `json:"qualified_name"`
	Dialect          string         `json:"dialect"`
	RowCountEstimate int64          `json:"row_count_estimate"`
	Estimated        bool           `json:"estimated"`
	ColumnCount      int            `json:"column_count"`
	Columns          []LiveColumn   `json:"columns"`
	PrimaryKeys      []string       `json:"primary_keys,omitempty"`
	IndexedColumns   []string       `json:"indexed_columns,omitempty"`
	PartitionKeys    []string       `json:"partition_keys,omitempty"`
	Sample           *LiveQueryRows `json:"sample,omitempty"`
	SampleRows       int            `json:"sample_rows"`
	Warnings         []string       `json:"warnings,omitempty"`
}

func (s *SourceService) SetCredentialSecret(authSecret string) {
	if len(authSecret) < 32 {
		panic("AUTH_SECRET too short for live source credentials")
	}
	s.credentialSecret = authSecret
}

func (s *SourceService) SetLiveConnectorResolver(resolver func(domain.SourceType) (LiveQueryConnector, error)) {
	s.liveConnectorResolver = resolver
}

func (s *SourceService) resolveLiveConnector(sourceType domain.SourceType) (LiveQueryConnector, error) {
	if s.liveConnectorResolver == nil {
		return nil, fmt.Errorf("live connector resolver is not configured")
	}
	connector, err := s.liveConnectorResolver(sourceType)
	if err != nil {
		return nil, err
	}
	if connector == nil {
		return nil, fmt.Errorf("source type %s does not support live read-only queries", sourceType)
	}
	return connector, nil
}

func estimateLiveValueBytes(val interface{}) int {
	switch v := val.(type) {
	case nil:
		return 0
	case string:
		return len(v) + 16
	case []byte:
		return len(v) + 16
	default:
		return 16
	}
}

func normalizeLiveScannedValue(val interface{}, dbTypeName string) interface{} {
	upperType := strings.ToUpper(strings.TrimSpace(dbTypeName))
	switch typed := val.(type) {
	case time.Time:
		if unwrapLiveDatabaseType(upperType) == "DATE" || (typed.Hour() == 0 && typed.Minute() == 0 && typed.Second() == 0 && typed.Nanosecond() == 0 && upperType == "") {
			return typed.Format("2006-01-02")
		}
		return typed.UTC().Format(time.RFC3339)
	case json.Number:
		if isIntegerLiveDatabaseType(upperType) || isDecimalOrFloatLiveDatabaseType(upperType) {
			return parseLiveNumericText(typed.String(), upperType)
		}
		if i, err := typed.Int64(); err == nil {
			return i
		}
		if f, err := typed.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
		return typed.String()
	case []byte:
		if isBinaryLiveDatabaseType(upperType) || !utf8.Valid(typed) {
			return "0x" + hex.EncodeToString(typed)
		}
		return parseLiveNumericText(string(typed), upperType)
	case string:
		if isIntegerLiveDatabaseType(upperType) || isDecimalOrFloatLiveDatabaseType(upperType) {
			return parseLiveNumericText(typed, upperType)
		}
		return typed
	default:
		return val
	}
}

func unwrapLiveDatabaseType(upperType string) string {
	t := strings.ToUpper(strings.TrimSpace(upperType))
	for {
		switch {
		case strings.HasPrefix(t, "LOWCARDINALITY(") && strings.HasSuffix(t, ")"):
			t = strings.TrimSpace(t[len("LOWCARDINALITY(") : len(t)-1])
			continue
		case strings.HasPrefix(t, "NULLABLE(") && strings.HasSuffix(t, ")"):
			t = strings.TrimSpace(t[len("NULLABLE(") : len(t)-1])
			continue
		}
		break
	}
	if idx := strings.IndexByte(t, '('); idx > 0 {
		t = strings.TrimSpace(t[:idx])
	}
	return t
}

func isBinaryLiveDatabaseType(upperType string) bool {
	switch unwrapLiveDatabaseType(upperType) {
	case "BYTEA", "BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "BINARY", "VARBINARY":
		return true
	default:
		return false
	}
}

func isIntegerLiveDatabaseType(upperType string) bool {
	switch unwrapLiveDatabaseType(upperType) {
	case "INT", "INT2", "INT4", "INT8", "INT16", "INT32", "INT64",
		"UINT8", "UINT16", "UINT32", "UINT64",
		"INTEGER", "SMALLINT", "BIGINT", "TINYINT", "MEDIUMINT",
		"UNSIGNED INT", "UNSIGNED BIGINT", "UNSIGNED SMALLINT", "UNSIGNED TINYINT", "UNSIGNED MEDIUMINT":
		return true
	default:
		return false
	}
}

func isDecimalOrFloatLiveDatabaseType(upperType string) bool {
	switch unwrapLiveDatabaseType(upperType) {
	case "DECIMAL", "DECIMAL32", "DECIMAL64", "DECIMAL128", "DECIMAL256",
		"NUMERIC", "NEWDECIMAL", "FLOAT", "FLOAT4", "FLOAT8", "FLOAT32", "FLOAT64",
		"DOUBLE", "DOUBLE PRECISION", "REAL":
		return true
	default:
		return false
	}
}

func parseLiveNumericText(raw string, upperType string) interface{} {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	unwrapped := unwrapLiveDatabaseType(upperType)
	if isIntegerLiveDatabaseType(unwrapped) {
		if parsed, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return parsed
		}
		if strings.HasPrefix(unwrapped, "UNSIGNED") || strings.HasPrefix(unwrapped, "UINT") {
			if parsed, err := strconv.ParseUint(trimmed, 10, 64); err == nil {
				return parsed
			}
		}
		return raw
	}
	if isDecimalOrFloatLiveDatabaseType(unwrapped) {
		if hasSafeFloatSignificantDigits(trimmed, 15) {
			if parsed, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
				return parsed
			}
		}
		return raw
	}
	return raw
}

func hasSafeFloatSignificantDigits(text string, limit int) bool {
	digits := 0
	seenNonZero := false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if ch == 'e' || ch == 'E' {
			break
		}
		if ch >= '0' && ch <= '9' {
			if ch != '0' || seenNonZero {
				seenNonZero = true
				digits++
				if digits > limit {
					return false
				}
			}
		}
	}
	return true
}

func liveAllowlistKey(schema, name string) string {
	return strings.ToLower(strings.TrimSpace(schema)) + "." + strings.ToLower(strings.TrimSpace(name))
}

func splitCatalogAndSchema(schema string) (catalog, dbSchema string) {
	parts := strings.Split(strings.TrimSpace(schema), ".")
	if len(parts) == 2 && strings.TrimSpace(parts[0]) != "" && strings.TrimSpace(parts[1]) != "" {
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	}
	return "", strings.TrimSpace(schema)
}

func (s *SourceService) loadConfiguredAllowlist(ctx context.Context, sourceID string) (map[string]AllowlistEntry, bool, error) {
	allowlist, hasAllowlist, _, err := s.loadConfiguredSourceBoundaryConfig(ctx, sourceID)
	return allowlist, hasAllowlist, err
}

func (s *SourceService) loadConfiguredSourceBoundaryConfig(ctx context.Context, sourceID string) (map[string]AllowlistEntry, bool, string, error) {
	if s.SourceConfigRepo == nil {
		return nil, false, "", nil
	}
	cfg, err := s.SourceConfigRepo.GetBySourceID(ctx, sourceID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, false, "", nil
	}
	if err != nil {
		return nil, false, "", err
	}
	var parsed struct {
		DatabaseName string           `json:"database_name"`
		Allowlist    []AllowlistEntry `json:"allowlist"`
	}
	if err := json.Unmarshal([]byte(cfg.ConfigJSON), &parsed); err != nil {
		return nil, false, "", fmt.Errorf("failed to parse source allowlist config: %w", err)
	}
	entries := make(map[string]AllowlistEntry, len(parsed.Allowlist))
	for _, entry := range parsed.Allowlist {
		kind := strings.TrimSpace(entry.Kind)
		if kind == "" {
			kind = "table"
		}
		entry.Kind = kind
		entries[liveAllowlistKey(entry.Schema, entry.Name)] = entry
	}
	return entries, true, strings.ToLower(strings.TrimSpace(parsed.DatabaseName)), nil
}

func (s *SourceService) BindLiveSourceObject(ctx context.Context, req LiveBindRequest) (*SnapshotImportResult, error) {
	if req.SourceID == "" || req.SessionID == "" || req.WorkspaceID == "" {
		return nil, fmt.Errorf("source_id, workspace_id and session_id are required")
	}
	if err := validateExactConfigText("schema_name", req.Object.Schema); err != nil {
		return nil, err
	}
	if err := validateExactConfigText("object_name", req.Object.Name); err != nil {
		return nil, err
	}
	if isSystemSchema(req.Object.Schema) {
		return nil, fmt.Errorf("system schema %q cannot be bound as a live source object", req.Object.Schema)
	}

	source, err := s.DataSourceRepo.GetByID(ctx, req.SourceID)
	if err != nil {
		return nil, err
	}
	if source.WorkspaceID != req.WorkspaceID {
		return nil, repository.ErrNotFound
	}
	if source.Status != "" && source.Status != domain.SourceStatusActive {
		return nil, fmt.Errorf("data source %s is %s and unavailable for live binding", source.ID, source.Status)
	}
	allowlist, hasAllowlist, err := s.loadConfiguredAllowlist(ctx, req.SourceID)
	if err != nil {
		return nil, err
	}
	if hasAllowlist {
		if _, allowed := allowlist[liveAllowlistKey(req.Object.Schema, req.Object.Name)]; !allowed {
			return nil, fmt.Errorf("object %s.%s is not in allowlist for source %s", req.Object.Schema, req.Object.Name, req.SourceID)
		}
	}
	connector, err := s.resolveLiveConnector(source.SourceType)
	if err != nil {
		return nil, err
	}

	snapshotID := "snap_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	preSnapshot := &domain.SourceSnapshot{
		ID:                snapshotID,
		SessionID:         req.SessionID,
		SourceID:          req.SourceID,
		UpstreamKind:      string(source.SourceType),
		UpstreamSchema:    req.Object.Schema,
		UpstreamObject:    req.Object.Name,
		AnalysisTableName: "",
		Status:            domain.SnapshotStatusCreating,
		ImportedAt:        time.Now(),
		Mode:              domain.SnapshotModeLive,
	}
	if err := s.SnapshotRepo.Create(ctx, preSnapshot); err != nil {
		return nil, fmt.Errorf("failed to create live snapshot record: %w", err)
	}

	metadataStart := time.Now()
	metadata, err := connector.FetchLiveObjectMetadata(ctx, req.SourceID, s.credentialSecret, req.Object)
	if err != nil {
		factErr := s.failSnapshotIfPresent(ctx, snapshotID, err)
		return nil, errors.Join(fmt.Errorf("live object metadata fetch failed: %w", err), factErr)
	}
	if len(metadata.Columns) == 0 {
		err := fmt.Errorf("upstream object %s.%s exposes no columns", req.Object.Schema, req.Object.Name)
		factErr := s.failSnapshotIfPresent(ctx, snapshotID, err)
		return nil, errors.Join(err, factErr)
	}

	columns := make([]data.ColumnInfo, 0, len(metadata.Columns))
	for _, column := range metadata.Columns {
		columns = append(columns, data.ColumnInfo{
			Name:         column.Name,
			DeclaredType: column.DeclaredType,
			Estimated:    true,
		})
	}
	qualifiedName, err := connectorQualifyName(connector, req.Object.Schema, req.Object.Name)
	if err != nil {
		factErr := s.failSnapshotIfPresent(ctx, snapshotID, err)
		return nil, errors.Join(err, factErr)
	}
	schemaInfo := &data.SchemaInfo{
		TableName:     qualifiedName,
		RowCount:      int(metadata.RowCountEstimate),
		Columns:       columns,
		PrimaryKeys:   append([]string(nil), metadata.PrimaryKeys...),
		IndexedCols:   append([]string(nil), metadata.IndexedColumns...),
		PartitionKeys: append([]string(nil), metadata.PartitionKeys...),
		Sampling: data.SamplingInfo{
			Method:     "live_catalog",
			SourceRows: int(metadata.RowCountEstimate),
			SampleRows: 0,
			Estimated:  true,
		},
	}
	facts := buildLiveProfileFacts(schemaInfo)

	schemaSignature := ComputeSchemaSignature(schemaInfo)
	profileStart := time.Now()
	profile, err := s.CreateSemanticProfile(ctx, req.SessionID, req.SourceID, snapshotID, "", schemaSignature, facts)
	if err != nil {
		factErr := s.failSnapshotIfPresent(ctx, snapshotID, err)
		return nil, errors.Join(err, factErr)
	}

	if err := s.SnapshotRepo.UpdateSnapshotCompletion(ctx, snapshotID,
		int(metadata.RowCountEstimate), len(metadata.Columns), schemaSignature,
		0, 0, 0, false,
		int(time.Since(metadataStart).Milliseconds()), int(time.Since(profileStart).Milliseconds()),
		0, domain.ProfileModeLive,
	); err != nil {
		return nil, fmt.Errorf("failed to finalize live snapshot facts: %w", err)
	}
	if err := s.SnapshotRepo.UpdateStatus(ctx, snapshotID, domain.SnapshotStatusReady, nil); err != nil {
		return nil, fmt.Errorf("failed to activate live snapshot: %w", err)
	}

	sourceObjectKey := SourceObjectKey(req.SourceID, string(source.SourceType), req.Object.Schema, req.Object.Name)
	binding := &domain.SessionSourceBinding{
		SessionID:        req.SessionID,
		SourceID:         req.SourceID,
		SourceObjectKey:  sourceObjectKey,
		ActiveSnapshotID: snapshotID,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
	if err := s.SessionSourceBindingRepo.Upsert(ctx, binding); err != nil {
		return nil, fmt.Errorf("failed to bind live source object: %w", err)
	}
	for _, cleanupErr := range s.cleanupSupersededSnapshots(ctx, nil, req.SessionID, req.SourceID, sourceObjectKey, snapshotID) {
		log.Printf("live bind cleanup issue session_id=%s source_id=%s err=%s", req.SessionID, req.SourceID, cleanupErr)
	}

	return &SnapshotImportResult{
		SnapshotID:        snapshotID,
		ProfileID:         profile.ID,
		TableName:         "",
		RowCount:          int(metadata.RowCountEstimate),
		ColCount:          len(metadata.Columns),
		RowsImported:      0,
		RowsSkipped:       0,
		ProfileDurationMs: int(time.Since(profileStart).Milliseconds()),
		ProfileMode:       domain.ProfileModeLive,
	}, nil
}

func buildLiveProfileFacts(schema *data.SchemaInfo) ProfiledFacts {
	facts := ProfiledFacts{
		Schema:      schema,
		ProfileMode: string(domain.ProfileModeLive),
	}
	facts.Warnings = append(facts.Warnings,
		"live source: row_count is an engine statistics estimate; column statistics are structural facts from the upstream catalog, not computed values")
	if schema != nil && len(schema.PartitionKeys) > 0 {
		facts.Warnings = append(facts.Warnings,
			fmt.Sprintf("live source partition keys: %s", strings.Join(schema.PartitionKeys, ", ")))
	}
	if schema != nil && len(schema.PrimaryKeys) > 0 {
		facts.Warnings = append(facts.Warnings,
			fmt.Sprintf("live source primary keys: %s", strings.Join(schema.PrimaryKeys, ", ")))
	}
	return facts
}

func qualifyUpstreamObject(schema, name string, quoter func(string) (string, error)) (string, error) {
	if err := validateExactConfigText("schema_name", schema); err != nil {
		return "", fmt.Errorf("invalid schema identifier: %w", err)
	}
	if err := validateExactConfigText("object_name", name); err != nil {
		return "", fmt.Errorf("invalid object identifier: %w", err)
	}
	schemaParts := strings.Split(schema, ".")
	if len(schemaParts) > 2 {
		return "", fmt.Errorf("invalid schema identifier %q: at most catalog.schema is allowed", schema)
	}
	quotedParts := make([]string, 0, len(schemaParts)+1)
	for _, part := range schemaParts {
		if part == "" || strings.TrimSpace(part) != part {
			return "", fmt.Errorf("invalid schema identifier %q", schema)
		}
		quoted, err := quoter(part)
		if err != nil {
			return "", fmt.Errorf("invalid schema identifier: %w", err)
		}
		quotedParts = append(quotedParts, quoted)
	}
	quotedName, err := quoter(name)
	if err != nil {
		return "", fmt.Errorf("invalid object identifier: %w", err)
	}
	quotedParts = append(quotedParts, quotedName)
	return strings.Join(quotedParts, "."), nil
}

func connectorQualifyName(connector LiveQueryConnector, schema, name string) (string, error) {
	if qualifier, ok := connector.(LiveObjectQualifier); ok {
		return qualifier.QualifyObject(schema, name)
	}
	if err := validateExactConfigText("schema_name", schema); err != nil {
		return "", err
	}
	if err := validateExactConfigText("object_name", name); err != nil {
		return "", err
	}
	return schema + "." + name, nil
}

type LiveObjectQualifier interface {
	QualifyObject(schema, name string) (string, error)
}

var (
	_ LiveObjectQualifier = (*PostgresConnector)(nil)
	_ LiveObjectQualifier = (*MySQLConnector)(nil)
)

func (s *SourceService) requireLiveBinding(ctx context.Context, sessionID, workspaceID, sourceID string) (*domain.DataSource, error) {
	source, _, err := s.requireLiveBindings(ctx, sessionID, workspaceID, sourceID)
	return source, err
}

func (s *SourceService) requireLiveBindings(ctx context.Context, sessionID, workspaceID, sourceID string) (*domain.DataSource, []domain.SessionSourceBinding, error) {
	source, err := s.DataSourceRepo.GetByID(ctx, sourceID)
	if err != nil {
		return nil, nil, err
	}
	if source.WorkspaceID != workspaceID {
		return nil, nil, repository.ErrNotFound
	}
	if source.Status != "" && source.Status != domain.SourceStatusActive {
		return nil, nil, fmt.Errorf("data source %s is %s and unavailable for live operations", source.ID, source.Status)
	}
	bindings, err := s.SessionSourceBindingRepo.GetBySession(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	bound := false
	for _, binding := range bindings {
		if binding.SourceID == sourceID {
			bound = true
			break
		}
	}
	if !bound {
		return nil, nil, fmt.Errorf("source %s is not bound to session %s", sourceID, sessionID)
	}
	return source, bindings, nil
}

func (s *SourceService) ExecuteSessionLiveQuery(ctx context.Context, call LiveQueryCall) (*LiveQueryRows, error) {
	if call.SessionID == "" || call.WorkspaceID == "" || call.SourceID == "" {
		return nil, fmt.Errorf("session_id, workspace_id and source_id are required")
	}
	if call.TimeoutSeconds < 1 || call.TimeoutSeconds > liveMaxTimeoutSeconds {
		return nil, fmt.Errorf("timeout_seconds must be between 1 and %d", liveMaxTimeoutSeconds)
	}
	maxRows := call.MaxRows
	if maxRows == 0 {
		maxRows = liveQueryProbeRows
	}
	if maxRows < 2 || maxRows > liveMaxMaterializeProbeRows {
		return nil, fmt.Errorf("max_rows must be between 2 and %d", liveMaxMaterializeProbeRows)
	}
	source, bindings, err := s.requireLiveBindings(ctx, call.SessionID, call.WorkspaceID, call.SourceID)
	if err != nil {
		return nil, err
	}
	connector, err := s.resolveLiveConnector(source.SourceType)
	if err != nil {
		return nil, err
	}
	normalizedSQL, err := data.NormalizeReadOnlyQueryForDialect(call.SQL, connector.Dialect())
	if err != nil {
		return nil, err
	}
	if err := s.enforceLiveQueryObjectBoundary(ctx, call.SessionID, call.SourceID, connector.Dialect(), bindings, normalizedSQL); err != nil {
		return nil, err
	}
	return connector.ExecuteLiveQuery(ctx, call.SourceID, s.credentialSecret, normalizedSQL, call.TimeoutSeconds, maxRows)
}

func isSystemSchemaSegment(segment string) bool {
	normalized := strings.ToLower(strings.TrimSpace(segment))
	switch normalized {
	case "pg_catalog", "information_schema", "mysql", "performance_schema", "sys", "pg_toast", "system":
		return true
	default:
		return strings.HasPrefix(normalized, "pg_temp")
	}
}

func isSystemSchema(schema string) bool {
	for _, part := range strings.Split(schema, ".") {
		if isSystemSchemaSegment(part) {
			return true
		}
	}
	return false
}

// enforceLiveQueryObjectBoundary is a guardrail, not workflow logic: it blocks
// live SQL that references objects outside the session's live-bound objects,
// references system schemas, uses ambiguous unqualified names, or references no
// bound table at all. CTE names defined in the query itself are excluded.
type liveBoundObjectMeta struct {
	snapshotID string
	rowCount   int
	qualified  string
}

func (s *SourceService) loadSnapshotKeyHints(ctx context.Context, sourceID, sessionID, snapshotID string) string {
	if s.SemanticProfileRepo == nil || snapshotID == "" {
		return ""
	}
	profiles, err := s.SemanticProfileRepo.ListBySource(ctx, sourceID)
	if err != nil {
		return ""
	}
	profile, err := selectProfileForSnapshot(profiles, sessionID, snapshotID)
	if err != nil || profile == nil {
		return ""
	}
	var facts ProfiledFacts
	if err := json.Unmarshal([]byte(profile.ProfileJSON), &facts); err != nil || facts.Schema == nil {
		return ""
	}
	var hints []string
	for _, col := range facts.Schema.PartitionKeys {
		hints = appendUniqueOrdered(hints, col)
	}
	for _, col := range facts.Schema.IndexedCols {
		hints = appendUniqueOrdered(hints, col)
	}
	for _, col := range facts.Schema.PrimaryKeys {
		hints = appendUniqueOrdered(hints, col)
	}
	if len(hints) == 0 {
		return ""
	}
	if len(hints) > 5 {
		hints = hints[:5]
	}
	return " on partition/indexed columns [" + strings.Join(hints, ", ") + "]"
}

func (s *SourceService) enforceLiveQueryObjectBoundary(ctx context.Context, sessionID, sourceID, dialect string, bindings []domain.SessionSourceBinding, normalizedSQL string) error {
	allowlist, hasAllowlist, configuredDBLower, err := s.loadConfiguredSourceBoundaryConfig(ctx, sourceID)
	if err != nil {
		return err
	}
	type qualifiedKey struct {
		schema string
		name   string
	}
	qualifiedAllowed := make(map[qualifiedKey]liveBoundObjectMeta)
	twoPartCounts := make(map[qualifiedKey]int)
	twoPartObjects := make(map[qualifiedKey]liveBoundObjectMeta)
	bareCounts := make(map[string]int)
	bareObjects := make(map[string]liveBoundObjectMeta)
	boundNames := make([]string, 0, len(bindings))
	sawLiveBinding := false
	for _, binding := range bindings {
		if binding.SourceID != sourceID {
			continue
		}
		snapshot, err := s.SnapshotRepo.GetByID(ctx, binding.ActiveSnapshotID)
		if err != nil {
			return err
		}
		if snapshot.Mode != domain.SnapshotModeLive {
			continue
		}
		sawLiveBinding = true
		schemaLower := strings.ToLower(strings.TrimSpace(snapshot.UpstreamSchema))
		nameLower := strings.ToLower(strings.TrimSpace(snapshot.UpstreamObject))
		if isSystemSchema(schemaLower) {
			continue
		}
		if hasAllowlist {
			if _, allowed := allowlist[liveAllowlistKey(schemaLower, nameLower)]; !allowed {
				continue
			}
		}
		key := qualifiedKey{schema: schemaLower, name: nameLower}
		if _, seen := qualifiedAllowed[key]; !seen {
			qualifiedName := schemaLower + "." + nameLower
			meta := liveBoundObjectMeta{
				snapshotID: snapshot.ID,
				rowCount:   snapshot.RowCount,
				qualified:  qualifiedName,
			}
			qualifiedAllowed[key] = meta
			bareCounts[nameLower]++
			bareObjects[nameLower] = meta
			if catPart, subSchemaPart := splitCatalogAndSchema(schemaLower); catPart != "" {
				twoKey := qualifiedKey{schema: subSchemaPart, name: nameLower}
				twoPartCounts[twoKey]++
				twoPartObjects[twoKey] = meta
			}
			boundNames = append(boundNames, qualifiedName)
		}
	}
	if len(qualifiedAllowed) == 0 {
		if sawLiveBinding && hasAllowlist {
			return fmt.Errorf("session %s bound objects for source %s are no longer in the source allowlist", sessionID, sourceID)
		}
		return fmt.Errorf("session %s has no live-bound objects for source %s; bind an object first", sessionID, sourceID)
	}
	sort.Strings(boundNames)

	refs, err := data.ExtractQueryTableRefsForDialect(normalizedSQL, dialect)
	if err != nil {
		return err
	}
	if len(refs) == 0 {
		return fmt.Errorf("live query must reference at least one bound table or view (%s)", strings.Join(boundNames, ", "))
	}

	var matchedLarge []liveBoundObjectMeta
	for _, ref := range refs {
		switch len(ref.Parts) {
		case 1:
			bareLower := strings.ToLower(strings.TrimSpace(ref.Parts[0]))
			switch bareCounts[bareLower] {
			case 1:
				if meta := bareObjects[bareLower]; meta.rowCount >= liveLargeTableRowThreshold {
					matchedLarge = append(matchedLarge, meta)
				}
				continue
			case 0:
				return fmt.Errorf("live query references %q which is outside the session's bound objects; bound objects for this source: %s (schema-qualified names are required for cross-schema references)", ref.String(), strings.Join(boundNames, ", "))
			default:
				return fmt.Errorf("unqualified table reference %q is ambiguous across bound schemas; use a schema-qualified name (%s)", ref.String(), strings.Join(boundNames, ", "))
			}
		case 2:
			schemaLower := strings.ToLower(strings.TrimSpace(ref.Parts[0]))
			nameLower := strings.ToLower(strings.TrimSpace(ref.Parts[1]))
			if isSystemSchema(schemaLower) {
				return fmt.Errorf("live query cannot reference system schema %q", ref.Parts[0])
			}
			key2 := qualifiedKey{schema: schemaLower, name: nameLower}
			if meta, ok := qualifiedAllowed[key2]; ok {
				if meta.rowCount >= liveLargeTableRowThreshold {
					matchedLarge = append(matchedLarge, meta)
				}
				continue
			}
			switch twoPartCounts[key2] {
			case 1:
				if meta := twoPartObjects[key2]; meta.rowCount >= liveLargeTableRowThreshold {
					matchedLarge = append(matchedLarge, meta)
				}
				continue
			case 0:
				return fmt.Errorf("live query references %q which is outside the session's bound objects; bound objects for this source: %s (schema-qualified names are required for cross-schema references)", ref.String(), strings.Join(boundNames, ", "))
			default:
				return fmt.Errorf("table reference %q is ambiguous across bound catalogs; use a catalog.schema.table name (%s)", ref.String(), strings.Join(boundNames, ", "))
			}
		case 3:
			catLower := strings.ToLower(strings.TrimSpace(ref.Parts[0]))
			schemaLower := strings.ToLower(strings.TrimSpace(ref.Parts[1]))
			nameLower := strings.ToLower(strings.TrimSpace(ref.Parts[2]))
			if isSystemSchema(catLower) || isSystemSchema(schemaLower) {
				return fmt.Errorf("live query cannot reference system schema %q", ref.Parts[0]+"."+ref.Parts[1])
			}
			if meta, ok := qualifiedAllowed[qualifiedKey{schema: catLower + "." + schemaLower, name: nameLower}]; ok {
				if meta.rowCount >= liveLargeTableRowThreshold {
					matchedLarge = append(matchedLarge, meta)
				}
				continue
			}
			if configuredDBLower != "" && catLower == configuredDBLower {
				if meta, ok := qualifiedAllowed[qualifiedKey{schema: schemaLower, name: nameLower}]; ok {
					if meta.rowCount >= liveLargeTableRowThreshold {
						matchedLarge = append(matchedLarge, meta)
					}
					continue
				}
			}
			return fmt.Errorf("live query references %q which is outside the session's bound objects; bound objects for this source: %s (schema-qualified names are required for cross-schema references)", ref.String(), strings.Join(boundNames, ", "))
		default:
			return fmt.Errorf("live query references %q which is outside the session's bound objects; bound objects for this source: %s", ref.String(), strings.Join(boundNames, ", "))
		}
	}

	if len(matchedLarge) > 0 {
		hasWhere, hasInnerLimit, hasFullScanOp, scanErr := data.InspectReadOnlyQueryScanSafety(normalizedSQL, dialect)
		if scanErr == nil && !hasWhere && (hasFullScanOp || !hasInnerLimit) {
			target := matchedLarge[0]
			hintSuffix := s.loadSnapshotKeyHints(ctx, sourceID, sessionID, target.snapshotID)
			return fmt.Errorf("live query performs an unfiltered scan or aggregation on large object %q (estimated %d rows); add a WHERE filter%s or explicit LIMIT", target.qualified, target.rowCount, hintSuffix)
		}
	}
	return nil
}

func (s *SourceService) ListSessionLiveTables(ctx context.Context, sessionID, workspaceID, sourceID string) ([]LiveTableFact, error) {
	source, err := s.requireLiveBinding(ctx, sessionID, workspaceID, sourceID)
	if err != nil {
		return nil, err
	}
	connector, err := s.resolveLiveConnector(source.SourceType)
	if err != nil {
		return nil, err
	}
	bindings, err := s.SessionSourceBindingRepo.GetBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	allowlist, hasAllowlist, err := s.loadConfiguredAllowlist(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	profiles, profErr := s.SemanticProfileRepo.ListBySource(ctx, sourceID)
	facts := make([]LiveTableFact, 0)
	for _, binding := range bindings {
		if binding.SourceID != sourceID {
			continue
		}
		snapshot, err := s.SnapshotRepo.GetByID(ctx, binding.ActiveSnapshotID)
		if err != nil {
			return nil, err
		}
		if snapshot.Mode != domain.SnapshotModeLive {
			continue
		}
		kind := "table"
		if hasAllowlist {
			entry, allowed := allowlist[liveAllowlistKey(snapshot.UpstreamSchema, snapshot.UpstreamObject)]
			if !allowed {
				continue
			}
			if entry.Kind != "" {
				kind = entry.Kind
			}
		}
		profileID := ""
		if profErr == nil {
			if profile, selErr := selectProfileForSnapshot(profiles, sessionID, snapshot.ID); selErr == nil && profile != nil {
				profileID = profile.ID
			}
		}
		qualifiedName, err := connectorQualifyName(connector, snapshot.UpstreamSchema, snapshot.UpstreamObject)
		if err != nil {
			return nil, err
		}
		facts = append(facts, LiveTableFact{
			Schema:           snapshot.UpstreamSchema,
			Name:             snapshot.UpstreamObject,
			QualifiedName:    qualifiedName,
			Kind:             kind,
			RowCountEstimate: int64(snapshot.RowCount),
			Estimated:        true,
			ProfileID:        profileID,
			SnapshotID:       snapshot.ID,
			Dialect:          connector.Dialect(),
		})
	}
	return facts, nil
}

func (s *SourceService) DescribeSessionLiveTable(ctx context.Context, call LiveDescribeCall) (*LiveTableDescription, error) {
	if call.SampleRows < 0 || call.SampleRows > 10000 {
		return nil, fmt.Errorf("sample_rows must be between 0 and 10000")
	}
	source, err := s.requireLiveBinding(ctx, call.SessionID, call.WorkspaceID, call.SourceID)
	if err != nil {
		return nil, err
	}
	allowlist, hasAllowlist, err := s.loadConfiguredAllowlist(ctx, call.SourceID)
	if err != nil {
		return nil, err
	}
	if hasAllowlist {
		if _, allowed := allowlist[liveAllowlistKey(call.Schema, call.Name)]; !allowed {
			return nil, fmt.Errorf("object %s.%s is no longer in allowlist for source %s", call.Schema, call.Name, call.SourceID)
		}
	}
	connector, err := s.resolveLiveConnector(source.SourceType)
	if err != nil {
		return nil, err
	}

	binding, err := s.SessionSourceBindingRepo.GetBySessionSourceObject(
		ctx, call.SessionID, call.SourceID,
		SourceObjectKey(call.SourceID, string(source.SourceType), call.Schema, call.Name),
	)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, fmt.Errorf("object %s.%s is not bound to session %s", call.Schema, call.Name, call.SessionID)
	}
	if err != nil {
		return nil, err
	}
	snapshot, err := s.SnapshotRepo.GetByID(ctx, binding.ActiveSnapshotID)
	if err != nil {
		return nil, err
	}
	if snapshot.Mode != domain.SnapshotModeLive {
		return nil, fmt.Errorf("object %s.%s is not a live-bound object", call.Schema, call.Name)
	}
	profiles, err := s.SemanticProfileRepo.ListBySource(ctx, call.SourceID)
	if err != nil {
		return nil, err
	}
	profile, err := selectProfileForSnapshot(profiles, call.SessionID, snapshot.ID)
	if err != nil {
		return nil, err
	}
	if profile == nil {
		return nil, fmt.Errorf("live object %s.%s has no structural profile", call.Schema, call.Name)
	}

	var facts ProfiledFacts
	if err := json.Unmarshal([]byte(profile.ProfileJSON), &facts); err != nil {
		return nil, fmt.Errorf("failed to parse live profile: %w", err)
	}
	columns := make([]LiveColumn, 0, len(facts.Schema.Columns))
	for _, column := range facts.Schema.Columns {
		columns = append(columns, LiveColumn{Name: column.Name, DeclaredType: column.DeclaredType})
	}

	qualifiedName, err := connectorQualifyName(connector, call.Schema, call.Name)
	if err != nil {
		return nil, err
	}
	description := &LiveTableDescription{
		SourceID:         call.SourceID,
		Schema:           call.Schema,
		Name:             call.Name,
		QualifiedName:    qualifiedName,
		Dialect:          connector.Dialect(),
		RowCountEstimate: int64(snapshot.RowCount),
		Estimated:        true,
		ColumnCount:      len(columns),
		Columns:          columns,
		PrimaryKeys:      append([]string(nil), facts.Schema.PrimaryKeys...),
		IndexedColumns:   append([]string(nil), facts.Schema.IndexedCols...),
		PartitionKeys:    append([]string(nil), facts.Schema.PartitionKeys...),
		SampleRows:       call.SampleRows,
		Warnings:         append([]string(nil), facts.Warnings...),
	}
	if call.SampleRows > 0 {
		sampleSQL := fmt.Sprintf("SELECT * FROM %s LIMIT %d", qualifiedName, call.SampleRows)
		rows, err := connector.ExecuteLiveQuery(ctx, call.SourceID, s.credentialSecret, sampleSQL, int(data.QueryTimeoutLarge/time.Second), call.SampleRows+1)
		if err != nil {
			description.Warnings = append(description.Warnings, fmt.Sprintf("sample query failed: %v", err))
		} else {
			description.Sample = rows
		}
	}
	return description, nil
}
