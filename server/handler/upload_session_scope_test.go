package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/auth"
	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	"github.com/ifnodoraemon/openDataAnalysis/repository"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
	"github.com/ifnodoraemon/openDataAnalysis/service"
	"github.com/ifnodoraemon/openDataAnalysis/session"
	localstorage "github.com/ifnodoraemon/openDataAnalysis/storage/local"
)

// wireUploadTestGlobals builds the globals UploadHandler depends on and seeds
// one workspace with two sessions in different upload scopes.
func wireUploadTestGlobals(t *testing.T) *metadata.Store {
	t.Helper()
	root := t.TempDir()
	config.Cfg = &config.Config{}
	store, err := metadata.Open(root + "/metadata.db")
	if err != nil {
		t.Fatalf("open metadata: %v", err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })

	previous := struct {
		store       *metadata.Store
		fileService *service.FileService
		source      *service.SourceService
		connectors  *service.SourceConnectorRegistry
		manager     *session.Manager
	}{metadataStore, fileService, sourceService, sourceConnectors, sessionManager}
	t.Cleanup(func() {
		metadataStore, fileService, sourceService, sourceConnectors, sessionManager =
			previous.store, previous.fileService, previous.source, previous.connectors, previous.manager
	})

	metadataStore = store
	userRepo = sqliterepo.NewUserRepository(store.DB)
	workspaceRepo = sqliterepo.NewWorkspaceRepository(store.DB)
	fileRepo := sqliterepo.NewFileRepository(store.DB)
	reportRepo = sqliterepo.NewReportRepository(store.DB)
	sessionRepo = sqliterepo.NewSessionRepository(store.DB)
	dataSourceRepo = sqliterepo.NewDataSourceRepository(store.DB)
	sourceConfigRepo = sqliterepo.NewSourceConfigRepository(store.DB)
	snapshotRepo = sqliterepo.NewSourceSnapshotRepository(store.DB)
	sessionSourceBindingRepo = sqliterepo.NewSessionSourceBindingRepository(store.DB)
	semanticProfileRepo = sqliterepo.NewSemanticProfileRepository(store.DB)
	semanticConfirmationRepo = sqliterepo.NewSemanticConfirmationRepository(store.DB)
	semanticAssetRepo = sqliterepo.NewSemanticAssetRepository(store.DB)
	auditEventRepo = sqliterepo.NewAuditEventRepository(store.DB)

	fileService = &service.FileService{
		Storage:       localstorage.New(root+"/objects", ""),
		FileRepo:      fileRepo,
		ReportRepo:    reportRepo,
		WorkspaceRepo: workspaceRepo,
		TempDir:       root + "/tmp",
	}
	sourceService = service.NewSourceService(
		dataSourceRepo, sourceConfigRepo, snapshotRepo, sessionSourceBindingRepo,
		semanticProfileRepo, semanticConfirmationRepo, semanticAssetRepo, auditEventRepo,
	)
	sourceConnectors = service.NewSourceConnectorRegistry()
	sourceConnectors.Register(service.NewFileUploadConnector(sourceService, fileService))
	sessionManager = session.NewManager(root+"/cache", fileService, sourceService)
	sessionManager.SetSessionRepository(sessionRepo)

	now := time.Now()
	if err := userRepo.Create(context.Background(), &domain.User{
		ID: "u_1", Email: "u@example.com", PasswordHash: mustHashPassword(t, "admin@123"),
		Name: "User", Status: domain.UserStatusActive, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := workspaceRepo.CreateWorkspace(context.Background(), &domain.Workspace{
		ID: "w_1", Name: "Workspace", Slug: "workspace", OwnerUserID: "u_1",
		Status: domain.WorkspaceStatusActive, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := workspaceRepo.AddMember(context.Background(), &domain.WorkspaceMember{
		WorkspaceID: "w_1", UserID: "u_1", Role: domain.WorkspaceRoleOwner, CreatedAt: now,
	}); err != nil {
		t.Fatalf("add workspace member: %v", err)
	}
	for _, sessionID := range []string{"s_1", "s_2"} {
		if err := sessionRepo.Create(context.Background(), &domain.Session{
			ID: sessionID, WorkspaceID: "w_1", UserID: "u_1", Title: "",
			Status: domain.SessionStatusActive, CreatedAt: now, UpdatedAt: now, LastSeenAt: now,
		}); err != nil {
			t.Fatalf("create session %s: %v", sessionID, err)
		}
	}
	return store
}

func postUpload(t *testing.T, sessionID, fileName, content string) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/upload?session_id="+sessionID, &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request = request.WithContext(auth.WithIdentity(request.Context(), auth.Identity{
		UserID: "u_1", UserName: "User", UserEmail: "u@example.com",
		WorkspaceID: "w_1", Workspace: "Workspace",
	}))
	recorder := httptest.NewRecorder()
	UploadHandler(recorder, request)

	var payload map[string]interface{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode upload response %q: %v", recorder.Body.String(), err)
	}
	return recorder, payload
}

