package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/repository"
)

func (s *SourceService) upsertSemanticAssetsFromConfirmation(ctx context.Context, profile *domain.SemanticProfile, confirmation *domain.SemanticConfirmation) ([]string, error) {
	return s.upsertSemanticAssetsWithRepos(ctx, repository.TxRepositories{
		SemanticAssets: s.SemanticAssetRepo,
		AuditEvents:    s.AuditEventRepo,
	}, profile, confirmation)
}

func (s *SourceService) upsertSemanticAssetsWithRepos(ctx context.Context, repos repository.TxRepositories, profile *domain.SemanticProfile, confirmation *domain.SemanticConfirmation) ([]string, error) {
	if repos.SemanticAssets == nil {
		return nil, fmt.Errorf("semantic asset repository is not configured")
	}
	if profile == nil || confirmation == nil {
		return nil, fmt.Errorf("profile and confirmation are required")
	}
	assets, err := semanticAssetsFromConfirmation(profile, confirmation)
	if err != nil {
		return nil, err
	}
	for i := range assets {
		if err := repos.SemanticAssets.Upsert(ctx, &assets[i]); err != nil {
			return nil, fmt.Errorf("upsert semantic asset %s/%s: %w", assets[i].AssetKind, assets[i].AssetKey, err)
		}
		payloadJSON, err := auditPayloadJSON(map[string]interface{}{
			"asset_kind":       string(assets[i].AssetKind),
			"asset_key":        assets[i].AssetKey,
			"asset_id":         assets[i].ID,
			"schema_signature": assets[i].SchemaSignature,
			"profile_id":       profile.ID,
			"confirmation_id":  confirmation.ID,
		})
		if err != nil {
			return nil, fmt.Errorf("serialize semantic asset audit facts: %w", err)
		}
		if err := recordAuditWithRepo(ctx, repos.AuditEvents, domain.AuditEvent{
			WorkspaceID:  assets[i].WorkspaceID,
			SessionID:    confirmation.SessionID,
			ActorUserID:  confirmation.ConfirmedBy,
			EventType:    "semantic_asset_upserted",
			ResourceType: "semantic_asset",
			ResourceID:   string(assets[i].AssetKind) + ":" + assets[i].AssetKey,
			PayloadJSON:  payloadJSON,
		}); err != nil {
			return nil, fmt.Errorf("record semantic asset audit %s/%s: %w", assets[i].AssetKind, assets[i].AssetKey, err)
		}
	}
	return nil, nil
}

func semanticAssetsFromConfirmation(profile *domain.SemanticProfile, confirmation *domain.SemanticConfirmation) ([]domain.SemanticAsset, error) {
	var patch map[string]json.RawMessage
	if err := decodeStrictJSON([]byte(confirmation.OverridesJSON), &patch); err != nil {
		return nil, err
	}
	if patch == nil {
		return nil, fmt.Errorf("confirmation patch must be a JSON object")
	}
	patchJSON, err := json.Marshal(patch)
	if err != nil {
		return nil, fmt.Errorf("serialize confirmation patch: %w", err)
	}
	if confirmation.ID == "" || confirmation.ID != strings.TrimSpace(confirmation.ID) {
		return nil, fmt.Errorf("confirmation ID must be a non-empty exact value")
	}
	now := time.Now()
	return []domain.SemanticAsset{{
		ID:                        semanticAssetID(confirmation.WorkspaceID, profile.SchemaSignature, domain.SemanticAssetKindPatch, confirmation.ID),
		WorkspaceID:               confirmation.WorkspaceID,
		SourceID:                  profile.SourceID,
		SchemaSignature:           profile.SchemaSignature,
		AssetKind:                 domain.SemanticAssetKindPatch,
		AssetKey:                  confirmation.ID,
		AssetValueJSON:            string(patchJSON),
		CreatedFromProfileID:      profile.ID,
		CreatedFromConfirmationID: confirmation.ID,
		CreatedBy:                 confirmation.ConfirmedBy,
		CreatedAt:                 now,
		UpdatedAt:                 now,
	}}, nil
}

func semanticAssetID(workspaceID, schemaSignature string, kind domain.SemanticAssetKind, key string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{workspaceID, schemaSignature, string(kind), key}, "\x00")))
	return "sa_" + fmt.Sprintf("%x", sum[:])[:20]
}

