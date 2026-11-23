package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type PostgresSourceConfig struct {
	Host         string           `json:"host"`
	Port         int              `json:"port"`
	DatabaseName string           `json:"database_name"`
	SSLMode      string           `json:"ssl_mode"`
	Username     string           `json:"username"`
	Allowlist    []AllowlistEntry `json:"allowlist"`
}

type PostgresCredential struct {
	Password string `json:"password"`
}

// credentialEncryptionKey derives the AES key for datasource credentials
// with domain separation, so the same AUTH_SECRET never signs tokens and
// encrypts credentials with identical key material.
func credentialEncryptionKey(secret string) [32]byte {
	return sha256.Sum256([]byte("oda:datasource-credential-encryption:v1:" + secret))
}

func EncryptCredential(payload interface{}, authSecret string) ([]byte, error) {
	key := credentialEncryptionKey(authSecret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("failed to create AES cipher: %w", err)
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCM: %w", err)
	}

	nonce := make([]byte, aesGCM.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("failed to generate nonce: %w", err)
	}

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to encode credential payload: %w", err)
	}

	ciphertext := aesGCM.Seal(nonce, nonce, payloadJSON, nil)
	return ciphertext, nil
}

func DecryptCredential(ciphertext []byte, authSecret string, out interface{}) error {
	key := credentialEncryptionKey(authSecret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return fmt.Errorf("failed to create AES cipher: %w", err)
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("failed to create GCM: %w", err)
	}

	nonceSize := aesGCM.NonceSize()
	if len(ciphertext) < nonceSize {
		return fmt.Errorf("ciphertext too short")
	}

	nonce, ciphertextBody := ciphertext[:nonceSize], ciphertext[nonceSize:]
	plaintext, err := aesGCM.Open(nil, nonce, ciphertextBody, nil)
	if err != nil {
		return fmt.Errorf("decryption failed: %w", err)
	}
	if err := decodeStrictJSON(plaintext, out); err != nil {
		return fmt.Errorf("failed to parse credential payload: %w", err)
	}
	return nil
}

func ParsePostgresSourceConfig(sourceConfig *domain.SourceConfig) (PostgresSourceConfig, error) {
	if sourceConfig == nil {
		return PostgresSourceConfig{}, fmt.Errorf("source config does not exist")
	}
	var cfg PostgresSourceConfig
	if err := decodeStrictJSON([]byte(sourceConfig.ConfigJSON), &cfg); err != nil {
		return PostgresSourceConfig{}, fmt.Errorf("failed to parse postgres source config: %w", err)
	}
	if err := validatePostgresConfig(cfg); err != nil {
		return PostgresSourceConfig{}, err
	}
	allowlist, err := ValidateAllowlist(cfg.Allowlist)
	if err != nil {
		return PostgresSourceConfig{}, err
	}
	cfg.Allowlist = allowlist
	return cfg, nil
}

func OpenPostgresConnection(ctx context.Context, sourceConfig *domain.SourceConfig, authSecret string) (*sql.DB, error) {
	cfg, err := ParsePostgresSourceConfig(sourceConfig)
	if err != nil {
		return nil, err
	}
	var credential PostgresCredential
	if err := DecryptCredential(sourceConfig.CredentialCiphertext, authSecret, &credential); err != nil {
		return nil, fmt.Errorf("credential decryption failed: %w", err)
	}
	return openPostgresDBWithConfig(ctx, cfg, credential.Password)
}

