package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ifnodoraemon/openDataAnalysis/metrics"
)

func init() {
	RegisterGlobalTool(func(ctx ToolContext) Tool {
		return &ManageReportBlocksTool{ReportState: ctx.ReportState, EditState: ctx.EditState}
	})
	RegisterGlobalTool(func(ctx ToolContext) Tool {
		return &FinalizeReportTool{
			ReportState: ctx.ReportState,
			Subgoals:    ctx.Subgoals,
		}
	})
}

// reportManageParams is the one argument contract for report_manage_blocks.
// Block mutations and layout mutations target the same report state, so they
// share one action enum instead of two tools whose schemas overlap.
type reportManageParams struct {
	reportBlockMutationParams
	CustomCSS string `json:"custom_css"`
	BodyClass string `json:"body_class"`
}

type ManageReportBlocksTool struct {
	ReportState *ReportState
	EditState   *ReportEditState
}

// FinalizeReportTool 校验并更新报告交付状态
type FinalizeReportTool struct {
	ReportState *ReportState
	Subgoals    SubgoalChecker
}

func (t *ManageReportBlocksTool) Name() string { return "report_manage_blocks" }
func (t *ManageReportBlocksTool) Capability() ToolCapability {
	return ToolCapability{Mode: "action", RuntimeEnabled: true, EmitsReportPreview: true}
}
func (t *ManageReportBlocksTool) Description() string {
	return "Apply an explicit mutation to report content or layout. append/upsert/remove/move target one block: block_id is required for block actions, and append/upsert also require block_kind. Markdown/html content may contain `{{chart:chart_id}}`; chart blocks use chart_id. configure_layout sets custom_css and/or body_class; reset_layout clears the layout. Layout actions touch no blocks or charts. The runtime does not choose a block kind, generate an ID, retain omitted citations, or infer an operation. Returns changed block or layout facts, block_count, and delivery_state. Partial edit scope limits what may change."
}
func (t *ManageReportBlocksTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"action": {"type": "string", "enum": ["append", "upsert", "remove", "move", "configure_layout", "reset_layout"], "description": "Exact mutation to perform."},
			"block_id": {"type": "string", "description": "Caller-provided stable block ID. Required for block actions: append, upsert, remove, move."},
			"block_kind": {"type": "string", "enum": ["markdown", "html", "chart"], "description": "Block type, required for append and upsert."},
			"title": {"type": "string", "description": "Block title."},
			"content": {"type": "string", "description": "Block content. Markdown/HTML blocks support {{chart:chart_id}} for inline charts; chart blocks use this as caption below the chart."},
			"chart_id": {"type": "string", "description": "Chart ID referenced by a chart block."},
			"before_block_id": {"type": "string", "description": "Insert before this block ID."},
			"after_block_id": {"type": "string", "description": "Insert after this block ID."},
			"custom_css": {"type": "string", "description": "For configure_layout: custom CSS appended to the page."},
			"body_class": {"type": "string", "description": "For configure_layout: class appended to the body element."},
			"sources": {
				"type": "array",
				"description": "Structured citations resolving to an existing analysis result, artifact, or chart ledger ID.",
				"items": {
					"type": "object",
					"additionalProperties": false,
					"properties": {
						"kind":       {"type": "string", "enum": ["result", "artifact", "chart"]},
						"result_id":  {"type": "string"},
						"artifact_id":{"type": "string"},
						"chart_id":   {"type": "string"},
						"label":      {"type": "string"}
					},
					"required": ["kind"]
				}
			}
		},
		"required": ["action"]
	}`)
}

func (t *ManageReportBlocksTool) Execute(args json.RawMessage) (string, error) {
	if t.ReportState == nil {
		return "", fmt.Errorf("report state is not initialized")
	}
	var params reportManageParams
	if err := decodeToolArgs(args, &params); err != nil {
		return "", fmt.Errorf("failed to parse parameters: %w", err)
	}

	switch params.Action {
	case "configure_layout", "reset_layout":
		return t.executeLayoutMutation(params)
	case "append", "upsert", "remove", "move":
		// block_id is a conditional requirement the provider-neutral schema
		// cannot express (the enum also carries layout actions), so the tool
		// enforces it here instead of relying on the provider.
		if strings.TrimSpace(params.BlockID) == "" {
			return "", fmt.Errorf("block_id is required for action %s", params.Action)
		}
	}

	t.ReportState.Lock()
	result, err := applyReportBlockMutation(t.ReportState, t.EditState, params.reportBlockMutationParams)
	if err != nil {
		t.ReportState.Unlock()
		var scopeErr reportBlockScopeError
		if errors.As(err, &scopeErr) {
			return reportEditScopeFailure("report_manage_blocks", "block_id", scopeErr.BlockID, " block", fmt.Sprintf("block %s is outside current partial edit scope", scopeErr.BlockID), map[string]interface{}{
				"action": scopeErr.Action,
			}, t.EditState), nil
		}
		return "", err
	}

	success := reportDraftSuccess("report_manage_blocks", t.ReportState, map[string]interface{}{
		"action":      result.Action,
		"block_id":    result.BlockID,
		"block_kind":  result.BlockKind,
		"block_count": result.BlockCount,
		"ui_summary":  result.UISummary,
	})
	t.ReportState.Unlock()
	return success, nil
}

// executeLayoutMutation applies the configure_layout/reset_layout actions. The
// layout lives on the same report state as blocks, so it shares the tool's edit
// scope guard: a partial block/selection/chart scope may not rewrite layout.
func (t *ManageReportBlocksTool) executeLayoutMutation(params reportManageParams) (string, error) {
	if t.EditState != nil && !t.EditState.LayoutMutationAllowed() {
		return reportEditScopeFailure("report_manage_blocks", "layout", "report_layout", "layout", "report layout is outside current partial edit scope", nil, t.EditState), nil
	}
	layoutAction := "merge"
	if params.Action == "reset_layout" {
		layoutAction = "reset"
	}
	t.ReportState.Lock()
	result, err := applyReportLayoutMutation(t.ReportState, reportLayoutParams{
		Action:    layoutAction,
		CustomCSS: params.CustomCSS,
		BodyClass: params.BodyClass,
	})
	if err != nil {
		t.ReportState.Unlock()
		return "", err
	}
	success := reportDraftSuccess("report_manage_blocks", t.ReportState, map[string]interface{}{
		"action":         params.Action,
		"has_custom_css": result.HasCustomCSS,
		"body_class":     result.BodyClass,
		"ui_summary":     result.UISummary,
	})
	t.ReportState.Unlock()
	return success, nil
}

func (t *FinalizeReportTool) Name() string { return "report_finalize" }
func (t *FinalizeReportTool) Capability() ToolCapability {
	return ToolCapability{Mode: "action", RuntimeEnabled: true, DeliveryBoundary: true}
}
func (t *FinalizeReportTool) Description() string {
	return "Validate report structure, active goal branches, chart references, and result/artifact citation IDs; if valid, write final title/author and set delivery_state to finalized. It does not interpret report prose, choose business semantics, auto-complete content, or silently rewrite blocks or charts."
}
func (t *FinalizeReportTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"report_title": {"type": "string", "description": "Report title"},
			"author": {"type": "string", "description": "Author/analyst name"}
		},
		"required": ["report_title"]
	}`)
}

