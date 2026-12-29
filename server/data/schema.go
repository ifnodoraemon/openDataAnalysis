package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	QueryTimeoutQuick       = 5 * time.Second
	QueryTimeoutLarge       = 30 * time.Second
	queryTimeout            = QueryTimeoutQuick
	queryRowLimit           = 200
	queryProbeRows          = queryRowLimit + 1
	schemaDistinctProbeRows = 200
)

// SchemaInfo 表 Schema 信息
type SchemaInfo struct {
	TableName     string       `json:"tableName"`
	RowCount      int          `json:"rowCount"`
	Columns       []ColumnInfo `json:"columns"`
	PrimaryKeys   []string     `json:"primaryKeys,omitempty"`
	IndexedCols   []string     `json:"indexedColumns,omitempty"`
	PartitionKeys []string     `json:"partitionKeys,omitempty"`
	Sampling      SamplingInfo `json:"sampling"`
}

type SamplingInfo struct {
	Method     string `json:"method"`
	SourceRows int    `json:"sourceRows"`
	SampleRows int    `json:"sampleRows"`
	Estimated  bool   `json:"estimated"`
}

// ColumnInfo 列信息
type ColumnInfo struct {
	Name         string   `json:"name"`
	DeclaredType string   `json:"declaredType"`
	NonEmptyRate float64  `json:"nonEmptyRate"`
	UniqueCount  int      `json:"uniqueCount"`
	SampleValues []string `json:"sampleValues"`
	Estimated    bool     `json:"estimated"`
}

// ExtractSchema 提取表的 Schema 和统计摘要 (full table scan)
func ExtractSchema(db *sql.DB, tableName string) (*SchemaInfo, error) {
	return extractSchemaInternal(db, tableName, 0)
}

// ExtractSchemaBounded uses an explicit positive row bound for structural
// statistics. A zero bound requests exact full-table statistics.
func ExtractSchemaBounded(db *sql.DB, tableName string, sampleRows int) (*SchemaInfo, error) {
	if sampleRows < 0 {
		return nil, fmt.Errorf("sample row bound cannot be negative")
	}
	return extractSchemaInternal(db, tableName, sampleRows)
}

