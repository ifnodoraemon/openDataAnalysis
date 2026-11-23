package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
)

type fakeLiveConnector struct {
	dialect     string
	metadata    *LiveObjectMetadata
	metadataErr error
	queryRows   *LiveQueryRows
	queryErr    error
	qualifyErr  error
	lastSQL     string
	lastTimeout int
	lastMaxRows int
}

func (c *fakeLiveConnector) FetchLiveObjectMetadata(ctx context.Context, sourceID, authSecret string, object SourceObjectRef) (*LiveObjectMetadata, error) {
	if c.metadataErr != nil {
		return nil, c.metadataErr
	}
	return c.metadata, nil
}

func (c *fakeLiveConnector) ExecuteLiveQuery(ctx context.Context, sourceID, authSecret, sql string, timeoutSeconds, maxRows int) (*LiveQueryRows, error) {
	if c.queryErr != nil {
		return nil, c.queryErr
	}
	c.lastSQL = sql
	c.lastTimeout = timeoutSeconds
	c.lastMaxRows = maxRows
	return c.queryRows, nil
}

func (c *fakeLiveConnector) Dialect() string { return c.dialect }

func (c *fakeLiveConnector) QualifyObject(schema, name string) (string, error) {
	if c.qualifyErr != nil {
		return "", c.qualifyErr
	}
	return schema + "." + name, nil
}

func newLiveTestService(t *testing.T) (*SourceService, *fakeLiveConnector) {
	t.Helper()
	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { store.DB.Close() })
	now := time.Now()
	for _, stmt := range []string{
		`INSERT INTO users (id,email,name,created_at,updated_at) VALUES ('u_1','u@example.com','User',?,?)`,
		`INSERT INTO workspaces (id,name,slug,owner_user_id,created_at,updated_at) VALUES ('ws_1','Workspace','workspace','u_1',?,?)`,
		`INSERT INTO sessions (id,workspace_id,user_id,title,created_at,updated_at,last_seen_at) VALUES ('s_1','ws_1','u_1','',?,?,?)`,
		`INSERT INTO data_sources (id,workspace_id,name,source_type,status,created_at,updated_at,created_by) VALUES ('ds_live','ws_1','Live DB','postgres_connection','active',?,?,'u_1')`,
	} {
		if _, err := store.DB.Exec(stmt, now, now, now, now); err != nil {
			t.Fatalf("seed metadata: %v stmt=%s err=%v", err, stmt, err)
		}
	}
	svc := NewSourceService(
		sqliterepo.NewDataSourceRepository(store.DB),
		sqliterepo.NewSourceConfigRepository(store.DB),
		sqliterepo.NewSourceSnapshotRepository(store.DB),
		sqliterepo.NewSessionSourceBindingRepository(store.DB),
		sqliterepo.NewSemanticProfileRepository(store.DB),
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		sqliterepo.NewSemanticAssetRepository(store.DB),
		sqliterepo.NewAuditEventRepository(store.DB),
	)
	connector := &fakeLiveConnector{
		dialect: "postgres",
		metadata: &LiveObjectMetadata{
			Columns: []LiveColumn{
				{Name: "id", DeclaredType: "integer"},
				{Name: "amount", DeclaredType: "numeric"},
			},
			RowCountEstimate: 4200,
		},
		queryRows: &LiveQueryRows{
			Columns: []string{"id", "amount"},
			Rows: []map[string]interface{}{
				{"id": int64(1), "amount": "12.5"},
			},
			Dialect: "postgres",
		},
	}
	svc.SetLiveConnectorResolver(func(sourceType domain.SourceType) (LiveQueryConnector, error) {
		if sourceType != domain.SourceTypePostgresConnection {
			return nil, fmt.Errorf("unexpected source type %s", sourceType)
		}
		return connector, nil
	})
	return svc, connector
}

