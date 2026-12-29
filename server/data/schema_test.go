package data

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeReadOnlyQuery(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		query   string
		wantErr bool
	}{
		{name: "select", query: "SELECT * FROM sales", wantErr: false},
		{name: "trailing semicolon is not rewritten", query: "SELECT * FROM sales;", wantErr: true},
		{name: "with", query: "WITH cte AS (SELECT 1 AS n) SELECT * FROM cte", wantErr: false},
		{name: "update", query: "UPDATE sales SET amount = 1", wantErr: true},
		{name: "multi statement", query: "SELECT 1; SELECT 2", wantErr: true},
		{name: "with body is delegated to sqlite query-only enforcement", query: "WITH gone AS (DELETE FROM sales RETURNING *) SELECT * FROM gone", wantErr: false},
		{name: "dollar quote semicolon bypass", query: "SELECT $a$'$a$; DELETE FROM sales", wantErr: true},
		{name: "dollar quote containing semicolon inside string", query: "SELECT $a$;$a$ FROM sales", wantErr: false},
		{name: "quoted SELECT is not keyword", query: `"SELECT" * FROM sales`, wantErr: true},
		{name: "unterminated string rejected", query: "SELECT 'abc FROM sales", wantErr: true},
		{name: "conditional mysql comment rejected", query: "SELECT /*!40000 1 */ FROM sales", wantErr: true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := normalizeReadOnlyQuery(tc.query)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for query %q", tc.query)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for query %q: %v", tc.query, err)
			}
		})
	}
}

func TestExecuteQueryRejectsOverRowLimit(t *testing.T) {
	t.Parallel()

	db := openTestSQLiteDB(t)
	if _, err := db.Exec(`CREATE TABLE sales (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	for i := 0; i < queryProbeRows; i++ {
		if _, err := db.Exec(`INSERT INTO sales (name) VALUES (?)`, fmt.Sprintf("row-%d", i)); err != nil {
			t.Fatalf("insert row %d: %v", i, err)
		}
	}

	_, err := ExecuteQueryDetailedContext(context.Background(), db, `SELECT id, name FROM sales ORDER BY id`, queryTimeout)
	if err == nil {
		t.Fatal("expected row limit error")
	}
}

func TestExecuteQueryReturnsRowsWithinLimit(t *testing.T) {
	t.Parallel()

	db := openTestSQLiteDB(t)
	if _, err := db.Exec(`CREATE TABLE sales (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := db.Exec(`INSERT INTO sales (name) VALUES (?)`, fmt.Sprintf("row-%d", i)); err != nil {
			t.Fatalf("insert row %d: %v", i, err)
		}
	}

	result, err := ExecuteQueryDetailedContext(context.Background(), db, `SELECT id, name FROM sales ORDER BY id LIMIT 3`, queryTimeout)
	if err != nil {
		t.Fatalf("ExecuteQuery returned error: %v", err)
	}
	if len(result.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(result.Rows))
	}
}

func TestExecuteQueryRestoresWritableConnection(t *testing.T) {
	t.Parallel()

	db := openTestSQLiteDB(t)
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE sales (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO sales (name) VALUES ('row-1')`); err != nil {
		t.Fatalf("insert initial row: %v", err)
	}

	if _, err := ExecuteQueryDetailedContext(context.Background(), db, `SELECT id, name FROM sales ORDER BY id LIMIT 1`, queryTimeout); err != nil {
		t.Fatalf("ExecuteQuery returned error: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO sales (name) VALUES ('row-2')`); err != nil {
		t.Fatalf("expected database connection to be writable after ExecuteQuery, got %v", err)
	}
}