func extractSchemaInternal(db *sql.DB, tableName string, sampleRows int) (result *SchemaInfo, resultErr error) {
	if err := ValidateSQLIdent(tableName); err != nil {
		return nil, fmt.Errorf("invalid table name: %w", err)
	}
	quotedTable, err := QuoteSQLiteIdentifier(tableName)
	if err != nil {
		return nil, err
	}
	schema := &SchemaInfo{TableName: tableName}

	// 获取行数 (always exact — COUNT(*) is a single scan)
	var rowCount int
	err = db.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s", quotedTable)).Scan(&rowCount)
	if err != nil {
		return nil, fmt.Errorf("failed to get row count: %w", err)
	}
	schema.RowCount = rowCount
	schema.Sampling = SamplingInfo{Method: "full_table", SourceRows: rowCount, SampleRows: rowCount}

	// For sampled mode, create a temporary bounded sample view
	sampleTable := ""
	actuallySampled := false
	if sampleRows > 0 && rowCount > sampleRows {
		sampleTable = "_oda_sample_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		quotedSampleTable, err := QuoteSQLiteIdentifier(sampleTable)
		if err != nil {
			return nil, err
		}
		if _, err := db.Exec(fmt.Sprintf("DROP VIEW IF EXISTS %s", quotedSampleTable)); err != nil {
			return nil, fmt.Errorf("failed to clear bounded schema sample: %w", err)
		}
		stride := int(math.Ceil(float64(rowCount) / float64(sampleRows)))
		_, err = db.Exec(fmt.Sprintf("CREATE TEMP VIEW %s AS SELECT * FROM %s WHERE (rowid - 1) %% %d = 0 LIMIT %d", quotedSampleTable, quotedTable, stride, sampleRows))
		if err != nil {
			return nil, fmt.Errorf("failed to create bounded schema sample: %w", err)
		}
		actuallySampled = true
		defer func() {
			if _, err := db.Exec(fmt.Sprintf("DROP VIEW IF EXISTS %s", quotedSampleTable)); err != nil {
				resultErr = errors.Join(resultErr, fmt.Errorf("failed to drop bounded schema sample: %w", err))
			}
		}()
		var sampleRows int
		if err := db.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s", quotedSampleTable)).Scan(&sampleRows); err != nil {
			return nil, fmt.Errorf("failed to count bounded schema sample: %w", err)
		}
		schema.Sampling = SamplingInfo{Method: "systematic_rowid_stride", SourceRows: rowCount, SampleRows: sampleRows, Estimated: true}
	}
	queryTable := tableName
	if sampleTable != "" {
		queryTable = sampleTable
	}
	quotedQueryTable, err := QuoteSQLiteIdentifier(queryTable)
	if err != nil {
		return nil, err
	}

	// 获取列信息
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", quotedTable))
	if err != nil {
		return nil, fmt.Errorf("failed to get column info: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("close column metadata rows: %w", closeErr))
		}
	}()

	type observedColumn struct {
		name         string
		declaredType string
	}
	var columns []observedColumn
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var defaultVal, pk interface{}
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			return nil, fmt.Errorf("failed to read column metadata: %w", err)
		}
		columns = append(columns, observedColumn{name: name, declaredType: colType})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed while reading column metadata: %w", err)
	}

	// 分析每一列
	for _, observed := range columns {
		col := observed.name
		quotedCol, err := QuoteSQLiteIdentifier(col)
		if err != nil {
			return nil, fmt.Errorf("invalid observed column name: %w", err)
		}
		colInfo := ColumnInfo{Name: col, DeclaredType: observed.declaredType, Estimated: actuallySampled}

		// 非空字符串率
		if sampleTable != "" {
			// Estimated from sample
			var sampleNonEmpty int
			var sampleTotal int
			if err := db.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s IS NOT NULL AND %s != ''", quotedQueryTable, quotedCol, quotedCol)).Scan(&sampleNonEmpty); err != nil {
				return nil, fmt.Errorf("failed to count non-empty values for %q: %w", col, err)
			}
			if err := db.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s", quotedQueryTable)).Scan(&sampleTotal); err != nil {
				return nil, fmt.Errorf("failed to count sample rows for %q: %w", col, err)
			}
			if sampleTotal > 0 {
				colInfo.NonEmptyRate = float64(sampleNonEmpty) / float64(sampleTotal)
			}
		} else {
			var nonEmptyCount int
			if err := db.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s IS NOT NULL AND %s != ''", quotedQueryTable, quotedCol, quotedCol)).Scan(&nonEmptyCount); err != nil {
				return nil, fmt.Errorf("failed to count non-empty values for %q: %w", col, err)
			}
			if rowCount > 0 {
				colInfo.NonEmptyRate = float64(nonEmptyCount) / float64(rowCount)
			}
		}

		// 唯一值数
		if err := db.QueryRow(fmt.Sprintf("SELECT COUNT(DISTINCT %s) FROM %s WHERE %s IS NOT NULL AND %s != ''", quotedCol, quotedQueryTable, quotedCol, quotedCol)).Scan(&colInfo.UniqueCount); err != nil {
			return nil, fmt.Errorf("failed to count distinct values for %q: %w", col, err)
		}

		observedValues, err := collectDistinctColumnValues(db, queryTable, col, schemaDistinctProbeRows)
		if err != nil {
			return nil, fmt.Errorf("failed to observe distinct values for %q: %w", col, err)
		}
		if len(observedValues) > 5 {
			colInfo.SampleValues = append(colInfo.SampleValues, observedValues[:5]...)
		} else {
			colInfo.SampleValues = append(colInfo.SampleValues, observedValues...)
		}
		schema.Columns = append(schema.Columns, colInfo)
	}

	return schema, nil
}

func collectDistinctColumnValues(db *sql.DB, tableName, column string, limit int) ([]string, error) {
	quotedTable, err := QuoteSQLiteIdentifier(tableName)
	if err != nil {
		return nil, err
	}
	quotedColumn, err := QuoteSQLiteIdentifier(column)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(fmt.Sprintf(
		"SELECT DISTINCT CAST(%s AS TEXT) FROM %s WHERE %s IS NOT NULL AND CAST(%s AS TEXT) != '' ORDER BY 1 LIMIT %d",
		quotedColumn, quotedTable, quotedColumn, quotedColumn, limit,
	))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	values := make([]string, 0, limit)
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

type QueryResult struct {
	Columns []string
	Rows    []map[string]interface{}
}

func ExecuteQueryDetailedContext(parent context.Context, db *sql.DB, query string, timeout time.Duration) (queryResult *QueryResult, resultErr error) {
	normalizedQuery, err := normalizeReadOnlyQuery(query)
	if err != nil {
		return nil, err
	}

	if timeout <= 0 {
		return nil, fmt.Errorf("query timeout must be greater than zero")
	}

	if parent == nil {
		return nil, fmt.Errorf("query parent context is required")
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}
	defer func() {
		resetCtx, resetCancel := context.WithTimeout(context.Background(), time.Second)
		defer resetCancel()
		if _, resetErr := conn.ExecContext(resetCtx, "PRAGMA query_only = OFF"); resetErr != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("failed to disable read-only query mode: %w", resetErr))
		}
		if closeErr := conn.Close(); closeErr != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("failed to close query connection: %w", closeErr))
		}
	}()

	if _, err := conn.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
		return nil, fmt.Errorf("failed to enable read-only query mode: %w", err)
	}

	wrappedQuery := fmt.Sprintf("SELECT * FROM (%s) AS _oda_query LIMIT %d", normalizedQuery, queryProbeRows)
	rows, err := conn.QueryContext(ctx, wrappedQuery)
	if err != nil {
		return nil, fmt.Errorf("SQL execution failed: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("failed to close SQL result rows: %w", closeErr))
		}
	}()

	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("failed to read SQL result columns: %w", err)
	}
	seenColumns := make(map[string]struct{}, len(columns))
	for _, column := range columns {
		if _, exists := seenColumns[column]; exists {
			return nil, fmt.Errorf("SQL result contains duplicate column name %q; use explicit aliases", column)
		}
		seenColumns[column] = struct{}{}
	}
	var result []map[string]interface{}

	for rows.Next() {
		values := make([]interface{}, len(columns))
		valuePtrs := make([]interface{}, len(columns))
		for i := range values {
			valuePtrs[i] = &values[i]
		}

		if err := rows.Scan(valuePtrs...); err != nil {
			return nil, fmt.Errorf("failed to scan SQL result row: %w", err)
		}

		row := make(map[string]interface{})
		for i, col := range columns {
			val := values[i]
			// 将 []byte 转为 string
			if b, ok := val.([]byte); ok {
				row[col] = string(b)
			} else {
				row[col] = val
			}
		}
		result = append(result, row)
		if len(result) >= queryProbeRows {
			return nil, fmt.Errorf("query probe exceeds %d row limit", queryRowLimit)
		}
	}

	if err := rows.Err(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("SQL query timeout (>%ds)", int(timeout/time.Second))
		}
		return nil, fmt.Errorf("failed to read SQL results: %w", err)
	}
	return &QueryResult{Columns: append([]string(nil), columns...), Rows: result}, nil
}