func TestBindLiveSourceObjectCreatesLiveSnapshotProfileAndBinding(t *testing.T) {
	ctx := context.Background()
	svc, _ := newLiveTestService(t)

	result, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID:    "ds_live",
		WorkspaceID: "ws_1",
		SessionID:   "s_1",
		Object:      SourceObjectRef{Schema: "public", Name: "orders"},
	})
	if err != nil {
		t.Fatalf("bind live source: %v", err)
	}
	if result.TableName != "" {
		t.Fatalf("live bind must not create a local analysis table, got %q", result.TableName)
	}
	if result.ProfileMode != domain.ProfileModeLive {
		t.Fatalf("expected live profile mode, got %q", result.ProfileMode)
	}
	snapshot, err := svc.SnapshotRepo.GetByID(ctx, result.SnapshotID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if snapshot.Mode != domain.SnapshotModeLive {
		t.Fatalf("expected live snapshot mode, got %q", snapshot.Mode)
	}
	if snapshot.Status != domain.SnapshotStatusReady {
		t.Fatalf("expected ready snapshot, got %q", snapshot.Status)
	}
	if snapshot.AnalysisTableName != "" {
		t.Fatalf("live snapshot must not reference a local table, got %q", snapshot.AnalysisTableName)
	}
	profile, confirmations, err := svc.GetProfileDetail(ctx, result.ProfileID)
	if err != nil {
		t.Fatalf("get profile detail: %v", err)
	}
	if len(confirmations) != 0 {
		t.Fatalf("live profile must not be self-confirmed, got %d confirmations", len(confirmations))
	}
	if !strings.Contains(profile.ProfileJSON, "\"live\"") {
		t.Fatalf("expected live profile mode in profile JSON: %s", profile.ProfileJSON)
	}
	binding, err := svc.SessionSourceBindingRepo.GetBySessionSourceObject(ctx, "s_1", "ds_live", SourceObjectKey("ds_live", "postgres_connection", "public", "orders"))
	if err != nil {
		t.Fatalf("expected live binding persisted: %v", err)
	}
	if binding.ActiveSnapshotID != result.SnapshotID {
		t.Fatalf("binding points at unexpected snapshot %s", binding.ActiveSnapshotID)
	}
}

func TestExecuteSessionLiveQueryRequiresBindingAndForwardsBounds(t *testing.T) {
	ctx := context.Background()
	svc, connector := newLiveTestService(t)

	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT 1", TimeoutSeconds: 5,
	}); err == nil || !strings.Contains(err.Error(), "not bound") {
		t.Fatalf("expected unbound source rejection, got %v", err)
	}

	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "orders"},
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}

	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "DELETE FROM x", TimeoutSeconds: 5,
	}); err == nil {
		t.Fatal("expected non-SELECT rejection")
	}

	rows, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT * FROM public.orders", TimeoutSeconds: 7,
	})
	if err != nil {
		t.Fatalf("live query: %v", err)
	}
	if rows.Dialect != "postgres" || len(rows.Rows) != 1 {
		t.Fatalf("unexpected live rows: %#v", rows)
	}
	if connector.lastTimeout != 7 || connector.lastMaxRows != liveQueryProbeRows {
		t.Fatalf("bounds not forwarded: timeout=%d maxRows=%d", connector.lastTimeout, connector.lastMaxRows)
	}
	if connector.lastSQL != "SELECT * FROM public.orders" {
		t.Fatalf("sql not forwarded verbatim: %s", connector.lastSQL)
	}

	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT * FROM public.orders", TimeoutSeconds: 60, MaxRows: 10000,
	}); err != nil {
		t.Fatalf("expected materialization bounds (60s, 10000 rows) to succeed, got %v", err)
	}
	if connector.lastTimeout != 60 || connector.lastMaxRows != 10000 {
		t.Fatalf("materialization bounds not forwarded: timeout=%d maxRows=%d", connector.lastTimeout, connector.lastMaxRows)
	}
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT * FROM public.orders", TimeoutSeconds: 61, MaxRows: 10000,
	}); err == nil {
		t.Fatal("expected timeout > 60s to be rejected")
	}
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT * FROM public.orders", TimeoutSeconds: 30, MaxRows: liveMaxMaterializeProbeRows + 1,
	}); err == nil {
		t.Fatal("expected max_rows above materialization probe bound to be rejected")
	}
}

