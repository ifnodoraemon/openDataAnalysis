package handler

import (
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/config"
)

func TestEnsureRequiredConfigRejectsPaddedValues(t *testing.T) {
	prev := config.Cfg
	config.Cfg = validRequiredConfig()
	config.Cfg.AuthSecret = " 8f3995c9dbd14f1eb1cf8d3f9a296e11"
	t.Cleanup(func() { config.Cfg = prev })

	err := ensureRequiredConfig()
	if err == nil {
		t.Fatal("expected padded config error")
	}
	if !strings.Contains(err.Error(), "AUTH_SECRET") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestEnsureRequiredConfigAllowsRandomLookingValues(t *testing.T) {
	prev := config.Cfg
	config.Cfg = validRequiredConfig()
	t.Cleanup(func() { config.Cfg = prev })

	if err := ensureRequiredConfig(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func validRequiredConfig() *config.Config {
	return &config.Config{
		AuthSecret:           "8f3995c9dbd14f1eb1cf8d3f9a296e11",
		DefaultUserID:        "example_user",
		DefaultUserEmail:     "admin@example.com",
		DefaultUserName:      "Administrator",
		DefaultUserPassword:  "secure-password-123",
		DefaultWorkspaceID:   "workspace_default",
		DefaultWorkspaceName: "Default Workspace",
	}
}
