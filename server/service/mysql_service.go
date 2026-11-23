package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
)

type MySQLSourceConfig struct {
	Host         string           `json:"host"`
	Port         int              `json:"port"`
	DatabaseName string           `json:"database_name"`
	TLSMode      string           `json:"tls_mode"`
	Username     string           `json:"username"`
	Allowlist    []AllowlistEntry `json:"allowlist"`
}

type MySQLCredential struct {
	Password string `json:"password"`
}

func ParseMySQLSourceConfig(sourceConfig *domain.SourceConfig) (MySQLSourceConfig, error) {
	if sourceConfig == nil {
		return MySQLSourceConfig{}, fmt.Errorf("source config does not exist")
	}
	var cfg MySQLSourceConfig
	if err := decodeStrictJSON([]byte(sourceConfig.ConfigJSON), &cfg); err != nil {
		return MySQLSourceConfig{}, fmt.Errorf("failed to parse mysql source config: %w", err)
	}
	if err := validateMySQLConfig(cfg); err != nil {
		return MySQLSourceConfig{}, err
	}
	allowlist, err := ValidateAllowlist(cfg.Allowlist)
	if err != nil {
		return MySQLSourceConfig{}, err
	}
	cfg.Allowlist = allowlist
	return cfg, nil
}

func OpenMySQLConnection(ctx context.Context, sourceConfig *domain.SourceConfig, authSecret string) (*sql.DB, error) {
	cfg, err := ParseMySQLSourceConfig(sourceConfig)
	if err != nil {
		return nil, err
	}
	var credential MySQLCredential
	if err := DecryptCredential(sourceConfig.CredentialCiphertext, authSecret, &credential); err != nil {
		return nil, fmt.Errorf("credential decryption failed: %w", err)
	}
	return openMySQLDBWithConfig(ctx, cfg, credential.Password)
}