func TestListSessionLiveTablesReturnsBoundObjects(t *testing.T) {
	ctx := context.Background()
	svc, _ := newLiveTestService(t)
	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "orders"},
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}
	facts, err := svc.ListSessionLiveTables(ctx, "s_1", "ws_1", "ds_live")
	if err != nil {
		t.Fatalf("list live tables: %v", err)
	}
	if len(facts) != 1 {
		t.Fatalf("expected one live table fact, got %d", len(facts))
	}
	if facts[0].QualifiedName != "public.orders" || facts[0].RowCountEstimate != 4200 || !facts[0].Estimated {
		t.Fatalf("unexpected fact: %#v", facts[0])
	}
	if facts[0].ProfileID == "" || facts[0].Dialect != "postgres" {
		t.Fatalf("expected profile and dialect facts: %#v", facts[0])
	}
}

func TestDescribeSessionLiveTableServesProfileAndBoundedSample(t *testing.T) {
	ctx := context.Background()
	svc, connector := newLiveTestService(t)
	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "orders"},
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}

	description, err := svc.DescribeSessionLiveTable(ctx, LiveDescribeCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		Schema: "public", Name: "orders", SampleRows: 0,
	})
	if err != nil {
		t.Fatalf("describe live table: %v", err)
	}
	if description.ColumnCount != 2 || len(description.Columns) != 2 {
		t.Fatalf("unexpected columns: %#v", description.Columns)
	}
	if description.Sample != nil {
		t.Fatalf("sample_rows=0 must skip the upstream query")
	}
	if connector.lastSQL != "" {
		t.Fatalf("no upstream query expected for structural-only describe, got %s", connector.lastSQL)
	}

	description, err = svc.DescribeSessionLiveTable(ctx, LiveDescribeCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		Schema: "public", Name: "orders", SampleRows: 10,
	})
	if err != nil {
		t.Fatalf("describe with sample: %v", err)
	}
	if description.Sample == nil || len(description.Sample.Rows) != 1 {
		t.Fatalf("expected bounded sample rows: %#v", description.Sample)
	}
	if connector.lastSQL != "SELECT * FROM public.orders LIMIT 10" {
		t.Fatalf("unexpected sample SQL: %s", connector.lastSQL)
	}
}

func TestRemoveSessionSourceRemovesLiveBindingWithoutTableDrop(t *testing.T) {
	ctx := context.Background()
	svc, _ := newLiveTestService(t)
	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "orders"},
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}
	dropCalled := false
	err := svc.RemoveSessionSource(ctx, "s_1", "ds_live",
		SourceObjectKey("ds_live", "postgres_connection", "public", "orders"),
		func(table SourceRuntimeTable) error {
			dropCalled = true
			return nil
		})
	if err != nil {
		t.Fatalf("remove live session source: %v", err)
	}
	if dropCalled {
		t.Fatal("live removal must not drop local tables")
	}
	if _, err := svc.ListSessionLiveTables(ctx, "s_1", "ws_1", "ds_live"); err == nil {
		t.Fatal("binding should be gone after removal")
	}
}

func TestBindLiveSourceObjectRejectsWorkspaceMismatch(t *testing.T) {
	ctx := context.Background()
	svc, _ := newLiveTestService(t)
	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_other", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "orders"},
	}); err == nil {
		t.Fatal("expected workspace mismatch rejection")
	}
}

func TestQualifyObjectInterfaceAndErrorPropagation(t *testing.T) {
	ctx := context.Background()
	svc, connector := newLiveTestService(t)

	pg := NewPostgresConnector(svc)
	gotPG, err := connectorQualifyName(pg, "public", "orders")
	if err != nil || gotPG != `"public"."orders"` {
		t.Fatalf("unexpected postgres qualified name %q err=%v", gotPG, err)
	}
	my := NewMySQLConnector(svc)
	gotMySQL, err := connectorQualifyName(my, "analytics", "orders")
	if err != nil || gotMySQL != "`analytics`.`orders`" {
		t.Fatalf("unexpected mysql qualified name %q err=%v", gotMySQL, err)
	}

	connector.qualifyErr = errors.New("qualify failed")
	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "orders"},
	}); err == nil || !strings.Contains(err.Error(), "qualify failed") {
		t.Fatalf("expected BindLiveSourceObject to propagate QualifyObject error, got %v", err)
	}

	connector.qualifyErr = nil
	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "orders"},
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}

	connector.qualifyErr = errors.New("qualify failed")
	if _, err := svc.ListSessionLiveTables(ctx, "s_1", "ws_1", "ds_live"); err == nil || !strings.Contains(err.Error(), "qualify failed") {
		t.Fatalf("expected ListSessionLiveTables to propagate QualifyObject error, got %v", err)
	}
	if _, err := svc.DescribeSessionLiveTable(ctx, LiveDescribeCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		Schema: "public", Name: "orders", SampleRows: 0,
	}); err == nil || !strings.Contains(err.Error(), "qualify failed") {
		t.Fatalf("expected DescribeSessionLiveTable to propagate QualifyObject error, got %v", err)
	}
}