func openPostgresDBWithConfig(ctx context.Context, cfg PostgresSourceConfig, password string) (*sql.DB, error) {
	if strings.TrimSpace(password) == "" {
		return nil, fmt.Errorf("postgres credential password is empty")
	}

	connURL := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.Username, password),
		Host:   net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Path:   cfg.DatabaseName,
	}
	q := connURL.Query()
	q.Set("sslmode", cfg.SSLMode)
	connURL.RawQuery = q.Encode()
	pgConfig, err := pgx.ParseConfig(connURL.String())
	if err != nil {
		return nil, fmt.Errorf("failed to parse PostgreSQL connection config: %w", err)
	}
	connectTimeout := pgConfig.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = 10 * time.Second
	}
	pgConfig.DialFunc = newSafeDialContext(connectTimeout, configuredSourceAllowedCIDRs())
	if pgConfig.RuntimeParams == nil {
		pgConfig.RuntimeParams = map[string]string{}
	}
	pgConfig.RuntimeParams["default_transaction_read_only"] = "on"

	db := stdlib.OpenDB(*pgConfig)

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

func resolveDiscoveryPassword(req SourceConfigRequest) (string, error) {
	if strings.TrimSpace(req.AuthSecret) == "" || len(req.AuthSecret) < 32 {
		return "", fmt.Errorf("AUTH_SECRET too short, cannot resolve source credentials")
	}
	type passwordPayload struct {
		Password string `json:"password"`
	}
	if req.CredentialProvided && len(req.RawCredential) > 0 {
		var cred passwordPayload
		if err := decodeStrictJSON(req.RawCredential, &cred); err != nil {
			return "", fmt.Errorf("invalid credential payload: %w", err)
		}
		if strings.TrimSpace(cred.Password) != "" {
			return cred.Password, nil
		}
	}
	if req.Existing != nil && len(req.Existing.CredentialCiphertext) > 0 {
		var cred passwordPayload
		if err := DecryptCredential(req.Existing.CredentialCiphertext, req.AuthSecret, &cred); err != nil {
			return "", fmt.Errorf("credential decryption failed: %w", err)
		}
		if strings.TrimSpace(cred.Password) != "" {
			return cred.Password, nil
		}
	}
	return "", fmt.Errorf("database credential password is required")
}

const postgresDiscoverObjectsSQL = `SELECT n.nspname,
       c.relname,
       CASE WHEN c.relkind IN ('v', 'm') THEN 'view' ELSE 'table' END AS kind
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')
  AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast')
  AND n.nspname NOT LIKE 'pg_temp%'
  AND n.nspname NOT LIKE 'pg_toast_temp%'
  AND pg_catalog.has_table_privilege(c.oid, 'SELECT')
ORDER BY n.nspname, c.relname
LIMIT 500`

func DiscoverPostgresObjects(ctx context.Context, req SourceConfigRequest) ([]AllowlistEntry, error) {
	var cfg PostgresSourceConfig
	if req.ConfigProvided {
		if err := decodeStrictJSON(req.RawConfig, &cfg); err != nil {
			return nil, fmt.Errorf("invalid postgres config: %w", err)
		}
	} else if req.Existing != nil {
		if err := decodeStrictJSON([]byte(req.Existing.ConfigJSON), &cfg); err != nil {
			return nil, fmt.Errorf("failed to parse existing postgres config: %w", err)
		}
	} else {
		return nil, fmt.Errorf("postgres config is required")
	}
	if err := validatePostgresConfig(cfg); err != nil {
		return nil, err
	}
	password, err := resolveDiscoveryPassword(req)
	if err != nil {
		return nil, err
	}

	discoverCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	db, err := openPostgresDBWithConfig(discoverCtx, cfg, password)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.QueryContext(discoverCtx, postgresDiscoverObjectsSQL)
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

// DiscoverUpstreamObjects connects directly with the provided (or stored)
// connection parameters and returns up to 500 readable tables/views so operators
// can select allowlist entries without typing them manually.
func (s *SourceService) DiscoverUpstreamObjects(ctx context.Context, sourceType domain.SourceType, req SourceConfigRequest) ([]AllowlistEntry, error) {
	switch sourceType {
	case domain.SourceTypePostgresConnection:
		return DiscoverPostgresObjects(ctx, req)
	case domain.SourceTypeMySQLConnection:
		return DiscoverMySQLObjects(ctx, req)
	case domain.SourceTypeClickHouseConnection:
		return s.DiscoverClickHouseObjects(ctx, req)
	default:
		return nil, fmt.Errorf("source type %s does not support upstream object discovery", sourceType)
	}
}

type AllowlistEntry struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
}