func openMySQLDBWithConfig(ctx context.Context, cfg MySQLSourceConfig, password string) (*sql.DB, error) {
	if strings.TrimSpace(password) == "" {
		return nil, fmt.Errorf("mysql credential password is empty")
	}

	mysqlCfg := mysql.NewConfig()
	mysqlCfg.User = cfg.Username
	mysqlCfg.Passwd = password
	mysqlCfg.Net = "tcp"
	mysqlCfg.Addr = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	mysqlCfg.DBName = cfg.DatabaseName
	mysqlCfg.TLSConfig = map[string]string{
		"disabled":        "false",
		"preferred":       "preferred",
		"verify_identity": "true",
		"skip_verify":     "skip-verify",
	}[cfg.TLSMode]
	mysqlCfg.ParseTime = true
	mysqlCfg.Timeout = 10 * time.Second
	mysqlCfg.ReadTimeout = 5 * time.Minute
	mysqlCfg.WriteTimeout = 30 * time.Second
	mysqlCfg.Params = map[string]string{
		"charset":   "utf8mb4",
		"collation": "utf8mb4_unicode_ci",
	}
	mysqlCfg.DialFunc = newSafeDialContext(mysqlCfg.Timeout, configuredSourceAllowedCIDRs())

	connector, err := mysql.NewConnector(mysqlCfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create MySQL connector: %w", err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(2 * time.Minute)
	db.SetConnMaxLifetime(15 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		closeErr := db.Close()
		return nil, errors.Join(fmt.Errorf("connection test failed: %w", err), closeErr)
	}
	return db, nil
}

const mysqlDiscoverObjectsSQL = `SELECT table_schema,
       table_name,
       CASE WHEN UPPER(table_type) LIKE '%VIEW%' THEN 'view' ELSE 'table' END AS kind
FROM information_schema.tables
WHERE table_schema = COALESCE(NULLIF(DATABASE(), ''), ?)
ORDER BY table_schema, table_name
LIMIT 500`

func DiscoverMySQLObjects(ctx context.Context, req SourceConfigRequest) ([]AllowlistEntry, error) {
	var cfg MySQLSourceConfig
	if req.ConfigProvided {
		if err := decodeStrictJSON(req.RawConfig, &cfg); err != nil {
			return nil, fmt.Errorf("invalid mysql config: %w", err)
		}
	} else if req.Existing != nil {
		if err := decodeStrictJSON([]byte(req.Existing.ConfigJSON), &cfg); err != nil {
			return nil, fmt.Errorf("failed to parse existing mysql config: %w", err)
		}
	} else {
		return nil, fmt.Errorf("mysql config is required")
	}
	if err := validateMySQLConfig(cfg); err != nil {
		return nil, err
	}
	password, err := resolveDiscoveryPassword(req)
	if err != nil {
		return nil, err
	}

	discoverCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	db, err := openMySQLDBWithConfig(discoverCtx, cfg, password)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.QueryContext(discoverCtx, mysqlDiscoverObjectsSQL, cfg.DatabaseName)
	if err != nil {
		return nil, fmt.Errorf("failed to list upstream objects: %w", err)
	}
	defer rows.Close()

	objects := make([]AllowlistEntry, 0, 32)
	for rows.Next() {
		var entry AllowlistEntry
		if err := rows.Scan(&entry.Schema, &entry.Name, &entry.Kind); err != nil {
			return nil, fmt.Errorf("failed to scan upstream object: %w", err)
		}
		objects = append(objects, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed while reading upstream objects: %w", err)
	}
	return objects, nil
}

func (s *SourceService) TestMySQLConnection(ctx context.Context, sourceID, authSecret string) (result SourceTestResult) {
	sourceConfig, err := s.findSourceConfig(ctx, sourceID)
	if err != nil {
		return SourceTestResult{Success: false, Error: err.Error()}
	}

	mysqlDB, err := OpenMySQLConnection(ctx, sourceConfig, authSecret)
	if err != nil {
		return SourceTestResult{Success: false, Error: err.Error()}
	}
	defer finalizeTestedConnectionClose(&result, mysqlDB)

	cfg, err := ParseMySQLSourceConfig(sourceConfig)
	if err != nil {
		return SourceTestResult{Success: false, Error: err.Error()}
	}
	validated := make([]SourceObjectTestFact, 0, len(cfg.Allowlist))
	for _, entry := range cfg.Allowlist {
		exists, err := s.checkMySQLObjectExists(ctx, mysqlDB, entry)
		if err != nil {
			return SourceTestResult{Success: false, Error: fmt.Sprintf("failed to inspect %s.%s: %v", entry.Schema, entry.Name, err), Objects: validated}
		}
		validated = append(validated, SourceObjectTestFact{
			Schema: entry.Schema, Name: entry.Name, Kind: entry.Kind, Exists: exists,
		})
	}

	return SourceTestResult{Success: true, Objects: validated}
}

func splitMySQLCatalogAndSchema(schema string) (catalog, dbSchema string) {
	parts := strings.Split(schema, ".")
	if len(parts) == 2 && strings.TrimSpace(parts[0]) != "" && strings.TrimSpace(parts[1]) != "" {
		return parts[0], parts[1]
	}
	return "", schema
}

func scanMySQLShowColumns(ctx context.Context, db *sql.DB, qualified string) ([]LiveColumn, error) {
	rows, err := db.QueryContext(ctx, "SHOW COLUMNS FROM "+qualified)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if len(cols) < 2 {
		return nil, fmt.Errorf("unexpected SHOW COLUMNS column count: %d", len(cols))
	}
	out := make([]LiveColumn, 0, 16)
	for rows.Next() {
		vals := make([]interface{}, len(cols))
		ptrs := make([]interface{}, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		out = append(out, LiveColumn{
			Name:         mysqlMetaValueString(vals[0]),
			DeclaredType: mysqlMetaValueString(vals[1]),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func mysqlMetaValueString(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(t)
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

func (s *SourceService) FetchMySQLLiveObjectMetadata(ctx context.Context, sourceConfig *domain.SourceConfig, authSecret string, object SourceObjectRef) (*LiveObjectMetadata, error) {
	mysqlDB, cached, err := s.getOrOpenLivePool(ctx, sourceConfig, authSecret, OpenMySQLConnection)
	if err != nil {
		return nil, err
	}
	if !cached {
		defer mysqlDB.Close()
	}

	catalog, dbSchema := splitMySQLCatalogAndSchema(object.Schema)
	columnRows, err := mysqlDB.QueryContext(ctx,
		`SELECT column_name, data_type FROM information_schema.columns
		 WHERE table_schema = ? AND table_name = ? ORDER BY ordinal_position`,
		dbSchema, object.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to read upstream column metadata: %w", err)
	}
	columns := make([]LiveColumn, 0, 16)
	for columnRows.Next() {
		var name, declaredType string
		if err := columnRows.Scan(&name, &declaredType); err != nil {
			columnRows.Close()
			return nil, fmt.Errorf("failed to scan upstream column metadata: %w", err)
		}
		columns = append(columns, LiveColumn{Name: name, DeclaredType: declaredType})
	}
	closeErr := columnRows.Close()
	if err := columnRows.Err(); err != nil {
		return nil, fmt.Errorf("failed while reading upstream column metadata: %w", err)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("failed to close upstream column metadata rows: %w", closeErr)
	}
	if len(columns) == 0 && catalog != "" {
		if qualified, qErr := qualifyUpstreamObject(object.Schema, object.Name, quoteMySQLIdentifier); qErr == nil {
			if showCols, showErr := scanMySQLShowColumns(ctx, mysqlDB, qualified); showErr == nil {
				columns = showCols
			}
		}
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("upstream object %s.%s does not exist or exposes no columns", object.Schema, object.Name)
	}

	var estimate sql.NullInt64
	estimateErr := mysqlDB.QueryRowContext(ctx,
		`SELECT table_rows FROM information_schema.tables WHERE table_schema = ? AND table_name = ?`,
		dbSchema, object.Name).Scan(&estimate)
	if estimateErr != nil {
		if errors.Is(estimateErr, sql.ErrNoRows) {
			if catalog == "" {
				return nil, fmt.Errorf("upstream object %s.%s does not exist", object.Schema, object.Name)
			}
		} else {
			// A failed estimate must surface as an error, not silently become the
			// structural fact row_count_estimate=0.
			return nil, fmt.Errorf("failed to estimate row count for %s.%s: %w", object.Schema, object.Name, estimateErr)
		}
	}
	if !estimate.Valid || estimate.Int64 < 0 {
		estimate.Int64 = 0
	}

	primaryKeys, indexedCols, partitionKeys := fetchMySQLObjectKeyMetadata(ctx, mysqlDB, dbSchema, object.Name, columns)
	return &LiveObjectMetadata{
		Columns:          columns,
		RowCountEstimate: estimate.Int64,
		PrimaryKeys:      primaryKeys,
		IndexedColumns:   indexedCols,
		PartitionKeys:    partitionKeys,
	}, nil
}

const mysqlIndexedColumnsSQL = `SELECT column_name, index_name
FROM information_schema.statistics
WHERE table_schema = ? AND table_name = ?
ORDER BY (index_name = 'PRIMARY') DESC, index_name, seq_in_index`

const mysqlPartitionKeysSQL = `SELECT DISTINCT partition_expression
FROM information_schema.partitions
WHERE table_schema = ? AND table_name = ? AND partition_expression IS NOT NULL AND partition_expression != ''`

func fetchMySQLObjectKeyMetadata(ctx context.Context, mysqlDB *sql.DB, schema, name string, columns []LiveColumn) (primaryKeys, indexedCols, partitionKeys []string) {
	idxRows, err := mysqlDB.QueryContext(ctx, mysqlIndexedColumnsSQL, schema, name)
	if err == nil {
		for idxRows.Next() {
			var colName, idxName string
			if scanErr := idxRows.Scan(&colName, &idxName); scanErr == nil && colName != "" {
				indexedCols = appendUniqueOrdered(indexedCols, colName)
				if strings.EqualFold(idxName, "PRIMARY") {
					primaryKeys = appendUniqueOrdered(primaryKeys, colName)
				}
			}
		}
		_ = idxRows.Close()
	}

	partRows, err := mysqlDB.QueryContext(ctx, mysqlPartitionKeysSQL, schema, name)
	if err == nil {
		var exprs []string
		for partRows.Next() {
			var expr sql.NullString
			if scanErr := partRows.Scan(&expr); scanErr == nil && expr.Valid && strings.TrimSpace(expr.String) != "" {
				exprs = append(exprs, expr.String)
			}
		}
		_ = partRows.Close()
		partitionKeys = extractPartitionKeyColumns(exprs, columns)
	}
	return primaryKeys, indexedCols, partitionKeys
}

func extractPartitionKeyColumns(exprs []string, columns []LiveColumn) []string {
	if len(exprs) == 0 || len(columns) == 0 {
		return nil
	}
	colMap := make(map[string]string, len(columns))
	for _, col := range columns {
		colMap[strings.ToLower(col.Name)] = col.Name
	}
	var out []string
	for _, expr := range exprs {
		parts := strings.FieldsFunc(expr, func(r rune) bool {
			return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_')
		})
		for _, part := range parts {
			if canonical, ok := colMap[strings.ToLower(part)]; ok {
				out = appendUniqueOrdered(out, canonical)
			}
		}
	}
	return out
}

type mysqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func applyMySQLSessionTimeout(ctx context.Context, conn mysqlExecer, timeoutSeconds int) error {
	candidates := []string{
		fmt.Sprintf("SET SESSION max_execution_time=%d", timeoutSeconds*1000),
		fmt.Sprintf("SET SESSION max_statement_time=%d", timeoutSeconds),
		fmt.Sprintf("SET SESSION query_timeout=%d", timeoutSeconds),
	}
	var lastErr error
	for _, stmt := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, stmt); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	log.Printf("mysql live query session timeout statement unsupported (%v); relying on context deadline", lastErr)
	return nil
}

func isMySQLReadOnlyTxUnsupportedError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, driver.ErrBadConn) {
		return false
	}
	lower := strings.ToLower(err.Error())
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1235, 1289, 1148, 3001:
			return true
		case 1064, 1105:
			if strings.Contains(lower, "syntax") ||
				strings.Contains(lower, "not support") ||
				strings.Contains(lower, "unsupported") ||
				strings.Contains(lower, "only support") ||
				strings.Contains(lower, "errcode = 2") ||
				strings.Contains(lower, "detailmessage") ||
				strings.Contains(lower, "read only") ||
				strings.Contains(lower, "transaction") {
				return true
			}
		}
	}
	if (strings.Contains(lower, "not support") || strings.Contains(lower, "unsupported") || strings.Contains(lower, "syntax error") || strings.Contains(lower, "errcode = 2")) &&
		(strings.Contains(lower, "transaction") || strings.Contains(lower, "read only") || strings.Contains(lower, "detailmessage")) {
		return true
	}
	return false
}

func beginMySQLReadOnlyTransaction(ctx context.Context, conn mysqlExecer) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := conn.ExecContext(ctx, "START TRANSACTION READ ONLY"); err != nil {
		if isMySQLReadOnlyTxUnsupportedError(err) {
			log.Printf("mysql live query read-only transaction unsupported (%v); relying on AST read-only validation", err)
			return false, nil
		}
		return false, fmt.Errorf("failed to begin read-only transaction: %w", err)
	}
	return true, nil
}

func (s *SourceService) ExecuteMySQLLiveQuery(ctx context.Context, sourceConfig *domain.SourceConfig, authSecret, sql string, timeoutSeconds, maxRows int) (*LiveQueryRows, error) {
	if timeoutSeconds < 1 {
		return nil, fmt.Errorf("timeout_seconds must be positive")
	}
	if maxRows < 1 {
		return nil, fmt.Errorf("max_rows must be positive")
	}
	mysqlDB, cached, err := s.getOrOpenLivePool(ctx, sourceConfig, authSecret, OpenMySQLConnection)
	if err != nil {
		return nil, err
	}
	if !cached {
		defer mysqlDB.Close()
	}

	queryCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	conn, err := mysqlDB.Conn(queryCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire upstream connection: %w", err)
	}
	defer conn.Close()

	if err := applyMySQLSessionTimeout(queryCtx, conn, timeoutSeconds); err != nil {
		return nil, fmt.Errorf("failed to set statement timeout: %w", err)
	}
	txStarted, err := beginMySQLReadOnlyTransaction(queryCtx, conn)
	if err != nil {
		return nil, err
	}
	if txStarted {
		defer func() {
			rollbackCtx, rollbackCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer rollbackCancel()
			_, _ = conn.ExecContext(rollbackCtx, "ROLLBACK")
		}()
	}

	wrapped := fmt.Sprintf("SELECT * FROM (%s) AS _oda_live_query LIMIT %d", sql, maxRows)
	rows, err := conn.QueryContext(queryCtx, wrapped)
	if err != nil {
		return nil, fmt.Errorf("live query execution failed: %w", err)
	}
	defer rows.Close()
	return scanLiveQueryRows(queryCtx, rows, "mysql", maxRows)
}

func quoteMySQLIdentifier(name string) (string, error) {
	if name == "" || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("empty MySQL identifier")
	}
	if strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("MySQL identifier contains NUL byte")
	}
	return "`" + strings.ReplaceAll(name, "`", "``") + "`", nil
}

func (s *SourceService) checkMySQLObjectExists(ctx context.Context, db *sql.DB, entry AllowlistEntry) (bool, error) {
	tableType, ok := map[string]string{"table": "BASE TABLE", "view": "VIEW"}[entry.Kind]
	if !ok {
		return false, fmt.Errorf("unsupported object kind %q", entry.Kind)
	}
	catalog, dbSchema := splitMySQLCatalogAndSchema(entry.Schema)
	if catalog != "" {
		qualified, err := qualifyUpstreamObject(entry.Schema, entry.Name, quoteMySQLIdentifier)
		if err != nil {
			return false, err
		}
		cols, err := scanMySQLShowColumns(ctx, db, qualified)
		if err == nil {
			return len(cols) > 0, nil
		}
		// Fall through to information_schema check when engine does not expose SHOW COLUMNS cleanly.
	}
	var count int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM information_schema.tables WHERE table_schema = ? AND table_name = ? AND table_type = ?`,
		dbSchema, entry.Name, tableType,
	).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}