func TestEnforceLiveQueryObjectBoundary(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name        string
		bindObjects []SourceObjectRef
		sql         string
		wantErr     string
	}{
		{
			name:        "rejects select without table ref pg_sleep",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT pg_sleep(10)",
			wantErr:     "at least one bound table",
		},
		{
			name:        "rejects select version",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT version()",
			wantErr:     "at least one bound table",
		},
		{
			name:        "rejects cte only query with no upstream table",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "WITH c AS (SELECT 1 AS n) SELECT * FROM c",
			wantErr:     "at least one bound table",
		},
		{
			name:        "allows unique bare table name",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT id FROM orders",
		},
		{
			name:        "rejects ambiguous bare table name when two schemas bind same name",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}, {Schema: "archive", Name: "orders"}},
			sql:         "SELECT id FROM orders",
			wantErr:     "ambiguous",
		},
		{
			name:        "allows qualified table name when two schemas bind same name",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}, {Schema: "archive", Name: "orders"}},
			sql:         "SELECT a.id FROM public.orders a, archive.orders b WHERE a.id = b.id",
		},
		{
			name:        "rejects comma join to unbound table",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT * FROM public.orders o, secret.users u",
			wantErr:     "secret.users",
		},
		{
			name:        "rejects scalar subquery to unbound table",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT (SELECT max(password) FROM secret.users) FROM public.orders",
			wantErr:     "secret.users",
		},
		{
			name:        "rejects cte wrapping unbound table",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "WITH leaked AS (SELECT * FROM secret.users) SELECT * FROM leaked JOIN public.orders ON true",
			wantErr:     "secret.users",
		},
		{
			name:        "allows recursive cte over bound table",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "WITH RECURSIVE r AS (SELECT id FROM public.orders UNION ALL SELECT o.id FROM public.orders o JOIN r ON o.id = r.id) SELECT * FROM r",
		},
		{
			name:        "rejects pg_catalog system schema",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT * FROM public.orders JOIN pg_catalog.pg_class ON true",
			wantErr:     "system schema",
		},
		{
			name:        "rejects information_schema system schema",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT * FROM information_schema.tables",
			wantErr:     "system schema",
		},
		{
			name:        "rejects mysql system schema",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT * FROM mysql.user",
			wantErr:     "system schema",
		},
		{
			name:        "rejects performance_schema system schema",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT * FROM performance_schema.threads",
			wantErr:     "system schema",
		},
		{
			name:        "rejects sys system schema",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT * FROM sys.session",
			wantErr:     "system schema",
		},
		{
			name:        "rejects quoted system schema bypass",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         `SELECT * FROM "PG_CATALOG"."pg_shadow"`,
			wantErr:     "system schema",
		},
		{
			name:        "rejects cross database 3-part reference",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT * FROM otherdb.public.orders",
			wantErr:     "outside",
		},
		{
			name:        "rejects dangerous table valued function",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT * FROM pg_read_file('/etc/passwd')",
			wantErr:     "pg_read_file",
		},
		{
			name:        "allows extract from column without false positive",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT EXTRACT(YEAR FROM created_at) FROM public.orders",
		},
		{
			name:        "allows safe analytical table function alongside bound table",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT o.id, tag FROM public.orders o JOIN unnest(o.tags) AS t(tag) ON true",
		},
		{
			name:        "rejects safe analytical table function without referencing any bound table",
			bindObjects: []SourceObjectRef{{Schema: "public", Name: "orders"}},
			sql:         "SELECT * FROM generate_series(1, 5)",
			wantErr:     "at least one bound table",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newLiveTestService(t)
			for _, obj := range tc.bindObjects {
				if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
					SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
					Object: obj,
				}); err != nil {
					t.Fatalf("bind %s.%s: %v", obj.Schema, obj.Name, err)
				}
			}
			_, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
				SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
				SQL: tc.sql, TimeoutSeconds: 5,
			})
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q for SQL %q, got nil", tc.wantErr, tc.sql)
				}
				if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErr)) {
					t.Fatalf("expected error containing %q for SQL %q, got %v", tc.wantErr, tc.sql, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for SQL %q: %v", tc.sql, err)
			}
		})
	}
}

