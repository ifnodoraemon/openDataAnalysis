package service

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
)

type ClickHouseSourceConfig struct {
	Host         string           `json:"host"`
	Port         int              `json:"port"`
	DatabaseName string           `json:"database_name"`
	TLSMode      string           `json:"tls_mode"`
	Username     string           `json:"username"`
	Allowlist    []AllowlistEntry `json:"allowlist"`
}

type ClickHouseCredential struct {
	Password string `json:"password"`
}

type clickHouseColumnMeta struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type clickHouseJSONCompactResponse struct {
	Meta []clickHouseColumnMeta `json:"meta"`
	Data [][]interface{}        `json:"data"`
	Rows int                    `json:"rows"`
}

func ParseClickHouseSourceConfig(sourceConfig *domain.SourceConfig) (ClickHouseSourceConfig, error) {
	if sourceConfig == nil {
		return ClickHouseSourceConfig{}, fmt.Errorf("source config does not exist")
	}
	var cfg ClickHouseSourceConfig
	if err := decodeStrictJSON([]byte(sourceConfig.ConfigJSON), &cfg); err != nil {
		return ClickHouseSourceConfig{}, fmt.Errorf("failed to parse clickhouse source config: %w", err)
	}
	if err := validateClickHouseConfig(cfg); err != nil {
		return ClickHouseSourceConfig{}, err
	}
	allowlist, err := ValidateAllowlist(cfg.Allowlist)
	if err != nil {
		return ClickHouseSourceConfig{}, err
	}
	cfg.Allowlist = allowlist
	return cfg, nil
}

func (s *SourceService) newClickHouseHTTPClient(cfg ClickHouseSourceConfig, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	// ClickHouse credentials are custom headers, which net/http does not
	// automatically suppress on cross-host redirects. Bind each request to
	// the configured endpoint instead of forwarding credentials or SQL.
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if s != nil && s.clickHouseTransport != nil {
		client.Transport = s.clickHouseTransport
		return client
	}
	transport := &http.Transport{
		DialContext:         newSafeDialContext(10*time.Second, configuredSourceAllowedCIDRs()),
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
	if cfg.TLSMode != "disabled" {
		transport.TLSClientConfig = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			ServerName:         cfg.Host,
			InsecureSkipVerify: cfg.TLSMode == "skip_verify",
		}
	}
	client.Transport = transport
	return client
}

