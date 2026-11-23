package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/auth"
	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/data"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/metadata"
	"github.com/ifnodoraemon/openDataAnalysis/repository"
	pgrepo "github.com/ifnodoraemon/openDataAnalysis/repository/postgres"
	sqliterepo "github.com/ifnodoraemon/openDataAnalysis/repository/sqlite"
	"github.com/ifnodoraemon/openDataAnalysis/service"
	"github.com/ifnodoraemon/openDataAnalysis/session"
	"github.com/ifnodoraemon/openDataAnalysis/storage"
	localstorage "github.com/ifnodoraemon/openDataAnalysis/storage/local"
	s3storage "github.com/ifnodoraemon/openDataAnalysis/storage/s3"
)

var (
	defaultIdentity            auth.Identity
	fileService                *service.FileService
	sourceService              *service.SourceService
	sourceConnectors           *service.SourceConnectorRegistry
	metadataStore              *metadata.Store
	tokenManager               *auth.TokenManager
	userRepo                   repository.UserRepository
	workspaceRepo              repository.WorkspaceRepository
	runRepo                    repository.RunRepository
	sessionRepo                repository.SessionRepository
	reportRepo                 repository.ReportRepository
	messageRepo                repository.MessageRepository
	dataSourceRepo             repository.DataSourceRepository
	sourceConfigRepo           repository.SourceConfigRepository
	snapshotRepo               repository.SourceSnapshotRepository
	sessionSourceBindingRepo   repository.SessionSourceBindingRepository
	semanticProfileRepo        repository.SemanticProfileRepository
	semanticConfirmationRepo   repository.SemanticConfirmationRepository
	semanticAssetRepo          repository.SemanticAssetRepository
	auditEventRepo             repository.AuditEventRepository
	revokedTokenRepo           repository.RevokedTokenRepository
	txManager                  repository.TxManager
	ShutdownEventPersistWorker func()
)