func TestIngesterInitDBConfiguresSQLite(t *testing.T) {
	t.Parallel()

	ing := NewIngester(t.TempDir())
	if err := ing.InitDB("sess_config"); err != nil {
		t.Fatalf("InitDB returned error: %v", err)
	}
	t.Cleanup(func() {
		if ing.db != nil {
			_ = ing.db.Close()
		}
	})

	var journalMode string
	if err := ing.db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if strings.ToLower(journalMode) != "wal" {
		t.Fatalf("expected WAL journal mode, got %q", journalMode)
	}

	var busyTimeout int
	if err := ing.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatalf("query busy_timeout: %v", err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("expected busy_timeout=5000, got %d", busyTimeout)
	}
}

func TestExtractSchemaReturnsStructuralFactsWithoutSemanticInference(t *testing.T) {
	t.Parallel()

	db := openTestSQLiteDB(t)
	if _, err := db.Exec(`CREATE TABLE spend (dt TEXT, channel TEXT, ad_spend INTEGER)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO spend (dt, channel, ad_spend) VALUES
		('2025-01-05','Search',980),
		('2025-01-12','Search',1040),
		('2025-01-19','Search',1120),
		('2025-01-26','Search',1190),
		('2025-01-06','Social',760),
		('2025-01-13','Social',790),
		('2025-01-20','Social',820),
		('2025-01-27','Social',850),
		('2025-02-02','Search',1210),
		('2025-02-09','Search',1260),
		('2025-02-16','Social',870),
		('2025-02-23','Social',910)
	`); err != nil {
		t.Fatalf("insert rows: %v", err)
	}

	schema, err := ExtractSchema(db, "spend")
	if err != nil {
		t.Fatalf("ExtractSchema returned error: %v", err)
	}
	found := false
	for _, column := range schema.Columns {
		if column.Name != "dt" {
			continue
		}
		found = true
		if column.DeclaredType != "TEXT" {
			t.Fatalf("expected declared SQLite type to remain TEXT, got %#v", column.DeclaredType)
		}
		if len(column.SampleValues) == 0 || column.UniqueCount != 12 {
			t.Fatalf("expected observed values and counts, got %#v", column)
		}
	}
	if !found {
		t.Fatalf("dt column not found in schema columns: %#v", schema.Columns)
	}
}

func openTestSQLiteDB(t *testing.T) *sql.DB {
	t.Helper()

	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	return db
}