func TestLiveSourceRejectsInactiveSourceAndRevokedAllowlist(t *testing.T) {
	ctx := context.Background()
	svc, _ := newLiveTestService(t)
	now := time.Now()

	cfg := &domain.SourceConfig{
		SourceID:             "ds_live",
		ConnectorType:        domain.SourceTypePostgresConnection,
		ConfigJSON:           `{"allowlist":[{"schema":"public","name":"v_orders","kind":"view"}]}`,
		CredentialCiphertext: []byte("{}"),
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	if err := svc.SourceConfigRepo.Create(ctx, cfg); err != nil {
		t.Fatalf("create source config: %v", err)
	}

	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID:    "ds_live",
		WorkspaceID: "ws_1",
		SessionID:   "s_1",
		Object:      SourceObjectRef{Schema: "public", Name: "other_table"},
	}); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("expected non-allowlisted object bind failure, got %v", err)
	}

	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID:    "ds_live",
		WorkspaceID: "ws_1",
		SessionID:   "s_1",
		Object:      SourceObjectRef{Schema: "public", Name: "v_orders"},
	}); err != nil {
		t.Fatalf("bind allowlisted view: %v", err)
	}

	tables, err := svc.ListSessionLiveTables(ctx, "s_1", "ws_1", "ds_live")
	if err != nil {
		t.Fatalf("list live tables: %v", err)
	}
	if len(tables) != 1 || tables[0].Kind != "view" {
		t.Fatalf("expected 1 live table fact with kind=view, got %#v", tables)
	}

	// Revoke public.v_orders from source allowlist.
	cfg.ConfigJSON = `{"allowlist":[{"schema":"public","name":"orders","kind":"table"}]}`
	cfg.UpdatedAt = time.Now()
	if err := svc.SourceConfigRepo.Update(ctx, cfg); err != nil {
		t.Fatalf("update source config: %v", err)
	}

	tables, err = svc.ListSessionLiveTables(ctx, "s_1", "ws_1", "ds_live")
	if err != nil {
		t.Fatalf("list live tables after allowlist revoke: %v", err)
	}
	if len(tables) != 0 {
		t.Fatalf("expected revoked object omitted from live tables, got %#v", tables)
	}
	if _, err := svc.DescribeSessionLiveTable(ctx, LiveDescribeCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		Schema: "public", Name: "v_orders", SampleRows: 0,
	}); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("expected describe rejection for revoked object, got %v", err)
	}
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT * FROM public.v_orders", TimeoutSeconds: 5,
	}); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("expected query rejection for revoked object, got %v", err)
	}

	// Restore allowlist and disable data source.
	cfg.ConfigJSON = `{"allowlist":[{"schema":"public","name":"v_orders","kind":"view"}]}`
	cfg.UpdatedAt = time.Now()
	if err := svc.SourceConfigRepo.Update(ctx, cfg); err != nil {
		t.Fatalf("restore source config: %v", err)
	}
	if err := svc.DataSourceRepo.UpdateStatus(ctx, "ds_live", domain.SourceStatusDisabled); err != nil {
		t.Fatalf("disable data source: %v", err)
	}

	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "v_orders"},
	}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected bind rejection on disabled source, got %v", err)
	}
	if _, err := svc.ListSessionLiveTables(ctx, "s_1", "ws_1", "ds_live"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected list rejection on disabled source, got %v", err)
	}
	if _, err := svc.DescribeSessionLiveTable(ctx, LiveDescribeCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		Schema: "public", Name: "v_orders", SampleRows: 0,
	}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected describe rejection on disabled source, got %v", err)
	}
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT * FROM public.v_orders", TimeoutSeconds: 5,
	}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected query rejection on disabled source, got %v", err)
	}
}

