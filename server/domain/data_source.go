package domain

import "time"

type SourceType string
type SourceStatus string

const (
	SourceTypeFileUpload           SourceType = "file_upload"
	SourceTypePostgresConnection   SourceType = "postgres_connection"
	SourceTypeMySQLConnection      SourceType = "mysql_connection"
	SourceTypeClickHouseConnection SourceType = "clickhouse_connection"

	SourceStatusActive   SourceStatus = "active"
	SourceStatusInvalid  SourceStatus = "invalid"
	SourceStatusDisabled SourceStatus = "disabled"
)

type DataSource struct {
	ID          string
	WorkspaceID string
	// SessionID scopes file-upload sources to the session that uploaded the
	// file. An empty SessionID marks a workspace-level source (connection
	// sources are shared across sessions) or a file-upload row written before
	// session scoping was introduced, which is treated as visible to every
	// session.
	SessionID  string
	Name       string
	SourceType SourceType
	Status     SourceStatus
	FileID     *string
	CreatedBy  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}