func (t *FinalizeReportTool) Execute(args json.RawMessage) (string, error) {
	if t.ReportState == nil {
		return "", fmt.Errorf("report state is not initialized")
	}
	var params reportFinalizeParams
	if err := decodeToolArgs(args, &params); err != nil {
		return "", fmt.Errorf("failed to parse parameters: %w", err)
	}

	t.ReportState.Lock()

	result, err := finalizeReportState(t.ReportState, t.Subgoals, params)
	if err != nil {
		metrics.ReportFinalizeTotal.WithLabelValues("failure").Inc()
		var blockedErr reportFinalizeBlockedError
		if errors.As(err, &blockedErr) {
			failure := reportFinalizeBlockedFailure(t.ReportState, blockedErr.Blockers)
			t.ReportState.Unlock()
			return failure, nil
		}
		var issuesErr reportFinalizeIssuesError
		if errors.As(err, &issuesErr) {
			failure := reportFinalizeIssuesFailure(t.ReportState, issuesErr.Issues)
			t.ReportState.Unlock()
			return failure, nil
		}
		var alreadyFinalizedErr reportAlreadyFinalizedError
		if errors.As(err, &alreadyFinalizedErr) {
			failure := reportAlreadyFinalizedFailure(t.ReportState)
			t.ReportState.Unlock()
			return failure, nil
		}
		t.ReportState.Unlock()
		return "", err
	}

	metrics.ReportFinalizeTotal.WithLabelValues("success").Inc()
	success := reportFinalizeSuccess(map[string]interface{}{
		"report_title": result.ReportTitle,
		"author":       result.Author,
		"block_count":  result.BlockCount,
		"chart_count":  result.ChartCount,
		"ui_summary":   fmt.Sprintf("报告已定稿，共 %d 个内容块、%d 个图表。", result.BlockCount, result.ChartCount),
	})
	t.ReportState.Unlock()
	return success, nil
}