func TestNormalizeLiveScannedValueAndScanLiveQueryRows(t *testing.T) {
	if got := normalizeLiveScannedValue([]byte("42"), "INT4"); got != int64(42) {
		t.Fatalf("expected int64(42), got %#v (%T)", got, got)
	}
	if got := normalizeLiveScannedValue([]byte("123.45"), "DECIMAL"); got != float64(123.45) {
		t.Fatalf("expected float64(123.45), got %#v (%T)", got, got)
	}
	highPrec := "123456789012345678.90123"
	if got := normalizeLiveScannedValue([]byte(highPrec), "NUMERIC"); got != highPrec {
		t.Fatalf("expected high precision decimal preserved as string %q, got %#v (%T)", highPrec, got, got)
	}
	if got := normalizeLiveScannedValue([]byte("NaN"), "NUMERIC"); got != "NaN" {
		t.Fatalf("expected NaN preserved as string, got %#v (%T)", got, got)
	}
	if got := normalizeLiveScannedValue([]byte{0xff, 0x00, 0xab}, "VARCHAR"); got != "0xff00ab" {
		t.Fatalf("expected invalid UTF-8 bytes encoded as hex, got %#v", got)
	}
	if got := normalizeLiveScannedValue([]byte("abc"), "BYTEA"); got != "0x616263" {
		t.Fatalf("expected BYTEA encoded as hex, got %#v", got)
	}
	if got := normalizeLiveScannedValue([]byte("hello"), "VARCHAR"); got != "hello" {
		t.Fatalf("expected UTF-8 string preserved, got %#v", got)
	}

	store, err := metadata.Open(t.TempDir() + "/scan_test.db")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.DB.Close()

	rows, err := store.DB.QueryContext(context.Background(), `SELECT 42 AS id, CAST('hello' AS TEXT) AS note, x'ff00ab' AS raw_bytes`)
	if err != nil {
		t.Fatalf("query sqlite: %v", err)
	}
	defer rows.Close()

	scanned, err := scanLiveQueryRows(context.Background(), rows, "sqlite", 10)
	if err != nil {
		t.Fatalf("scan live query rows: %v", err)
	}
	if len(scanned.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(scanned.Rows))
	}
	if scanned.Rows[0]["id"] != int64(42) {
		t.Fatalf("expected id=int64(42), got %#v (%T)", scanned.Rows[0]["id"], scanned.Rows[0]["id"])
	}
	if scanned.Rows[0]["note"] != "hello" {
		t.Fatalf("expected note=hello, got %#v", scanned.Rows[0]["note"])
	}
	if scanned.Rows[0]["raw_bytes"] != "0xff00ab" {
		t.Fatalf("expected raw_bytes=0xff00ab, got %#v", scanned.Rows[0]["raw_bytes"])
	}
}

func TestLiveSourceLargeTableGuardrailAndKeyMetadata(t *testing.T) {
	ctx := context.Background()
	svc, connector := newLiveTestService(t)
	connector.metadata = &LiveObjectMetadata{
		Columns: []LiveColumn{
			{Name: "id", DeclaredType: "bigint"},
			{Name: "dt", DeclaredType: "date"},
			{Name: "amount", DeclaredType: "numeric"},
		},
		RowCountEstimate: 2500000,
		PrimaryKeys:      []string{"id"},
		IndexedColumns:   []string{"id", "dt"},
		PartitionKeys:    []string{"dt"},
	}

	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "events"},
	}); err != nil {
		t.Fatalf("bind large table: %v", err)
	}

	desc, err := svc.DescribeSessionLiveTable(ctx, LiveDescribeCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		Schema: "public", Name: "events", SampleRows: 0,
	})
	if err != nil {
		t.Fatalf("describe large table: %v", err)
	}
	if len(desc.PartitionKeys) != 1 || desc.PartitionKeys[0] != "dt" || len(desc.PrimaryKeys) != 1 || desc.PrimaryKeys[0] != "id" {
		t.Fatalf("expected partition/primary keys preserved, got pk=%v pt=%v idx=%v", desc.PrimaryKeys, desc.PartitionKeys, desc.IndexedColumns)
	}

	// Unfiltered COUNT(*) on >= 1M rows must be blocked with key hints.
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT COUNT(*) FROM public.events", TimeoutSeconds: 5,
	}); err == nil || !strings.Contains(err.Error(), "WHERE") || !strings.Contains(err.Error(), "dt") {
		t.Fatalf("expected large-table unfiltered aggregation error mentioning WHERE and partition key dt, got %v", err)
	}

	// Unfiltered GROUP BY even with LIMIT must be blocked.
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT dt, COUNT(*) FROM public.events GROUP BY dt LIMIT 10", TimeoutSeconds: 5,
	}); err == nil || !strings.Contains(err.Error(), "WHERE") {
		t.Fatalf("expected large-table unfiltered GROUP BY error, got %v", err)
	}

	// Unfiltered SELECT * without LIMIT must be blocked.
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT id, dt FROM public.events", TimeoutSeconds: 5,
	}); err == nil || !strings.Contains(err.Error(), "LIMIT") {
		t.Fatalf("expected large-table unfiltered SELECT without LIMIT to be blocked, got %v", err)
	}

	// Filtered aggregation with WHERE succeeds.
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT COUNT(*) FROM public.events WHERE dt >= '2026-01-01'", TimeoutSeconds: 5,
	}); err != nil {
		t.Fatalf("expected filtered aggregation to pass, got %v", err)
	}

	// Simple unfiltered preview with explicit LIMIT succeeds.
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT id, dt FROM public.events LIMIT 20", TimeoutSeconds: 5,
	}); err != nil {
		t.Fatalf("expected bounded sample select to pass, got %v", err)
	}
}

