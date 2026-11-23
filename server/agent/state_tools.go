package agent

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ifnodoraemon/openDataAnalysis/internal/jsoncontract"
	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

// InspectToolResultTool reads back a tool result that was too large to keep in
// the conversation. The conversation carries a bounded preview plus a
// full_result_id; this tool returns any window of that payload.
type InspectToolResultTool struct{}

func (t *InspectToolResultTool) Execute(args json.RawMessage) (string, error) {
	var payload struct {
		ResultID string `json:"result_id"`
		Offset   int    `json:"offset"`
		Limit    int    `json:"limit"`
	}
	if err := jsoncontract.Decode(args, &payload); err != nil {
		return "", fmt.Errorf("invalid arguments: %v", err)
	}
	content, total, err := readSpilledToolResult(payload.ResultID, payload.Offset, payload.Limit)
	if err != nil {
		return "", err
	}
	result := map[string]interface{}{
		"ok":          true,
		"tool":        "state_tool_result_inspect",
		"result_id":   payload.ResultID,
		"total_chars": total,
		"offset":      payload.Offset,
		"content":     content,
		"has_more":    payload.Offset+len([]rune(content)) < total,
		"ui_summary":  "已读取超出上下文上限的工具结果片段。",
	}
	return marshalToolPayload(result)
}

type InspectGoalsTool struct {
	Subgoals *SubgoalManager
}

func (t *InspectGoalsTool) Execute(args json.RawMessage) (string, error) {
	if err := tools.ValidateNoArgs(args); err != nil {
		return "", fmt.Errorf("failed to parse parameters: %w", err)
	}
	if t.Subgoals == nil {
		return "", fmt.Errorf("subgoals is not initialized")
	}

	payload := buildGoalStateFacts(t.Subgoals, true)
	payload["ok"] = true
	payload["tool"] = "state_goal_inspect"
	payload["ui_summary"] = fmt.Sprintf("当前共有 %d 个目标，其中 %d 个活动分支。", payload["goal_count"], payload["active_branch_count"])

	return marshalToolPayload(payload)
}

type InspectReportStateTool struct {
	ReportState *tools.ReportState
	// EditState is the same scope the report action tools enforce. Exposing it
	// here means the model reads the active edit scope from the report facts
	// instead of paying for a second observation tool that shadows this state.
	EditState *tools.ReportEditState
	// Subgoals is the same checker report_finalize consults. Exposing its
	// verdict here means the observation surface states the precondition the
	// action enforces, instead of the model discovering it by failing.
	Subgoals tools.SubgoalChecker
}

func (t *InspectReportStateTool) Execute(args json.RawMessage) (string, error) {
	if err := tools.ValidateNoArgs(args); err != nil {
		return "", fmt.Errorf("failed to parse parameters: %w", err)
	}
	if t.ReportState == nil {
		return "", fmt.Errorf("report state is not initialized")
	}

	t.ReportState.RLock()

	type reportBlockSnapshot struct {
		ID          string   `json:"id"`
		Kind        string   `json:"kind"`
		Title       string   `json:"title,omitempty"`
		ChartID     string   `json:"chart_id,omitempty"`
		ChartRefs   []string `json:"chart_refs,omitempty"`
		SourceCount int      `json:"source_count"`
		Sources     []string `json:"sources,omitempty"`
		HasContent  bool     `json:"has_content"`
	}

	blocks := make([]reportBlockSnapshot, 0, len(t.ReportState.Blocks))
	referenceCounts := make(map[string]int)
	groundedBlockCount := 0
	var ungroundedBlocks []string
	for _, block := range t.ReportState.Blocks {
		refs := tools.ChartReferences(block.Content)
		if block.Kind == "chart" && block.ChartID != "" {
			refs = append(refs, block.ChartID)
		}
		for _, ref := range refs {
			referenceCounts[ref]++
		}
		sources := formatEvidenceRefStrings(block.Sources)
		hasContent := strings.TrimSpace(block.Content) != ""
		if len(sources) > 0 {
			groundedBlockCount++
		} else if block.Kind == "chart" || hasContent {
			ungroundedBlocks = append(ungroundedBlocks, block.ID)
		}
		blocks = append(blocks, reportBlockSnapshot{
			ID:          block.ID,
			Kind:        block.Kind,
			Title:       block.Title,
			ChartID:     block.ChartID,
			ChartRefs:   refs,
			SourceCount: len(sources),
			Sources:     sources,
			HasContent:  hasContent,
		})
	}

	chartIDs := make([]string, 0, len(t.ReportState.Charts))
	chartSet := make(map[string]struct{}, len(t.ReportState.Charts))
	var ungroundedCharts []string
	for _, chart := range t.ReportState.Charts {
		chartID := chart.ID
		if chartID == "" {
			continue
		}
		chartIDs = append(chartIDs, chartID)
		chartSet[chartID] = struct{}{}
		if len(chart.Sources) == 0 {
			ungroundedCharts = append(ungroundedCharts, chartID)
		}
	}
	sort.Strings(chartIDs)
	sort.Strings(ungroundedCharts)

	var unreferencedCharts []string
	for _, chartID := range chartIDs {
		if referenceCounts[chartID] == 0 {
			unreferencedCharts = append(unreferencedCharts, chartID)
		}
	}

	var missingChartRefs []string
	for chartID := range referenceCounts {
		if _, ok := chartSet[chartID]; !ok {
			missingChartRefs = append(missingChartRefs, chartID)
		}
	}
	sort.Strings(missingChartRefs)

	duplicated := make(map[string]int)
	for chartID, count := range referenceCounts {
		if count > 1 {
			duplicated[chartID] = count
		}
	}

	delivery := tools.DescribeReportDeliveryStateLocked(t.ReportState)
	finalizeIssues := tools.ReportFinalizeIssuesForAgentLocked(t.ReportState)
	renderableBlockCount := tools.RenderableReportBlockCountLocked(t.ReportState)
	blockCount := len(t.ReportState.Blocks)

	t.ReportState.RUnlock()

	// What report_finalize would refuse on must be visible before the attempt.
	canFinalize := true
	var activeGoalBlockers []string
	if t.Subgoals != nil {
		canFinalize, activeGoalBlockers = t.Subgoals.CanFinalize()
	}
	finalizeIssueCount := len(finalizeIssues)

	uiSummary := fmt.Sprintf("当前报告包含 %d 个可渲染内容块和 %d 个图表。", renderableBlockCount, len(chartIDs))

	payload := map[string]interface{}{
		"ok":                       true,
		"tool":                     "state_report_inspect",
		"can_finalize":             canFinalize && finalizeIssueCount == 0,
		"active_goal_blockers":     activeGoalBlockers,
		"block_count":              blockCount,
		"renderable_block_count":   renderableBlockCount,
		"chart_count":              len(chartIDs),
		"blocks":                   blocks,
		"chart_ids":                chartIDs,
		"chart_reference_counts":   referenceCounts,
		"unreferenced_charts":      unreferencedCharts,
		"missing_chart_references": missingChartRefs,
		"duplicated_chart_refs":    duplicated,
		"grounded_block_count":     groundedBlockCount,
		"ungrounded_blocks":        ungroundedBlocks,
		"ungrounded_charts":        ungroundedCharts,
		"has_content":              delivery.HasContent,
		"delivery_state":           delivery.DeliveryState,
		"is_finalized":             delivery.IsFinalized,
		"needs_finalize":           delivery.NeedsFinalize,
		"final_title":              delivery.FinalTitle,
		"final_author":             delivery.FinalAuthor,
		"finalize_issue_count":     len(finalizeIssues),
		"finalize_issues":          finalizeIssues,
	}
	if t.EditState != nil {
		payload["edit_scope_active"] = t.EditState.Active()
		if t.EditState.Active() {
			editScope, editSummary := describeEditScopeFacts(t.EditState, t.ReportState)
			payload["edit_scope"] = editScope
			uiSummary += " " + editSummary
		}
	}
	payload["ui_summary"] = uiSummary
	return marshalToolPayload(payload)
}

