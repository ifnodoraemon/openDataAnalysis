package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ifnodoraemon/openDataAnalysis/service"
)

type SessionSourcesProvider func(context.Context) ([]service.SessionSourceSummary, error)
type PendingFileSourcesProvider func(context.Context) ([]service.PendingFileSource, error)
type ProfileDetailProvider func(context.Context, string) (profileJSON string, confirmationsJSON string, reusablePatchesJSON string, err error)
type ProfileConfirmer func(context.Context, string, string, string, string) ([]string, error)
type GovernanceProvider func(context.Context) (service.GovernanceInspection, error)

func init() {
	RegisterGlobalTool(func(ctx ToolContext) Tool {
		if ctx.ProfileConfirmer == nil {
			return nil
		}
		return &ConfirmSourceProfileTool{
			Confirmer:   ctx.ProfileConfirmer,
			SessionID:   ctx.SessionID,
			WorkspaceID: ctx.WorkspaceID,
		}
	})
}

// InspectSourcesTool reads the session data-source fact surface. section
// selects the view: sources, governance, or profile. Every view returns facts
// only; the tool never ranks, classifies, or recommends.
type InspectSourcesTool struct {
	Sources    SessionSourcesProvider
	Pending    PendingFileSourcesProvider
	Profile    ProfileDetailProvider
	Governance GovernanceProvider
	parentCtx  context.Context
}

type sourcesInspectParams struct {
	Section   string `json:"section"`
	ProfileID string `json:"profile_id"`
}

func (t *InspectSourcesTool) SetExecutionContext(ctx context.Context) { t.parentCtx = ctx }

func (t *InspectSourcesTool) Execute(args json.RawMessage) (string, error) {
	var params sourcesInspectParams
	if err := decodeToolArgs(args, &params); err != nil {
		return toolFailure("state_sources_inspect", "invalid_parameters", fmt.Sprintf("failed to parse parameters: %v", err), nil), nil
	}
	if t.parentCtx == nil {
		return toolFailure("state_sources_inspect", "missing_execution_context", "tool execution context is not initialized", nil), nil
	}
	switch params.Section {
	case "sources":
		return t.inspectSources()
	case "governance":
		return t.inspectGovernance()
	case "profile":
		return t.inspectProfile(params.ProfileID)
	default:
		return toolFailure("state_sources_inspect", "unknown_section", fmt.Sprintf("unknown section: %s", params.Section), nil), nil
	}
}

func (t *InspectSourcesTool) inspectSources() (string, error) {
	if t.Sources == nil {
		return toolFailure("state_sources_inspect", "provider_not_initialized", "session sources provider is not initialized", nil), nil
	}
	sources, err := t.Sources(t.parentCtx)
	if err != nil {
		return "", err
	}
	var pending []service.PendingFileSource
	if t.Pending != nil {
		// A failed pending-file lookup must be a hard error: returning
		// success with no pending_file_uploads is indistinguishable from
		// "nothing pending" and breaks the needs-agent recovery contract.
		pendingFiles, pendErr := t.Pending(t.parentCtx)
		if pendErr != nil {
			return "", pendErr
		}
		pending = append(pending, pendingFiles...)
	}
	// Input completeness is a fact the model can check instead of assuming the
	// data it sees is all the data there is: an import can truncate rows, skip
	// dirty rows, or never happen at all (pending uploads).
	truncatedSources := make([]map[string]interface{}, 0)
	for _, source := range sources {
		if !source.ImportTruncated && source.RowsSkipped == 0 {
			continue
		}
		truncatedSources = append(truncatedSources, map[string]interface{}{
			"source_id":        source.SourceID,
			"rows_skipped":     source.RowsSkipped,
			"import_row_limit": source.ImportRowLimit,
			"import_unbounded": source.ImportUnbounded,
			"truncated":        source.ImportTruncated,
		})
	}
	payload := map[string]interface{}{
		"source_count": len(sources),
		"sources":      sources,
		"input_completeness": map[string]interface{}{
			"complete":             len(truncatedSources) == 0 && len(pending) == 0,
			"truncated_sources":    truncatedSources,
			"pending_upload_count": len(pending),
		},
		"ui_summary": fmt.Sprintf("当前会话包含 %d 个数据源。", len(sources)),
	}
	if len(pending) > 0 {
		payload["pending_file_uploads"] = pending
		payload["ui_summary"] = fmt.Sprintf("当前会话包含 %d 个数据源，另有 %d 个待导入的上传文件。", len(sources), len(pending))
	}
	return toolSuccess("state_sources_inspect", payload), nil
}

func (t *InspectSourcesTool) inspectGovernance() (string, error) {
	if t.Governance == nil {
		return toolFailure("state_sources_inspect", "provider_not_initialized", "governance provider is not initialized", nil), nil
	}
	inspection, err := t.Governance(t.parentCtx)
	if err != nil {
		return "", err
	}
	payload := map[string]interface{}{
		"source_count":         inspection.SourceCount,
		"semantic_asset_count": inspection.SemanticAssetCount,
		"sources":              inspection.Sources,
		"profile_warnings":     inspection.ProfileWarnings,
		"observation_errors":   inspection.ObservationErrors,
		"generated_at":         inspection.GeneratedAt,
		"ui_summary":           fmt.Sprintf("已检查 %d 条数据源事实。", inspection.SourceCount),
	}
	return toolSuccess("state_sources_inspect", payload), nil
}

