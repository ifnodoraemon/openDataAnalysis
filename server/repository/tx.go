package repository

import "context"

// TxRepositories bundles repository instances bound to a single database
// transaction so cross-repository operations execute atomically.
type TxRepositories struct {
	Users                 UserRepository
	Workspaces            WorkspaceRepository
	Files                 FileRepository
	Reports               ReportRepository
	DataSources           DataSourceRepository
	SourceConfigs         SourceConfigRepository
	SourceSnapshots       SourceSnapshotRepository
	SessionSourceBindings SessionSourceBindingRepository
	SemanticProfiles      SemanticProfileRepository
	SemanticConfirmations SemanticConfirmationRepository
	SemanticAssets        SemanticAssetRepository
	AuditEvents           AuditEventRepository
}

// TxManager executes fn inside a single database transaction. Returning an
// error rolls back the transaction; returning nil commits it.
type TxManager interface {
	WithTx(ctx context.Context, fn func(repos TxRepositories) error) error
}