func TestExtractQueryTableRefsForDialect(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		dialect string
		query   string
		want    []string
		wantErr bool
	}{
		{
			name:  "simple qualified table",
			query: `SELECT id, amount FROM public.orders WHERE amount > 0`,
			want:  []string{"public.orders"},
		},
		{
			name:  "comma implicit join with aliases",
			query: `SELECT a.id, b.sku FROM public.orders a, public.order_items AS b WHERE a.id = b.order_id`,
			want:  []string{"public.orders", "public.order_items"},
		},
		{
			name:  "multiple joins and parenthesized join",
			query: `SELECT * FROM (public.orders o INNER JOIN public.customers c ON o.customer_id = c.id) LEFT JOIN analytics.regions r ON c.region_id = r.id`,
			want:  []string{"public.orders", "public.customers", "analytics.regions"},
		},
		{
			name:  "subqueries in from select where and on",
			query: `SELECT (SELECT max(v) FROM secret.rates), o.id FROM (SELECT * FROM public.orders) o JOIN public.customers c ON c.id IN (SELECT cid FROM secret.vip) WHERE EXISTS (SELECT 1 FROM pg_catalog.pg_class)`,
			want:  []string{"secret.rates", "public.orders", "public.customers", "secret.vip", "pg_catalog.pg_class"},
		},
		{
			name:  "multiple CTEs and WITH RECURSIVE exclude CTE names",
			query: `WITH RECURSIVE tree AS (SELECT id, parent_id FROM public.nodes UNION ALL SELECT n.id, n.parent_id FROM public.nodes n JOIN tree t ON n.parent_id = t.id), summary AS (SELECT parent_id, count(*) AS cnt FROM tree GROUP BY 1) SELECT * FROM summary JOIN public.orders o ON o.id = summary.parent_id`,
			want:  []string{"public.nodes", "public.nodes", "public.orders"},
		},
		{
			name:  "CTE with column list and materialized",
			query: `WITH c1(id) AS MATERIALIZED (SELECT id FROM public.orders), c2(id) AS NOT MATERIALIZED (SELECT id FROM c1) SELECT * FROM c2`,
			want:  []string{"public.orders"},
		},
		{
			name:  "inner subquery CTE does not leak to outer query",
			query: `SELECT * FROM (WITH pg_class AS (SELECT 1 AS x) SELECT * FROM pg_class) sub JOIN pg_class ON true`,
			want:  []string{"pg_class"},
		},
		{
			name:  "comments and strings stripped before parsing",
			query: `SELECT /* FROM secret.one */ 'FROM secret.two' AS note, "public"."orders".id FROM "public"."orders" -- JOIN secret.three`,
			want:  []string{"public.orders"},
		},
		{
			name:    "postgres dollar quotes and nested comments",
			dialect: "postgres",
			query:   `SELECT /* outer /* FROM secret.one */ */ $tag$' FROM secret.two$tag$, E'\\\' FROM secret.three' FROM public.orders`,
			want:    []string{"public.orders"},
		},
		{
			name:    "mysql hash comments backslash escapes and backticks",
			dialect: "mysql",
			query:   "SELECT 'it\\'s FROM secret.one' # FROM secret.two\nFROM `analytics`.`orders` a USE INDEX (idx_created) JOIN `analytics`.`users` b ON a.uid = b.id",
			want:    []string{"analytics.orders", "analytics.users"},
		},
		{
			name:  "extract trim and substring FROM are not table refs",
			query: `SELECT EXTRACT(YEAR FROM created_at), TRIM(BOTH ' ' FROM status), SUBSTRING(code FROM 1 FOR 3) FROM public.orders`,
			want:  []string{"public.orders"},
		},
		{
			name:  "table valued function in FROM is captured",
			query: `SELECT * FROM pg_read_file('/etc/passwd')`,
			want:  []string{"pg_read_file"},
		},
		{
			name:    "safe analytical table valued functions are allowed without bypassing table refs",
			dialect: "postgres",
			query:   `SELECT o.id, tag, gs FROM public.orders o JOIN unnest(o.tags) WITH ORDINALITY AS t(tag, ord) ON true JOIN pg_catalog.generate_series(1, 5) AS gs ON true`,
			want:    []string{"public.orders"},
		},
		{
			name:    "mysql JSON_TABLE is allowed without false table ref",
			dialect: "mysql",
			query:   `SELECT o.id, jt.item FROM analytics.orders o JOIN JSON_TABLE(o.payload, '$[*]' COLUMNS (item VARCHAR(64) PATH '$.item')) AS jt ON true`,
			want:    []string{"analytics.orders"},
		},
		{
			name:    "subquery inside safe table valued function is still captured",
			dialect: "postgres",
			query:   `SELECT * FROM unnest(ARRAY(SELECT email FROM secret.users))`,
			want:    []string{"secret.users"},
		},
		{
			name:  "query with no table refs returns empty",
			query: `SELECT pg_sleep(10), version()`,
			want:  []string{},
		},
		{
			name:  "postgres ONLY and TABLESAMPLE",
			query: `SELECT * FROM ONLY public.orders TABLESAMPLE SYSTEM (10) REPEATABLE (1) AS o(id, total)`,
			want:  []string{"public.orders"},
		},
		{
			name:    "unterminated string rejected",
			dialect: "postgres",
			query:   `SELECT 'unclosed FROM public.orders`,
			wantErr: true,
		},
		{
			name:    "mysql backslash quote bypass attempt in postgres rejected",
			dialect: "postgres",
			query:   `SELECT '\'' FROM public.orders WHERE x = 'y' AND (SELECT 1 FROM pg_catalog.pg_shadow)`,
			wantErr: true,
		},
		{
			name:    "mysql conditional comment rejected",
			dialect: "mysql",
			query:   `SELECT * FROM analytics.orders /*! UNION SELECT * FROM mysql.user */`,
			wantErr: true,
		},
		{
			name:    "dml inside cte rejected",
			dialect: "postgres",
			query:   `WITH gone AS (DELETE FROM public.orders RETURNING *) SELECT * FROM gone`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			refs, err := ExtractQueryTableRefsForDialect(tc.query, tc.dialect)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got refs %v", tc.query, refs)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.query, err)
			}
			got := make([]string, 0, len(refs))
			for _, ref := range refs {
				got = append(got, ref.String())
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ExtractQueryTableRefsForDialect(%q) = %v, want %v", tc.query, got, tc.want)
			}
		})
	}
}

