package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
)

func TestPostgresConnectorNormalizeConfigBuildsGenericSourceConfig(t *testing.T) {
	t.Parallel()

	secret := "12345678901234567890123456789012"
	connector := NewPostgresConnector(&SourceService{})
	cfg, err := connector.NormalizeConfig(context.Background(), SourceConfigRequest{
		ConfigProvided: true,
		RawConfig: []byte(`{
			"host":"db.example.com",
			"port":5432,
			"database_name":"analytics",
			"ssl_mode":"disable",
			"username":"reader",
			"allowlist":[{"schema":"public","name":"orders","kind":"table"}]
		}`),
		RawCredential:      []byte(`{"password":"secret"}`),
		CredentialProvided: true,
		RequireCredential:  true,
		AuthSecret:         secret,
	})
	if err != nil {
		t.Fatalf("NormalizeConfig returned error: %v", err)
	}
	if cfg.ConnectorType != domain.SourceTypePostgresConnection {
		t.Fatalf("unexpected connector type: %s", cfg.ConnectorType)
	}
	if strings.Contains(cfg.ConfigJSON, "secret") || strings.Contains(cfg.ConfigJSON, "password") {
		t.Fatalf("config json must not contain credentials: %s", cfg.ConfigJSON)
	}

	parsed, err := ParsePostgresSourceConfig(cfg)
	if err != nil {
		t.Fatalf("ParsePostgresSourceConfig returned error: %v", err)
	}
	if parsed.SSLMode != "disable" {
		t.Fatalf("unexpected ssl mode: %q", parsed.SSLMode)
	}
	if len(parsed.Allowlist) != 1 || parsed.Allowlist[0].Schema != "public" {
		t.Fatalf("unexpected allowlist: %#v", parsed.Allowlist)
	}

	var credential PostgresCredential
	if err := DecryptCredential(cfg.CredentialCiphertext, secret, &credential); err != nil {
		t.Fatalf("DecryptCredential returned error: %v", err)
	}
	if credential.Password != "secret" {
		t.Fatalf("unexpected decrypted credential: %#v", credential)
	}
}

func TestPostgresConnectorRejectsImplicitOrUnknownConfig(t *testing.T) {
	t.Parallel()

	connector := NewPostgresConnector(&SourceService{})
	base := SourceConfigRequest{
		ConfigProvided:     true,
		RawCredential:      []byte(`{"password":"secret"}`),
		CredentialProvided: true,
		RequireCredential:  true,
		AuthSecret:         "12345678901234567890123456789012",
	}
	for _, raw := range []string{
		`{"host":"db.example.com","port":5432,"database_name":"analytics","username":"reader","allowlist":[{"schema":"public","name":"orders","kind":"table"}]}`,
		`{"driver":"postgres","host":"db.example.com","port":5432,"database_name":"analytics","ssl_mode":"disable","username":"reader","allowlist":[{"schema":"public","name":"orders","kind":"table"}]}`,
		`{"host":"db.example.com","port":5432,"database_name":"analytics","ssl_mode":"disable","username":"reader","allowlist":[{"schema":"","name":"orders","kind":"table"}]}`,
	} {
		request := base
		request.RawConfig = []byte(raw)
		if _, err := connector.NormalizeConfig(context.Background(), request); err == nil {
			t.Fatalf("expected config to be rejected: %s", raw)
		}
	}
}

func TestPostgresConnectorProductionSSLModeEnforcement(t *testing.T) {
	baseCfg := PostgresSourceConfig{
		Host:         "db.example.com",
		Port:         5432,
		DatabaseName: "analytics",
		Username:     "reader",
		Allowlist:    []AllowlistEntry{{Schema: "public", Name: "orders", Kind: "table"}},
	}

	for _, mode := range []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"} {
		cfg := baseCfg
		cfg.SSLMode = mode
		if err := validatePostgresConfigForMode(cfg, false); err != nil {
			t.Fatalf("development mode should allow ssl_mode=%q: %v", mode, err)
		}
	}

	for _, mode := range []string{"disable", "allow", "prefer", "require"} {
		cfg := baseCfg
		cfg.SSLMode = mode
		if err := validatePostgresConfigForMode(cfg, true); err == nil {
			t.Fatalf("production mode must reject ssl_mode=%q", mode)
		}
	}
	for _, mode := range []string{"verify-ca", "verify-full"} {
		cfg := baseCfg
		cfg.SSLMode = mode
		if err := validatePostgresConfigForMode(cfg, true); err != nil {
			t.Fatalf("production mode should allow ssl_mode=%q: %v", mode, err)
		}
	}

	prevCfg := config.Cfg
	defer func() { config.Cfg = prevCfg }()
	config.Cfg = &config.Config{DeploymentMode: "production"}

	connector := NewPostgresConnector(&SourceService{})
	_, err := connector.NormalizeConfig(context.Background(), SourceConfigRequest{
		ConfigProvided:     true,
		RawConfig:          []byte(`{"host":"db.example.com","port":5432,"database_name":"analytics","ssl_mode":"disable","username":"reader","allowlist":[{"schema":"public","name":"orders","kind":"table"}]}`),
		RawCredential:      []byte(`{"password":"secret"}`),
		CredentialProvided: true,
		RequireCredential:  true,
		AuthSecret:         "12345678901234567890123456789012",
	})
	if err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("expected production ssl_mode rejection, got %v", err)
	}
}