func normalizeReadOnlyQuery(query string) (string, error) {
	return NormalizeReadOnlyQueryForDialect(query, "")
}

// NormalizeReadOnlyQueryForDialect validates single-statement SELECT/WITH
// using the same dialect as the live table-reference parser.
func NormalizeReadOnlyQueryForDialect(query, dialect string) (string, error) {
	if strings.TrimSpace(query) == "" {
		return "", fmt.Errorf("SQL cannot be empty")
	}
	if query != strings.TrimSpace(query) {
		return "", fmt.Errorf("SQL must not contain leading or trailing whitespace")
	}

	tokens, err := tokenizeSQL(query, dialect)
	if err != nil {
		return "", err
	}
	for _, tok := range tokens {
		if tok.kind == tokSemicolon {
			return "", fmt.Errorf("only single SQL statement allowed")
		}
	}
	if len(tokens) == 0 || tokens[0].kind != tokWord || (!tokens[0].isKeyword("SELECT") && !tokens[0].isKeyword("WITH")) {
		return "", fmt.Errorf("only read-only SELECT / WITH queries allowed")
	}

	return query, nil
}

// NormalizeReadOnlyQuery exposes the same parser used by the query executor so
// live query paths can validate a model-selected SELECT.
func NormalizeReadOnlyQuery(query string) (string, error) {
	return normalizeReadOnlyQuery(query)
}

// QueryTableRef represents a parsed table or table-valued reference extracted
// from a SQL query (e.g. ["orders"], ["public", "orders"]).
type QueryTableRef struct {
	Parts []string
}

func (r QueryTableRef) String() string {
	return strings.Join(r.Parts, ".")
}

type sqlTokenKind int

const (
	tokWord sqlTokenKind = iota
	tokQuotedIdent
	tokString
	tokNumber
	tokLParen
	tokRParen
	tokComma
	tokDot
	tokSemicolon
	tokOther
)

type sqlToken struct {
	kind  sqlTokenKind
	val   string
	upper string
}

func (t sqlToken) isKeyword(kw string) bool {
	return t.kind == tokWord && t.upper == kw
}

func (t sqlToken) isIdent() bool {
	return t.kind == tokWord || t.kind == tokQuotedIdent
}

