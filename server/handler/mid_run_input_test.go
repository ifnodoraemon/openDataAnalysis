package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/ifnodoraemon/openDataAnalysis/auth"
	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
	"github.com/ifnodoraemon/openDataAnalysis/session"
)

// A message sent while a task is running is a supplement for that task: it is
// queued for the engine's next iteration, persisted on the same run, and the
// HTTP response says so instead of starting a second run.
func TestChatQueuesSupplementForRunningRun(t *testing.T) {
	previousRunRepo := runRepo
	previousMessageRepo := messageRepo
	previousSessionRepo := sessionRepo
	previousWorkspaceRepo := workspaceRepo
	previousSessionManager := sessionManager
	previousConfig := config.Cfg
	t.Cleanup(func() {
		runRepo = previousRunRepo
		messageRepo = previousMessageRepo
		sessionRepo = previousSessionRepo
		workspaceRepo = previousWorkspaceRepo
		sessionManager = previousSessionManager
		config.Cfg = previousConfig
	})

	store, err := metadata.Open(t.TempDir() + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	runRepo = sqliterepo.NewRunRepository(store.DB)
	messageRepo = sqliterepo.NewMessageRepository(store.DB)
	sessionRepo = sqliterepo.NewSessionRepository(store.DB)
	workspaceRepo = sqliterepo.NewWorkspaceRepository(store.DB)
	sessionManager = session.NewManager(t.TempDir(), nil, nil)
	config.Cfg = nil
	t.Setenv("PROXY_TOKEN", "")

	ctx := context.Background()
	now := time.Now()
	uRepo := sqliterepo.NewUserRepository(store.DB)
	if err := uRepo.Create(ctx, &domain.User{
		ID: "u_1", Email: "user@example.com", PasswordHash: "hash", Name: "User",
		Status: domain.UserStatusActive, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := workspaceRepo.CreateWorkspace(ctx, &domain.Workspace{
		ID: "w_1", Name: "Workspace", Slug: "workspace", OwnerUserID: "u_1",
		Status: domain.WorkspaceStatusActive, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := workspaceRepo.AddMember(ctx, &domain.WorkspaceMember{
		WorkspaceID: "w_1", UserID: "u_1", Role: domain.WorkspaceRoleOwner, CreatedAt: now,
	}); err != nil {
		t.Fatalf("add workspace member: %v", err)
	}
	if err := sessionRepo.Create(ctx, &domain.Session{
		ID: "s_1", WorkspaceID: "w_1", UserID: "u_1", Title: "Mid-run",
		Status: domain.SessionStatusActive, CreatedAt: now, UpdatedAt: now, LastSeenAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	// A live session with a running task: this is the state the queue targets.
	sess, _, err := sessionManager.GetOrCreate(ctx, "s_1", "w_1", "u_1")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	runID, _, err := sess.StartRun(ctx)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := runRepo.Create(ctx, &domain.AnalysisRun{
		ID: runID, SessionID: "s_1", WorkspaceID: "w_1", UserID: "u_1",
		RunKind: domain.RunKindRoot, Status: domain.RunStatusRunning,
		InputMessage: "分析销售数据", StartedAt: &now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create run: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/sessions/s_1/chat", strings.NewReader(`{"content":"补充：只用毛利口径"}`))
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("sessionID", "s_1")
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeCtx))
	request = request.WithContext(auth.WithIdentity(request.Context(), auth.Identity{
		UserID: "u_1", WorkspaceID: "w_1",
	}))
	recorder := httptest.NewRecorder()

	ChatHandler(recorder, request)

	if recorder.Code != http.StatusAccepted {
		t.Fatalf("expected the supplement to be queued, got %d: %s", recorder.Code, recorder.Body.String())
	}
	var response map[string]interface{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response["status"] != "queued" || response["run_id"] != runID {
		t.Fatalf("unexpected response: %#v", response)
	}

	messages, err := messageRepo.ListByRun(ctx, runID)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	persisted := false
	for _, message := range messages {
		if message.Type == "user" && message.Content == "补充：只用毛利口径" {
			persisted = true
			break
		}
	}
	if !persisted {
		t.Fatalf("expected the supplement to be persisted on the running run, got %#v", messages)
	}
}