type failingCloser struct{ err error }

func (f failingCloser) Close() error { return f.err }

func TestFinalizeTestedConnectionClosePreservesPriorError(t *testing.T) {
	t.Parallel()

	successRes := SourceTestResult{
		Success: true,
		Objects: []SourceObjectTestFact{{Schema: "public", Name: "orders", Kind: "table", Exists: true}},
	}
	finalizeTestedConnectionClose(&successRes, failingCloser{err: errors.New("close boom")})
	if successRes.Success || !strings.Contains(successRes.Error, "close boom") {
		t.Fatalf("expected success result to fail on close error, got %#v", successRes)
	}
	if len(successRes.Objects) != 1 {
		t.Fatalf("expected inspected objects preserved, got %#v", successRes.Objects)
	}

	failRes := SourceTestResult{
		Success: false,
		Error:   "failed to inspect public.orders: permission denied",
		Objects: []SourceObjectTestFact{{Schema: "public", Name: "orders", Kind: "table", Exists: false}},
	}
	finalizeTestedConnectionClose(&failRes, failingCloser{err: errors.New("close boom")})
	if failRes.Success {
		t.Fatal("failed result must remain failed")
	}
	if !strings.Contains(failRes.Error, "permission denied") || !strings.Contains(failRes.Error, "close boom") {
		t.Fatalf("expected both original and close errors preserved, got %q", failRes.Error)
	}

	okRes := SourceTestResult{Success: true}
	finalizeTestedConnectionClose(&okRes, failingCloser{err: nil})
	if !okRes.Success || okRes.Error != "" {
		t.Fatalf("expected clean close to leave result unchanged, got %#v", okRes)
	}
}

func TestPostgresMetadataAndObjectCheckSQLSupportsMaterializedViewsAndPartitions(t *testing.T) {
	t.Parallel()

	tableSQL, err := postgresCheckObjectExistsSQL("table")
	if err != nil {
		t.Fatalf("table sql: %v", err)
	}
	if !strings.Contains(tableSQL, "pg_catalog.pg_class") || !strings.Contains(tableSQL, "'p'") {
		t.Fatalf("expected table check SQL to support partitioned tables (relkind 'p'), got %q", tableSQL)
	}

	viewSQL, err := postgresCheckObjectExistsSQL("view")
	if err != nil {
		t.Fatalf("view sql: %v", err)
	}
	if !strings.Contains(viewSQL, "'v'") || !strings.Contains(viewSQL, "'m'") {
		t.Fatalf("expected view check SQL to include materialized views (relkind 'm'), got %q", viewSQL)
	}

	mvSQL, err := postgresCheckObjectExistsSQL("materialized_view")
	if err != nil {
		t.Fatalf("materialized_view sql: %v", err)
	}
	if !strings.Contains(mvSQL, "relkind = 'm'") {
		t.Fatalf("expected materialized_view check SQL to query relkind='m', got %q", mvSQL)
	}

	if _, err := postgresCheckObjectExistsSQL("sequence"); err == nil {
		t.Fatal("expected unsupported object kind error")
	}

	if !strings.Contains(postgresAttributeColumnsSQL, "pg_catalog.pg_attribute") || !strings.Contains(postgresAttributeColumnsSQL, "'m'") {
		t.Fatalf("expected fallback attribute SQL to inspect materialized views, got %q", postgresAttributeColumnsSQL)
	}
	if !strings.Contains(postgresRowEstimateSQL, "WITH RECURSIVE rel_tree") || !strings.Contains(postgresRowEstimateSQL, "pg_catalog.pg_inherits") {
		t.Fatalf("expected row estimate SQL to sum pg_inherits partitions recursively, got %q", postgresRowEstimateSQL)
	}
}

