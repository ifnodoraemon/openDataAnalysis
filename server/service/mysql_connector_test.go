package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
)

func TestMySQLConnectorNormalizeConfigBuildsGenericSourceConfig(t *testing.T) {
	t.Parallel()

	secret := "12345678901234567890123456789012"
	connector := NewMySQLConnector(&SourceService{})
	cfg, err := connector.NormalizeConfig(context.Background(), SourceConfigRequest{
		ConfigProvided: true,
		RawConfig: []byte(`{
			"host":"db.example.com",
			"port":3306,
			"database_name":"analytics",
			"tls_mode":"verify_identity",
			"username":"reader",
			"allowlist":[{"schema":"analytics","name":"orders","kind":"table"}]
		}`),
		RawCredential:      []byte(`{"password":"secret"}`),
		CredentialProvided: true,
		RequireCredential:  true,
		AuthSecret:         secret,
	})
	if err != nil {
		t.Fatalf("NormalizeConfig returned error: %v", err)
	}
	if cfg.ConnectorType != domain.SourceTypeMySQLConnection {
		t.Fatalf("unexpected connector type: %s", cfg.ConnectorType)
	}
	if strings.Contains(cfg.ConfigJSON, "secret") || strings.Contains(cfg.ConfigJSON, "password") {
		t.Fatalf("config json must not contain credentials: %s", cfg.ConfigJSON)
	}

	parsed, err := ParseMySQLSourceConfig(cfg)
	if err != nil {
		t.Fatalf("ParseMySQLSourceConfig returned error: %v", err)
	}
	if len(parsed.Allowlist) != 1 || parsed.Allowlist[0].Schema != "analytics" {
		t.Fatalf("unexpected allowlist: %#v", parsed.Allowlist)
	}
	if parsed.TLSMode != "verify_identity" {
		t.Fatalf("unexpected tls mode: %q", parsed.TLSMode)
	}

	var credential MySQLCredential
	if err := DecryptCredential(cfg.CredentialCiphertext, secret, &credential); err != nil {
		t.Fatalf("DecryptCredential returned error: %v", err)
	}
	if credential.Password != "secret" {
		t.Fatalf("unexpected decrypted credential: %#v", credential)
	}
}

func TestValidateAllowlistRejectsImplicitNormalization(t *testing.T) {
	t.Parallel()

	for _, entries := range [][]AllowlistEntry{
		{{Schema: "analytics", Name: "orders", Kind: ""}},
		{{Schema: "", Name: "orders", Kind: "table"}},
		{{Schema: "analytics", Name: "orders", Kind: "TABLE"}},
		{{Schema: "analytics", Name: "orders", Kind: "table"}, {Schema: "analytics", Name: "orders", Kind: "table"}},
	} {
		if _, err := ValidateAllowlist(entries); err == nil {
			t.Fatalf("expected allowlist to be rejected: %#v", entries)
		}
	}
}

func TestMySQLConnectorProductionTLSModeEnforcement(t *testing.T) {
	baseCfg := MySQLSourceConfig{
		Host:         "db.example.com",
		Port:         3306,
		DatabaseName: "analytics",
		Username:     "reader",
		Allowlist:    []AllowlistEntry{{Schema: "analytics", Name: "orders", Kind: "table"}},
	}

	for _, mode := range []string{"disabled", "preferred", "skip_verify", "verify_identity"} {
		cfg := baseCfg
		cfg.TLSMode = mode
		if err := validateMySQLConfigForMode(cfg, false); err != nil {
			t.Fatalf("development mode should allow tls_mode=%q: %v", mode, err)
		}
	}

	for _, mode := range []string{"disabled", "preferred", "skip_verify"} {
		cfg := baseCfg
		cfg.TLSMode = mode
		if err := validateMySQLConfigForMode(cfg, true); err == nil {
			t.Fatalf("production mode must reject tls_mode=%q", mode)
		}
	}
	baseCfg.TLSMode = "verify_identity"
	if err := validateMySQLConfigForMode(baseCfg, true); err != nil {
		t.Fatalf("production mode should allow verify_identity: %v", err)
	}

	prevCfg := config.Cfg
	defer func() { config.Cfg = prevCfg }()
	config.Cfg = &config.Config{DeploymentMode: "production"}

	connector := NewMySQLConnector(&SourceService{})
	_, err := connector.NormalizeConfig(context.Background(), SourceConfigRequest{
		ConfigProvided:     true,
		RawConfig:          []byte(`{"host":"db.example.com","port":3306,"database_name":"analytics","tls_mode":"skip_verify","username":"reader","allowlist":[{"schema":"analytics","name":"orders","kind":"table"}]}`),
		RawCredential:      []byte(`{"password":"secret"}`),
		CredentialProvided: true,
		RequireCredential:  true,
		AuthSecret:         "12345678901234567890123456789012",
	})
	if err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("expected production tls_mode rejection, got %v", err)
	}
}

type fakeMySQLExecer struct {
	failPrefixes map[string]error
	executed     []string
}

func (f *fakeMySQLExecer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	f.executed = append(f.executed, query)
	for prefix, err := range f.failPrefixes {
		if strings.Contains(query, prefix) {
			return nil, err
		}
	}
	return nil, nil
}