func (s *SourceService) execClickHouseJSONCompact(ctx context.Context, cfg ClickHouseSourceConfig, password, query string, timeoutSeconds int) (*clickHouseJSONCompactResponse, error) {
	if strings.TrimSpace(password) == "" {
		return nil, fmt.Errorf("clickhouse credential password is empty")
	}
	if timeoutSeconds < 1 {
		timeoutSeconds = 10
	}
	scheme := "https"
	if cfg.TLSMode == "disabled" {
		scheme = "http"
	}
	endpoint := url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Path:   "/",
	}
	q := endpoint.Query()
	q.Set("database", cfg.DatabaseName)
	q.Set("readonly", "1")
	q.Set("max_execution_time", strconv.Itoa(timeoutSeconds))
	q.Set("default_format", "JSONCompact")
	endpoint.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(strings.TrimRight(strings.TrimSpace(query), ";")))
	if err != nil {
		return nil, fmt.Errorf("failed to build ClickHouse request: %w", err)
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("X-ClickHouse-User", cfg.Username)
	req.Header.Set("X-ClickHouse-Key", password)

	client := s.newClickHouseHTTPClient(cfg, time.Duration(timeoutSeconds+5)*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("clickhouse HTTP request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("clickhouse HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var parsed clickHouseJSONCompactResponse
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("failed to decode ClickHouse JSONCompact response: %w", err)
	}
	return &parsed, nil
}

func (s *SourceService) TestClickHouseConnection(ctx context.Context, sourceID, authSecret string) SourceTestResult {
	sourceConfig, err := s.findSourceConfig(ctx, sourceID)
	if err != nil {
		return SourceTestResult{Success: false, Error: err.Error()}
	}
	cfg, err := ParseClickHouseSourceConfig(sourceConfig)
	if err != nil {
		return SourceTestResult{Success: false, Error: err.Error()}
	}
	var credential ClickHouseCredential
	if err := DecryptCredential(sourceConfig.CredentialCiphertext, authSecret, &credential); err != nil {
		return SourceTestResult{Success: false, Error: fmt.Sprintf("credential decryption failed: %v", err)}
	}

	testCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	if _, err := s.execClickHouseJSONCompact(testCtx, cfg, credential.Password, "SELECT 1", 10); err != nil {
		return SourceTestResult{Success: false, Error: err.Error()}
	}

	validated := make([]SourceObjectTestFact, 0, len(cfg.Allowlist))
	for _, entry := range cfg.Allowlist {
		exists, checkErr := s.checkClickHouseObjectExists(testCtx, cfg, credential.Password, entry)
		if checkErr != nil {
			return SourceTestResult{
				Success: false,
				Error:   fmt.Sprintf("failed to inspect %s.%s: %v", entry.Schema, entry.Name, checkErr),
				Objects: validated,
			}
		}
		validated = append(validated, SourceObjectTestFact{
			Schema: entry.Schema, Name: entry.Name, Kind: entry.Kind, Exists: exists,
		})
	}
	return SourceTestResult{Success: true, Objects: validated}
}

func (s *SourceService) checkClickHouseObjectExists(ctx context.Context, cfg ClickHouseSourceConfig, password string, entry AllowlistEntry) (bool, error) {
	var kindPredicate string
	switch entry.Kind {
	case "table":
		kindPredicate = "NOT (engine LIKE '%View%')"
	case "view":
		kindPredicate = "engine LIKE '%View%'"
	default:
		return false, fmt.Errorf("unsupported object kind %q", entry.Kind)
	}
	query := fmt.Sprintf(
		`SELECT count() FROM system.tables WHERE database = %s AND name = %s AND %s`,
		quoteClickHouseStringLiteral(entry.Schema),
		quoteClickHouseStringLiteral(entry.Name),
		kindPredicate,
	)
	res, err := s.execClickHouseJSONCompact(ctx, cfg, password, query, 10)
	if err != nil {
		return false, err
	}
	if len(res.Data) == 0 || len(res.Data[0]) == 0 {
		return false, nil
	}
	count, ok := clickHouseInt64(res.Data[0][0])
	return ok && count > 0, nil
}

const clickHouseDiscoverObjectsSQL = `SELECT database, name, multiIf(engine LIKE '%View%', 'view', 'table') AS kind
FROM system.tables
WHERE database NOT IN ('system', 'information_schema', 'INFORMATION_SCHEMA')
ORDER BY database, name
LIMIT 500`

func (s *SourceService) DiscoverClickHouseObjects(ctx context.Context, req SourceConfigRequest) ([]AllowlistEntry, error) {
	var cfg ClickHouseSourceConfig
	if req.ConfigProvided {
		if err := decodeStrictJSON(req.RawConfig, &cfg); err != nil {
			return nil, fmt.Errorf("invalid clickhouse config: %w", err)
		}
	} else if req.Existing != nil {
		if err := decodeStrictJSON([]byte(req.Existing.ConfigJSON), &cfg); err != nil {
			return nil, fmt.Errorf("failed to parse existing clickhouse config: %w", err)
		}
	} else {
		return nil, fmt.Errorf("clickhouse config is required")
	}
	if err := validateClickHouseConfig(cfg); err != nil {
		return nil, err
	}
	password, err := resolveDiscoveryPassword(req)
	if err != nil {
		return nil, err
	}

	discoverCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	res, err := s.execClickHouseJSONCompact(discoverCtx, cfg, password, clickHouseDiscoverObjectsSQL, 10)
	if err != nil {
		return nil, fmt.Errorf("failed to list upstream objects: %w", err)
	}
	objects := make([]AllowlistEntry, 0, len(res.Data))
	for _, row := range res.Data {
		if len(row) < 3 {
			continue
		}
		schema := strings.TrimSpace(fmt.Sprint(row[0]))
		name := strings.TrimSpace(fmt.Sprint(row[1]))
		kind := strings.TrimSpace(fmt.Sprint(row[2]))
		if schema == "" || name == "" {
			continue
		}
		if kind != "view" {
			kind = "table"
		}
		objects = append(objects, AllowlistEntry{
			Schema: schema,
			Name:   name,
			Kind:   kind,
		})
	}
	return objects, nil
}

func (s *SourceService) FetchClickHouseLiveObjectMetadata(ctx context.Context, sourceConfig *domain.SourceConfig, authSecret string, object SourceObjectRef) (*LiveObjectMetadata, error) {
	cfg, err := ParseClickHouseSourceConfig(sourceConfig)
	if err != nil {
		return nil, err
	}
	var credential ClickHouseCredential
	if err := DecryptCredential(sourceConfig.CredentialCiphertext, authSecret, &credential); err != nil {
		return nil, fmt.Errorf("credential decryption failed: %w", err)
	}

	colQuery := fmt.Sprintf(
		`SELECT name, type, is_in_primary_key, is_in_sorting_key, is_in_partition_key FROM system.columns WHERE database = %s AND table = %s ORDER BY position`,
		quoteClickHouseStringLiteral(object.Schema),
		quoteClickHouseStringLiteral(object.Name),
	)
	colRes, err := s.execClickHouseJSONCompact(ctx, cfg, credential.Password, colQuery, 15)
	if err != nil {
		return nil, fmt.Errorf("failed to read upstream column metadata: %w", err)
	}

	columns := make([]LiveColumn, 0, len(colRes.Data))
	var primaryKeys, indexedCols, partitionKeys []string
	for _, row := range colRes.Data {
		if len(row) < 2 {
			continue
		}
		colName := strings.TrimSpace(fmt.Sprint(row[0]))
		declaredType := strings.TrimSpace(fmt.Sprint(row[1]))
		if colName == "" {
			continue
		}
		columns = append(columns, LiveColumn{Name: colName, DeclaredType: declaredType})
		if len(row) > 2 && clickHouseTruthy(row[2]) {
			primaryKeys = appendUniqueOrdered(primaryKeys, colName)
			indexedCols = appendUniqueOrdered(indexedCols, colName)
		}
		if len(row) > 3 && clickHouseTruthy(row[3]) {
			indexedCols = appendUniqueOrdered(indexedCols, colName)
		}
		if len(row) > 4 && clickHouseTruthy(row[4]) {
			partitionKeys = appendUniqueOrdered(partitionKeys, colName)
		}
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("upstream object %s.%s does not exist or exposes no columns", object.Schema, object.Name)
	}

	countQuery := fmt.Sprintf(
		`SELECT coalesce(total_rows, 0) FROM system.tables WHERE database = %s AND name = %s`,
		quoteClickHouseStringLiteral(object.Schema),
		quoteClickHouseStringLiteral(object.Name),
	)
	countRes, err := s.execClickHouseJSONCompact(ctx, cfg, credential.Password, countQuery, 15)
	if err != nil {
		return nil, fmt.Errorf("failed to estimate row count for %s.%s: %w", object.Schema, object.Name, err)
	}
	if len(countRes.Data) == 0 || len(countRes.Data[0]) == 0 {
		return nil, fmt.Errorf("upstream object %s.%s does not exist", object.Schema, object.Name)
	}
	estimate, ok := clickHouseInt64(countRes.Data[0][0])
	if !ok || estimate < 0 {
		estimate = 0
	}

	return &LiveObjectMetadata{
		Columns:          columns,
		RowCountEstimate: estimate,
		PrimaryKeys:      primaryKeys,
		IndexedColumns:   indexedCols,
		PartitionKeys:    partitionKeys,
	}, nil
}

func (s *SourceService) ExecuteClickHouseLiveQuery(ctx context.Context, sourceConfig *domain.SourceConfig, authSecret, sqlText string, timeoutSeconds, maxRows int) (*LiveQueryRows, error) {
	if timeoutSeconds < 1 {
		return nil, fmt.Errorf("timeout_seconds must be positive")
	}
	if maxRows < 1 {
		return nil, fmt.Errorf("max_rows must be positive")
	}
	cfg, err := ParseClickHouseSourceConfig(sourceConfig)
	if err != nil {
		return nil, err
	}
	var credential ClickHouseCredential
	if err := DecryptCredential(sourceConfig.CredentialCiphertext, authSecret, &credential); err != nil {
		return nil, fmt.Errorf("credential decryption failed: %w", err)
	}

	queryCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	wrapped := fmt.Sprintf("SELECT * FROM (%s) AS _oda_live_query LIMIT %d", sqlText, maxRows)
	res, err := s.execClickHouseJSONCompact(queryCtx, cfg, credential.Password, wrapped, timeoutSeconds)
	if err != nil {
		if queryCtx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("live query timeout")
		}
		return nil, fmt.Errorf("live query execution failed: %w", err)
	}

	columns := make([]string, len(res.Meta))
	metaTypes := make([]string, len(res.Meta))
	seen := make(map[string]struct{}, len(res.Meta))
	for i, colMeta := range res.Meta {
		if _, exists := seen[colMeta.Name]; exists {
			return nil, fmt.Errorf("live query result contains duplicate column name %q; use explicit aliases", colMeta.Name)
		}
		seen[colMeta.Name] = struct{}{}
		columns[i] = colMeta.Name
		metaTypes[i] = colMeta.Type
	}

	result := make([]map[string]interface{}, 0, len(res.Data))
	totalBytes := 0
	for _, rawRow := range res.Data {
		if len(rawRow) != len(columns) {
			return nil, fmt.Errorf("clickhouse row width %d does not match metadata column count %d", len(rawRow), len(columns))
		}
		row := make(map[string]interface{}, len(columns))
		totalBytes += len(columns) * 32
		for i, colName := range columns {
			normalized := normalizeLiveScannedValue(rawRow[i], metaTypes[i])
			row[colName] = normalized
			totalBytes += estimateLiveValueBytes(normalized)
		}
		if totalBytes > liveMaxResultBytes {
			return nil, fmt.Errorf("live query result exceeds %d MiB memory limit", liveMaxResultBytes/(1024*1024))
		}
		result = append(result, row)
		if len(result) >= maxRows {
			return nil, fmt.Errorf("query exceeds the %d row limit", maxRows-1)
		}
	}

	return &LiveQueryRows{
		Columns: columns,
		Rows:    result,
		Dialect: "clickhouse",
	}, nil
}

