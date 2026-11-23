package domain

import "time"

type SemanticAssetKind string

const (
	SemanticAssetKindPatch SemanticAssetKind = "patch"
)

type SemanticAsset struct {
	ID                        string            `json:"id"`
	WorkspaceID               string            `json:"workspace_id"`
	SourceID                  string            `json:"source_id"`
	SchemaSignature           string            `json:"schema_signature"`
	AssetKind                 SemanticAssetKind `json:"asset_kind"`
	AssetKey                  string            `json:"asset_key"`
	AssetValueJSON            string            `json:"asset_value_json"`
	CreatedFromProfileID      string            `json:"created_from_profile_id"`
	CreatedFromConfirmationID string            `json:"created_from_confirmation_id"`
	CreatedBy                 string            `json:"created_by"`
	CreatedAt                 time.Time         `json:"created_at"`
	UpdatedAt                 time.Time         `json:"updated_at"`
}
