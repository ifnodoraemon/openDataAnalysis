package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/ifnodoraemon/openDataAnalysis/auth"
	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/service"
	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

type clickHouseTestRewriteTransport struct {
	targetURL *url.URL
	inner     http.RoundTripper
}

func (t *clickHouseTestRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	rewritten := *req.URL
	rewritten.Scheme = t.targetURL.Scheme
	rewritten.Host = t.targetURL.Host
	clone.URL = &rewritten
	return t.inner.RoundTrip(clone)
}

func TestClickHouseLiveDatasourceEndToEndPipeline(t *testing.T) {
	chServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("readonly") != "1" || r.URL.Query().Get("default_format") != "JSONCompact" {
			http.Error(w, "missing readonly=1 or default_format=JSONCompact", http.StatusBadRequest)
			return
		}
		if r.Header.Get("X-ClickHouse-User") != "ch_reader" || r.Header.Get("X-ClickHouse-Key") != "ch_secret" {
			http.Error(w, "authentication failed", http.StatusForbidden)
			return
		}
		bodyBytes, _ := io.ReadAll(r.Body)
		query := strings.TrimSpace(string(bodyBytes))
		w.Header().Set("Content-Type", "application/json")

		respond := func(meta []map[string]string, data [][]interface{}) {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"meta": meta,
				"data": data,
				"rows": len(data),
			})
		}

		switch {
		case query == "SELECT 1":
			respond([]map[string]string{{"name": "1", "type": "UInt8"}}, [][]interface{}{{1}})
		case strings.Contains(query, "FROM system.tables") && strings.Contains(query, "multiIf"):
			respond(
				[]map[string]string{
					{"name": "database", "type": "String"},
					{"name": "name", "type": "String"},
					{"name": "kind", "type": "String"},
				},
				[][]interface{}{
					{"analytics", "orders", "table"},
					{"analytics", "big_events", "table"},
				},
			)
		case strings.Contains(query, "SELECT count() FROM system.tables"):
			if strings.Contains(query, "'orders'") || strings.Contains(query, "'big_events'") {
				respond([]map[string]string{{"name": "count()", "type": "UInt64"}}, [][]interface{}{{"1"}})
				return
			}
			respond([]map[string]string{{"name": "count()", "type": "UInt64"}}, [][]interface{}{{"0"}})
		case strings.Contains(query, "FROM system.columns") && strings.Contains(query, "'orders'"):
			respond(
				[]map[string]string{
					{"name": "name", "type": "String"},
					{"name": "type", "type": "String"},
					{"name": "is_in_primary_key", "type": "UInt8"},
					{"name": "is_in_sorting_key", "type": "UInt8"},
					{"name": "is_in_partition_key", "type": "UInt8"},
				},
				[][]interface{}{
					{"order_id", "Int64", 1, 1, 0},
					{"dt", "Date", 0, 0, 1},
					{"region", "LowCardinality(String)", 0, 1, 0},
					{"amount", "Nullable(Decimal(18, 2))", 0, 0, 0},
				},
			)
		case strings.Contains(query, "FROM system.columns") && strings.Contains(query, "'big_events'"):
			respond(
				[]map[string]string{
					{"name": "name", "type": "String"},
					{"name": "type", "type": "String"},
					{"name": "is_in_primary_key", "type": "UInt8"},
					{"name": "is_in_sorting_key", "type": "UInt8"},
					{"name": "is_in_partition_key", "type": "UInt8"},
				},
				[][]interface{}{
					{"event_id", "UInt64", 1, 1, 0},
					{"dt", "Date", 0, 0, 1},
					{"user_id", "UInt64", 0, 1, 0},
				},
			)
		case strings.Contains(query, "coalesce(total_rows, 0)"):
			if strings.Contains(query, "'big_events'") {
				respond([]map[string]string{{"name": "total_rows", "type": "UInt64"}}, [][]interface{}{{"2500000"}})
				return
			}
			respond([]map[string]string{{"name": "total_rows", "type": "UInt64"}}, [][]interface{}{{"3"}})
		case strings.Contains(query, "GROUP BY region"):
			respond(
				[]map[string]string{
					{"name": "region", "type": "LowCardinality(String)"},
					{"name": "revenue", "type": "Decimal(18, 2)"},
				},
				[][]interface{}{
					{"CN", "300.50"},
					{"US", "199.50"},
				},
			)
		case strings.Contains(query, "analytics.orders"):
			respond(
				[]map[string]string{
					{"name": "order_id", "type": "Int64"},
					{"name": "region", "type": "LowCardinality(String)"},
					{"name": "amount", "type": "Nullable(Decimal(18, 2))"},
				},
				[][]interface{}{
					{1, "CN", "120.50"},
					{2, "CN", "180.00"},
					{3, "US", "199.50"},
				},
			)
		default:
			http.Error(w, "unexpected query: "+query, http.StatusBadRequest)
		}
	}))
	defer chServer.Close()

	wireUploadTestGlobals(t)
	prevCfg := config.Cfg
	t.Cleanup(func() { config.Cfg = prevCfg })
	config.Cfg = &config.Config{
		AuthSecret: "12345678901234567890123456789012",
	}

	targetURL, err := url.Parse(chServer.URL)
	if err != nil {
		t.Fatalf("parse mock clickhouse url: %v", err)
	}
	sourceService.SetClickHouseHTTPTransport(&clickHouseTestRewriteTransport{
		targetURL: targetURL,
		inner:     chServer.Client().Transport,
	})
	sourceService.SetCredentialSecret(config.Cfg.AuthSecret)
	sourceConnectors.Register(service.NewPostgresConnector(sourceService))
	sourceConnectors.Register(service.NewMySQLConnector(sourceService))
	sourceConnectors.Register(service.NewClickHouseConnector(sourceService))
	sourceService.SetLiveConnectorResolver(func(sourceType domain.SourceType) (service.LiveQueryConnector, error) {
		connector, getErr := sourceConnectors.Get(sourceType)
		if getErr != nil {
			return nil, getErr
		}
		live, ok := connector.(service.LiveQueryConnector)
		if !ok {
			return nil, nil
		}
		return live, nil
	})

	router := chi.NewRouter()
	router.Get("/api/data-source-types", ListDataSourceTypesHandler)
	router.Post("/api/data-sources/discover", DiscoverDataSourceObjectsHandler)
	router.Post("/api/data-sources", CreateDataSourceHandler)
	router.Post("/api/data-sources/{sourceID}/test", TestDataSourceHandler)
	router.Get("/api/data-sources/{sourceID}/catalog", CatalogDataSourceHandler)
	router.Post("/api/data-sources/{sourceID}/import", ImportDataSourceHandler)
	router.Get("/api/sessions/{sessionID}/sources", SessionSourcesHandler)
	router.Get("/api/semantic-profiles/{profileID}", SemanticProfileDetailHandler)

	doJSON := func(method, path string, body interface{}) *httptest.ResponseRecorder {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("marshal %s body: %v", path, mErr)
			}
			reader = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{
			UserID: "u_1", WorkspaceID: "w_1",
		}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Source type spec includes clickhouse_connection.
	typesRec := doJSON(http.MethodGet, "/api/data-source-types", nil)
	if typesRec.Code != http.StatusOK || !strings.Contains(typesRec.Body.String(), "clickhouse_connection") {
		t.Fatalf("GET /api/data-source-types = %d %s", typesRec.Code, typesRec.Body.String())
	}

	// 2. Discover objects without requiring prefilled allowlist.
	discRec := doJSON(http.MethodPost, "/api/data-sources/discover", map[string]interface{}{
		"source_type": "clickhouse_connection",
		"config": map[string]interface{}{
			"host":          "clickhouse.example.test",
			"port":          8123,
			"database_name": "analytics",
			"tls_mode":      "disabled",
			"username":      "ch_reader",
			"allowlist":     []interface{}{},
		},
		"credential": map[string]interface{}{"password": "ch_secret"},
	})
	if discRec.Code != http.StatusOK {
		t.Fatalf("POST /api/data-sources/discover = %d %s", discRec.Code, discRec.Body.String())
	}
	var discPayload struct {
		Objects []service.AllowlistEntry `json:"objects"`
	}
	if err := json.Unmarshal(discRec.Body.Bytes(), &discPayload); err != nil {
		t.Fatalf("decode discover: %v", err)
	}
	if len(discPayload.Objects) != 2 {
		t.Fatalf("expected 2 discovered objects, got %#v", discPayload.Objects)
	}

	// 3. Create ClickHouse data source with discovered allowlist.
	createRec := doJSON(http.MethodPost, "/api/data-sources", map[string]interface{}{
		"name":        "Prod ClickHouse",
		"source_type": "clickhouse_connection",
		"config": map[string]interface{}{
			"host":          "clickhouse.example.test",
			"port":          8123,
			"database_name": "analytics",
			"tls_mode":      "disabled",
			"username":      "ch_reader",
			"allowlist":     discPayload.Objects,
		},
		"credential": map[string]interface{}{"password": "ch_secret"},
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/data-sources = %d %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode created source: %v body=%s", err, createRec.Body.String())
	}

	// 4. Test connection reports success and both allowlist objects exist.
	testRec := doJSON(http.MethodPost, "/api/data-sources/"+created.ID+"/test", nil)
	if testRec.Code != http.StatusOK {
		t.Fatalf("POST /test = %d %s", testRec.Code, testRec.Body.String())
	}
	var testPayload service.SourceTestResult
	if err := json.Unmarshal(testRec.Body.Bytes(), &testPayload); err != nil {
		t.Fatalf("decode test result: %v", err)
	}
	if !testPayload.Success || len(testPayload.Objects) != 2 || !testPayload.Objects[0].Exists || !testPayload.Objects[1].Exists {
		t.Fatalf("unexpected test result: %#v", testPayload)
	}

	// 5. Catalog exposes {"objects": [...]}.
	catRec := doJSON(http.MethodGet, "/api/data-sources/"+created.ID+"/catalog", nil)
	if catRec.Code != http.StatusOK || !strings.Contains(catRec.Body.String(), `"objects"`) {
		t.Fatalf("GET /catalog = %d %s", catRec.Code, catRec.Body.String())
	}

	// 6. Bind both tables to session s_1.
	for _, objName := range []string{"orders", "big_events"} {
		bindRec := doJSON(http.MethodPost, "/api/data-sources/"+created.ID+"/import", map[string]interface{}{
			"session_id":  "s_1",
			"schema_name": "analytics",
			"object_name": objName,
		})
		if bindRec.Code != http.StatusOK {
			t.Fatalf("POST /import (%s) = %d %s", objName, bindRec.Code, bindRec.Body.String())
		}
	}

	// 7. Session sources and profile details carry ClickHouse key metadata & row estimate.
	sessSourcesRec := doJSON(http.MethodGet, "/api/sessions/s_1/sources", nil)
	if sessSourcesRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/s_1/sources = %d %s", sessSourcesRec.Code, sessSourcesRec.Body.String())
	}
	var sessSourcesPayload struct {
		Sources []service.SessionSourceSummary `json:"sources"`
	}
	if err := json.Unmarshal(sessSourcesRec.Body.Bytes(), &sessSourcesPayload); err != nil {
		t.Fatalf("decode session sources: %v", err)
	}
	var bigProfileID string
	for _, src := range sessSourcesPayload.Sources {
		if src.UpstreamObject == "big_events" {
			bigProfileID = src.ProfileID
		}
	}
	if bigProfileID == "" {
		t.Fatalf("expected big_events live binding with profile_id, got %#v", sessSourcesPayload.Sources)
	}
	profRec := doJSON(http.MethodGet, "/api/semantic-profiles/"+bigProfileID, nil)
	if profRec.Code != http.StatusOK {
		t.Fatalf("GET /semantic-profiles/%s = %d %s", bigProfileID, profRec.Code, profRec.Body.String())
	}
	var profPayload struct {
		ProfileJSON struct {
			Schema struct {
				RowCount      int      `json:"rowCount"`
				PrimaryKeys   []string `json:"primaryKeys"`
				PartitionKeys []string `json:"partitionKeys"`
				IndexedCols   []string `json:"indexedColumns"`
			} `json:"schema"`
		} `json:"profile_json"`
	}
	if err := json.Unmarshal(profRec.Body.Bytes(), &profPayload); err != nil {
		t.Fatalf("decode profile: %v", err)
	}
	if profPayload.ProfileJSON.Schema.RowCount != 2500000 ||
		len(profPayload.ProfileJSON.Schema.PartitionKeys) != 1 || profPayload.ProfileJSON.Schema.PartitionKeys[0] != "dt" ||
		len(profPayload.ProfileJSON.Schema.PrimaryKeys) != 1 || profPayload.ProfileJSON.Schema.PrimaryKeys[0] != "event_id" {
		t.Fatalf("unexpected ClickHouse profile schema: %#v", profPayload.ProfileJSON.Schema)
	}

	// 8. Large-table guardrail blocks unfiltered aggregation on big_events while filtered orders query returns normalized numbers.
	ctx := context.Background()
	if _, err := sourceService.ExecuteSessionLiveQuery(ctx, service.LiveQueryCall{
		SourceID: created.ID, SessionID: "s_1", WorkspaceID: "w_1",
		SQL: "SELECT count() FROM analytics.big_events", TimeoutSeconds: 10,
	}); err == nil || !strings.Contains(err.Error(), "WHERE") || !strings.Contains(err.Error(), "dt") {
		t.Fatalf("expected large-table unfiltered aggregation rejection mentioning dt, got %v", err)
	}

	aggRows, err := sourceService.ExecuteSessionLiveQuery(ctx, service.LiveQueryCall{
		SourceID: created.ID, SessionID: "s_1", WorkspaceID: "w_1",
		SQL: "SELECT region, sum(amount) AS revenue FROM analytics.orders WHERE dt >= '2026-01-01' GROUP BY region", TimeoutSeconds: 10,
	})
	if err != nil {
		t.Fatalf("ExecuteSessionLiveQuery orders failed: %v", err)
	}
	if aggRows.Dialect != "clickhouse" || len(aggRows.Rows) != 2 || aggRows.Rows[0]["revenue"] != float64(300.50) {
		t.Fatalf("unexpected ClickHouse live query result: %#v", aggRows)
	}

	// 9. data_import_artifact materializes ClickHouse query into typed session SQLite table.
	sess, _, err := sessionManager.GetOrCreate(ctx, "s_1", "w_1", "u_1")
	if err != nil {
		t.Fatalf("GetOrCreate session s_1: %v", err)
	}
	tool := &tools.ImportArtifactTool{
		SourceService: sourceService,
		FileService:   fileService,
		Ingester:      sess.Ingester,
		LiveQuery: func(qCtx context.Context, req tools.LiveQueryRequest) (*tools.LiveQueryResult, error) {
			rows, qErr := sourceService.ExecuteSessionLiveQuery(qCtx, service.LiveQueryCall{
				SourceID:       req.SourceID,
				SessionID:      "s_1",
				WorkspaceID:    "w_1",
				SQL:            req.SQL,
				TimeoutSeconds: req.TimeoutSeconds,
				MaxRows:        req.MaxRows,
			})
			if qErr != nil {
				return nil, qErr
			}
			return &tools.LiveQueryResult{
				SourceID: req.SourceID,
				Dialect:  rows.Dialect,
				Columns:  rows.Columns,
				Rows:     rows.Rows,
				RowCount: len(rows.Rows),
			}, nil
		},
	}
	tool.SetExecutionContext(tools.WithExecutionMetadata(ctx, tools.ExecutionMetadata{
		UserID: "u_1", WorkspaceID: "w_1", SessionID: "s_1", RunID: "run_ch_1",
	}))
	resRaw, err := tool.Execute(json.RawMessage(`{"source_id":"` + created.ID + `","sql":"SELECT order_id, region, amount FROM analytics.orders WHERE dt >= '2026-01-01'","name":"ch_orders_mat"}`))
	if err != nil {
		t.Fatalf("ImportArtifactTool Execute: %v", err)
	}
	var matPayload map[string]interface{}
	if err := json.Unmarshal([]byte(resRaw), &matPayload); err != nil {
		t.Fatalf("decode materialization payload: %v raw=%s", err, resRaw)
	}
	if matPayload["ok"] != true || matPayload["row_count"] != float64(3) || matPayload["dialect"] != "clickhouse" {
		t.Fatalf("unexpected materialization payload: %#v", matPayload)
	}
	tableName, _ := matPayload["analysis_table_name"].(string)

	colTypes := map[string]string{}
	pRows, err := sess.Ingester.GetDB().Query(`PRAGMA table_info("` + tableName + `")`)
	if err != nil {
		t.Fatalf("PRAGMA table_info: %v", err)
	}
	defer pRows.Close()
	for pRows.Next() {
		var cid, notNull, pk int
		var name, dtype string
		var dflt interface{}
		if err := pRows.Scan(&cid, &name, &dtype, &notNull, &dflt, &pk); err != nil {
			t.Fatalf("scan pragma: %v", err)
		}
		colTypes[name] = dtype
	}
	if colTypes["order_id"] != "INTEGER" || colTypes["region"] != "TEXT" || colTypes["amount"] != "REAL" {
		t.Fatalf("expected typed SQLite columns (INTEGER, TEXT, REAL), got %#v", colTypes)
	}

	var cnTotal float64
	if err := sess.Ingester.GetDB().QueryRow(`SELECT SUM(amount) FROM "` + tableName + `" WHERE region = 'CN'`).Scan(&cnTotal); err != nil {
		t.Fatalf("query materialized sqlite table: %v", err)
	}
	if cnTotal != 300.50 {
		t.Fatalf("expected CN total 300.50, got %v", cnTotal)
	}
}