func auditPayloadJSON(payload map[string]interface{}) (string, error) {
	out, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (s *SourceService) recordAudit(ctx context.Context, event domain.AuditEvent) error {
	return recordAuditWithRepo(ctx, s.AuditEventRepo, event)
}

func recordAuditWithRepo(ctx context.Context, auditRepo repository.AuditEventRepository, event domain.AuditEvent) error {
	if auditRepo == nil || strings.TrimSpace(event.WorkspaceID) == "" || strings.TrimSpace(event.EventType) == "" {
		return fmt.Errorf("audit repository, workspace_id, and event_type are required")
	}
	for field, value := range map[string]string{
		"workspace_id":  event.WorkspaceID,
		"session_id":    event.SessionID,
		"run_id":        event.RunID,
		"actor_user_id": event.ActorUserID,
		"event_type":    event.EventType,
		"resource_type": event.ResourceType,
		"resource_id":   event.ResourceID,
	} {
		if value != strings.TrimSpace(value) {
			return fmt.Errorf("audit %s must be an exact value", field)
		}
	}
	if event.PayloadJSON == "" || event.PayloadJSON != strings.TrimSpace(event.PayloadJSON) {
		return fmt.Errorf("audit payload_json must be a non-empty exact JSON object")
	}
	var payload map[string]json.RawMessage
	if err := decodeStrictJSON([]byte(event.PayloadJSON), &payload); err != nil {
		return fmt.Errorf("audit payload_json must be a strict JSON object: %w", err)
	}
	if payload == nil {
		return fmt.Errorf("audit payload_json must be a JSON object")
	}
	if strings.TrimSpace(event.ID) == "" {
		event.ID = "ae_" + uuid.New().String()[:12]
	} else if event.ID != strings.TrimSpace(event.ID) {
		return fmt.Errorf("audit ID must be an exact value")
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now()
	}
	return auditRepo.Create(ctx, &event)
}

func (s *SourceService) RecordAuditEvent(ctx context.Context, event domain.AuditEvent) error {
	return s.recordAudit(ctx, event)
}

func (s *SourceService) GetSemanticAssets(ctx context.Context, workspaceID, schemaSignature string) ([]domain.SemanticAsset, error) {
	if s.SemanticAssetRepo == nil {
		return nil, fmt.Errorf("semantic asset repository is not configured")
	}
	if workspaceID == "" || workspaceID != strings.TrimSpace(workspaceID) || schemaSignature == "" || schemaSignature != strings.TrimSpace(schemaSignature) {
		return nil, fmt.Errorf("workspace ID and schema signature must be non-empty exact values")
	}
	return s.SemanticAssetRepo.ListBySchema(ctx, workspaceID, schemaSignature)
}

const (
	minSemanticOverlapColumns = 2
	minSemanticOverlapRatio   = 0.30
)

type MatchedSemanticAsset struct {
	Asset         domain.SemanticAsset `json:"asset"`
	MatchType     string               `json:"match_type"` // "exact_schema" | "column_overlap"
	OverlapRatio  float64              `json:"overlap_ratio"`
	SharedColumns []string             `json:"shared_columns,omitempty"`
}

func (s *SourceService) ListWorkspaceSemanticAssets(ctx context.Context, workspaceID string) ([]domain.SemanticAsset, error) {
	if s.SemanticAssetRepo == nil {
		return nil, fmt.Errorf("semantic asset repository is not configured")
	}
	if workspaceID == "" || workspaceID != strings.TrimSpace(workspaceID) {
		return nil, fmt.Errorf("workspace ID must be a non-empty exact value")
	}
	return s.SemanticAssetRepo.ListByWorkspace(ctx, workspaceID)
}

func (s *SourceService) DeleteWorkspaceSemanticAsset(ctx context.Context, workspaceID, sessionID, actorUserID, assetID string) error {
	if s.SemanticAssetRepo == nil {
		return fmt.Errorf("semantic asset repository is not configured")
	}
	if workspaceID == "" || workspaceID != strings.TrimSpace(workspaceID) || assetID == "" || assetID != strings.TrimSpace(assetID) {
		return fmt.Errorf("workspace ID and asset ID must be non-empty exact values")
	}
	return s.withTx(ctx, func(repos repository.TxRepositories) error {
		if repos.SemanticAssets == nil {
			return fmt.Errorf("semantic asset repository is not configured")
		}
		asset, err := repos.SemanticAssets.GetByID(ctx, assetID)
		if err != nil {
			return err
		}
		if asset.WorkspaceID != workspaceID {
			return repository.ErrNotFound
		}
		if err := repos.SemanticAssets.Delete(ctx, workspaceID, assetID); err != nil {
			return err
		}
		payloadJSON, err := auditPayloadJSON(map[string]interface{}{
			"asset_id":         asset.ID,
			"asset_kind":       string(asset.AssetKind),
			"asset_key":        asset.AssetKey,
			"schema_signature": asset.SchemaSignature,
			"source_id":        asset.SourceID,
		})
		if err != nil {
			return fmt.Errorf("serialize semantic asset deletion audit: %w", err)
		}
		return recordAuditWithRepo(ctx, repos.AuditEvents, domain.AuditEvent{
			WorkspaceID:  workspaceID,
			SessionID:    sessionID,
			ActorUserID:  actorUserID,
			EventType:    "semantic_asset_deleted",
			ResourceType: "semantic_asset",
			ResourceID:   asset.ID,
			PayloadJSON:  payloadJSON,
		})
	})
}

func (s *SourceService) MatchSemanticAssetsForProfile(ctx context.Context, workspaceID string, profile *domain.SemanticProfile) ([]MatchedSemanticAsset, error) {
	if s.SemanticAssetRepo == nil {
		return nil, fmt.Errorf("semantic asset repository is not configured")
	}
	if workspaceID == "" || workspaceID != strings.TrimSpace(workspaceID) {
		return nil, fmt.Errorf("workspace ID must be a non-empty exact value")
	}
	if profile == nil || profile.SchemaSignature == "" {
		return nil, fmt.Errorf("semantic profile with schema signature is required")
	}

	assets, err := s.SemanticAssetRepo.ListByWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	targetCols := extractProfileColumns(profile.ProfileJSON)
	profileColsCache := map[string]map[string]string{}
	if profile.ID != "" {
		profileColsCache[profile.ID] = targetCols
	}

	matched := make([]MatchedSemanticAsset, 0)
	for _, asset := range assets {
		if asset.SchemaSignature == profile.SchemaSignature {
			shared := sortedColumnDisplayNames(targetCols)
			matched = append(matched, MatchedSemanticAsset{
				Asset:         asset,
				MatchType:     "exact_schema",
				OverlapRatio:  1.0,
				SharedColumns: shared,
			})
			continue
		}
		if len(targetCols) < minSemanticOverlapColumns || s.SemanticProfileRepo == nil || strings.TrimSpace(asset.CreatedFromProfileID) == "" {
			continue
		}
		srcCols, cached := profileColsCache[asset.CreatedFromProfileID]
		if !cached {
			srcProfile, profErr := s.SemanticProfileRepo.GetByID(ctx, asset.CreatedFromProfileID)
			if profErr != nil {
				if errors.Is(profErr, repository.ErrNotFound) {
					profileColsCache[asset.CreatedFromProfileID] = nil
					continue
				}
				return nil, fmt.Errorf("load asset source profile %s: %w", asset.CreatedFromProfileID, profErr)
			}
			srcCols = extractProfileColumns(srcProfile.ProfileJSON)
			profileColsCache[asset.CreatedFromProfileID] = srcCols
		}
		if len(srcCols) < minSemanticOverlapColumns {
			continue
		}
		shared, ratio := computeColumnOverlap(targetCols, srcCols)
		if len(shared) >= minSemanticOverlapColumns && ratio >= minSemanticOverlapRatio {
			matched = append(matched, MatchedSemanticAsset{
				Asset:         asset,
				MatchType:     "column_overlap",
				OverlapRatio:  ratio,
				SharedColumns: shared,
			})
		}
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].MatchType != matched[j].MatchType {
			return matched[i].MatchType == "exact_schema"
		}
		if matched[i].OverlapRatio != matched[j].OverlapRatio {
			return matched[i].OverlapRatio > matched[j].OverlapRatio
		}
		return matched[i].Asset.UpdatedAt.After(matched[j].Asset.UpdatedAt)
	})
	return matched, nil
}