func ParseAllowlist(allowlistJSON string) ([]AllowlistEntry, error) {
	var entries []AllowlistEntry
	if err := decodeStrictJSON([]byte(allowlistJSON), &entries); err != nil {
		return nil, fmt.Errorf("failed to parse allowlist: %w", err)
	}
	return entries, nil
}

func (s *SourceService) TestPostgresConnection(ctx context.Context, sourceID, authSecret string) (result SourceTestResult) {
	sourceConfig, err := s.findSourceConfig(ctx, sourceID)
	if err != nil {
		return SourceTestResult{Success: false, Error: err.Error()}
	}

	pgDB, err := OpenPostgresConnection(ctx, sourceConfig, authSecret)
	if err != nil {
		return SourceTestResult{Success: false, Error: err.Error()}
	}
	defer finalizeTestedConnectionClose(&result, pgDB)

	cfg, err := ParsePostgresSourceConfig(sourceConfig)
	if err != nil {
		return SourceTestResult{Success: false, Error: err.Error()}
	}
	validated := make([]SourceObjectTestFact, 0, len(cfg.Allowlist))
	for _, entry := range cfg.Allowlist {
		exists, err := s.checkObjectExists(ctx, pgDB, entry)
		if err != nil {
			return SourceTestResult{Success: false, Error: fmt.Sprintf("failed to inspect %s.%s: %v", entry.Schema, entry.Name, err), Objects: validated}
		}
		validated = append(validated, SourceObjectTestFact{
			Schema: entry.Schema, Name: entry.Name, Kind: entry.Kind, Exists: exists,
		})
	}

	return SourceTestResult{Success: true, Objects: validated}
}

const postgresAttributeColumnsSQL = `SELECT a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod)
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relname = $2
  AND a.attnum > 0
  AND NOT a.attisdropped
  AND c.relkind IN ('r', 'p', 'v', 'm', 'f')
ORDER BY a.attnum`

const postgresRowEstimateSQL = `WITH RECURSIVE rel_tree AS (
	SELECT c.oid, c.relkind, c.reltuples
	FROM pg_catalog.pg_class c
	JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	WHERE n.nspname = $1 AND c.relname = $2
	UNION ALL
	SELECT child.oid, child.relkind, child.reltuples
	FROM pg_catalog.pg_inherits i
	JOIN rel_tree parent ON i.inhparent = parent.oid
	JOIN pg_catalog.pg_class child ON child.oid = i.inhrelid
)
SELECT COALESCE(SUM(CASE WHEN relkind = 'p' THEN 0 ELSE GREATEST(reltuples, 0) END), 0)::bigint
FROM rel_tree
HAVING COUNT(*) > 0`

const postgresIndexedColumnsSQL = `SELECT a.attname, bool_or(ix.indisprimary) AS is_pk
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_index ix ON ix.indrelid = c.oid
JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum = ANY(ix.indkey)
WHERE n.nspname = $1
  AND c.relname = $2
  AND a.attnum > 0
  AND NOT a.attisdropped
  AND ix.indisvalid
GROUP BY a.attname
ORDER BY bool_or(ix.indisprimary) DESC, MIN(a.attnum)`

const postgresPartitionKeysSQL = `SELECT a.attname
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_partitioned_table pt ON pt.partrelid = c.oid
CROSS JOIN LATERAL unnest(pt.partattrs::int2[]) WITH ORDINALITY AS p(attnum, pos)
JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum = p.attnum
WHERE n.nspname = $1
  AND c.relname = $2
  AND p.attnum > 0
  AND NOT a.attisdropped
ORDER BY p.pos`