func Initialize() error {
	if err := ensureProductionReadiness(); err != nil {
		return err
	}
	if err := ensureSupportedBackends(); err != nil {
		return err
	}
	if err := ensureRequiredConfig(); err != nil {
		return err
	}
	tokenManager = auth.NewTokenManager(config.Cfg.AuthSecret)
	if config.Cfg.BootstrapDefaultIdentity {
		defaultIdentity = auth.Identity{
			UserID: config.Cfg.DefaultUserID, UserName: config.Cfg.DefaultUserName,
			UserEmail: config.Cfg.DefaultUserEmail, WorkspaceID: config.Cfg.DefaultWorkspaceID,
			Workspace: config.Cfg.DefaultWorkspaceName,
		}
	} else {
		defaultIdentity = auth.Identity{}
	}

	var (
		fileRepo repository.FileRepository
		err      error
	)

	switch config.Cfg.MetadataStore {
	case "postgres":
		fileRepo, err = initPostgresBackend()
	case "sqlite":
		fileRepo, err = initSQLiteBackend()
	default:
		return fmt.Errorf("不支持的元数据库类型: %s", config.Cfg.MetadataStore)
	}
	if err != nil {
		return err
	}

	tokenManager.SetRevocationStore(newRevocationStoreAdapter(revokedTokenRepo))
	if err := tokenManager.LoadRevocations(context.Background()); err != nil {
		return fmt.Errorf("加载令牌吊销记录失败: %w", err)
	}

	if config.Cfg.BootstrapDefaultIdentity {
		if err := ensureBootstrapIdentity(context.Background()); err != nil {
			return fmt.Errorf("初始化默认身份失败: %w", err)
		}
	}

	objectStorage, err := configuredObjectStorage()
	if err != nil {
		return err
	}

	fileService = &service.FileService{
		Storage:       objectStorage,
		FileRepo:      fileRepo,
		ReportRepo:    reportRepo,
		WorkspaceRepo: workspaceRepo,
		TxManager:     txManager,
		TempDir:       config.Cfg.TempDir,
	}

	sourceService = service.NewSourceService(
		dataSourceRepo,
		sourceConfigRepo,
		snapshotRepo,
		sessionSourceBindingRepo,
		semanticProfileRepo,
		semanticConfirmationRepo,
		semanticAssetRepo,
		auditEventRepo,
	)
	sourceService.SetTxManager(txManager)
	sourceService.SetFileProber(func(ctx context.Context, sessionID, workspaceID, fileID string) (*data.FileStructureProbe, error) {
		tempPath, file, err := fileService.MaterializeToTemp(ctx, sessionID, workspaceID, fileID)
		if err != nil {
			return nil, err
		}
		defer os.Remove(tempPath)
		probe, err := data.ProbeFileStructure(tempPath)
		if err != nil {
			return nil, err
		}
		if probe != nil && file != nil && probe.SizeBytes == 0 {
			probe.SizeBytes = file.SizeBytes
		}
		return probe, nil
	})
	sourceConnectors = service.NewSourceConnectorRegistry()
	sourceConnectors.Register(service.NewPostgresConnector(sourceService))
	sourceConnectors.Register(service.NewMySQLConnector(sourceService))
	sourceConnectors.Register(service.NewClickHouseConnector(sourceService))
	sourceConnectors.Register(service.NewFileUploadConnector(sourceService, fileService))

	// Datasource credentials use a dedicated secret when configured; otherwise
	// a domain-separated derivation of AUTH_SECRET keeps credential encryption
	// independent from token signing.
	credentialSecret := config.Cfg.DatasourceCredentialSecret
	if credentialSecret == "" {
		credentialSecret = config.Cfg.AuthSecret
	}
	sourceService.SetCredentialSecret(credentialSecret)
	sourceService.SetLiveConnectorResolver(func(sourceType domain.SourceType) (service.LiveQueryConnector, error) {
		connector, err := sourceConnectors.Get(sourceType)
		if err != nil {
			return nil, err
		}
		live, ok := connector.(service.LiveQueryConnector)
		if !ok {
			return nil, fmt.Errorf("source type %s does not support live read-only queries", sourceType)
		}
		return live, nil
	})

	sessionManager = session.NewManager(config.Cfg.CacheRoot, fileService, sourceService)
	sessionManager.SetSessionRepository(sessionRepo)

	// 注册全链路删除回调，供 TTL 清理器使用
	sessionManager.SetFullDeleteFunc(func(ctx context.Context, sessionID string) error {
		sess, err := sessionRepo.GetByID(ctx, sessionID)
		if err != nil {
			return err
		}
		return deleteSessionResources(ctx, *sess)
	})

	sessionManager.StartPeriodicCleanup(
		config.Cfg.SessionTTLHours,
		config.Cfg.TraceRetentionDays,
		config.Cfg.LLMDebugDir,
		config.Cfg.TempDir,
		config.Cfg.TempCleanupOnStart,
	)

	StartLoginCleanup()
	ShutdownEventPersistWorker = startEventPersistWorker()
	return nil
}

func initSQLiteBackend() (repository.FileRepository, error) {
	store, err := metadata.Open(config.Cfg.MetadataDBPath)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 元数据库失败: %w", err)
	}
	metadataStore = store
	txManager = sqliterepo.NewTxManager(store.DB)

	userRepo = sqliterepo.NewUserRepository(store.DB)
	workspaceRepo = sqliterepo.NewWorkspaceRepository(store.DB)
	fileRepo := sqliterepo.NewFileRepository(store.DB)
	reportRepo = sqliterepo.NewReportRepository(store.DB)
	sessionRepo = sqliterepo.NewSessionRepository(store.DB)
	runRepo = sqliterepo.NewRunRepository(store.DB)
	messageRepo = sqliterepo.NewMessageRepository(store.DB)
	dataSourceRepo = sqliterepo.NewDataSourceRepository(store.DB)
	sourceConfigRepo = sqliterepo.NewSourceConfigRepository(store.DB)
	snapshotRepo = sqliterepo.NewSourceSnapshotRepository(store.DB)
	sessionSourceBindingRepo = sqliterepo.NewSessionSourceBindingRepository(store.DB)
	semanticProfileRepo = sqliterepo.NewSemanticProfileRepository(store.DB)
	semanticConfirmationRepo = sqliterepo.NewSemanticConfirmationRepository(store.DB)
	semanticAssetRepo = sqliterepo.NewSemanticAssetRepository(store.DB)
	auditEventRepo = sqliterepo.NewAuditEventRepository(store.DB)
	revokedTokenRepo = sqliterepo.NewRevokedTokenRepository(store.DB)
	return fileRepo, nil
}

