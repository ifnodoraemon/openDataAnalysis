package handler

import (
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/config"
)

func TestEnsureSupportedBackendsRejectsUnsupportedProvider(t *testing.T) {
	prev := config.Cfg
	config.Cfg = &config.Config{
		MetadataStore:       "sqlite",
		StorageProvider:     "unsupported_provider",
		RunBackend:          "inprocess",
		AnalysisStore:       "session_sqlite",
		PythonArtifactStore: "object_storage",
	}
	t.Cleanup(func() { config.Cfg = prev })

	err := ensureSupportedBackends()
	if err == nil {
		t.Fatal("expected unsupported backend error")
	}
	if !strings.Contains(err.Error(), "STORAGE_PROVIDER=unsupported_provider") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestConfiguredObjectStorageRejectsMissingProvider(t *testing.T) {
	prev := config.Cfg
	config.Cfg = &config.Config{StorageRoot: t.TempDir()}
	t.Cleanup(func() { config.Cfg = prev })

	if _, err := configuredObjectStorage(); err == nil {
		t.Fatal("expected missing storage provider error")
	}
}

func TestEnsureProductionReadinessReturnsChineseOpsMessage(t *testing.T) {
	prev := config.Cfg
	config.Cfg = &config.Config{
		DeploymentMode:  "production",
		MetadataStore:   "sqlite",
		StorageProvider: "local",
		RunBackend:      "inprocess",
		AnalysisStore:   "session_sqlite",
	}
	t.Cleanup(func() { config.Cfg = prev })

	err := ensureProductionReadiness()
	if err == nil {
		t.Fatal("expected production mode error")
	}
	if !strings.Contains(err.Error(), "当前版本仅支持单节点 development 模式（inprocess/session_sqlite）") {
		t.Fatalf("expected Chinese ops error, got %v", err)
	}
}
