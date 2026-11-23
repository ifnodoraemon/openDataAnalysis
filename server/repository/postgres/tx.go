package postgres

import (
	"context"
	"errors"

	"github.com/ifnodoraemon/openDataAnalysis/repository"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TxManager coordinates PostgreSQL transactions over *pgxpool.Pool.
type TxManager struct {
	pool *pgxpool.Pool
}

func NewTxManager(pool *pgxpool.Pool) *TxManager {
	return &TxManager{pool: pool}
}

func (m *TxManager) WithTx(ctx context.Context, fn func(repos repository.TxRepositories) error) error {
	tx, err := m.pool.BeginTx(ctx, pgx.TxOptions{})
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
		if rbErr := tx.Rollback(ctx); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
			return errors.Join(err, rbErr)
		}
		return err
	}
	return tx.Commit(ctx)
}
