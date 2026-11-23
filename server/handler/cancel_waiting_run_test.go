package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/ifnodoraemon/openDataAnalysis/agent"
	"github.com/ifnodoraemon/openDataAnalysis/auth"
	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
	"github.com/ifnodoraemon/openDataAnalysis/session"
)

// A run suspended on user input has no goroutine left to cancel. Abandoning it
// must finish the run through the cancelled lifecycle event: persist the event,
// persist the terminal status and clear the session's waiting mark. The generic
// CancelRun path would instead leave the run in "cancelling" forever.
func TestCancelRunHandlerAbandonsWaitingRun(t *testing.T) {
	previousRunRepo := runRepo
	previousMessageRepo := messageRepo
	previousWorkspaceRepo := workspaceRepo
	previousSessionManager := sessionManager
	previousConfig := config.Cfg
	t.Cleanup(func() {
		runRepo = previousRunRepo
		messageRepo = previousMessageRepo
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
	workspaceRepo = sqliterepo.NewWorkspaceRepository(store.DB)
	sessionManager = session.NewManager(t.TempDir(), nil, nil)
	config.Cfg = nil
	t.Setenv("PROXY_TOKEN", "")

	uRepo := sqliterepo.NewUserRepository(store.DB)
	sRepo := sqliterepo.NewSessionRepository(store.DB)

	ctx := context.Background()
	now := time.Now()
	if err := uRepo.Create(ctx, &domain.User{
		ID:           "u_1",
		Email:        "user@example.com",
		PasswordHash: "hash",
		Name:         "User",
		Status:       domain.UserStatusActive,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := workspaceRepo.CreateWorkspace(ctx, &domain.Workspace{
		ID:          "w_1",
		Name:        "Workspace",
		Slug:        "workspace",
		OwnerUserID: "u_1",
		Status:      domain.WorkspaceStatusActive,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := workspaceRepo.AddMember(ctx, &domain.WorkspaceMember{
		WorkspaceID: "w_1",
		UserID:      "u_1",
		Role:        domain.WorkspaceRoleOwner,
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("add workspace member: %v", err)
	}
	if err := sRepo.Create(ctx, &domain.Session{
		ID:          "s_1",
		WorkspaceID: "w_1",
		UserID:      "u_1",
		Title:       "Cancel",
		Status:      domain.SessionStatusActive,
		CreatedAt:   now,
		UpdatedAt:   now,
		LastSeenAt:  now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	run := &domain.AnalysisRun{
		ID:           "r_wait",
		SessionID:    "s_1",
		WorkspaceID:  "w_1",
		UserID:       "u_1",
		RunKind:      domain.RunKindRoot,
		Status:       domain.RunStatusWaitingUserInput,
		InputMessage: "采用哪个口径？",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := runRepo.Create(ctx, run); err != nil {
		t.Fatalf("create run: %v", err)
	}

	sess, _, err := sessionManager.GetOrCreate(ctx, "s_1", "w_1", "u_1")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if !sess.RestoreWaitingRun("r_wait") {
		t.Fatal("expected the waiting mark to be restored")
	}

	request := httptest.NewRequest(http.MethodPost, "/api/runs/r_wait/cancel", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("runID", "r_wait")
	request = request.WithContext(
		context.WithValue(request.Context(), chi.RouteCtxKey, routeCtx),
	)
	request = request.WithContext(auth.WithIdentity(request.Context(), auth.Identity{
		UserID:      "u_1",
		WorkspaceID: "w_1",
	}))
	recorder := httptest.NewRecorder()

	CancelRunHandler(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected cancel to succeed, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if waitingRunID, waiting := sess.GetWaitingRunID(); waiting {
		t.Fatalf("expected the waiting mark to be cleared, still %q", waitingRunID)
	}
	stored, err := runRepo.GetByID(ctx, "r_wait")
	if err != nil {
		t.Fatalf("reload run: %v", err)
	}
	if stored.Status != domain.RunStatusCancelled {
		t.Fatalf("expected persisted status cancelled, got %s", stored.Status)
	}
	messages, err := messageRepo.ListByRun(ctx, "r_wait")
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	persistedCancellation := false
	for _, message := range messages {
		if message.Type == agent.EventRunCancelled {
			persistedCancellation = true
			break
		}
	}
	if !persistedCancellation {
		t.Fatalf("expected a persisted run_cancelled event, got %#v", messages)
	}
}

// waitingRunRestartFixture rebuilds the persisted state a restarted process
// finds: a waiting run, its question in the event log, and no live session in
// memory. Both the abandon and the answer endpoints must adopt this state.
type waitingRunRestartFixture struct {
	ctx     context.Context
	request *http.Request
}

func newWaitingRunRestartFixture(t *testing.T, answerEndpoint bool) waitingRunRestartFixture {
	t.Helper()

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
	// A fresh manager has no live session: this is the restart case.
	sessionManager = session.NewManager(t.TempDir(), nil, nil)
	config.Cfg = nil
	t.Setenv("PROXY_TOKEN", "")

	uRepo := sqliterepo.NewUserRepository(store.DB)
	ctx := context.Background()
	now := time.Now()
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
		ID: "s_1", WorkspaceID: "w_1", UserID: "u_1", Title: "Restart",
		Status: domain.SessionStatusActive, CreatedAt: now, UpdatedAt: now, LastSeenAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := runRepo.Create(ctx, &domain.AnalysisRun{
		ID: "r_wait", SessionID: "s_1", WorkspaceID: "w_1", UserID: "u_1",
		RunKind: domain.RunKindRoot, Status: domain.RunStatusWaitingUserInput,
		InputMessage: "分析销售数据", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create run: %v", err)
	}

	questions := []domain.RunMessage{
		{
			ID: "m_user", RunID: "r_wait", SessionID: "s_1", WorkspaceID: "w_1",
			Type: "user", Content: "分析销售数据", CreatedAt: now.Add(time.Second),
		},
		{
			ID: "m_status", RunID: "r_wait", SessionID: "s_1", WorkspaceID: "w_1",
			Type: agent.EventAssistantStatus, Content: "需要确认口径", CreatedAt: now.Add(2 * time.Second),
		},
		{
			ID: "m_ask", RunID: "r_wait", SessionID: "s_1", WorkspaceID: "w_1",
			Type:      agent.EventUserRequestInput,
			Content:   `{"question":"采用哪个口径？","required":true,"selection_mode":"single","allow_custom":true,"options":[{"id":"gmv","label":"GMV"}],"tool_call_id":"call_ask"}`,
			CreatedAt: now.Add(3 * time.Second),
		},
	}
	for _, message := range questions {
		if err := messageRepo.Create(ctx, &message); err != nil {
			t.Fatalf("create message %s: %v", message.ID, err)
		}
	}

	path := "/api/runs/r_wait/cancel"
	if answerEndpoint {
		path = "/api/runs/r_wait/input"
	}
	request := httptest.NewRequest(http.MethodPost, path, nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("runID", "r_wait")
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeCtx))
	request = request.WithContext(auth.WithIdentity(request.Context(), auth.Identity{
		UserID: "u_1", WorkspaceID: "w_1",
	}))
	return waitingRunRestartFixture{ctx: ctx, request: request}
}

// A question asked before a restart exists only in the persisted status and
// event log. Abandoning it must hydrate the session first, then finish the run.
func TestCancelRunHandlerAbandonsWaitingRunAfterRestart(t *testing.T) {
	fixture := newWaitingRunRestartFixture(t, false)

	recorder := httptest.NewRecorder()
	CancelRunHandler(recorder, fixture.request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected cancel to succeed, got %d: %s", recorder.Code, recorder.Body.String())
	}
	stored, err := runRepo.GetByID(fixture.ctx, "r_wait")
	if err != nil {
		t.Fatalf("reload run: %v", err)
	}
	if stored.Status != domain.RunStatusCancelled {
		t.Fatalf("expected persisted status cancelled, got %s", stored.Status)
	}
	messages, err := messageRepo.ListByRun(fixture.ctx, "r_wait")
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	persistedCancellation := false
	for _, message := range messages {
		if message.Type == agent.EventRunCancelled {
			persistedCancellation = true
			break
		}
	}
	if !persistedCancellation {
		t.Fatalf("expected a persisted run_cancelled event, got %#v", messages)
	}
}

// The answer endpoint has the same restart requirement: the waiting mark and
// model history must be hydrated before the answer is applied, otherwise the
// answer is rejected as "not waiting" even though the run is still waiting in
// the durable log.
func TestSubmitUserInputResumesWaitingRunAfterRestart(t *testing.T) {
	fixture := newWaitingRunRestartFixture(t, true)
	fixture.request.Body = io.NopCloser(strings.NewReader(`{"response":"用毛利口径"}`))

	recorder := httptest.NewRecorder()
	SubmitUserInputHandler(recorder, fixture.request)

	if recorder.Code != http.StatusAccepted {
		t.Fatalf("expected the answer to be accepted, got %d: %s", recorder.Code, recorder.Body.String())
	}
	messages, err := messageRepo.ListByRun(fixture.ctx, "r_wait")
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	persistedAnswer := false
	for _, message := range messages {
		if message.Type == "user" && message.Content == "用毛利口径" {
			persistedAnswer = true
			break
		}
	}
	if !persistedAnswer {
		t.Fatalf("expected the answer to be persisted as a user event, got %#v", messages)
	}

	// The handler dispatches the resumed run asynchronously. Wait until the run
	// settles so no writer touches the store after this test closes it, then
	// cancel whatever is still active.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stored, err := runRepo.GetByID(fixture.ctx, "r_wait")
		if err == nil && stored.Status != domain.RunStatusRunning && stored.Status != domain.RunStatusWaitingUserInput {
			return
		}
		if sess, ok, err := sessionManager.Peek("s_1", "w_1", "u_1"); err == nil && ok {
			sess.CancelRun("r_wait")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
