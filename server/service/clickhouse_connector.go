package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
)

type ClickHouseConnector struct {
	Sources *SourceService
}

func NewClickHouseConnector(sources *SourceService) *ClickHouseConnector {
	if sources == nil {
		panic("clickhouse connector requires a source service")
	}
	return &ClickHouseConnector{Sources: sources}
}

func (c *ClickHouseConnector) Type() domain.SourceType {
	return domain.SourceTypeClickHouseConnection
}

func (c *ClickHouseConnector) Spec() SourceConnectorSpec {
	return SourceConnectorSpec{
		SourceType:        domain.SourceTypeClickHouseConnection,
		Label:             "ClickHouse",
		Category:          "sql",
		Configurable:      true,
		SecurityModeField: "tls_mode",
		SecurityModeOptions: []SourceConnectorEnumOption{
			{Value: "disabled", Label: "不使用加密"},
			{Value: "preferred", Label: "优先加密"},
			{Value: "verify_identity", Label: "验证证书与主机身份"},
			{Value: "skip_verify", Label: "加密但不验证证书"},
		},
		SupportsAllowlist: true,
		SupportsCatalog:   true,
		SupportsImport:    false,
	}
}

func (c *ClickHouseConnector) NormalizeConfig(ctx context.Context, req SourceConfigRequest) (*domain.SourceConfig, error) {
	if strings.TrimSpace(req.AuthSecret) == "" || len(req.AuthSecret) < 32 {
		return nil, fmt.Errorf("AUTH_SECRET too short, cannot store source credentials")
	}
	cfg, err := normalizeClickHouseConfigJSON(req.RawConfig, req.ConfigProvided, req.Existing)
	if err != nil {
		return nil, err
	}
	configJSON, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize clickhouse config: %w", err)
	}

	credentialCiphertext := []byte(nil)
	if req.Existing != nil {
		credentialCiphertext = req.Existing.CredentialCiphertext
	}
	if req.CredentialProvided {
		var credential ClickHouseCredential
		if err := decodeStrictJSON(req.RawCredential, &credential); err != nil {
			return nil, fmt.Errorf("invalid clickhouse credential: %w", err)
		}
		if strings.TrimSpace(credential.Password) == "" {
			return nil, fmt.Errorf("clickhouse credential password is required")
		}
		ciphertext, err := EncryptCredential(credential, req.AuthSecret)
		if err != nil {
			return nil, fmt.Errorf("credential encryption failed: %w", err)
		}
		credentialCiphertext = ciphertext
	}
	if req.RequireCredential && len(credentialCiphertext) == 0 {
		return nil, fmt.Errorf("clickhouse credential is required")
	}

	now := time.Now()
	return &domain.SourceConfig{
		SourceID:             req.SourceID,
		ConnectorType:        domain.SourceTypeClickHouseConnection,
		ConfigJSON:           string(configJSON),
		CredentialCiphertext: credentialCiphertext,
		CreatedAt:            now,
		UpdatedAt:            now,
	}, nil
}

func (c *ClickHouseConnector) PublicConfig(ctx context.Context, sourceID string) (map[string]interface{}, error) {
	sourceConfig, err := c.Sources.findSourceConfig(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	cfg, err := ParseClickHouseSourceConfig(sourceConfig)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"host":               cfg.Host,
		"port":               cfg.Port,
		"database_name":      cfg.DatabaseName,
		"tls_mode":           cfg.TLSMode,
		"username":           cfg.Username,
		"allowlist":          cfg.Allowlist,
		"last_tested_at":     sourceConfig.LastTestedAt,
		"last_test_status":   sourceConfig.LastTestStatus,
		"last_error_message": sourceConfig.LastErrorMessage,
	}, nil
}

func (c *ClickHouseConnector) Test(ctx context.Context, req SourceTestRequest) (SourceTestResult, error) {
	return c.Sources.TestClickHouseConnection(ctx, req.SourceID, req.AuthSecret), nil
}

