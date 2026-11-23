package data

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestCSVImportPreservesTextValuesWithoutSemanticInference(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	ing := NewIngester(cacheDir)
	if err := ing.InitDB("sess_csv_facts"); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = ing.Destroy() })

	csvPath := filepath.Join(cacheDir, "facts.csv")
	content := "code,marker,empty,padded\n001,\" N/A \",null,\"  padded  \"\n002,-,,\" \"\n"
	if err := os.WriteFile(csvPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	tableName, rowCount, colCount, err := ing.ImportFileRaw(csvPath)
	if err != nil {
		t.Fatalf("ImportFileRaw: %v", err)
	}
	if rowCount != 2 || colCount != 4 {
		t.Fatalf("unexpected shape: rows=%d columns=%d", rowCount, colCount)
	}

	rows, err := ing.db.Query(`SELECT code, marker, empty, padded, typeof(code), typeof(empty) FROM facts ORDER BY rowid`)
	if err != nil {
		t.Fatalf("query imported data: %v", err)
	}
	defer rows.Close()

	want := [][6]string{
		{"001", " N/A ", "null", "  padded  ", "text", "text"},
		{"002", "-", "", " ", "text", "text"},
	}
	var got [][6]string
	for rows.Next() {
		var row [6]string
		if err := rows.Scan(&row[0], &row[1], &row[2], &row[3], &row[4], &row[5]); err != nil {
			t.Fatalf("scan imported row: %v", err)
		}
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate imported rows: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d = %#v, want %#v", i, got[i], want[i])
		}
	}
	if tableName != "facts" {
		t.Fatalf("table name = %q, want facts", tableName)
	}
}

func TestCSVImportPreservesObservedColumnNames(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	ing := NewIngester(cacheDir)
	if err := ing.InitDB("sess_csv_columns"); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = ing.Destroy() })

	csvPath := filepath.Join(cacheDir, "columns.csv")
	if err := os.WriteFile(csvPath, []byte("\" Order ID \",客户,\"a\"\"b\"\n001,张三,value\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, _, _, err := ing.ImportFileRaw(csvPath); err != nil {
		t.Fatalf("ImportFileRaw: %v", err)
	}

	var orderID, customer, quoted string
	if err := ing.db.QueryRow(`SELECT " Order ID ", "客户", "a""b" FROM columns`).Scan(&orderID, &customer, &quoted); err != nil {
		t.Fatalf("query exact column names: %v", err)
	}
	if orderID != "001" || customer != "张三" || quoted != "value" {
		t.Fatalf("unexpected values: %q %q %q", orderID, customer, quoted)
	}
	schema, err := ExtractSchema(ing.db, "columns")
	if err != nil {
		t.Fatalf("ExtractSchema: %v", err)
	}
	wantNames := []string{" Order ID ", "客户", `a"b`}
	if len(schema.Columns) != len(wantNames) {
		t.Fatalf("columns = %#v", schema.Columns)
	}
	for i, want := range wantNames {
		if schema.Columns[i].Name != want {
			t.Fatalf("column %d = %q, want %q", i, schema.Columns[i].Name, want)
		}
	}
}

func TestCSVImportRejectsAmbiguousDuplicateHeaders(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	ing := NewIngester(cacheDir)
	if err := ing.InitDB("sess_csv_duplicate_columns"); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = ing.Destroy() })

	csvPath := filepath.Join(cacheDir, "duplicates.csv")
	if err := os.WriteFile(csvPath, []byte("value,value\n1,2\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, _, _, err := ing.ImportFileRaw(csvPath); err == nil {
		t.Fatal("expected duplicate headers to be rejected instead of renamed")
	}
}

func TestDropTableRejectsMissingAnalysisDatabase(t *testing.T) {
	t.Parallel()

	ing := NewIngester(t.TempDir())
	if err := ing.DropTable("facts"); err == nil {
		t.Fatal("expected missing analysis database to be reported")
	}
}