func fetchPostgresObjectKeyMetadata(ctx context.Context, pgDB *sql.DB, schema, name string) (primaryKeys, indexedCols, partitionKeys []string) {
	idxRows, err := pgDB.QueryContext(ctx, postgresIndexedColumnsSQL, schema, name)
	if err == nil {
		for idxRows.Next() {
			var colName string
			var isPK bool
			if scanErr := idxRows.Scan(&colName, &isPK); scanErr == nil && colName != "" {
				indexedCols = appendUniqueOrdered(indexedCols, colName)
				if isPK {
					primaryKeys = appendUniqueOrdered(primaryKeys, colName)
				}
			}
		}
		_ = idxRows.Close()
	}

	partRows, err := pgDB.QueryContext(ctx, postgresPartitionKeysSQL, schema, name)
	if err == nil {
		for partRows.Next() {
			var colName string
			if scanErr := partRows.Scan(&colName); scanErr == nil && colName != "" {
				partitionKeys = appendUniqueOrdered(partitionKeys, colName)
			}
		}
		_ = partRows.Close()
	}
	return primaryKeys, indexedCols, partitionKeys
}

func appendUniqueOrdered(list []string, item string) []string {
	for _, existing := range list {
		if strings.EqualFold(existing, item) {
			return list
		}
	}
	return append(list, item)
}