func TestUploadHandlerScopesUploadedSourceToSession(t *testing.T) {
	wireUploadTestGlobals(t)
	ctx := context.Background()

	firstRecorder, first := postUpload(t, "s_1", "sales.csv", "region,amount\neast,10\n")
	if firstRecorder.Code != http.StatusOK {
		t.Fatalf("upload for session 1 failed: status=%d body=%s", firstRecorder.Code, firstRecorder.Body.String())
	}
	firstSourceID, _ := first["source_id"].(string)
	if firstSourceID == "" {
		t.Fatalf("upload response has no source_id: %#v", first)
	}
	firstSource, err := dataSourceRepo.GetByID(ctx, firstSourceID)
	if err != nil {
		t.Fatalf("load uploaded source: %v", err)
	}
	if firstSource.SessionID != "s_1" {
		t.Fatalf("expected the upload source to belong to session s_1, got %q", firstSource.SessionID)
	}

	_, second := postUpload(t, "s_2", "costs.csv", "item,cost\nrent,5\n")
	secondSourceID, _ := second["source_id"].(string)
	if secondSourceID == "" || secondSourceID == firstSourceID {
		t.Fatalf("expected a distinct source for session 2, got %q and %q", firstSourceID, secondSourceID)
	}
	secondSource, err := dataSourceRepo.GetByID(ctx, secondSourceID)
	if err != nil {
		t.Fatalf("load second uploaded source: %v", err)
	}
	if secondSource.SessionID != "s_2" {
		t.Fatalf("expected the upload source to belong to session s_2, got %q", secondSource.SessionID)
	}

	// Each session's pending upload list contains only its own unbound uploads.
	pending := func(sessionID string) map[string]struct{} {
		t.Helper()
		items, err := sourceService.ListPendingFileSources(ctx, "w_1", sessionID)
		if err != nil {
			t.Fatalf("list pending uploads for %s: %v", sessionID, err)
		}
		ids := make(map[string]struct{}, len(items))
		for _, item := range items {
			ids[item.SourceID] = struct{}{}
		}
		return ids
	}
	if _, ok := pending("s_1")[secondSourceID]; ok {
		t.Error("session 1 sees session 2's uploaded source as pending")
	}
	if _, ok := pending("s_2")[firstSourceID]; ok {
		t.Error("session 2 sees session 1's uploaded source as pending")
	}

	// The workspace-level data source listing hides session-scoped uploads.
	allWorkspaceSources, err := dataSourceRepo.ListByWorkspace(ctx, "w_1")
	if err != nil {
		t.Fatalf("list workspace data sources: %v", err)
	}
	for _, ds := range repository.WorkspaceScopedSources(allWorkspaceSources) {
		if ds.ID == firstSourceID || ds.ID == secondSourceID {
			t.Errorf("workspace data source view leaked session-scoped upload %s", ds.ID)
		}
	}
}

func postUploadWithContentType(t *testing.T, sessionID, userID, fileName, partContentType, content string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, fileName))
	if partContentType != "" {
		h.Set("Content-Type", partContentType)
	}
	part, err := writer.CreatePart(h)
	if err != nil {
		t.Fatalf("create part: %v", err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/upload?session_id="+sessionID, &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request = request.WithContext(auth.WithIdentity(request.Context(), auth.Identity{
		UserID: userID, UserName: "User", UserEmail: "u@example.com",
		WorkspaceID: "w_1", Workspace: "Workspace",
	}))
	recorder := httptest.NewRecorder()
	UploadHandler(recorder, request)
	return recorder
}

func TestUploadHandlerAcceptsCSVWithCharsetParam(t *testing.T) {
	wireUploadTestGlobals(t)

	rec := postUploadWithContentType(t, "s_1", "u_1", "utf8.csv", "text/csv; charset=utf-8", "name,val\na,1\n")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for text/csv; charset=utf-8, got %d: %s", rec.Code, rec.Body.String())
	}

	badRec := postUploadWithContentType(t, "s_1", "u_1", "bad.csv", "text/plain; charset=utf-8", "name,val\na,1\n")
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed mime type, got %d: %s", badRec.Code, badRec.Body.String())
	}
	if !strings.Contains(badRec.Body.String(), "不允许使用 MIME 类型") {
		t.Fatalf("expected Chinese mime rejection message, got %q", badRec.Body.String())
	}
}

func TestUploadHandlerRejectsNonMember(t *testing.T) {
	wireUploadTestGlobals(t)

	rec := postUploadWithContentType(t, "s_1", "u_outsider", "sales.csv", "text/csv; charset=utf-8", "name,val\na,1\n")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-member upload, got %d: %s", rec.Code, rec.Body.String())
	}
}
