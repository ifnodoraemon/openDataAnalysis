package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
)

func TestClickHouseConnectorNormalizeConfigAndProductionTLS(t *testing.T) {
	t.Parallel()

	secret := "12345678901234567890123456789012"
	connector := NewClickHouseConnector(&SourceService{})
	cfg, err := connector.NormalizeConfig(context.Background(), SourceConfigRequest{
		ConfigProvided: true,
		RawConfig: []byte(`{
			"host":"ch.example.com",
			"port":8443,
			"database_name":"analytics",
			"tls_mode":"verify_identity",
			"username":"reader",
			"allowlist":[{"schema":"analytics","name":"orders","kind":"table"}]
		}`),
		CredentialProvided: true,
		RawCredential:      []byte(`{"password":"secret"}`),
		RequireCredential:  true,
		AuthSecret:         secret,
	})
	if err != nil {
		t.Fatalf("NormalizeConfig: %v", err)
	}
	if cfg.ConnectorType != domain.SourceTypeClickHouseConnection {
		t.Fatalf("unexpected connector type: %s", cfg.ConnectorType)
	}

	// Production mode rejects any tls_mode other than verify_identity.
	base := ClickHouseSourceConfig{
		Host:         "ch.example.com",
		Port:         8443,
		DatabaseName: "analytics",
		Username:     "reader",
	}
	for _, mode := range []string{"disabled", "preferred", "skip_verify"} {
		bad := base
		bad.TLSMode = mode
		if err := validateClickHouseConfigForMode(bad, true); err == nil {
			t.Fatalf("expected production mode to reject tls_mode=%q", mode)
		}
	}
	okCfg := base
	okCfg.TLSMode = "verify_identity"
	if err := validateClickHouseConfigForMode(okCfg, true); err != nil {
		t.Fatalf("expected verify_identity allowed in production mode, got %v", err)
	}

	// SSRF loopback rejection remains enforced.
	loopbackCfg := okCfg
	loopbackCfg.Host = "127.0.0.1"
	if err := validateClickHouseConfigForMode(loopbackCfg, false); err == nil {
		t.Fatal("expected loopback IP rejected by SSRF validation")
	}

	// QualifyObject quotes 2-part and 3-part names with ClickHouse backticks.
	q2, err := connector.QualifyObject("analytics", "orders")
	if err != nil || q2 != "`analytics`.`orders`" {
		t.Fatalf("unexpected 2-part qualification: %q err=%v", q2, err)
	}
	q3, err := connector.QualifyObject("hive.sales", "orders")
	if err != nil || q3 != "`hive`.`sales`.`orders`" {
		t.Fatalf("unexpected 3-part qualification: %q err=%v", q3, err)
	}
}

// This test temporarily changes process-global configuration read by the
// other datasource connectors. Keep it serial, like the MySQL/Postgres
// production-mode tests, while the pure tests above remain parallel.
func TestClickHouseConnectorProductionModeUsesGlobalConfig(t *testing.T) {
	secret := "12345678901234567890123456789012"
	connector := NewClickHouseConnector(&SourceService{})
	prevCfg := config.Cfg
	t.Cleanup(func() { config.Cfg = prevCfg })
	config.Cfg = &config.Config{DeploymentMode: "production"}
	if _, err := connector.NormalizeConfig(context.Background(), SourceConfigRequest{
		ConfigProvided:     true,
		RawConfig:          []byte(`{"host":"ch.example.com","port":8123,"database_name":"analytics","tls_mode":"disabled","username":"reader","allowlist":[{"schema":"analytics","name":"orders","kind":"table"}]}`),
		CredentialProvided: true,
		RawCredential:      []byte(`{"password":"secret"}`),
		RequireCredential:  true,
		AuthSecret:         secret,
	}); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("expected production tls_mode error, got %v", err)
	}
}

func TestClickHouseTypeUnwrappingAndNumericNormalization(t *testing.T) {
	t.Parallel()

	if got := unwrapLiveDatabaseType("LowCardinality(Nullable(String))"); got != "STRING" {
		t.Fatalf("unwrap LowCardinality(Nullable(String)) = %q, want STRING", got)
	}
	if got := unwrapLiveDatabaseType("Nullable(Decimal(18, 2))"); got != "DECIMAL" {
		t.Fatalf("unwrap Nullable(Decimal(18, 2)) = %q, want DECIMAL", got)
	}
	if got := unwrapLiveDatabaseType("Decimal64(2)"); got != "DECIMAL64" {
		t.Fatalf("unwrap Decimal64(2) = %q, want DECIMAL64", got)
	}

	if got := normalizeLiveScannedValue("42", "Int64"); got != int64(42) {
		t.Fatalf("Int64 normalization = %#v (%T), want int64(42)", got, got)
	}
	if got := normalizeLiveScannedValue("18446744073709551615", "UInt64"); got != uint64(18446744073709551615) {
		t.Fatalf("UInt64 max normalization = %#v (%T), want uint64 max", got, got)
	}
	if got := normalizeLiveScannedValue("123.45", "Nullable(Decimal(18, 2))"); got != float64(123.45) {
		t.Fatalf("Nullable(Decimal) normalization = %#v (%T), want 123.45", got, got)
	}
	if got := normalizeLiveScannedValue(json.Number("99"), "LowCardinality(UInt32)"); got != int64(99) {
		t.Fatalf("json.Number UInt32 normalization = %#v (%T), want int64(99)", got, got)
	}
	if got := normalizeLiveScannedValue("east", "LowCardinality(String)"); got != "east" {
		t.Fatalf("LowCardinality(String) = %#v, want east", got)
	}
}