// describeEditScopeFacts returns the fact view of the active report edit
// scope. The grounded target block or chart is included only when the scope
// names one.
func describeEditScopeFacts(editState *tools.ReportEditState, reportState *tools.ReportState) (map[string]interface{}, string) {
	payload := editState.Snapshot()
	if reportState != nil && editState.Active() {
		reportState.RLock()
		if editState.TargetBlockID != "" {
			if block, ok := findEditTargetBlock(reportState, editState.TargetBlockID); ok {
				payload["target_block"] = map[string]interface{}{
					"id":       block.ID,
					"kind":     block.Kind,
					"title":    block.Title,
					"chart_id": block.ChartID,
					"content":  block.Content,
				}
			}
		}
		if editState.TargetChartID != "" {
			if chart, ok := findEditTargetChart(reportState, editState.TargetChartID); ok {
				payload["target_chart"] = map[string]interface{}{
					"id":     chart.ID,
					"width":  chart.Width,
					"height": chart.Height,
					"option": chart.Option,
				}
			}
		}
		reportState.RUnlock()
	}
	return payload, describeEditScopeUISummary(editState)
}

// describeEditScopeUISummary states the active scope in one sentence.
func describeEditScopeUISummary(editState *tools.ReportEditState) string {
	if !editState.Active() {
		return "当前没有活动的报告编辑范围。"
	}
	switch editState.ScopeKind() {
	case "whole_report":
		return "当前正在编辑整份报告。"
	case "layout":
		return "当前正在编辑报告布局。"
	case "partial_chart":
		return fmt.Sprintf("当前正在局部编辑图表 %s。", editState.TargetChartID)
	case "partial_selection":
		if editState.SelectionRangeSet && editState.SelectionEnd > editState.SelectionStart {
			return fmt.Sprintf("当前正在局部编辑内容块 %s 的 %d-%d 区间。", editState.TargetBlockID, editState.SelectionStart, editState.SelectionEnd)
		}
		return fmt.Sprintf("当前正在局部编辑内容块 %s。", editState.TargetBlockID)
	default:
		return fmt.Sprintf("当前正在局部编辑内容块 %s。", editState.TargetBlockID)
	}
}

func findEditTargetBlock(state *tools.ReportState, blockID string) (tools.ReportBlock, bool) {
	if state == nil {
		return tools.ReportBlock{}, false
	}
	for _, block := range state.Blocks {
		if block.ID == blockID {
			return block, true
		}
	}
	return tools.ReportBlock{}, false
}

func findEditTargetChart(state *tools.ReportState, chartID string) (tools.ChartData, bool) {
	if state == nil {
		return tools.ChartData{}, false
	}
	for _, chart := range state.Charts {
		if chart.ID == chartID {
			return chart, true
		}
	}
	return tools.ChartData{}, false
}

func marshalToolPayload(payload map[string]interface{}) (string, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func formatEvidenceRefStrings(refs []tools.EvidenceRef) []string {
	if len(refs) == 0 {
		return nil
	}
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		switch ref.Kind {
		case "result":
			if ref.ResultID != "" {
				out = append(out, "result:"+ref.ResultID)
			}
		case "artifact":
			if ref.ArtifactID != "" {
				out = append(out, "artifact:"+ref.ArtifactID)
			}
		case "chart":
			if ref.ChartID != "" {
				out = append(out, "chart:"+ref.ChartID)
			}
		}
	}
	return out
}