func openTestSQLiteDB2(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestCSVImportRaggedRowReturnsStructureError(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	ing := NewIngester(cacheDir)
	if err := ing.InitDB("sess_struct_csv"); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = ing.Destroy() })

	csvPath := filepath.Join(cacheDir, "ragged.csv")
	if err := os.WriteFile(csvPath, []byte("a,b\n1,2,3\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	_, _, _, err := ing.ImportFileRaw(csvPath)
	if err == nil {
		t.Fatal("expected ragged CSV to be rejected")
	}
	var structErr *StructureError
	if !errors.As(err, &structErr) {
		t.Fatalf("expected StructureError, got %T: %v", err, err)
	}
	if !strings.Contains(structErr.Detail, "failed to read CSV row 2") {
		t.Fatalf("unexpected detail: %s", structErr.Detail)
	}
}

func TestExcelImportTitleRowReturnsStructureError(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	ing := NewIngester(cacheDir)
	if err := ing.InitDB("sess_struct_xlsx"); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = ing.Destroy() })

	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	if err := f.SetSheetRow(sheet, "A1", &[]interface{}{"报表标题", "型号A"}); err != nil {
		t.Fatalf("SetSheetRow: %v", err)
	}
	if err := f.SetSheetRow(sheet, "A2", &[]interface{}{"时间", "调用次数", "Token量"}); err != nil {
		t.Fatalf("SetSheetRow: %v", err)
	}
	if err := f.SetSheetRow(sheet, "A3", &[]interface{}{"2026-09-01", "5", "1200"}); err != nil {
		t.Fatalf("SetSheetRow: %v", err)
	}
	xlsxPath := filepath.Join(cacheDir, "titled.xlsx")
	if err := f.SaveAs(xlsxPath); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}

	_, _, _, err := ing.ImportFileRaw(xlsxPath)
	if err == nil {
		t.Fatal("expected title-row workbook to be rejected by the deterministic importer")
	}
	var structErr *StructureError
	if !errors.As(err, &structErr) {
		t.Fatalf("expected StructureError, got %T: %v", err, err)
	}
	if !strings.Contains(structErr.Detail, "row 2 has 3 cells; header has 2") {
		t.Fatalf("unexpected detail: %s", structErr.Detail)
	}
}

