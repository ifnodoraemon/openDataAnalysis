package handler

import (
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/ifnodoraemon/openDataAnalysis/service"
	"github.com/ifnodoraemon/openDataAnalysis/session"
	localstorage "github.com/ifnodoraemon/openDataAnalysis/storage/local"
)

func setupPaginationAndScopeTestEnv(t *testing.T) *metadata.Store {
	t.Helper()
	root := t.TempDir()
	store, err := metadata.Open(root + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	prev := struct {
		store         *metadata.Store
		fileService   *service.FileService
		sourceService *service.SourceService
		manager       *session.Manager
		cfg           *config.Config
	}{
		metadataStore, fileService, sourceService, sessionManager, config.Cfg,
	}
	t.Cleanup(func() {
		metadataStore = prev.store
		fileService = prev.fileService
		sourceService = prev.sourceService
		sessionManager = prev.manager
		config.Cfg = prev.cfg
	})

	prevU := userRepo
	prevW := workspaceRepo
	prevS := sessionRepo
	prevR := runRepo
	prevRep := reportRepo
	prevM := messageRepo
	t.Cleanup(func() {
		userRepo = prevU
		workspaceRepo = prevW
		sessionRepo = prevS
		runRepo = prevR
		reportRepo = prevRep
		messageRepo = prevM
	})

	metadataStore = store
	config.Cfg = &config.Config{}
	userRepo = sqliterepo.NewUserRepository(store.DB)
	workspaceRepo = sqliterepo.NewWorkspaceRepository(store.DB)
	sessionRepo = sqliterepo.NewSessionRepository(store.DB)
	runRepo = sqliterepo.NewRunRepository(store.DB)
	reportRepo = sqliterepo.NewReportRepository(store.DB)
	messageRepo = sqliterepo.NewMessageRepository(store.DB)
	fileRepo := sqliterepo.NewFileRepository(store.DB)
	fileService = &service.FileService{
		Storage:       localstorage.New(root+"/objects", ""),
		FileRepo:      fileRepo,
		ReportRepo:    reportRepo,
		WorkspaceRepo: workspaceRepo,
		TempDir:       root + "/tmp",
	}
	sourceService = service.NewSourceService(
		sqliterepo.NewDataSourceRepository(store.DB),
		sqliterepo.NewSourceConfigRepository(store.DB),
		sqliterepo.NewSourceSnapshotRepository(store.DB),
		sqliterepo.NewSessionSourceBindingRepository(store.DB),
		sqliterepo.NewSemanticProfileRepository(store.DB),
		sqliterepo.NewSemanticConfirmationRepository(store.DB),
		sqliterepo.NewSemanticAssetRepository(store.DB),
		sqliterepo.NewAuditEventRepository(store.DB),
	)
	sessionManager = session.NewManager(root+"/cache", fileService, sourceService)
	sessionManager.SetSessionRepository(sessionRepo)

	ctx := context.Background()
	now := time.Now()
	_ = userRepo.Create(ctx, &domain.User{ID: "u_1", Email: "u1@example.com", PasswordHash: "h", Name: "U1", Status: domain.UserStatusActive, CreatedAt: now, UpdatedAt: now})
	_ = userRepo.Create(ctx, &domain.User{ID: "u_2", Email: "u2@example.com", PasswordHash: "h", Name: "U2", Status: domain.UserStatusActive, CreatedAt: now, UpdatedAt: now})
	_ = workspaceRepo.CreateWorkspace(ctx, &domain.Workspace{ID: "w_1", Name: "W1", Slug: "w_1", OwnerUserID: "u_1", Status: domain.WorkspaceStatusActive, CreatedAt: now, UpdatedAt: now})
	_ = workspaceRepo.CreateWorkspace(ctx, &domain.Workspace{ID: "w_2", Name: "W2", Slug: "w_2", OwnerUserID: "u_2", Status: domain.WorkspaceStatusActive, CreatedAt: now, UpdatedAt: now})
	_ = workspaceRepo.AddMember(ctx, &domain.WorkspaceMember{WorkspaceID: "w_1", UserID: "u_1", Role: domain.WorkspaceRoleOwner, CreatedAt: now})
	_ = workspaceRepo.AddMember(ctx, &domain.WorkspaceMember{WorkspaceID: "w_2", UserID: "u_2", Role: domain.WorkspaceRoleOwner, CreatedAt: now})

	return store
}

func TestPaginationOnSessionsRunsAndBootstrap(t *testing.T) {
	setupPaginationAndScopeTestEnv(t)
	ctx := context.Background()
	base := time.Now().Add(-10 * time.Minute)

	// Seed 5 sessions and 5 runs in s_5.
	for i := 1; i <= 5; i++ {
		ts := base.Add(time.Duration(i) * time.Minute)
		_ = sessionRepo.Create(ctx, &domain.Session{
			ID: fmt.Sprintf("s_%d", i), WorkspaceID: "w_1", UserID: "u_1",
			Title: fmt.Sprintf("S%d", i), Status: domain.SessionStatusActive,
			CreatedAt: ts, UpdatedAt: ts, LastSeenAt: ts,
		})
	}
	for i := 1; i <= 5; i++ {
		ts := base.Add(time.Duration(i) * time.Minute)
		_ = runRepo.Create(ctx, &domain.AnalysisRun{
			ID: fmt.Sprintf("r_%d", i), SessionID: "s_5", WorkspaceID: "w_1", UserID: "u_1",
			RunKind: domain.RunKindRoot, Status: domain.RunStatusCompleted,
			InputMessage: fmt.Sprintf("msg_%d", i), CreatedAt: ts, UpdatedAt: ts,
		})
	}

	idCtx := auth.WithIdentity(context.Background(), auth.Identity{
		UserID: "u_1", UserName: "U1", UserEmail: "u1@example.com", WorkspaceID: "w_1", Workspace: "W1",
	})

	// 1. ListSessionsHandler page 1 (limit=2, offset=0) -> has_more=true
	req := httptest.NewRequest(http.MethodGet, "/api/sessions?limit=2&offset=0", nil).WithContext(idCtx)
	rr := httptest.NewRecorder()
	ListSessionsHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("ListSessionsHandler page 1 status=%d body=%s", rr.Code, rr.Body.String())
	}
	var sessResp struct {
		Sessions []map[string]interface{} `json:"sessions"`
		HasMore  bool                     `json:"has_more"`
		Limit    int                      `json:"limit"`
		Offset   int                      `json:"offset"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &sessResp)
	if len(sessResp.Sessions) != 2 || !sessResp.HasMore || sessResp.Limit != 2 || sessResp.Offset != 0 {
		t.Fatalf("unexpected sessions page 1: %#v", sessResp)
	}
	if sessResp.Sessions[0]["id"] != "s_5" || sessResp.Sessions[1]["id"] != "s_4" {
		t.Fatalf("unexpected sessions order: %#v", sessResp.Sessions)
	}

	// 2. ListSessionsHandler last page (limit=2, offset=4) -> 1 item, has_more=false
	req = httptest.NewRequest(http.MethodGet, "/api/sessions?limit=2&offset=4", nil).WithContext(idCtx)
	rr = httptest.NewRecorder()
	ListSessionsHandler(rr, req)
	_ = json.Unmarshal(rr.Body.Bytes(), &sessResp)
	if len(sessResp.Sessions) != 1 || sessResp.HasMore || sessResp.Sessions[0]["id"] != "s_1" {
		t.Fatalf("unexpected sessions last page: %#v", sessResp)
	}

	// 3. Invalid limit rejected with 400; limit > 200 clamped to 200.
	badReq := httptest.NewRequest(http.MethodGet, "/api/sessions?limit=-1", nil).WithContext(idCtx)
	badRR := httptest.NewRecorder()
	ListSessionsHandler(badRR, badReq)
	if badRR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative limit, got %d", badRR.Code)
	}
	clampReq := httptest.NewRequest(http.MethodGet, "/api/sessions?limit=999", nil).WithContext(idCtx)
	clampRR := httptest.NewRecorder()
	ListSessionsHandler(clampRR, clampReq)
	_ = json.Unmarshal(clampRR.Body.Bytes(), &sessResp)
	if sessResp.Limit != 200 {
		t.Fatalf("expected limit clamped to 200, got %d", sessResp.Limit)
	}

	// 4. ListRunsHandler pagination
	runsReq := httptest.NewRequest(http.MethodGet, "/api/runs?session_id=s_5&limit=3&offset=1", nil).WithContext(idCtx)
	runsRR := httptest.NewRecorder()
	ListRunsHandler(runsRR, runsReq)
	if runsRR.Code != http.StatusOK {
		t.Fatalf("ListRunsHandler status=%d body=%s", runsRR.Code, runsRR.Body.String())
	}
	var runsResp struct {
		Runs    []map[string]interface{} `json:"runs"`
		HasMore bool                     `json:"has_more"`
	}
	_ = json.Unmarshal(runsRR.Body.Bytes(), &runsResp)
	if len(runsResp.Runs) != 3 || !runsResp.HasMore || runsResp.Runs[0]["id"] != "r_4" {
		t.Fatalf("unexpected runs page: %#v", runsResp)
	}

	// 5. BootstrapHandler pagination flags
	bootReq := httptest.NewRequest(http.MethodGet, "/api/bootstrap?limit=2&offset=0&run_limit=2&run_offset=0", nil).WithContext(idCtx)
	bootRR := httptest.NewRecorder()
	BootstrapHandler(bootRR, bootReq)
	if bootRR.Code != http.StatusOK {
		t.Fatalf("BootstrapHandler status=%d body=%s", bootRR.Code, bootRR.Body.String())
	}
	var bootResp struct {
		Sessions        []map[string]interface{} `json:"sessions"`
		Runs            []map[string]interface{} `json:"runs"`
		HasMore         bool                     `json:"has_more"`
		SessionsHasMore bool                     `json:"sessions_has_more"`
		RunsHasMore     bool                     `json:"runs_has_more"`
	}
	_ = json.Unmarshal(bootRR.Body.Bytes(), &bootResp)
	if len(bootResp.Sessions) != 2 || !bootResp.HasMore || !bootResp.SessionsHasMore {
		t.Fatalf("unexpected bootstrap sessions pagination: %#v", bootResp)
	}
	if len(bootResp.Runs) != 2 || !bootResp.RunsHasMore {
		t.Fatalf("unexpected bootstrap runs pagination: %#v", bootResp)
	}
}

func TestChatAndReportCaptureValidateSessionBeforeGetOrCreate(t *testing.T) {
	setupPaginationAndScopeTestEnv(t)
	ctx := context.Background()
	now := time.Now()
	_ = sessionRepo.Create(ctx, &domain.Session{
		ID: "s_other", WorkspaceID: "w_2", UserID: "u_2", Title: "Other",
		Status: domain.SessionStatusActive, CreatedAt: now, UpdatedAt: now, LastSeenAt: now,
	})

	idCtx := auth.WithIdentity(context.Background(), auth.Identity{
		UserID: "u_1", WorkspaceID: "w_1",
	})

	for _, tc := range []struct {
		name      string
		sessionID string
		wantCode  int
	}{
		{name: "missing session", sessionID: "s_missing", wantCode: http.StatusNotFound},
		{name: "cross workspace session", sessionID: "s_other", wantCode: http.StatusForbidden},
	} {
		t.Run("chat_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+tc.sessionID+"/chat", strings.NewReader(`{"content":"hi"}`))
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("sessionID", tc.sessionID)
			req = req.WithContext(context.WithValue(idCtx, chi.RouteCtxKey, rctx))
			rr := httptest.NewRecorder()
			ChatHandler(rr, req)
			if rr.Code != tc.wantCode {
				t.Fatalf("expected %d, got %d: %s", tc.wantCode, rr.Code, rr.Body.String())
			}
			if _, ok, err := sessionManager.Peek(tc.sessionID, "w_1", "u_1"); err != nil || ok {
				t.Fatalf("expected sessionManager.GetOrCreate NOT to be called, ok=%t err=%v", ok, err)
			}
		})

		t.Run("report_capture_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+tc.sessionID+"/report/view", nil)
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("sessionID", tc.sessionID)
			req = req.WithContext(context.WithValue(idCtx, chi.RouteCtxKey, rctx))
			rr := httptest.NewRecorder()
			CaptureReportViewHandler(rr, req)
			if rr.Code != tc.wantCode {
				t.Fatalf("expected %d, got %d: %s", tc.wantCode, rr.Code, rr.Body.String())
			}
			if _, ok, err := sessionManager.Peek(tc.sessionID, "w_1", "u_1"); err != nil || ok {
				t.Fatalf("expected sessionManager.GetOrCreate NOT to be called, ok=%t err=%v", ok, err)
			}
		})
	}
}

func TestReadyzHandlerProbesDependencies(t *testing.T) {
	setupPaginationAndScopeTestEnv(t)

	pyHealthy := true
	pySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" || !pyHealthy {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer pySrv.Close()

	config.Cfg.PythonMCPURL = pySrv.URL

	req := httptest.NewRequest(http.MethodGet, "/api/readyz", nil)
	rr := httptest.NewRecorder()
	ReadyzHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 readyz, got %d: %s", rr.Code, rr.Body.String())
	}

	pyHealthy = false
	rr2 := httptest.NewRecorder()
	ReadyzHandler(rr2, req)
	if rr2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when python-executor unhealthy, got %d: %s", rr2.Code, rr2.Body.String())
	}
}