func TestLiveSourceSupportsThreePartCatalogReferencesAndRejectsUnboundCatalogs(t *testing.T) {
	ctx := context.Background()
	svc, _ := newLiveTestService(t)
	now := time.Now()

	cfg := &domain.SourceConfig{
		SourceID:             "ds_live",
		ConnectorType:        domain.SourceTypePostgresConnection,
		ConfigJSON:           `{"database_name":"analytics","allowlist":[{"schema":"hive.sales","name":"orders","kind":"table"},{"schema":"public","name":"customers","kind":"table"}]}`,
		CredentialCiphertext: []byte("{}"),
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	if err := svc.SourceConfigRepo.Create(ctx, cfg); err != nil {
		t.Fatalf("create source config: %v", err)
	}

	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "hive.sales", Name: "orders"},
	}); err != nil {
		t.Fatalf("bind 3-part catalog object: %v", err)
	}
	if _, err := svc.BindLiveSourceObject(ctx, LiveBindRequest{
		SourceID: "ds_live", WorkspaceID: "ws_1", SessionID: "s_1",
		Object: SourceObjectRef{Schema: "public", Name: "customers"},
	}); err != nil {
		t.Fatalf("bind 2-part public.customers: %v", err)
	}

	// 1. Exact 3-part catalog.schema.table matches bound Schema="hive.sales", Name="orders".
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT * FROM hive.sales.orders LIMIT 10", TimeoutSeconds: 5,
	}); err != nil {
		t.Fatalf("expected bound 3-part catalog query to succeed, got %v", err)
	}

	// 2. Database-prefixed 3-part reference matching configured database_name succeeds.
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT * FROM analytics.public.customers LIMIT 10", TimeoutSeconds: 5,
	}); err != nil {
		t.Fatalf("expected database_name-qualified 3-part query to succeed, got %v", err)
	}

	// 3. Unbound 3-part database reference is still rejected.
	if _, err := svc.ExecuteSessionLiveQuery(ctx, LiveQueryCall{
		SourceID: "ds_live", SessionID: "s_1", WorkspaceID: "ws_1",
		SQL: "SELECT * FROM otherdb.public.customers LIMIT 10", TimeoutSeconds: 5,
	}); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("expected otherdb.public.customers rejection, got %v", err)
	}

	// 4. Dialect qualifiers split catalog.schema cleanly.
	pgQuoted, err := (&PostgresConnector{Sources: svc}).QualifyObject("hive.sales", "orders")
	if err != nil || pgQuoted != `"hive"."sales"."orders"` {
		t.Fatalf("unexpected postgres 3-part qualification: %q err=%v", pgQuoted, err)
	}
	myQuoted, err := (&MySQLConnector{Sources: svc}).QualifyObject("hive.sales", "orders")
	if err != nil || myQuoted != "`hive`.`sales`.`orders`" {
		t.Fatalf("unexpected mysql 3-part qualification: %q err=%v", myQuoted, err)
	}
}
