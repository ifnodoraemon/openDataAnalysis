package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ifnodoraemon/openDataAnalysis/repository"
)

// TxManager coordinates SQLite transactions over *sql.DB.
type TxManager struct {
	db *sql.DB
}

func NewTxManager(db *sql.DB) *TxManager {
	return &TxManager{db: db}
}

func (m *TxManager) WithTx(ctx context.Context, fn func(repos repository.TxRepositories) error) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	repos := repository.TxRepositories{
		Users:                 NewUserRepository(tx),
		Workspaces:            NewWorkspaceRepository(tx),
		Files:                 NewFileRepository(tx),
		Reports:               NewReportRepository(tx),
		DataSources:           NewDataSourceRepository(tx),
		SourceConfigs:         NewSourceConfigRepository(tx),
		SourceSnapshots:       NewSourceSnapshotRepository(tx),
		SessionSourceBindings: NewSessionSourceBindingRepository(tx),
		SemanticProfiles:      NewSemanticProfileRepository(tx),
		SemanticConfirmations: NewSemanticConfirmationRepository(tx),
		SemanticAssets:        NewSemanticAssetRepository(tx),
		AuditEvents:           NewAuditEventRepository(tx),
	}
	if err := fn(repos); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			return errors.Join(err, rbErr)
		}
		return err
	}
	return tx.Commit()
}