func (c *ClickHouseConnector) Catalog(ctx context.Context, sourceID string) ([]SourceCatalogObject, error) {
	sourceConfig, err := c.Sources.findSourceConfig(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	cfg, err := ParseClickHouseSourceConfig(sourceConfig)
	if err != nil {
		return nil, err
	}
	objects := make([]SourceCatalogObject, 0, len(cfg.Allowlist))
	for _, entry := range cfg.Allowlist {
		objects = append(objects, SourceCatalogObject{
			Schema:          entry.Schema,
			Name:            entry.Name,
			Kind:            entry.Kind,
			SourceObjectKey: SourceObjectKey(sourceID, string(domain.SourceTypeClickHouseConnection), entry.Schema, entry.Name),
		})
	}
	return objects, nil
}

func (c *ClickHouseConnector) Dialect() string { return "clickhouse" }

func (c *ClickHouseConnector) QualifyObject(schema, name string) (string, error) {
	return qualifyUpstreamObject(schema, name, quoteClickHouseIdentifier)
}

func (c *ClickHouseConnector) FetchLiveObjectMetadata(ctx context.Context, sourceID, authSecret string, object SourceObjectRef) (*LiveObjectMetadata, error) {
	if c.Sources == nil {
		return nil, fmt.Errorf("clickhouse connector is not initialized")
	}
	sourceConfig, err := c.Sources.findSourceConfig(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	cfg, err := ParseClickHouseSourceConfig(sourceConfig)
	if err != nil {
		return nil, err
	}
	if err := validateExactConfigText("schema_name", object.Schema); err != nil {
		return nil, err
	}
	if err := validateExactConfigText("object_name", object.Name); err != nil {
		return nil, err
	}
	if !isInAllowlist(cfg.Allowlist, object.Schema, object.Name) {
		return nil, fmt.Errorf("object %s.%s is not in the data source allowlist", object.Schema, object.Name)
	}
	return c.Sources.FetchClickHouseLiveObjectMetadata(ctx, sourceConfig, authSecret, object)
}

func (c *ClickHouseConnector) ExecuteLiveQuery(ctx context.Context, sourceID, authSecret, sql string, timeoutSeconds, maxRows int) (*LiveQueryRows, error) {
	if c.Sources == nil {
		return nil, fmt.Errorf("clickhouse connector is not initialized")
	}
	sourceConfig, err := c.Sources.findSourceConfig(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	return c.Sources.ExecuteClickHouseLiveQuery(ctx, sourceConfig, authSecret, sql, timeoutSeconds, maxRows)
}

func normalizeClickHouseConfigJSON(raw json.RawMessage, provided bool, existing *domain.SourceConfig) (ClickHouseSourceConfig, error) {
	if !provided {
		if existing == nil {
			return ClickHouseSourceConfig{}, fmt.Errorf("clickhouse config is required")
		}
		return ParseClickHouseSourceConfig(existing)
	}
	var cfg ClickHouseSourceConfig
	if err := decodeStrictJSON(raw, &cfg); err != nil {
		return ClickHouseSourceConfig{}, fmt.Errorf("invalid clickhouse config: %w", err)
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

func validateClickHouseConfig(cfg ClickHouseSourceConfig) error {
	return validateClickHouseConfigForMode(cfg, config.Cfg != nil && config.Cfg.IsProduction())
}

func validateClickHouseConfigForMode(cfg ClickHouseSourceConfig, production bool) error {
	for _, item := range []struct{ field, value string }{
		{"host", cfg.Host}, {"database_name", cfg.DatabaseName}, {"tls_mode", cfg.TLSMode}, {"username", cfg.Username},
	} {
		if err := validateExactConfigText(item.field, item.value); err != nil {
			return err
		}
	}
	if err := validateHostSafety(cfg.Host); err != nil {
		return err
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	switch cfg.TLSMode {
	case "disabled", "preferred", "verify_identity", "skip_verify":
	default:
		return fmt.Errorf("unsupported tls_mode: %s", cfg.TLSMode)
	}
	if production && cfg.TLSMode != "verify_identity" {
		return fmt.Errorf("tls_mode %q is not allowed in production deployment mode; use verify_identity", cfg.TLSMode)
	}
	return nil
}