func TestResetDBRemovesSQLiteSidecars(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	ing := NewIngester(cacheDir)
	if err := ing.InitDB("sess_reset"); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = ing.Destroy() })

	if err := ing.CreateTypedTable("items", []string{"id"}, []ColumnType{TypeInteger}); err != nil {
		t.Fatalf("CreateTypedTable: %v", err)
	}

	dbPath := filepath.Join(cacheDir, "sess_reset.db")
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.WriteFile(dbPath+suffix, []byte("stale-sidecar"), 0o600); err != nil {
			t.Fatalf("seed sidecar %s: %v", suffix, err)
		}
	}

	if err := ing.ResetDB("sess_reset"); err != nil {
		t.Fatalf("ResetDB: %v", err)
	}

	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		data, err := os.ReadFile(dbPath + suffix)
		if err == nil && string(data) == "stale-sidecar" {
			t.Fatalf("expected stale sidecar %s to be deleted during ResetDB", suffix)
		}
	}

	var count int
	if err := ing.GetDB().QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='items'`).Scan(&count); err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected reset db to be empty, found %d tables", count)
	}
}

func TestProbeFileStructureCSVExcelAndErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	// CSV with header + 4 rows (only first 3 data rows previewed)
	csvPath := filepath.Join(dir, "orders.csv")
	if err := os.WriteFile(csvPath, []byte("id,channel,amount\n1,search,10.5\n2,social,20.0\n3,email,5.25\n4,direct,8.0\n"), 0o600); err != nil {
		t.Fatalf("write csv: %v", err)
	}
	csvProbe, err := ProbeFileStructure(csvPath)
	if err != nil {
		t.Fatalf("ProbeFileStructure csv: %v", err)
	}
	if csvProbe.Format != "csv" || csvProbe.StructureError != "" {
		t.Fatalf("unexpected csv probe: %#v", csvProbe)
	}
	if len(csvProbe.PreviewRows) != 4 || csvProbe.PreviewRows[0][0] != "id" || csvProbe.PreviewRows[3][1] != "email" {
		t.Fatalf("expected header + 3 preview rows, got %#v", csvProbe.PreviewRows)
	}

	// Header-only CSV reports structure error
	emptyCSVPath := filepath.Join(dir, "empty_data.csv")
	if err := os.WriteFile(emptyCSVPath, []byte("id,channel\n"), 0o600); err != nil {
		t.Fatalf("write empty csv: %v", err)
	}
	emptyProbe, err := ProbeFileStructure(emptyCSVPath)
	if err != nil {
		t.Fatalf("ProbeFileStructure empty csv: %v", err)
	}
	if emptyProbe.StructureError == "" {
		t.Fatalf("expected structure error for empty csv data, got %#v", emptyProbe)
	}

	// Multi-sheet XLSX
	xlsxPath := filepath.Join(dir, "multi.xlsx")
	f := excelize.NewFile()
	f.SetSheetName("Sheet1", "summary")
	_ = f.SetSheetRow("summary", "A1", &[]string{"month", "revenue"})
	_ = f.SetSheetRow("summary", "A2", &[]interface{}{"2026-01", 100})
	_, _ = f.NewSheet("detail")
	_ = f.SetSheetRow("detail", "A1", &[]string{"order_id", "sku"})
	_ = f.SetSheetRow("detail", "A2", &[]interface{}{"o1", "s1"})
	_ = f.SetSheetRow("detail", "A3", &[]interface{}{"o2", "s2"})
	_, _ = f.NewSheet("hidden_sheet")
	_ = f.SetSheetVisible("hidden_sheet", false)
	if err := f.SaveAs(xlsxPath); err != nil {
		t.Fatalf("save xlsx: %v", err)
	}
	_ = f.Close()

	xlsxProbe, err := ProbeFileStructure(xlsxPath)
	if err != nil {
		t.Fatalf("ProbeFileStructure xlsx: %v", err)
	}
	if xlsxProbe.Format != "xlsx" || !xlsxProbe.WorksheetSelectionRequired {
		t.Fatalf("expected multi-sheet worksheet selection required, got %#v", xlsxProbe)
	}
	if len(xlsxProbe.Worksheets) != 2 || len(xlsxProbe.WorksheetPreviews) != 2 {
		t.Fatalf("expected 2 visible worksheets, got %#v", xlsxProbe)
	}
	if xlsxProbe.WorksheetPreviews[1].Name != "detail" || xlsxProbe.WorksheetPreviews[1].RowEstimate != 2 {
		t.Fatalf("unexpected detail preview: %#v", xlsxProbe.WorksheetPreviews[1])
	}
}

func TestImportRowsAsPreservesValuesAndRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	ing := NewIngester(cacheDir)
	if err := ing.InitDB("sess_import_rows"); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = ing.Destroy() })

	tableName, err := ing.ImportRowsAs("roi_snapshot", []string{"code", "spend", "roas"}, []map[string]interface{}{
		{"code": "001", "spend": json.Number("120"), "roas": json.Number("2.5")},
		{"code": "002", "spend": nil, "roas": 3.0},
	})
	if err != nil {
		t.Fatalf("ImportRowsAs: %v", err)
	}
	if tableName != "roi_snapshot" {
		t.Fatalf("unexpected table name %q", tableName)
	}

	var code string
	var spend sql.NullInt64
	var roas float64
	if err := ing.GetDB().QueryRow(`SELECT code, spend, roas FROM "roi_snapshot" ORDER BY code LIMIT 1`).Scan(&code, &spend, &roas); err != nil {
		t.Fatalf("query imported row: %v", err)
	}
	if code != "001" || !spend.Valid || spend.Int64 != 120 || roas != 2.5 {
		t.Fatalf("unexpected imported values: code=%q spend=%#v roas=%v", code, spend, roas)
	}

	if _, err := ing.ImportRowsAs("bad table", []string{"a"}, nil); err == nil {
		t.Fatal("expected invalid table name to fail")
	}
	var structErr *StructureError
	if _, err := ing.ImportRowsAs("empty_cols", nil, nil); !errors.As(err, &structErr) {
		t.Fatalf("expected StructureError for empty columns, got %v", err)
	}
}

func TestImportRowsAsInfersSQLiteColumnTypesAndFormatsTimeValues(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	ing := NewIngester(cacheDir)
	if err := ing.InitDB("sess_typed_rows"); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = ing.Destroy() })

	tableName, err := ing.ImportRowsAs("typed_orders",
		[]string{"code", "qty", "amount", "order_date", "created_at"},
		[]map[string]interface{}{
			{
				"code":       "001",
				"qty":        int64(5),
				"amount":     123.45,
				"order_date": time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
				"created_at": time.Date(2026, 1, 15, 8, 30, 0, 0, time.FixedZone("CST", 8*3600)),
			},
			{
				"code":       "002",
				"qty":        nil,
				"amount":     int64(100),
				"order_date": nil,
				"created_at": time.Date(2026, 1, 16, 1, 0, 0, 0, time.UTC),
			},
		},
	)
	if err != nil {
		t.Fatalf("ImportRowsAs: %v", err)
	}

	gotTypes := map[string]string{}
	pragmaRows, err := ing.GetDB().Query(`PRAGMA table_info("` + tableName + `")`)
	if err != nil {
		t.Fatalf("PRAGMA table_info: %v", err)
	}
	defer pragmaRows.Close()
	for pragmaRows.Next() {
		var cid int
		var name, declaredType string
		var notNull int
		var dflt interface{}
		var pk int
		if err := pragmaRows.Scan(&cid, &name, &declaredType, &notNull, &dflt, &pk); err != nil {
			t.Fatalf("scan pragma: %v", err)
		}
		gotTypes[name] = declaredType
	}
	wantTypes := map[string]string{
		"code":       "TEXT",
		"qty":        "INTEGER",
		"amount":     "REAL",
		"order_date": "TEXT",
		"created_at": "TEXT",
	}
	for col, want := range wantTypes {
		if gotTypes[col] != want {
			t.Fatalf("column %s type = %q, want %q (all=%v)", col, gotTypes[col], want, gotTypes)
		}
	}

	var code, orderDate, createdAt string
	var qty int64
	var amount float64
	if err := ing.GetDB().QueryRow(`SELECT code, qty, amount, order_date, created_at FROM "` + tableName + `" ORDER BY code LIMIT 1`).Scan(&code, &qty, &amount, &orderDate, &createdAt); err != nil {
		t.Fatalf("query typed row: %v", err)
	}
	if code != "001" || qty != 5 || amount != 123.45 || orderDate != "2026-01-15" || createdAt != "2026-01-15T00:30:00Z" {
		t.Fatalf("unexpected row values: code=%q qty=%d amount=%v orderDate=%q createdAt=%q", code, qty, amount, orderDate, createdAt)
	}
}
