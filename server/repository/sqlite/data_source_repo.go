package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
)

type DataSourceRepository struct{ db DBTX }

func NewDataSourceRepository(db DBTX) *DataSourceRepository { return &DataSourceRepository{db: db} }

const dataSourceColumns = `id, workspace_id, session_id, name, source_type, status, file_id, created_by, created_at, updated_at`

func (r *DataSourceRepository) Create(ctx context.Context, ds *domain.DataSource) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO data_sources (`+dataSourceColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ds.ID, ds.WorkspaceID, ds.SessionID, ds.Name, string(ds.SourceType), string(ds.Status), ds.FileID, ds.CreatedBy, ds.CreatedAt, ds.UpdatedAt)
	return err
}

func scanDataSourceRow(row interface{ Scan(...interface{}) error }) (*domain.DataSource, error) {
	var ds domain.DataSource
	var sourceType, status string
	var fileID sql.NullString
	if err := row.Scan(&ds.ID, &ds.WorkspaceID, &ds.SessionID, &ds.Name, &sourceType, &status, &fileID, &ds.CreatedBy, &ds.CreatedAt, &ds.UpdatedAt); err != nil {
		return nil, err
	}
	ds.SourceType = domain.SourceType(sourceType)
	ds.Status = domain.SourceStatus(status)
	if fileID.Valid {
		ds.FileID = &fileID.String
	}
	return &ds, nil
}

func (r *DataSourceRepository) GetByID(ctx context.Context, id string) (*domain.DataSource, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+dataSourceColumns+` FROM data_sources WHERE id = ?`, id)
	ds, err := scanDataSourceRow(row)
	if err != nil {
		return nil, normalizeLookupError(err)
	}
	return ds, nil
}

func (r *DataSourceRepository) GetByFileID(ctx context.Context, fileID string) (*domain.DataSource, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+dataSourceColumns+` FROM data_sources WHERE file_id = ? ORDER BY created_at ASC LIMIT 1`, fileID)
	ds, err := scanDataSourceRow(row)
	if err != nil {
		return nil, normalizeLookupError(err)
	}
	return ds, nil
}

func (r *DataSourceRepository) GetByFileIDForSession(ctx context.Context, fileID, sessionID string) (*domain.DataSource, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+dataSourceColumns+` FROM data_sources WHERE file_id = ? AND session_id = ? ORDER BY created_at ASC LIMIT 1`, fileID, sessionID)
	ds, err := scanDataSourceRow(row)
	if err != nil {
		return nil, normalizeLookupError(err)
	}
	return ds, nil
}

func (r *DataSourceRepository) ListByWorkspace(ctx context.Context, workspaceID string) ([]domain.DataSource, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+dataSourceColumns+` FROM data_sources WHERE workspace_id = ? ORDER BY created_at ASC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return collectDataSources(rows)
}

func (r *DataSourceRepository) ListForSession(ctx context.Context, workspaceID, sessionID string) ([]domain.DataSource, error) {
	// The empty session_id branch keeps workspace-shared connection sources and
	// legacy file-upload rows (written before session scoping) visible.
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+dataSourceColumns+` FROM data_sources WHERE workspace_id = ? AND (session_id = ? OR session_id = '') ORDER BY created_at ASC`,
		workspaceID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return collectDataSources(rows)
}

func collectDataSources(rows *sql.Rows) ([]domain.DataSource, error) {
	var results []domain.DataSource
	for rows.Next() {
		ds, err := scanDataSourceRow(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, *ds)
	}
	return results, rows.Err()
}

func (r *DataSourceRepository) Update(ctx context.Context, ds *domain.DataSource) error {
	ds.UpdatedAt = time.Now()
	_, err := r.db.ExecContext(ctx,
		`UPDATE data_sources SET name = ?, status = ?, updated_at = ? WHERE id = ?`,
		ds.Name, string(ds.Status), ds.UpdatedAt, ds.ID)
	return err
}

func (r *DataSourceRepository) UpdateStatus(ctx context.Context, id string, status domain.SourceStatus) error {
	_, err := r.db.ExecContext(ctx, `UPDATE data_sources SET status = ?, updated_at = ? WHERE id = ?`, string(status), time.Now(), id)
	return err
}

func (r *DataSourceRepository) Delete(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM data_sources WHERE id = ?`, id)
	return err
}