func initPostgresBackend() (repository.FileRepository, error) {
	ctx := context.Background()
	pgStore, err := metadata.OpenPostgres(ctx, config.Cfg.PostgresDSN)
	if err != nil {
		return nil, fmt.Errorf("执行 Postgres 迁移失败: %w", err)
	}
	metadataStore = &metadata.Store{DB: pgStore.DB, Dialect: metadata.DialectPostgres}

	pool, err := pgrepo.NewPool(ctx, config.Cfg.PostgresDSN)
	if err != nil {
		return nil, fmt.Errorf("连接 Postgres 连接池失败: %w", err)
	}
	txManager = pgrepo.NewTxManager(pool)

	userRepo = pgrepo.NewUserRepository(pool)
	workspaceRepo = pgrepo.NewWorkspaceRepository(pool)
	fileRepo := pgrepo.NewFileRepository(pool)
	reportRepo = pgrepo.NewReportRepository(pool)
	sessionRepo = pgrepo.NewSessionRepository(pool)
	runRepo = pgrepo.NewRunRepository(pool)
	messageRepo = pgrepo.NewMessageRepository(pool)
	dataSourceRepo = pgrepo.NewDataSourceRepository(pool)
	sourceConfigRepo = pgrepo.NewSourceConfigRepository(pool)
	snapshotRepo = pgrepo.NewSourceSnapshotRepository(pool)
	sessionSourceBindingRepo = pgrepo.NewSessionSourceBindingRepository(pool)
	semanticProfileRepo = pgrepo.NewSemanticProfileRepository(pool)
	semanticConfirmationRepo = pgrepo.NewSemanticConfirmationRepository(pool)
	semanticAssetRepo = pgrepo.NewSemanticAssetRepository(pool)
	auditEventRepo = pgrepo.NewAuditEventRepository(pool)
	revokedTokenRepo = pgrepo.NewRevokedTokenRepository(pool)

	return fileRepo, nil
}

