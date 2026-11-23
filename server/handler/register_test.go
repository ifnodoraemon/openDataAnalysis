package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/auth"
	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	"github.com/ifnodoraemon/openDataAnalysis/repository"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
)

func TestRegisterHandlerValidations(t *testing.T) {
	// Weak password test
	reqBody, _ := json.Marshal(map[string]string{
		"name":     "Test User",
		"email":    "test@example.com",
		"password": "123",
	})
	req := httptest.NewRequest("POST", "/api/auth/register", bytes.NewReader(reqBody))
	rr := httptest.NewRecorder()

	RegisterHandler(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for weak password, got %d", rr.Code)
	}
}

func setupRegisterTestEnv(t *testing.T) *metadata.Store {
	t.Helper()
	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	prevUserRepo := userRepo
	prevWorkspaceRepo := workspaceRepo
	prevTxManager := txManager
	prevTokenManager := tokenManager
	prevConfig := config.Cfg
	t.Cleanup(func() {
		userRepo = prevUserRepo
		workspaceRepo = prevWorkspaceRepo
		txManager = prevTxManager
		tokenManager = prevTokenManager
		config.Cfg = prevConfig
	})

	userRepo = sqliterepo.NewUserRepository(store.DB)
	workspaceRepo = sqliterepo.NewWorkspaceRepository(store.DB)
	txManager = sqliterepo.NewTxManager(store.DB)
	tokenManager = auth.NewTokenManager("0123456789abcdef0123456789abcdef")
	config.Cfg = &config.Config{AuthCookieSecure: false}
	return store
}

func TestRegisterHandlerGeneratesDefaultWorkspaceName(t *testing.T) {
	setupRegisterTestEnv(t)

	reqBody, _ := json.Marshal(map[string]string{
		"name":     "张三",
		"email":    "zhangsan@example.com",
		"password": "Password123",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/register", bytes.NewReader(reqBody))
	req.RemoteAddr = "198.51.100.10:1234"
	rr := httptest.NewRecorder()

	RegisterHandler(rr, req)

	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	ws, _ := resp["workspace"].(map[string]interface{})
	if ws["name"] != "张三的工作区" {
		t.Fatalf("expected default workspace name 张三的工作区, got %#v", ws)
	}
}

func TestRegisterHandlerRollsBackTransactionOnFailure(t *testing.T) {
	store := setupRegisterTestEnv(t)

	// Force workspace_members insertion to fail so the entire registration transaction rolls back.
	if _, err := store.DB.Exec(`CREATE TRIGGER fail_member_insert BEFORE INSERT ON workspace_members BEGIN SELECT RAISE(ABORT, 'member insert failed'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	reqBody, _ := json.Marshal(map[string]string{
		"name":     "李四",
		"email":    "lisi@example.com",
		"password": "Password123",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/register", bytes.NewReader(reqBody))
	req.RemoteAddr = "198.51.100.11:1234"
	rr := httptest.NewRecorder()

	RegisterHandler(rr, req)

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on transaction failure, got %d: %s", rr.Code, rr.Body.String())
	}

	if _, err := userRepo.GetByEmail(context.Background(), "lisi@example.com"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("expected orphan user to be rolled back, got err=%v", err)
	}
	var wsCount int
	if err := store.DB.QueryRow(`SELECT COUNT(1) FROM workspaces`).Scan(&wsCount); err != nil {
		t.Fatalf("count workspaces: %v", err)
	}
	if wsCount != 0 {
		t.Fatalf("expected orphan workspace to be rolled back, got count=%d", wsCount)
	}
}