func TestLivePoolCacheReusesAndEvictsOnFingerprintChangeOrDelete(t *testing.T) {
	t.Parallel()

	svc := &SourceService{}
	openCalls := 0
	openedDBs := make([]*sql.DB, 0, 3)

	opener := func(ctx context.Context, cfg *domain.SourceConfig, authSecret string) (*sql.DB, error) {
		openCalls++
		store, err := metadata.Open(t.TempDir() + "/pool.db")
		if err != nil {
			return nil, err
		}
		openedDBs = append(openedDBs, store.DB)
		return store.DB, nil
	}
	defer func() {
		svc.EvictLivePool("ds_pool")
		for _, db := range openedDBs {
			_ = db.Close()
		}
	}()

	cfg1 := &domain.SourceConfig{
		SourceID:      "ds_pool",
		ConnectorType: domain.SourceTypePostgresConnection,
		ConfigJSON:    `{"host":"db1.example.com","port":5432}`,
	}
	db1, cached1, err := svc.getOrOpenLivePool(context.Background(), cfg1, "secret_a", opener)
	if err != nil || !cached1 || db1 == nil {
		t.Fatalf("first pool open failed: db=%v cached=%v err=%v", db1, cached1, err)
	}
	if openCalls != 1 {
		t.Fatalf("expected 1 open call, got %d", openCalls)
	}

	// Same config & secret reuses cached pool without invoking opener again.
	db2, cached2, err := svc.getOrOpenLivePool(context.Background(), cfg1, "secret_a", opener)
	if err != nil || !cached2 || db2 != db1 {
		t.Fatalf("expected cached pool reuse: db2=%v db1=%v cached=%v err=%v", db2, db1, cached2, err)
	}
	if openCalls != 1 {
		t.Fatalf("expected cached reuse with openCalls=1, got %d", openCalls)
	}

	// Changing ConfigJSON opens a replacement pool and closes the stale one.
	cfg2 := &domain.SourceConfig{
		SourceID:      "ds_pool",
		ConnectorType: domain.SourceTypePostgresConnection,
		ConfigJSON:    `{"host":"db2.example.com","port":5432}`,
	}
	db3, cached3, err := svc.getOrOpenLivePool(context.Background(), cfg2, "secret_a", opener)
	if err != nil || !cached3 || db3 == db1 {
		t.Fatalf("expected new pool after config change: db3=%v db1=%v cached=%v err=%v", db3, db1, cached3, err)
	}
	if openCalls != 2 {
		t.Fatalf("expected 2 open calls after config change, got %d", openCalls)
	}
	if err := db1.PingContext(context.Background()); err == nil {
		t.Fatal("expected stale pool db1 to be closed after replacement")
	}

	// EvictLivePool closes the active pool and forces future opens to dial again.
	svc.EvictLivePool("ds_pool")
	if err := db3.PingContext(context.Background()); err == nil {
		t.Fatal("expected evicted pool db3 to be closed")
	}

	db4, cached4, err := svc.getOrOpenLivePool(context.Background(), cfg2, "secret_a", opener)
	if err != nil || !cached4 || db4 == db3 {
		t.Fatalf("expected fresh pool after eviction: db4=%v cached=%v err=%v", db4, cached4, err)
	}
	if openCalls != 3 {
		t.Fatalf("expected 3 open calls after eviction, got %d", openCalls)
	}
}

func TestDiscoverUpstreamObjectsValidation(t *testing.T) {
	t.Parallel()

	svc := &SourceService{}
	secret := "12345678901234567890123456789012"

	if _, err := svc.DiscoverUpstreamObjects(context.Background(), domain.SourceTypeFileUpload, SourceConfigRequest{
		AuthSecret: secret,
	}); err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Fatalf("expected file_upload discovery rejection, got %v", err)
	}

	if _, err := svc.DiscoverUpstreamObjects(context.Background(), domain.SourceTypePostgresConnection, SourceConfigRequest{
		ConfigProvided: true,
		RawConfig:      []byte(`{"host":"127.0.0.1","port":5432,"database_name":"analytics","ssl_mode":"disable","username":"reader","allowlist":[]}`),
		AuthSecret:     secret,
	}); err == nil {
		t.Fatal("expected loopback SSRF rejection during discovery")
	}

	if _, err := svc.DiscoverUpstreamObjects(context.Background(), domain.SourceTypeMySQLConnection, SourceConfigRequest{
		ConfigProvided: true,
		RawConfig:      []byte(`{"host":"db.example.com","port":3306,"database_name":"analytics","tls_mode":"preferred","username":"reader","allowlist":[]}`),
		AuthSecret:     secret,
	}); err == nil || !strings.Contains(err.Error(), "password") {
		t.Fatalf("expected missing password error, got %v", err)
	}
}