func TestApplyMySQLSessionTimeoutFallbackCascade(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. Standard MySQL 8+/TiDB accepts max_execution_time in milliseconds.
	mysqlExec := &fakeMySQLExecer{}
	if err := applyMySQLSessionTimeout(ctx, mysqlExec, 5); err != nil {
		t.Fatalf("mysql timeout failed: %v", err)
	}
	if len(mysqlExec.executed) != 1 || mysqlExec.executed[0] != "SET SESSION max_execution_time=5000" {
		t.Fatalf("unexpected executed statements: %#v", mysqlExec.executed)
	}

	// 2. MariaDB rejects max_execution_time and accepts max_statement_time in seconds.
	mariaExec := &fakeMySQLExecer{
		failPrefixes: map[string]error{
			"max_execution_time": errors.New("Unknown system variable 'max_execution_time'"),
		},
	}
	if err := applyMySQLSessionTimeout(ctx, mariaExec, 5); err != nil {
		t.Fatalf("mariadb timeout failed: %v", err)
	}
	wantMaria := []string{
		"SET SESSION max_execution_time=5000",
		"SET SESSION max_statement_time=5",
	}
	if strings.Join(mariaExec.executed, "|") != strings.Join(wantMaria, "|") {
		t.Fatalf("expected MariaDB fallback sequence %v, got %v", wantMaria, mariaExec.executed)
	}

	// 3. StarRocks/Doris rejects max_execution_time and max_statement_time, accepts query_timeout in seconds.
	dorisExec := &fakeMySQLExecer{
		failPrefixes: map[string]error{
			"max_execution_time": errors.New("Unknown system variable 'max_execution_time'"),
			"max_statement_time": errors.New("Unknown system variable 'max_statement_time'"),
		},
	}
	if err := applyMySQLSessionTimeout(ctx, dorisExec, 5); err != nil {
		t.Fatalf("doris timeout failed: %v", err)
	}
	wantDoris := []string{
		"SET SESSION max_execution_time=5000",
		"SET SESSION max_statement_time=5",
		"SET SESSION query_timeout=5",
	}
	if strings.Join(dorisExec.executed, "|") != strings.Join(wantDoris, "|") {
		t.Fatalf("expected StarRocks/Doris fallback sequence %v, got %v", wantDoris, dorisExec.executed)
	}

	// 4. Unsupported engine falls back cleanly to Go context deadline without failing query.
	unsupportedExec := &fakeMySQLExecer{
		failPrefixes: map[string]error{
			"SET SESSION": errors.New("not supported"),
		},
	}
	if err := applyMySQLSessionTimeout(ctx, unsupportedExec, 5); err != nil {
		t.Fatalf("expected context-deadline fallback without error, got %v", err)
	}
	if len(unsupportedExec.executed) != 3 {
		t.Fatalf("expected all 3 candidates attempted, got %v", unsupportedExec.executed)
	}
}

func TestBeginMySQLReadOnlyTransactionCompatibility(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. Standard MySQL accepts START TRANSACTION READ ONLY.
	stdExec := &fakeMySQLExecer{}
	txStarted, err := beginMySQLReadOnlyTransaction(ctx, stdExec)
	if err != nil || !txStarted {
		t.Fatalf("expected standard MySQL txStarted=true, err=nil; got txStarted=%v err=%v", txStarted, err)
	}

	// 2. StarRocks / Doris syntax error for START TRANSACTION READ ONLY degrades cleanly.
	dorisExec := &fakeMySQLExecer{
		failPrefixes: map[string]error{
			"START TRANSACTION READ ONLY": &mysql.MySQLError{
				Number:  1064,
				Message: "errCode = 2, detailMessage = Syntax error in line 1: START TRANSACTION READ ONLY",
			},
		},
	}
	txStarted, err = beginMySQLReadOnlyTransaction(ctx, dorisExec)
	if err != nil || txStarted {
		t.Fatalf("expected StarRocks/Doris txStarted=false, err=nil; got txStarted=%v err=%v", txStarted, err)
	}

	// 3. Engine feature unsupported error code 1235 degrades cleanly.
	unsupportedExec := &fakeMySQLExecer{
		failPrefixes: map[string]error{
			"START TRANSACTION READ ONLY": &mysql.MySQLError{
				Number:  1235,
				Message: "This version does not yet support 'READ ONLY TRANSACTION'",
			},
		},
	}
	txStarted, err = beginMySQLReadOnlyTransaction(ctx, unsupportedExec)
	if err != nil || txStarted {
		t.Fatalf("expected feature-disabled txStarted=false, err=nil; got txStarted=%v err=%v", txStarted, err)
	}

	// 4. Genuine transport/connection errors still fail immediately.
	connErrExec := &fakeMySQLExecer{
		failPrefixes: map[string]error{
			"START TRANSACTION READ ONLY": driver.ErrBadConn,
		},
	}
	if _, err := beginMySQLReadOnlyTransaction(ctx, connErrExec); err == nil {
		t.Fatal("expected driver.ErrBadConn to fail")
	}

	resetErrExec := &fakeMySQLExecer{
		failPrefixes: map[string]error{
			"START TRANSACTION READ ONLY": errors.New("connection reset by peer"),
		},
	}
	if _, err := beginMySQLReadOnlyTransaction(ctx, resetErrExec); err == nil {
		t.Fatal("expected transport error to fail")
	}
}