func TestRealPostgresContainerWarehouseEndToEnd(t *testing.T) {
	pgHost := strings.TrimSpace(os.Getenv("ODA_REAL_PG_HOST"))
	if pgHost == "" {
		t.Skip("ODA_REAL_PG_HOST not set")
	}

	wireUploadTestGlobals(t)
	prevCfg := config.Cfg
	t.Cleanup(func() { config.Cfg = prevCfg })

	_, net172, err := net.ParseCIDR("172.16.0.0/12")
	if err != nil {
		t.Fatalf("parse cidr: %v", err)
	}
	config.Cfg = &config.Config{
		AuthSecret:         "12345678901234567890123456789012",
		SourceAllowedCIDRs: []*net.IPNet{net172},
	}

	sourceService.SetCredentialSecret(config.Cfg.AuthSecret)
	sourceConnectors.Register(service.NewPostgresConnector(sourceService))
	sourceConnectors.Register(service.NewMySQLConnector(sourceService))
	sourceConnectors.Register(service.NewClickHouseConnector(sourceService))
	sourceService.SetLiveConnectorResolver(func(sourceType domain.SourceType) (service.LiveQueryConnector, error) {
		connector, getErr := sourceConnectors.Get(sourceType)
		if getErr != nil {
			return nil, getErr
		}
		live, ok := connector.(service.LiveQueryConnector)
		if !ok {
			return nil, nil
		}
		return live, nil
	})

	router := chi.NewRouter()
	router.Post("/api/data-sources/discover", DiscoverDataSourceObjectsHandler)
	router.Post("/api/data-sources", CreateDataSourceHandler)
	router.Post("/api/data-sources/{sourceID}/test", TestDataSourceHandler)
	router.Get("/api/data-sources/{sourceID}/catalog", CatalogDataSourceHandler)
	router.Post("/api/data-sources/{sourceID}/import", ImportDataSourceHandler)
	router.Get("/api/sessions/{sessionID}/sources", SessionSourcesHandler)
	router.Get("/api/semantic-profiles/{profileID}", SemanticProfileDetailHandler)

	doJSON := func(method, path string, body interface{}) *httptest.ResponseRecorder {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("marshal %s body: %v", path, mErr)
			}
			reader = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{
			UserID: "u_1", WorkspaceID: "w_1",
		}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Discover tables, partitioned parent tables, views, and materialized views from real Postgres 17.
	discRec := doJSON(http.MethodPost, "/api/data-sources/discover", map[string]interface{}{
		"source_type": "postgres_connection",
		"config": map[string]interface{}{
			"host":          pgHost,
			"port":          5432,
			"database_name": "ecommerce_dw",
			"ssl_mode":      "disable",
			"username":      "dw_analyst",
			"allowlist":     []interface{}{},
		},
		"credential": map[string]interface{}{"password": "dw_pass_2026"},
	})
	if discRec.Code != http.StatusOK {
		t.Fatalf("POST /discover = %d %s", discRec.Code, discRec.Body.String())
	}
	var discPayload struct {
		Objects []service.AllowlistEntry `json:"objects"`
	}
	if err := json.Unmarshal(discRec.Body.Bytes(), &discPayload); err != nil {
		t.Fatalf("decode discover: %v", err)
	}
	discoveredKinds := map[string]string{}
	for _, obj := range discPayload.Objects {
		discoveredKinds[obj.Schema+"."+obj.Name] = obj.Kind
	}
	expectedAllowlist := []service.AllowlistEntry{
		{Schema: "analytics", Name: "customers", Kind: "table"},
		{Schema: "analytics", Name: "orders", Kind: "table"},
		{Schema: "analytics", Name: "huge_event_log", Kind: "table"},
		{Schema: "analytics", Name: "mv_monthly_channel_kpi", Kind: "view"},
		{Schema: "analytics", Name: "v_high_value_orders", Kind: "view"},
	}
	for _, want := range expectedAllowlist {
		if gotKind := discoveredKinds[want.Schema+"."+want.Name]; gotKind != want.Kind {
			t.Fatalf("discovered[%s.%s] = %q, want %q (all=%v)", want.Schema, want.Name, gotKind, want.Kind, discoveredKinds)
		}
	}

	// 2. Create real Postgres data source with the 5 discovered allowlist entries.
	createRec := doJSON(http.MethodPost, "/api/data-sources", map[string]interface{}{
		"name":        "Real PG Warehouse",
		"source_type": "postgres_connection",
		"config": map[string]interface{}{
			"host":          pgHost,
			"port":          5432,
			"database_name": "ecommerce_dw",
			"ssl_mode":      "disable",
			"username":      "dw_analyst",
			"allowlist":     expectedAllowlist,
		},
		"credential": map[string]interface{}{"password": "dw_pass_2026"},
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /data-sources = %d %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode create response: %v body=%s", err, createRec.Body.String())
	}
	t.Cleanup(func() { sourceService.EvictLivePool(created.ID) })

	// 3. Test real connection & object existence (including relkind 'p' and 'm').
	testRec := doJSON(http.MethodPost, "/api/data-sources/"+created.ID+"/test", nil)
	if testRec.Code != http.StatusOK {
		t.Fatalf("POST /test = %d %s", testRec.Code, testRec.Body.String())
	}
	var testRes service.SourceTestResult
	if err := json.Unmarshal(testRec.Body.Bytes(), &testRes); err != nil {
		t.Fatalf("decode test result: %v", err)
	}
	if !testRes.Success || len(testRes.Objects) != 5 {
		t.Fatalf("expected successful test with 5 objects, got %#v", testRes)
	}
	for _, obj := range testRes.Objects {
		if !obj.Exists {
			t.Fatalf("expected allowlist object %s.%s (%s) to exist in real PG", obj.Schema, obj.Name, obj.Kind)
		}
	}

	// 4. Bind all 5 objects and inspect real PG metadata (recursive partitions, keys, materialized views).
	profileIDs := map[string]string{}
	for _, entry := range expectedAllowlist {
		bindRec := doJSON(http.MethodPost, "/api/data-sources/"+created.ID+"/import", map[string]interface{}{
			"session_id":  "s_1",
			"schema_name": entry.Schema,
			"object_name": entry.Name,
		})
		if bindRec.Code != http.StatusOK {
			t.Fatalf("POST /import %s.%s = %d %s", entry.Schema, entry.Name, bindRec.Code, bindRec.Body.String())
		}
		var bindPayload struct {
			SemanticProfileID string `json:"semantic_profile_id"`
		}
		if err := json.Unmarshal(bindRec.Body.Bytes(), &bindPayload); err != nil {
			t.Fatalf("decode bind payload: %v", err)
		}
		profileIDs[entry.Name] = bindPayload.SemanticProfileID
	}

	readProfile := func(objName string) (rowCount int, colCount int, pks, ptks, idxs []string) {
		t.Helper()
		rec := doJSON(http.MethodGet, "/api/semantic-profiles/"+profileIDs[objName], nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET profile %s = %d %s", objName, rec.Code, rec.Body.String())
		}
		var payload struct {
			ProfileJSON struct {
				Schema struct {
					RowCount      int               `json:"rowCount"`
					Columns       []json.RawMessage `json:"columns"`
					PrimaryKeys   []string          `json:"primaryKeys"`
					PartitionKeys []string          `json:"partitionKeys"`
					IndexedCols   []string          `json:"indexedColumns"`
				} `json:"schema"`
			} `json:"profile_json"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode profile %s: %v", objName, err)
		}
		s := payload.ProfileJSON.Schema
		return s.RowCount, len(s.Columns), s.PrimaryKeys, s.PartitionKeys, s.IndexedCols
	}

	ordersRows, ordersCols, ordersPK, ordersPT, ordersIdx := readProfile("orders")
	if ordersRows != 20000 || ordersCols != 12 {
		t.Fatalf("analytics.orders rowCount=%d cols=%d, want 20000 rows / 12 cols", ordersRows, ordersCols)
	}
	if len(ordersPK) != 2 || len(ordersPT) != 1 || ordersPT[0] != "order_date" {
		t.Fatalf("unexpected analytics.orders keys: pk=%v pt=%v idx=%v", ordersPK, ordersPT, ordersIdx)
	}
	if !strings.Contains(strings.Join(ordersIdx, ","), "region") || !strings.Contains(strings.Join(ordersIdx, ","), "channel") {
		t.Fatalf("expected region/channel indexed on analytics.orders, got %v", ordersIdx)
	}

	mvRows, mvCols, _, _, _ := readProfile("mv_monthly_channel_kpi")
	if mvRows != 64 || mvCols != 7 {
		t.Fatalf("analytics.mv_monthly_channel_kpi rowCount=%d cols=%d, want 64 rows / 7 cols", mvRows, mvCols)
	}

	hugeRows, hugeCols, _, hugePT, _ := readProfile("huge_event_log")
	if hugeRows != 2500000 || hugeCols != 5 || len(hugePT) != 1 || hugePT[0] != "dt" {
		t.Fatalf("unexpected analytics.huge_event_log facts: rows=%d cols=%d pt=%v", hugeRows, hugeCols, hugePT)
	}

	// 5. Real PG live SQL queries: TVF unnest + join + NUMERIC normalization + MV + 3-part catalog + huge table guardrail.
	ctx := context.Background()
	unnestRes, err := sourceService.ExecuteSessionLiveQuery(ctx, service.LiveQueryCall{
		SourceID: created.ID, SessionID: "s_1", WorkspaceID: "w_1", TimeoutSeconds: 15,
		SQL: `SELECT tag, c.segment, COUNT(*) AS order_cnt, ROUND(SUM(o.net_revenue), 2) AS total_rev
		      FROM analytics.orders o
		      CROSS JOIN LATERAL unnest(o.tags) AS t(tag)
		      JOIN analytics.customers c ON c.customer_id = o.customer_id
		      WHERE o.order_date >= '2026-01-01'
		      GROUP BY tag, c.segment
		      ORDER BY total_rev DESC
		      LIMIT 10`,
	})
	if err != nil {
		t.Fatalf("ExecuteSessionLiveQuery unnest+join failed: %v", err)
	}
	if len(unnestRes.Rows) == 0 {
		t.Fatal("expected non-empty unnest aggregation rows from real PG")
	}
	if _, ok := unnestRes.Rows[0]["order_cnt"].(int64); !ok {
		t.Fatalf("expected order_cnt as int64, got %T (%#v)", unnestRes.Rows[0]["order_cnt"], unnestRes.Rows[0]["order_cnt"])
	}
	if _, ok := unnestRes.Rows[0]["total_rev"].(float64); !ok {
		t.Fatalf("expected total_rev NUMERIC normalized to float64, got %T (%#v)", unnestRes.Rows[0]["total_rev"], unnestRes.Rows[0]["total_rev"])
	}
	t.Logf("Real PG unnest+join top row: %#v", unnestRes.Rows[0])

	mvRes, err := sourceService.ExecuteSessionLiveQuery(ctx, service.LiveQueryCall{
		SourceID: created.ID, SessionID: "s_1", WorkspaceID: "w_1", TimeoutSeconds: 15,
		SQL: "SELECT order_month, region, channel, order_count, total_revenue, margin_pct FROM analytics.mv_monthly_channel_kpi ORDER BY total_revenue DESC LIMIT 5",
	})
	if err != nil || len(mvRes.Rows) != 5 {
		t.Fatalf("ExecuteSessionLiveQuery materialized view err=%v len=%d", err, len(mvRes.Rows))
	}
	t.Logf("Real PG MV top row: %#v", mvRes.Rows[0])

	catRes, err := sourceService.ExecuteSessionLiveQuery(ctx, service.LiveQueryCall{
		SourceID: created.ID, SessionID: "s_1", WorkspaceID: "w_1", TimeoutSeconds: 10,
		SQL: "SELECT COUNT(*) AS cnt FROM ecommerce_dw.analytics.customers",
	})
	if err != nil || catRes.Rows[0]["cnt"] != int64(2000) {
		t.Fatalf("3-part ecommerce_dw.analytics.customers query err=%v rows=%#v", err, catRes)
	}

	if _, err := sourceService.ExecuteSessionLiveQuery(ctx, service.LiveQueryCall{
		SourceID: created.ID, SessionID: "s_1", WorkspaceID: "w_1", TimeoutSeconds: 10,
		SQL: "SELECT COUNT(*) FROM other_db.analytics.customers",
	}); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("expected other_db.analytics.customers boundary rejection, got %v", err)
	}

	if _, err := sourceService.ExecuteSessionLiveQuery(ctx, service.LiveQueryCall{
		SourceID: created.ID, SessionID: "s_1", WorkspaceID: "w_1", TimeoutSeconds: 10,
		SQL: "SELECT COUNT(*) FROM analytics.huge_event_log",
	}); err == nil || !strings.Contains(err.Error(), "WHERE") || !strings.Contains(err.Error(), "dt") {
		t.Fatalf("expected huge_event_log unfiltered scan guardrail with dt hint, got %v", err)
	}

	hugeFiltered, err := sourceService.ExecuteSessionLiveQuery(ctx, service.LiveQueryCall{
		SourceID: created.ID, SessionID: "s_1", WorkspaceID: "w_1", TimeoutSeconds: 10,
		SQL: "SELECT COUNT(*) AS cnt FROM analytics.huge_event_log WHERE dt >= '2026-04-01'",
	})
	if err != nil || hugeFiltered.Rows[0]["cnt"] != int64(1000) {
		t.Fatalf("expected filtered huge_event_log count=1000, err=%v res=%#v", err, hugeFiltered)
	}

	// 6. Materialize 1,500 aggregated rows from real Postgres 17 into local SQLite via data_import_artifact.
	sess, _, err := sessionManager.GetOrCreate(ctx, "s_1", "w_1", "u_1")
	if err != nil {
		t.Fatalf("GetOrCreate session s_1: %v", err)
	}
	tool := &tools.ImportArtifactTool{
		SourceService: sourceService,
		FileService:   fileService,
		Ingester:      sess.Ingester,
		LiveQuery: func(qCtx context.Context, req tools.LiveQueryRequest) (*tools.LiveQueryResult, error) {
			rows, qErr := sourceService.ExecuteSessionLiveQuery(qCtx, service.LiveQueryCall{
				SourceID:       req.SourceID,
				SessionID:      "s_1",
				WorkspaceID:    "w_1",
				SQL:            req.SQL,
				TimeoutSeconds: req.TimeoutSeconds,
				MaxRows:        req.MaxRows,
			})
			if qErr != nil {
				return nil, qErr
			}
			return &tools.LiveQueryResult{
				SourceID: req.SourceID,
				Dialect:  rows.Dialect,
				Columns:  rows.Columns,
				Rows:     rows.Rows,
				RowCount: len(rows.Rows),
			}, nil
		},
	}
	tool.SetExecutionContext(tools.WithExecutionMetadata(ctx, tools.ExecutionMetadata{
		UserID: "u_1", WorkspaceID: "w_1", SessionID: "s_1", RunID: "run_real_pg_1",
	}))
	resRaw, err := tool.Execute(json.RawMessage(`{
		"source_id": "` + created.ID + `",
		"sql": "SELECT c.customer_code, c.segment, o.region, o.order_date, COUNT(*) AS order_cnt, ROUND(SUM(o.net_revenue), 2) AS revenue FROM analytics.orders o JOIN analytics.customers c ON c.customer_id = o.customer_id GROUP BY c.customer_code, c.segment, o.region, o.order_date ORDER BY c.customer_code, o.order_date LIMIT 1500",
		"name": "pg_customer_daily_orders"
	}`))
	if err != nil {
		t.Fatalf("ImportArtifactTool Execute: %v", err)
	}
	var matPayload map[string]interface{}
	if err := json.Unmarshal([]byte(resRaw), &matPayload); err != nil {
		t.Fatalf("decode materialization payload: %v raw=%s", err, resRaw)
	}
	if matPayload["ok"] != true || matPayload["row_count"] != float64(1500) || matPayload["dialect"] != "postgres" {
		t.Fatalf("unexpected real PG materialization payload: %#v", matPayload)
	}
	tableName, _ := matPayload["analysis_table_name"].(string)

	colTypes := map[string]string{}
	pRows, err := sess.Ingester.GetDB().Query(`PRAGMA table_info("` + tableName + `")`)
	if err != nil {
		t.Fatalf("PRAGMA table_info: %v", err)
	}
	defer pRows.Close()
	for pRows.Next() {
		var cid, notNull, pk int
		var name, dtype string
		var dflt interface{}
		if err := pRows.Scan(&cid, &name, &dtype, &notNull, &dflt, &pk); err != nil {
			t.Fatalf("scan pragma: %v", err)
		}
		colTypes[name] = dtype
	}
	if colTypes["customer_code"] != "TEXT" || colTypes["order_date"] != "TEXT" || colTypes["order_cnt"] != "INTEGER" || colTypes["revenue"] != "REAL" {
		t.Fatalf("unexpected materialized SQLite column types: %#v", colTypes)
	}

	var firstCode string
	if err := sess.Ingester.GetDB().QueryRow(`SELECT customer_code FROM "` + tableName + `" WHERE customer_code = '0001' LIMIT 1`).Scan(&firstCode); err != nil || firstCode != "0001" {
		t.Fatalf("expected leading-zero customer_code '0001' preserved, err=%v got=%q", err, firstCode)
	}

	var monthBuckets int
	if err := sess.Ingester.GetDB().QueryRow(`SELECT COUNT(DISTINCT strftime('%Y-%m', order_date)) FROM "` + tableName + `"`).Scan(&monthBuckets); err != nil || monthBuckets < 1 {
		t.Fatalf("expected valid ISO dates compatible with strftime, err=%v buckets=%d", err, monthBuckets)
	}
	t.Logf("Real PG 1,500-row materialization verified: table=%s month_buckets=%d types=%v", tableName, monthBuckets, colTypes)
}