func extractProfileColumns(profileJSON string) map[string]string {
	var parsed struct {
		Schema struct {
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
		} `json:"schema"`
	}
	if strings.TrimSpace(profileJSON) == "" || json.Unmarshal([]byte(profileJSON), &parsed) != nil {
		return nil
	}
	cols := make(map[string]string, len(parsed.Schema.Columns))
	for _, col := range parsed.Schema.Columns {
		trimmed := strings.TrimSpace(col.Name)
		if trimmed == "" {
			continue
		}
		norm := strings.ToLower(trimmed)
		if _, exists := cols[norm]; !exists {
			cols[norm] = trimmed
		}
	}
	return cols
}

func sortedColumnDisplayNames(cols map[string]string) []string {
	if len(cols) == 0 {
		return nil
	}
	out := make([]string, 0, len(cols))
	for _, name := range cols {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func computeColumnOverlap(targetCols, candidateCols map[string]string) ([]string, float64) {
	if len(targetCols) == 0 || len(candidateCols) == 0 {
		return nil, 0
	}
	var shared []string
	for norm, display := range targetCols {
		if _, ok := candidateCols[norm]; ok {
			shared = append(shared, display)
		}
	}
	sort.Strings(shared)
	unionSize := len(targetCols) + len(candidateCols) - len(shared)
	if unionSize <= 0 {
		return shared, 0
	}
	ratio := math.Round((float64(len(shared))/float64(unionSize))*1000) / 1000
	return shared, ratio
}