func tokenizeSQL(query, dialect string) ([]sqlToken, error) {
	tokens := make([]sqlToken, 0, 32)
	isMySQL := strings.EqualFold(dialect, "mysql")
	isClickHouse := strings.EqualFold(dialect, "clickhouse")
	isPostgres := strings.EqualFold(dialect, "postgres") || strings.EqualFold(dialect, "postgresql")

	for i := 0; i < len(query); {
		ch := query[i]

		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f' || ch == '\v' {
			i++
			continue
		}

		// Line comments: -- (all dialects) and # (MySQL)
		if (ch == '-' && i+1 < len(query) && query[i+1] == '-') || (isMySQL && ch == '#') {
			for i < len(query) && query[i] != '\n' {
				i++
			}
			continue
		}

		// Block comments /* ... */
		if ch == '/' && i+1 < len(query) && query[i+1] == '*' {
			if i+2 < len(query) && query[i+2] == '!' {
				return nil, fmt.Errorf("conditional SQL comments are not allowed")
			}
			end, err := skipBlockComment(query, i, isPostgres)
			if err != nil {
				return nil, err
			}
			i = end
			continue
		}

		// PostgreSQL dollar-quoted strings: $tag$...$tag$
		if ch == '$' && !isMySQL {
			if tag, tagEnd, ok := parseDollarQuoteTag(query, i); ok {
				closeIdx := strings.Index(query[tagEnd:], tag)
				if closeIdx < 0 {
					return nil, fmt.Errorf("unterminated dollar-quoted string")
				}
				tokens = append(tokens, sqlToken{kind: tokString})
				i = tagEnd + closeIdx + len(tag)
				continue
			}
		}

		// PostgreSQL escape string literal: E'...' or e'...'
		if (ch == 'E' || ch == 'e') && i+1 < len(query) && query[i+1] == '\'' && !isMySQL && !isIdentStartBoundary(query, i) {
			end, err := skipSingleQuotedString(query, i+1, true)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, sqlToken{kind: tokString})
			i = end
			continue
		}

		// Single-quoted string literal
		if ch == '\'' {
			end, err := skipSingleQuotedString(query, i, isMySQL || isClickHouse)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, sqlToken{kind: tokString})
			i = end
			continue
		}

		// Double-quoted identifier
		if ch == '"' {
			ident, end, err := readQuotedIdentifier(query, i, '"', isMySQL, isClickHouse)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, sqlToken{kind: tokQuotedIdent, val: ident})
			i = end
			continue
		}

		// Backtick-quoted identifier
		if ch == '`' {
			ident, end, err := readQuotedIdentifier(query, i, '`', false, isClickHouse)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, sqlToken{kind: tokQuotedIdent, val: ident})
			i = end
			continue
		}

		switch ch {
		case '(':
			tokens = append(tokens, sqlToken{kind: tokLParen, val: "("})
			i++
			continue
		case ')':
			tokens = append(tokens, sqlToken{kind: tokRParen, val: ")"})
			i++
			continue
		case ',':
			tokens = append(tokens, sqlToken{kind: tokComma, val: ","})
			i++
			continue
		case '.':
			tokens = append(tokens, sqlToken{kind: tokDot, val: "."})
			i++
			continue
		case ';':
			tokens = append(tokens, sqlToken{kind: tokSemicolon, val: ";"})
			i++
			continue
		}

		// Numbers
		if ch >= '0' && ch <= '9' {
			start := i
			for i < len(query) && (isASCIIDigit(query[i]) || query[i] == '.' || query[i] == 'e' || query[i] == 'E' || query[i] == 'x' || query[i] == 'X' || (query[i] >= 'a' && query[i] <= 'f') || (query[i] >= 'A' && query[i] <= 'F')) {
				i++
			}
			tokens = append(tokens, sqlToken{kind: tokNumber, val: query[start:i]})
			continue
		}

		// Unquoted identifier or keyword
		r, size := utf8.DecodeRuneInString(query[i:])
		if r == '_' || unicode.IsLetter(r) {
			start := i
			i += size
			for i < len(query) {
				nr, nsize := utf8.DecodeRuneInString(query[i:])
				if nr == '_' || nr == '$' || unicode.IsLetter(nr) || unicode.IsDigit(nr) {
					i += nsize
					continue
				}
				break
			}
			word := query[start:i]
			tokens = append(tokens, sqlToken{kind: tokWord, val: word, upper: strings.ToUpper(word)})
			continue
		}

		// Other single-byte operator/symbol
		tokens = append(tokens, sqlToken{kind: tokOther, val: query[i : i+size]})
		i += size
	}

	return tokens, nil
}

func isASCIIDigit(ch byte) bool {
	return ch >= '0' && ch <= '9'
}

func isIdentStartBoundary(query string, idx int) bool {
	if idx <= 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(query[:idx])
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func skipBlockComment(query string, start int, allowNested bool) (int, error) {
	depth := 1
	i := start + 2
	for i < len(query) {
		if allowNested && query[i] == '/' && i+1 < len(query) && query[i+1] == '*' {
			if i+2 < len(query) && query[i+2] == '!' {
				return 0, fmt.Errorf("conditional SQL comments are not allowed")
			}
			depth++
			i += 2
			continue
		}
		if query[i] == '*' && i+1 < len(query) && query[i+1] == '/' {
			depth--
			i += 2
			if depth == 0 {
				return i, nil
			}
			continue
		}
		i++
	}
	return 0, fmt.Errorf("unterminated block comment")
}

func parseDollarQuoteTag(query string, start int) (string, int, bool) {
	i := start + 1
	if i < len(query) && query[i] == '$' {
		return "$$", i + 1, true
	}
	if i >= len(query) {
		return "", 0, false
	}
	first := query[i]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || first == '_') {
		return "", 0, false
	}
	i++
	for i < len(query) {
		ch := query[i]
		if ch == '$' {
			return query[start : i+1], i + 1, true
		}
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || isASCIIDigit(ch) || ch == '_') {
			return "", 0, false
		}
		i++
	}
	return "", 0, false
}