func (t *InspectSourcesTool) inspectProfile(profileID string) (string, error) {
	if strings.TrimSpace(profileID) == "" {
		return toolFailure("state_sources_inspect", "missing_profile_id", "profile_id is required when section=profile", nil), nil
	}
	if t.Profile == nil {
		return toolFailure("state_sources_inspect", "provider_not_initialized", "profile detail provider is not initialized", nil), nil
	}
	profileJSON, confirmationsJSON, reusablePatchesJSON, err := t.Profile(t.parentCtx, profileID)
	if err != nil {
		return toolFailure("state_sources_inspect", "profile_lookup_failed", err.Error(), map[string]interface{}{"profile_id": profileID}), nil
	}
	payload := map[string]interface{}{
		"profile_id":       profileID,
		"profile_json":     json.RawMessage(profileJSON),
		"confirmations":    json.RawMessage(confirmationsJSON),
		"reusable_patches": json.RawMessage(reusablePatchesJSON),
		"ui_summary":       fmt.Sprintf("已加载画像 %s 的详情。", profileID),
	}
	return toolSuccess("state_sources_inspect", payload), nil
}

type ConfirmSourceProfileTool struct {
	Confirmer   ProfileConfirmer
	SessionID   string
	WorkspaceID string
	parentCtx   context.Context
}

func (t *ConfirmSourceProfileTool) SetExecutionContext(ctx context.Context) { t.parentCtx = ctx }

func (t *ConfirmSourceProfileTool) CloneForRun() Tool {
	if t == nil {
		return nil
	}
	clone := *t
	clone.parentCtx = nil
	return &clone
}

func (t *ConfirmSourceProfileTool) Name() string { return "profile_patch_commit" }
func (t *ConfirmSourceProfileTool) Capability() ToolCapability {
	return ToolCapability{Mode: "action", RuntimeEnabled: true}
}
func (t *ConfirmSourceProfileTool) Description() string {
	return "Commit an exact user-authorized patch for one stored profile. Requires a single-use authorization receipt bound to action=profile_patch_commit, this profile_id, and the canonical scope/patch payload. Writes actor and receipt provenance; it does not modify source data or infer additional fields."
}

// ApprovalReceiptID returns the receipt supplied with this call, or "" when the
// model has not obtained authorization yet.
func (t *ConfirmSourceProfileTool) ApprovalReceiptID(args json.RawMessage) string {
	var params struct {
		ReceiptID string `json:"confirmation_receipt_id"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return ""
	}
	return params.ReceiptID
}

// ApprovalRequest returns the exact authorization this call needs. The runtime
// evaluates it before execution, so an unapproved call never reaches Execute.
func (t *ConfirmSourceProfileTool) ApprovalRequest(args json.RawMessage) (ApprovalRequest, error) {
	var params struct {
		ProfileID     string `json:"profile_id"`
		Scope         string `json:"scope"`
		OverridesJSON string `json:"overrides_json"`
	}
	if err := decodeToolArgs(args, &params); err != nil {
		return ApprovalRequest{}, err
	}
	if strings.TrimSpace(params.ProfileID) == "" {
		return ApprovalRequest{}, fmt.Errorf("profile_id must be a non-empty exact value")
	}
	payload, err := SemanticConfirmationAuthorizationPayload(params.Scope, params.OverridesJSON)
	if err != nil {
		return ApprovalRequest{}, err
	}
	return ApprovalRequest{
		Action:      "profile_patch_commit",
		ResourceRef: params.ProfileID,
		PayloadJSON: payload,
	}, nil
}
func (t *ConfirmSourceProfileTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
				"profile_id": {"type": "string", "description": "The semantic profile ID to confirm"},
				"scope": {"type": "string", "enum": ["session", "workspace"], "description": "Scope of the confirmation. Use 'session' for session-level overrides."},
				"overrides_json": {"type": "string", "description": "JSON object containing exactly the authorized profile patch."},
				"confirmation_receipt_id": {"type": "string", "description": "Single-use authorization receipt bound to this exact change."}
			},
			"required": ["profile_id", "scope", "overrides_json", "confirmation_receipt_id"]
		}`)
}

func (t *ConfirmSourceProfileTool) Execute(args json.RawMessage) (string, error) {
	var params struct {
		ProfileID     string `json:"profile_id"`
		Scope         string `json:"scope"`
		OverridesJSON string `json:"overrides_json"`
		ReceiptID     string `json:"confirmation_receipt_id"`
	}
	if err := decodeToolArgs(args, &params); err != nil {
		return "", fmt.Errorf("failed to parse parameters: %w", err)
	}
	if t.Confirmer == nil {
		return "", fmt.Errorf("profile confirmer is not initialized")
	}
	if t.parentCtx == nil {
		return "", fmt.Errorf("tool execution context is not initialized")
	}
	auditErrors, err := t.Confirmer(t.parentCtx, params.ProfileID, params.Scope, params.OverridesJSON, params.ReceiptID)
	if err != nil {
		return "", err
	}
	payload := map[string]interface{}{
		"profile_id":              params.ProfileID,
		"scope":                   params.Scope,
		"confirmation_receipt_id": params.ReceiptID,
		"ui_summary":              fmt.Sprintf("已按作用域 %s 提交画像 %s 的授权补丁。", params.Scope, params.ProfileID),
	}
	if len(auditErrors) > 0 {
		payload["audit_errors"] = auditErrors
	}
	return toolSuccess("profile_patch_commit", payload), nil
}
