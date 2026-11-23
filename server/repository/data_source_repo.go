package repository

import (
	"context"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
)

type DataSourceRepository interface {
	Create(ctx context.Context, ds *domain.DataSource) error
	GetByID(ctx context.Context, id string) (*domain.DataSource, error)
	GetByFileID(ctx context.Context, fileID string) (*domain.DataSource, error)
	// GetByFileIDForSession scopes the file lookup to one session so two
	// sessions that reference the same backing file each get their own
	// session-scoped source instead of sharing the first row. Workspace-level
	// rows (empty session_id, including legacy uploads) are not returned.
	GetByFileIDForSession(ctx context.Context, fileID, sessionID string) (*domain.DataSource, error)
	// ListByWorkspace lists every source in the workspace, including
	// session-scoped uploads. Callers that expose a workspace-level view must
	// filter out rows whose SessionID is non-empty.
	ListByWorkspace(ctx context.Context, workspaceID string) ([]domain.DataSource, error)
	// ListForSession lists the sources visible to one session: workspace-level
	// sources (empty session_id, i.e. connection sources and legacy uploads)
	// plus file-upload sources owned by that session.
	ListForSession(ctx context.Context, workspaceID, sessionID string) ([]domain.DataSource, error)
	Update(ctx context.Context, ds *domain.DataSource) error
	UpdateStatus(ctx context.Context, id string, status domain.SourceStatus) error
	Delete(ctx context.Context, id string) error
}

// WorkspaceScopedSources filters a workspace listing down to the sources shared
// by every session: connection sources, and file-upload rows written before
// session scoping (empty SessionID). Session-scoped uploads are excluded so a
// workspace-level view never exposes another session's files.
func WorkspaceScopedSources(sources []domain.DataSource) []domain.DataSource {
	if len(sources) == 0 {
		return nil
	}
	scoped := make([]domain.DataSource, 0, len(sources))
	for _, ds := range sources {
		if ds.SessionID != "" {
			continue
		}
		scoped = append(scoped, ds)
	}
	return scoped
}

type SourceConfigRepository interface {
	Create(ctx context.Context, cfg *domain.SourceConfig) error
	GetBySourceID(ctx context.Context, sourceID string) (*domain.SourceConfig, error)
	Update(ctx context.Context, cfg *domain.SourceConfig) error
	UpdateTestResult(ctx context.Context, sourceID string, testedAt *time.Time, status string, errMsg *string) error
}

type SourceSnapshotRepository interface {
	Create(ctx context.Context, snapshot *domain.SourceSnapshot) error
	GetByID(ctx context.Context, id string) (*domain.SourceSnapshot, error)
	ListBySession(ctx context.Context, sessionID string) ([]domain.SourceSnapshot, error)
	ListBySource(ctx context.Context, sourceID string) ([]domain.SourceSnapshot, error)
	UpdateStatus(ctx context.Context, id string, status domain.SnapshotStatus, errorMsg *string) error
	UpdateRuntimeFacts(ctx context.Context, id string, rowsImported, rowsSkipped, importRowLimit int, importTruncated bool, importDurationMs, profileDurationMs int, snapshotSizeBytes int64, profileMode domain.ProfileMode) error
	UpdateSnapshotCompletion(ctx context.Context, id string, rowCount, colCount int, schemaSignature string, rowsImported, rowsSkipped, importRowLimit int, importTruncated bool, importDurationMs, profileDurationMs int, snapshotSizeBytes int64, profileMode domain.ProfileMode) error
	Delete(ctx context.Context, id string) error
}

type SessionSourceBindingRepository interface {
	Upsert(ctx context.Context, binding *domain.SessionSourceBinding) error
	GetBySession(ctx context.Context, sessionID string) ([]domain.SessionSourceBinding, error)
	GetBySessionSourceObject(ctx context.Context, sessionID, sourceID, sourceObjectKey string) (*domain.SessionSourceBinding, error)
	Delete(ctx context.Context, sessionID, sourceID, sourceObjectKey string) error
}

type SemanticProfileRepository interface {
	Create(ctx context.Context, profile *domain.SemanticProfile) error
	GetByID(ctx context.Context, id string) (*domain.SemanticProfile, error)
	ListBySession(ctx context.Context, sessionID string) ([]domain.SemanticProfile, error)
	ListBySource(ctx context.Context, sourceID string) ([]domain.SemanticProfile, error)
	UpdateStatus(ctx context.Context, id string, status domain.ProfileStatus) error
	UpdateProfileJSON(ctx context.Context, id string, profileJSON string) error
	Delete(ctx context.Context, id string) error
}

type SemanticConfirmationRepository interface {
	Create(ctx context.Context, confirmation *domain.SemanticConfirmation) error
	ListByProfile(ctx context.Context, profileID string) ([]domain.SemanticConfirmation, error)
	ListBySession(ctx context.Context, sessionID string) ([]domain.SemanticConfirmation, error)
	ListByWorkspace(ctx context.Context, workspaceID string) ([]domain.SemanticConfirmation, error)
	DeleteByProfile(ctx context.Context, profileID string) error
}

type SemanticAssetRepository interface {
	Upsert(ctx context.Context, asset *domain.SemanticAsset) error
	GetByID(ctx context.Context, assetID string) (*domain.SemanticAsset, error)
	ListByWorkspace(ctx context.Context, workspaceID string) ([]domain.SemanticAsset, error)
	ListBySchema(ctx context.Context, workspaceID, schemaSignature string) ([]domain.SemanticAsset, error)
	Delete(ctx context.Context, workspaceID, assetID string) error
}

type AuditEventRepository interface {
	Create(ctx context.Context, event *domain.AuditEvent) error
	ListByWorkspace(ctx context.Context, workspaceID string, limit int) ([]domain.AuditEvent, error)
}