func TestInspectReadOnlyQueryScanSafety(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		query     string
		wantWhere bool
		wantLimit bool
		wantFull  bool
	}{
		{
			name:      "unfiltered count star",
			query:     `SELECT COUNT(*) FROM public.big_events`,
			wantWhere: false,
			wantLimit: false,
			wantFull:  true,
		},
		{
			name:      "unfiltered group by with limit",
			query:     `SELECT event_type, COUNT(*) FROM public.big_events GROUP BY event_type LIMIT 20`,
			wantWhere: false,
			wantLimit: true,
			wantFull:  true,
		},
		{
			name:      "filtered aggregation",
			query:     `SELECT COUNT(*) FROM public.big_events WHERE dt >= '2026-01-01'`,
			wantWhere: true,
			wantLimit: false,
			wantFull:  true,
		},
		{
			name:      "unfiltered select star with explicit limit",
			query:     `SELECT id, dt FROM public.big_events LIMIT 50`,
			wantWhere: false,
			wantLimit: true,
			wantFull:  false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotWhere, gotLimit, gotFull, err := InspectReadOnlyQueryScanSafety(tc.query, "postgres")
			if err != nil {
				t.Fatalf("InspectReadOnlyQueryScanSafety(%q): %v", tc.query, err)
			}
			if gotWhere != tc.wantWhere || gotLimit != tc.wantLimit || gotFull != tc.wantFull {
				t.Fatalf("got (where=%v, limit=%v, full=%v), want (where=%v, limit=%v, full=%v)",
					gotWhere, gotLimit, gotFull, tc.wantWhere, tc.wantLimit, tc.wantFull)
			}
		})
	}
}

func TestClickHouseQuotedIdentifierBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		query string
		want  string
	}{
		{"SELECT * FROM `analytics`.`one\\\\two`", "one\\two"},
		{"SELECT * FROM `analytics`.`a\\`b`", "a`b"},
		{"SELECT * FROM \"analytics\".\"a\\\"b\"", "a\"b"},
		{"SELECT * FROM `analytics`.`a\\\\\\`b`", "a\\`b"},
	} {
		normalized, err := NormalizeReadOnlyQueryForDialect(tc.query, "clickhouse")
		if err != nil {
			t.Fatalf("normalize %q: %v", tc.query, err)
		}
		refs, err := ExtractQueryTableRefsForDialect(normalized, "clickhouse")
		if err != nil || len(refs) != 1 || len(refs[0].Parts) != 2 || refs[0].Parts[0] != "analytics" || refs[0].Parts[1] != tc.want {
			t.Fatalf("extract %q: refs=%v err=%v; want exact table name %q", tc.query, refs, err, tc.want)
		}
	}
	// Unhandled escape forms cannot be compared safely against an allowlist.
	if _, err := NormalizeReadOnlyQueryForDialect("SELECT * FROM `analytics`.`other\\x41`", "clickhouse"); err == nil {
		t.Fatal("expected unsupported identifier escape to fail closed")
	}
	if _, err := NormalizeReadOnlyQueryForDialect("SELECT * FROM `analytics`.`a\\`b`; SELECT 1", "clickhouse"); err == nil {
		t.Fatal("expected a second SQL statement to be rejected")
	}
}