func skipSingleQuotedString(query string, start int, allowBackslash bool) (int, error) {
	for i := start + 1; i < len(query); i++ {
		ch := query[i]
		if allowBackslash && ch == '\\' {
			if i+1 >= len(query) {
				return 0, fmt.Errorf("unterminated string literal")
			}
			i++
			continue
		}
		if ch == '\'' {
			if i+1 < len(query) && query[i+1] == '\'' {
				i++
				continue
			}
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("unterminated string literal")
}

func readQuotedIdentifier(query string, start int, quote byte, rejectBackslashQuote, clickHouseEscapes bool) (string, int, error) {
	var b strings.Builder
	for i := start + 1; i < len(query); i++ {
		ch := query[i]
		if clickHouseEscapes && ch == '\\' {
			if i+1 >= len(query) {
				return "", 0, fmt.Errorf("unterminated ClickHouse quoted identifier")
			}
			next := query[i+1]
			// Our ClickHouse identifier renderer escapes backslash and
			// the delimiter. Decode these exactly, and reject other
			// escapes rather than compare an ambiguous object name to
			// the live database allowlist.
			if next != '\\' && next != quote {
				return "", 0, fmt.Errorf("unsupported backslash escape in ClickHouse quoted identifier")
			}
			b.WriteByte(next)
			i++
			continue
		}
		if rejectBackslashQuote && ch == '\\' && i+1 < len(query) {
			if query[i+1] == quote {
				return "", 0, fmt.Errorf("ambiguous backslash escape inside double-quoted token")
			}
			if query[i+1] == '\\' {
				b.WriteByte('\\')
				b.WriteByte('\\')
				i++
				continue
			}
		}
		if ch == quote {
			if i+1 < len(query) && query[i+1] == quote {
				b.WriteByte(quote)
				i++
				continue
			}
			return b.String(), i + 1, nil
		}
		b.WriteByte(ch)
	}
	return "", 0, fmt.Errorf("unterminated quoted identifier")
}

// ExtractQueryTableRefs returns the dotted upstream table references mentioned
// in a read-only SELECT/WITH query while excluding CTE names defined within the
// query. It strips comments and string literals before parsing.
func ExtractQueryTableRefs(query string) []string {
	parsed, err := ExtractQueryTableRefsForDialect(query, "")
	if err != nil {
		return nil
	}
	refs := make([]string, 0, len(parsed))
	for _, ref := range parsed {
		refs = append(refs, ref.String())
	}
	return refs
}

// ExtractQueryTableRefsForDialect tokenizes query according to dialect
// ("postgres", "mysql", or "" for generic) and returns all referenced tables
// and table-valued functions while excluding CTE names scoped to the query.
func ExtractQueryTableRefsForDialect(query, dialect string) ([]QueryTableRef, error) {
	tokens, err := tokenizeSQL(query, dialect)
	if err != nil {
		return nil, err
	}
	refs := make([]QueryTableRef, 0, 4)
	if err := parseQueryTokens(tokens, map[string]struct{}{}, &refs); err != nil {
		return nil, err
	}
	return refs, nil
}

func parseQueryTokens(tokens []sqlToken, cteNames map[string]struct{}, refs *[]QueryTableRef) error {
	if len(tokens) == 0 {
		return nil
	}
	if isDisallowedStatementStart(tokens[0]) {
		return fmt.Errorf("statement keyword %q is not allowed in read-only live queries", tokens[0].upper)
	}

	hasSelect := false
	i := 0
	for i < len(tokens) {
		tok := tokens[i]

		if tok.isKeyword("WITH") && !hasSelect {
			if next, handled, err := parseWithClause(tokens, i, cteNames, refs); err != nil {
				return err
			} else if handled {
				i = next
				continue
			}
		}

		if tok.isKeyword("SELECT") {
			hasSelect = true
			i++
			continue
		}

		if tok.kind == tokLParen {
			endIdx, err := findMatchingParen(tokens, i)
			if err != nil {
				return err
			}
			if err := parseQueryTokens(tokens[i+1:endIdx], copyStringSet(cteNames), refs); err != nil {
				return err
			}
			i = endIdx + 1
			continue
		}

		if tok.isKeyword("FROM") && hasSelect {
			i++
			if err := parseFromClause(tokens, &i, cteNames, refs); err != nil {
				return err
			}
			continue
		}

		i++
	}
	return nil
}

func isDisallowedStatementStart(tok sqlToken) bool {
	if tok.kind != tokWord {
		return false
	}
	switch tok.upper {
	case "INSERT", "UPDATE", "DELETE", "MERGE", "REPLACE",
		"DROP", "ALTER", "CREATE", "TRUNCATE", "RENAME",
		"COPY", "GRANT", "REVOKE", "CALL", "DO", "EXECUTE",
		"PREPARE", "DEALLOCATE", "LOCK", "VACUUM":
		return true
	default:
		return false
	}
}

func parseWithClause(tokens []sqlToken, start int, cteNames map[string]struct{}, refs *[]QueryTableRef) (int, bool, error) {
	i := start + 1
	if i < len(tokens) && tokens[i].isKeyword("RECURSIVE") {
		i++
	}
	parsedAny := false
	for i < len(tokens) {
		if !tokens[i].isIdent() {
			if !parsedAny {
				return start, false, nil
			}
			return i, true, nil
		}
		cteName := strings.ToLower(tokens[i].val)
		i++

		// Optional column list: cte_name(c1, c2)
		if i < len(tokens) && tokens[i].kind == tokLParen {
			endCols, err := findMatchingParen(tokens, i)
			if err != nil {
				return 0, false, err
			}
			i = endCols + 1
		}

		if i >= len(tokens) || !tokens[i].isKeyword("AS") {
			if !parsedAny {
				return start, false, nil
			}
			return 0, false, fmt.Errorf("expected AS in CTE definition for %q", cteName)
		}
		i++

		// Optional PostgreSQL 12+ [NOT] MATERIALIZED
		if i < len(tokens) && tokens[i].isKeyword("NOT") && i+1 < len(tokens) && tokens[i+1].isKeyword("MATERIALIZED") {
			i += 2
		} else if i < len(tokens) && tokens[i].isKeyword("MATERIALIZED") {
			i++
		}

		if i >= len(tokens) || tokens[i].kind != tokLParen {
			if !parsedAny {
				return start, false, nil
			}
			return 0, false, fmt.Errorf("expected parenthesized query in CTE definition for %q", cteName)
		}
		endBody, err := findMatchingParen(tokens, i)
		if err != nil {
			return 0, false, err
		}
		// Register CTE before parsing its body so recursive CTEs recognize self-references.
		cteNames[cteName] = struct{}{}
		parsedAny = true

		if err := parseQueryTokens(tokens[i+1:endBody], copyStringSet(cteNames), refs); err != nil {
			return 0, false, err
		}
		i = endBody + 1

		if i < len(tokens) && tokens[i].kind == tokComma {
			i++
			continue
		}
		break
	}
	return i, parsedAny, nil
}

var safeAnalyticalTableFunctions = map[string]struct{}{
	"unnest":                    {},
	"generate_series":           {},
	"generate_subscripts":       {},
	"json_array_elements":       {},
	"json_array_elements_text":  {},
	"jsonb_array_elements":      {},
	"jsonb_array_elements_text": {},
	"json_each":                 {},
	"json_each_text":            {},
	"jsonb_each":                {},
	"jsonb_each_text":           {},
	"json_object_keys":          {},
	"jsonb_object_keys":         {},
	"json_to_record":            {},
	"json_to_recordset":         {},
	"jsonb_to_record":           {},
	"jsonb_to_recordset":        {},
	"json_populate_record":      {},
	"json_populate_recordset":   {},
	"jsonb_populate_record":     {},
	"jsonb_populate_recordset":  {},
	"json_tree":                 {},
	"json_table":                {},
	"xmltable":                  {},
	"string_to_table":           {},
	"regexp_split_to_table":     {},
	"regexp_matches":            {},
	"numbers":                   {},
	"arrayjoin":                 {},
}

func isSafeAnalyticalTableFunction(parts []string) bool {
	if len(parts) == 1 {
		_, ok := safeAnalyticalTableFunctions[strings.ToLower(parts[0])]
		return ok
	}
	if len(parts) == 2 && strings.EqualFold(parts[0], "pg_catalog") {
		_, ok := safeAnalyticalTableFunctions[strings.ToLower(parts[1])]
		return ok
	}
	return false
}

func parseFromClause(tokens []sqlToken, idx *int, cteNames map[string]struct{}, refs *[]QueryTableRef) error {
	for *idx < len(tokens) {
		tok := tokens[*idx]
		if tok.kind == tokRParen || tok.kind == tokSemicolon || isFromTerminatorKeyword(tok) {
			return nil
		}

		for *idx < len(tokens) && (tokens[*idx].isKeyword("LATERAL") || tokens[*idx].isKeyword("ONLY")) {
			*idx++
		}
		if *idx >= len(tokens) {
			return fmt.Errorf("unexpected end of FROM clause")
		}

		if tokens[*idx].kind == tokLParen {
			endIdx, err := findMatchingParen(tokens, *idx)
			if err != nil {
				return err
			}
			inner := tokens[*idx+1 : endIdx]
			if startsAsQueryOrParenSubquery(inner) {
				if err := parseQueryTokens(inner, copyStringSet(cteNames), refs); err != nil {
					return err
				}
			} else {
				innerIdx := 0
				if err := parseFromClause(inner, &innerIdx, copyStringSet(cteNames), refs); err != nil {
					return err
				}
			}
			*idx = endIdx + 1
			if err := skipTableFactorSuffix(tokens, idx); err != nil {
				return err
			}
		} else if tokens[*idx].isIdent() {
			parts := []string{tokens[*idx].val}
			*idx++
			for *idx+1 < len(tokens) && tokens[*idx].kind == tokDot && tokens[*idx+1].isIdent() {
				parts = append(parts, tokens[*idx+1].val)
				*idx += 2
			}
			if *idx < len(tokens) && tokens[*idx].kind == tokLParen {
				// Table-valued function in FROM clause: allow pure in-memory expansion
				// helpers while still recording unknown/unsafe functions (e.g. pg_read_file,
				// dblink) for allowlist rejection, and always scan inside arguments for nested queries.
				if !isSafeAnalyticalTableFunction(parts) {
					*refs = append(*refs, QueryTableRef{Parts: parts})
				}
				endArgs, err := findMatchingParen(tokens, *idx)
				if err != nil {
					return err
				}
				if err := parseQueryTokens(tokens[*idx+1:endArgs], copyStringSet(cteNames), refs); err != nil {
					return err
				}
				*idx = endArgs + 1
				if *idx+1 < len(tokens) && tokens[*idx].isKeyword("WITH") && tokens[*idx+1].isKeyword("ORDINALITY") {
					*idx += 2
				}
			} else if len(parts) == 1 {
				if _, isCTE := cteNames[strings.ToLower(parts[0])]; !isCTE {
					*refs = append(*refs, QueryTableRef{Parts: parts})
				}
			} else {
				*refs = append(*refs, QueryTableRef{Parts: parts})
			}
			if err := skipTableFactorSuffix(tokens, idx); err != nil {
				return err
			}
		} else {
			return fmt.Errorf("unexpected token %q in FROM clause", tokens[*idx].val)
		}

		// Handle ON / USING / comma / JOIN separators after this table factor.
		for *idx < len(tokens) {
			cur := tokens[*idx]
			if cur.kind == tokComma {
				*idx++
				break
			}
			if cur.isKeyword("ON") {
				*idx++
				if err := skipJoinCondition(tokens, idx, cteNames, refs); err != nil {
					return err
				}
				continue
			}
			if cur.isKeyword("USING") {
				*idx++
				if *idx < len(tokens) && tokens[*idx].kind == tokLParen {
					endUsing, err := findMatchingParen(tokens, *idx)
					if err != nil {
						return err
					}
					*idx = endUsing + 1
				}
				continue
			}
			if isJoinKeyword(cur) {
				for *idx < len(tokens) && isJoinKeyword(tokens[*idx]) {
					*idx++
				}
				break
			}
			return nil
		}
	}
	return nil
}

func startsAsQueryOrParenSubquery(tokens []sqlToken) bool {
	for _, tok := range tokens {
		if tok.kind == tokLParen {
			continue
		}
		return tok.isKeyword("SELECT") || tok.isKeyword("WITH") || tok.isKeyword("VALUES")
	}
	return false
}

func skipTableFactorSuffix(tokens []sqlToken, idx *int) error {
	for *idx < len(tokens) {
		tok := tokens[*idx]
		if tok.isKeyword("TABLESAMPLE") {
			*idx++
			if *idx < len(tokens) && tokens[*idx].isIdent() {
				*idx++
			}
			if *idx < len(tokens) && tokens[*idx].kind == tokLParen {
				endIdx, err := findMatchingParen(tokens, *idx)
				if err != nil {
					return err
				}
				*idx = endIdx + 1
			}
			if *idx < len(tokens) && tokens[*idx].isKeyword("REPEATABLE") {
				*idx++
				if *idx < len(tokens) && tokens[*idx].kind == tokLParen {
					endIdx, err := findMatchingParen(tokens, *idx)
					if err != nil {
						return err
					}
					*idx = endIdx + 1
				}
			}
			continue
		}
		if (tok.isKeyword("USE") || tok.isKeyword("IGNORE") || tok.isKeyword("FORCE")) &&
			*idx+1 < len(tokens) && (tokens[*idx+1].isKeyword("INDEX") || tokens[*idx+1].isKeyword("KEY")) {
			*idx += 2
			if *idx < len(tokens) && tokens[*idx].isKeyword("FOR") {
				*idx++
				if *idx < len(tokens) && (tokens[*idx].isKeyword("JOIN") || tokens[*idx].isKeyword("ORDER") || tokens[*idx].isKeyword("GROUP")) {
					*idx++
					if *idx < len(tokens) && tokens[*idx].isKeyword("BY") {
						*idx++
					}
				}
			}
			if *idx < len(tokens) && tokens[*idx].kind == tokLParen {
				endIdx, err := findMatchingParen(tokens, *idx)
				if err != nil {
					return err
				}
				*idx = endIdx + 1
			}
			continue
		}
		if tok.isKeyword("AS") {
			*idx++
			if *idx < len(tokens) && tokens[*idx].isIdent() {
				*idx++
				if *idx < len(tokens) && tokens[*idx].kind == tokLParen {
					endIdx, err := findMatchingParen(tokens, *idx)
					if err != nil {
						return err
					}
					*idx = endIdx + 1
				}
			}
			continue
		}
		if tok.isIdent() && !isJoinKeyword(tok) && !isFromTerminatorKeyword(tok) && !tok.isKeyword("ON") && !tok.isKeyword("USING") {
			*idx++
			if *idx < len(tokens) && tokens[*idx].kind == tokLParen {
				endIdx, err := findMatchingParen(tokens, *idx)
				if err != nil {
					return err
				}
				*idx = endIdx + 1
			}
			continue
		}
		break
	}
	return nil
}

func skipJoinCondition(tokens []sqlToken, idx *int, cteNames map[string]struct{}, refs *[]QueryTableRef) error {
	for *idx < len(tokens) {
		tok := tokens[*idx]
		if tok.kind == tokComma || tok.kind == tokRParen || tok.kind == tokSemicolon || isJoinKeyword(tok) || isFromTerminatorKeyword(tok) {
			return nil
		}
		if tok.kind == tokLParen {
			endIdx, err := findMatchingParen(tokens, *idx)
			if err != nil {
				return err
			}
			if err := parseQueryTokens(tokens[*idx+1:endIdx], copyStringSet(cteNames), refs); err != nil {
				return err
			}
			*idx = endIdx + 1
			continue
		}
		*idx++
	}
	return nil
}

func findMatchingParen(tokens []sqlToken, openIdx int) (int, error) {
	depth := 0
	for i := openIdx; i < len(tokens); i++ {
		switch tokens[i].kind {
		case tokLParen:
			depth++
		case tokRParen:
			depth--
			if depth == 0 {
				return i, nil
			}
		}
	}
	return 0, fmt.Errorf("unbalanced parentheses in SQL query")
}

func isJoinKeyword(tok sqlToken) bool {
	if tok.kind != tokWord {
		return false
	}
	switch tok.upper {
	case "JOIN", "INNER", "LEFT", "RIGHT", "FULL", "OUTER", "CROSS", "NATURAL", "STRAIGHT_JOIN":
		return true
	default:
		return false
	}
}

func isFromTerminatorKeyword(tok sqlToken) bool {
	if tok.kind != tokWord {
		return false
	}
	switch tok.upper {
	case "WHERE", "GROUP", "HAVING", "WINDOW", "QUALIFY", "ORDER", "LIMIT",
		"OFFSET", "FETCH", "FOR", "UNION", "INTERSECT", "EXCEPT", "INTO",
		"LOCK", "RETURNING", "SET":
		return true
	default:
		return false
	}
}

func copyStringSet(src map[string]struct{}) map[string]struct{} {
	dst := make(map[string]struct{}, len(src))
	for k := range src {
		dst[k] = struct{}{}
	}
	return dst
}

// InspectReadOnlyQueryScanSafety checks whether a read-only SQL query includes
// filtering (WHERE), an inner row bound (LIMIT/FETCH), or full-scan operations
// (aggregations, GROUP BY, ORDER BY, DISTINCT, JOIN, set operations, or windows).
func InspectReadOnlyQueryScanSafety(sqlText, dialect string) (hasWhere bool, hasInnerLimit bool, hasFullScanOp bool, err error) {
	tokens, err := tokenizeSQL(sqlText, dialect)
	if err != nil {
		return false, false, false, err
	}
	for i, tok := range tokens {
		if tok.isKeyword("WHERE") {
			hasWhere = true
		}
		if tok.isKeyword("LIMIT") || tok.isKeyword("FETCH") {
			hasInnerLimit = true
		}
		if tok.kind == tokWord {
			switch tok.upper {
			case "GROUP", "ORDER", "DISTINCT", "JOIN", "UNION", "INTERSECT", "EXCEPT", "HAVING", "WINDOW", "OVER":
				hasFullScanOp = true
			}
		}
		if tok.isIdent() && i+1 < len(tokens) && tokens[i+1].kind == tokLParen {
			switch strings.ToLower(tok.val) {
			case "count", "sum", "avg", "min", "max", "stddev", "variance",
				"percentile_cont", "percentile_disc", "string_agg", "group_concat", "array_agg", "json_agg":
				hasFullScanOp = true
			}
		}
	}
	return hasWhere, hasInnerLimit, hasFullScanOp, nil
}