func scanPostgresColumns(columnRows *sql.Rows) ([]LiveColumn, error) {
	columns := make([]LiveColumn, 0, 16)
	for columnRows.Next() {
		var name, declaredType string
		if err := columnRows.Scan(&name, &declaredType); err != nil {
			_ = columnRows.Close()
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
	return columns, nil
}

func (s *SourceService) FetchPostgresLiveObjectMetadata(ctx context.Context, sourceConfig *domain.SourceConfig, authSecret string, object SourceObjectRef) (*LiveObjectMetadata, error) {
	pgDB, cached, err := s.getOrOpenLivePool(ctx, sourceConfig, authSecret, OpenPostgresConnection)
	if err != nil {
		return nil, err
	}
	if !cached {
		defer pgDB.Close()
	}

	columnRows, err := pgDB.QueryContext(ctx,
		`SELECT column_name, data_type FROM information_schema.columns
		 WHERE table_schema = $1 AND table_name = $2 ORDER BY ordinal_position`,
		object.Schema, object.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to read upstream column metadata: %w", err)
	}
	columns, err := scanPostgresColumns(columnRows)
	if err != nil {
		return nil, err
	}
	if len(columns) == 0 {
		// information_schema.columns omits PostgreSQL materialized views (relkind='m').
		attrRows, attrErr := pgDB.QueryContext(ctx, postgresAttributeColumnsSQL, object.Schema, object.Name)
		if attrErr != nil {
			return nil, fmt.Errorf("failed to read upstream attribute metadata: %w", attrErr)
		}
		columns, err = scanPostgresColumns(attrRows)
		if err != nil {
			return nil, err
		}
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("upstream object %s.%s does not exist or exposes no columns", object.Schema, object.Name)
	}

	var estimate int64
	estimateErr := pgDB.QueryRowContext(ctx, postgresRowEstimateSQL, object.Schema, object.Name).Scan(&estimate)
	if estimateErr != nil {
		if errors.Is(estimateErr, sql.ErrNoRows) {
			return nil, fmt.Errorf("upstream object %s.%s does not exist", object.Schema, object.Name)
		}
		// A failed estimate must surface as an error, not silently become the
		// structural fact row_count_estimate=0.
		return nil, fmt.Errorf("failed to estimate row count for %s.%s: %w", object.Schema, object.Name, estimateErr)
	}

	primaryKeys, indexedCols, partitionKeys := fetchPostgresObjectKeyMetadata(ctx, pgDB, object.Schema, object.Name)
	return &LiveObjectMetadata{
		Columns:          columns,
		RowCountEstimate: estimate,
		PrimaryKeys:      primaryKeys,
		IndexedColumns:   indexedCols,
		PartitionKeys:    partitionKeys,
	}, nil
}

func (s *SourceService) ExecutePostgresLiveQuery(ctx context.Context, sourceConfig *domain.SourceConfig, authSecret, sql string, timeoutSeconds, maxRows int) (*LiveQueryRows, error) {
	if timeoutSeconds < 1 {
		return nil, fmt.Errorf("timeout_seconds must be positive")
	}
	if maxRows < 1 {
		return nil, fmt.Errorf("max_rows must be positive")
	}
	pgDB, cached, err := s.getOrOpenLivePool(ctx, sourceConfig, authSecret, OpenPostgresConnection)
	if err != nil {
		return nil, err
	}
	if !cached {
		defer pgDB.Close()
	}

	queryCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	conn, err := pgDB.Conn(queryCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire upstream connection: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(queryCtx, "BEGIN TRANSACTION READ ONLY"); err != nil {
		return nil, fmt.Errorf("failed to begin read-only transaction: %w", err)
	}
	defer func() {
		rollbackCtx, rollbackCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer rollbackCancel()
		_, _ = conn.ExecContext(rollbackCtx, "ROLLBACK")
	}()

	if _, err := conn.ExecContext(queryCtx, fmt.Sprintf("SET LOCAL statement_timeout = %d", timeoutSeconds*1000)); err != nil {
		return nil, fmt.Errorf("failed to set statement timeout: %w", err)
	}

	wrapped := fmt.Sprintf("SELECT * FROM (%s) AS _oda_live_query LIMIT %d", sql, maxRows)
	rows, err := conn.QueryContext(queryCtx, wrapped)
	if err != nil {
		return nil, fmt.Errorf("live query execution failed: %w", err)
	}
	defer rows.Close()
	return scanLiveQueryRows(queryCtx, rows, "postgres", maxRows)
}

func quotePGIdentifier(name string) (string, error) {
	if name == "" || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("empty PostgreSQL identifier")
	}
	if strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("PostgreSQL identifier contains NUL byte")
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`, nil
}

func (s *SourceService) findSourceConfig(ctx context.Context, sourceID string) (*domain.SourceConfig, error) {
	return s.SourceConfigRepo.GetBySourceID(ctx, sourceID)
}

func postgresCheckObjectExistsSQL(kind string) (string, error) {
	switch kind {
	case "table":
		return `SELECT COUNT(1) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p', 'f')`, nil
	case "view":
		return `SELECT COUNT(1) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('v', 'm')`, nil
	case "materialized_view":
		return `SELECT COUNT(1) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind = 'm'`, nil
	default:
		return "", fmt.Errorf("unsupported object kind %q", kind)
	}
}

func (s *SourceService) checkObjectExists(ctx context.Context, pgDB *sql.DB, entry AllowlistEntry) (bool, error) {
	query, err := postgresCheckObjectExistsSQL(entry.Kind)
	if err != nil {
		return false, err
	}
	var count int
	if err := pgDB.QueryRowContext(ctx, query, entry.Schema, entry.Name).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func isInAllowlist(entries []AllowlistEntry, schema, object string) bool {
	for _, e := range entries {
		if e.Schema == schema && e.Name == object {
			return true
		}
	}
	return false
}

func finalizeTestedConnectionClose(result *SourceTestResult, closer io.Closer) {
	if closer == nil || result == nil {
		return
	}
	if closeErr := closer.Close(); closeErr != nil {
		if result.Success {
			result.Success = false
			result.Error = fmt.Sprintf("failed to close tested connection: %v", closeErr)
			return
		}
		if result.Error != "" {
			result.Error = fmt.Sprintf("%s; failed to close tested connection: %v", result.Error, closeErr)
			return
		}
		result.Error = fmt.Sprintf("failed to close tested connection: %v", closeErr)
	}
}