func ensureBootstrapIdentity(ctx context.Context) error {
	user, err := userRepo.GetByID(ctx, defaultIdentity.UserID)
	if errors.Is(err, repository.ErrNotFound) {
		passwordHash, hashErr := auth.HashPassword(config.Cfg.DefaultUserPassword)
		if hashErr != nil {
			return fmt.Errorf("hash bootstrap password: %w", hashErr)
		}
		now := time.Now()
		user = &domain.User{
			ID:           defaultIdentity.UserID,
			Email:        defaultIdentity.UserEmail,
			PasswordHash: passwordHash,
			Name:         defaultIdentity.UserName,
			Status:       domain.UserStatusActive,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := userRepo.Create(ctx, user); err != nil {
			return fmt.Errorf("create bootstrap user: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("read bootstrap user: %w", err)
	} else if user.Email != defaultIdentity.UserEmail || user.Name != defaultIdentity.UserName || user.Status != domain.UserStatusActive || !auth.VerifyPassword(config.Cfg.DefaultUserPassword, user.PasswordHash) {
		return fmt.Errorf("persisted bootstrap user does not exactly match configured identity")
	}

	workspace, err := workspaceRepo.GetByID(ctx, defaultIdentity.WorkspaceID)
	if errors.Is(err, repository.ErrNotFound) {
		now := time.Now()
		workspace = &domain.Workspace{
			ID:          defaultIdentity.WorkspaceID,
			Name:        defaultIdentity.Workspace,
			Slug:        defaultIdentity.WorkspaceID,
			OwnerUserID: defaultIdentity.UserID,
			Status:      domain.WorkspaceStatusActive,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := workspaceRepo.CreateWorkspace(ctx, workspace); err != nil {
			return fmt.Errorf("create bootstrap workspace: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("read bootstrap workspace: %w", err)
	} else if workspace.Name != defaultIdentity.Workspace || workspace.Slug != defaultIdentity.WorkspaceID || workspace.OwnerUserID != defaultIdentity.UserID || workspace.Status != domain.WorkspaceStatusActive {
		return fmt.Errorf("persisted bootstrap workspace does not exactly match configured workspace")
	}

	isMember, err := workspaceRepo.IsMember(ctx, defaultIdentity.WorkspaceID, defaultIdentity.UserID)
	if err != nil {
		return fmt.Errorf("read bootstrap workspace membership: %w", err)
	}
	if !isMember {
		if err := workspaceRepo.AddMember(ctx, &domain.WorkspaceMember{
			WorkspaceID: defaultIdentity.WorkspaceID,
			UserID:      defaultIdentity.UserID,
			Role:        domain.WorkspaceRoleOwner,
			CreatedAt:   time.Now(),
		}); err != nil {
			return fmt.Errorf("create bootstrap workspace membership: %w", err)
		}
	}
	return nil
}

func ensureProductionReadiness() error {
	if config.Cfg == nil {
		return fmt.Errorf("配置尚未加载")
	}
	if config.Cfg.IsProduction() {
		if err := config.Cfg.ValidateProductionReadiness(); err != nil {
			return fmt.Errorf("当前版本仅支持单节点 development 模式（inprocess/session_sqlite）：%w", err)
		}
		return fmt.Errorf("当前版本仅支持单节点 development 模式（inprocess/session_sqlite）")
	}
	return config.Cfg.ValidateProductionReadiness()
}

func ensureSupportedBackends() error {
	if config.Cfg == nil {
		return fmt.Errorf("配置尚未加载")
	}
	requirements := []struct {
		Env       string
		Value     string
		Supported []string
	}{
		{Env: "METADATA_STORE", Value: config.Cfg.MetadataStore, Supported: []string{"sqlite", "postgres"}},
		{Env: "STORAGE_PROVIDER", Value: config.Cfg.StorageProvider, Supported: []string{"local", "s3"}},
		{Env: "RUN_BACKEND", Value: config.Cfg.RunBackend, Supported: []string{"inprocess"}},
		{Env: "ANALYSIS_STORE", Value: config.Cfg.AnalysisStore, Supported: []string{"session_sqlite"}},
		{Env: "PYTHON_ARTIFACT_STORE", Value: config.Cfg.PythonArtifactStore, Supported: []string{"object_storage"}},
	}
	for _, requirement := range requirements {
		isSupported := false
		for _, s := range requirement.Supported {
			if requirement.Value == s {
				isSupported = true
				break
			}
		}
		if !isSupported {
			return fmt.Errorf("不支持的后端配置 %s=%s（当前版本仅支持单节点 development 模式（inprocess/session_sqlite））", requirement.Env, requirement.Value)
		}
	}
	return nil
}

func configuredObjectStorage() (storage.ObjectStorage, error) {
	if config.Cfg == nil {
		return nil, fmt.Errorf("配置尚未加载")
	}
	switch config.Cfg.StorageProvider {
	case "local":
		return localstorage.New(config.Cfg.StorageRoot, ""), nil
	case "s3":
		s3Store, err := s3storage.New(context.Background(), s3storage.Config{
			Endpoint:       config.Cfg.S3Endpoint,
			Region:         config.Cfg.S3Region,
			Bucket:         config.Cfg.S3Bucket,
			AccessKey:      config.Cfg.S3AccessKey,
			SecretKey:      config.Cfg.S3SecretKey,
			ForcePathStyle: config.Cfg.S3ForcePathStyle,
		})
		if err != nil {
			return nil, fmt.Errorf("初始化 S3 对象存储失败: %w", err)
		}
		return s3Store, nil
	default:
		return nil, fmt.Errorf("不支持的对象存储类型: %s", config.Cfg.StorageProvider)
	}
}

func AuthMiddleware(next http.Handler) http.Handler {
	return auth.Middleware(tokenManager)(next)
}

func ensureRequiredConfig() error {
	if config.Cfg == nil {
		return fmt.Errorf("配置尚未加载")
	}
	required := map[string]string{
		"AUTH_SECRET": config.Cfg.AuthSecret,
	}
	if config.Cfg.BootstrapDefaultIdentity {
		required["DEFAULT_USER_ID"] = config.Cfg.DefaultUserID
		required["DEFAULT_USER_EMAIL"] = config.Cfg.DefaultUserEmail
		required["DEFAULT_USER_NAME"] = config.Cfg.DefaultUserName
		required["DEFAULT_USER_PASSWORD"] = config.Cfg.DefaultUserPassword
		required["DEFAULT_WORKSPACE_ID"] = config.Cfg.DefaultWorkspaceID
		required["DEFAULT_WORKSPACE_NAME"] = config.Cfg.DefaultWorkspaceName
	}
	for key, value := range required {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("缺少必需配置项: %s", key)
		}
		if strings.TrimSpace(value) != value {
			return fmt.Errorf("配置项 %s 不能包含首尾空白字符", key)
		}
	}
	if len(config.Cfg.AuthSecret) < 32 {
		return fmt.Errorf("AUTH_SECRET 长度至少需要 32 字节")
	}
	return nil
}