func quoteClickHouseIdentifier(name string) (string, error) {
	if name == "" || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("empty ClickHouse identifier")
	}
	if strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("ClickHouse identifier contains NUL byte")
	}
	// ClickHouse quoted identifiers use backslash escape sequences. Escape
	// the original backslashes before escaping the delimiter.
	escaped := strings.NewReplacer("\\", "\\\\", "`", "\\`").Replace(name)
	return "`" + escaped + "`", nil
}

func quoteClickHouseStringLiteral(val string) string {
	escaped := strings.ReplaceAll(val, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `'`, `\'`)
	return "'" + escaped + "'"
}

func clickHouseTruthy(v interface{}) bool {
	switch typed := v.(type) {
	case bool:
		return typed
	case json.Number:
		n, err := typed.Int64()
		return err == nil && n != 0
	case float64:
		return typed != 0
	case int64:
		return typed != 0
	case int:
		return typed != 0
	case string:
		trimmed := strings.TrimSpace(strings.ToLower(typed))
		return trimmed == "1" || trimmed == "true"
	default:
		return false
	}
}

func clickHouseInt64(v interface{}) (int64, bool) {
	switch typed := v.(type) {
	case json.Number:
		n, err := typed.Int64()
		if err == nil {
			return n, true
		}
		f, fErr := typed.Float64()
		if fErr == nil {
			return int64(f), true
		}
		return 0, false
	case float64:
		return int64(typed), true
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}
