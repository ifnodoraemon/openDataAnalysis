package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

func executeInspectState(t *testing.T, tool *InspectStateTool, args string) map[string]interface{} {
	t.Helper()
	result, err := tool.Execute(json.RawMessage(args))
	if err != nil {
		t.Fatalf("execute %s: %v", args, err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected a JSON payload for %s, got %q: %v", args, result, err)
	}
	return payload
}

func newRouterTestTool() *InspectStateTool {
	return &InspectStateTool{
		Report: &InspectReportStateTool{ReportState: &tools.ReportState{
			Blocks: []tools.ReportBlock{{ID: "intro", Kind: "markdown", Content: "body"}},
		}},
		Goals:  &InspectGoalsTool{Subgoals: NewSubgoalManager()},
		Memory: &InspectMemoryTool{Memory: NewWorkingMemory()},
	}
}

// The router must keep the selected view's payload intact and stamp one tool
// name plus the selected resource, so the model sees a single contract.
func TestInspectStateRoutesReportFacts(t *testing.T) {
	t.Parallel()

	payload := executeInspectState(t, newRouterTestTool(), `{"resource":"report"}`)
	if payload["ok"] != true || payload["tool"] != "state_inspect" || payload["resource"] != "report" {
		t.Fatalf("unexpected routed payload: %#v", payload)
	}
	if payload["block_count"] != float64(1) {
		t.Fatalf("expected the report view's own facts to survive routing, got %#v", payload["block_count"])
	}
}

func TestInspectStateRoutesGoalAndMemoryFacts(t *testing.T) {
	t.Parallel()

	tool := newRouterTestTool()
	goals := executeInspectState(t, tool, `{"resource":"goals"}`)
	if goals["tool"] != "state_inspect" || goals["resource"] != "goals" || goals["goal_count"] != float64(0) {
		t.Fatalf("unexpected goals view: %#v", goals)
	}
	memory := executeInspectState(t, tool, `{"resource":"memory"}`)
	if memory["tool"] != "state_inspect" || memory["resource"] != "memory" || memory["entry_count"] != float64(0) {
		t.Fatalf("unexpected memory view: %#v", memory)
	}
}

func TestInspectStateRejectsUnknownResource(t *testing.T) {
	t.Parallel()

	payload := executeInspectState(t, newRouterTestTool(), `{"resource":"everything"}`)
	if payload["ok"] != false || payload["error_code"] != "invalid_arguments" {
		t.Fatalf("expected an invalid_arguments failure, got %#v", payload)
	}
}

func TestInspectStateRequiresPerViewArguments(t *testing.T) {
	t.Parallel()

	tool := newRouterTestTool()
	for _, args := range []string{
		`{"resource":"profile"}`,
		`{"resource":"job","job_id":""}`,
		`{"resource":"tool_result"}`,
	} {
		payload := executeInspectState(t, tool, args)
		if payload["ok"] != false || payload["error_code"] != "invalid_arguments" {
			t.Fatalf("expected %s to require its own argument, got %#v", args, payload)
		}
	}
}

func TestInspectStateReportsUnavailableView(t *testing.T) {
	t.Parallel()

	// No sources, time or job providers are wired in this context.
	payload := executeInspectState(t, &InspectStateTool{}, `{"resource":"sources"}`)
	if payload["ok"] != false || payload["error_code"] != "resource_unavailable" || payload["resource"] != "sources" {
		t.Fatalf("expected resource_unavailable, got %#v", payload)
	}
}

// The router is the only observation tool advertised to the model. Per-view
// implementations must not leak their old names back into the registry.
func TestObservationSurfaceIsOneTool(t *testing.T) {
	t.Parallel()

	registry := tools.NewRegistry()
	registry.LoadGlobalTools(tools.ToolContext{
		ReportState: &tools.ReportState{},
		EditState:   &tools.ReportEditState{},
		Memory:      NewWorkingMemory(),
		Subgoals:    NewSubgoalManager(),
		Jobs:        NewJobManager(),
	})
	if _, err := registry.Get("state_inspect"); err != nil {
		t.Fatalf("state_inspect must be registered: %v", err)
	}
	for _, retired := range []string{
		"state_report_inspect",
		"state_goal_inspect",
		"state_memory_inspect",
		"state_job_inspect",
		"state_tool_result_inspect",
		"state_analysis_ledger_inspect",
		"state_time_context_inspect",
		"state_sources_inspect",
	} {
		if _, err := registry.Get(retired); err == nil {
			t.Fatalf("%s must not be registered separately anymore", retired)
		}
	}
}

func TestJobSubmitDescriptionPointsAtUnifiedObservation(t *testing.T) {
	t.Parallel()

	description := (&SubmitJobTool{}).Description()
	for _, want := range []string{"state_inspect (resource=job)", "state_inspect (resource=tool_result)"} {
		if !strings.Contains(description, want) {
			t.Fatalf("expected job_submit description to mention %q, got %q", want, description)
		}
	}
}

func TestInspectReportStateToolReportsGroundingFacts(t *testing.T) {
	t.Parallel()

	reportState := &tools.ReportState{
		Blocks: []tools.ReportBlock{
			{
				ID:      "blk_grounded",
				Kind:    "markdown",
				Title:   "渠道表现",
				Content: "搜索渠道 ROI 最高。",
				Sources: []tools.EvidenceRef{
					{Kind: "result", ResultID: "res_1"},
					{Kind: "artifact", ArtifactID: "art_1"},
				},
			},
			{
				ID:      "blk_ungrounded",
				Kind:    "markdown",
				Title:   "补充说明",
				Content: "暂无引用来源的正文。",
			},
		},
		Charts: []tools.ChartData{
			{ID: "c_grounded", Option: json.RawMessage(`{"series":[]}`), Sources: []tools.EvidenceRef{{Kind: "result", ResultID: "res_1"}}},
			{ID: "c_ungrounded", Option: json.RawMessage(`{"series":[]}`)},
		},
	}

	tool := &InspectStateTool{
		Report: &InspectReportStateTool{ReportState: reportState},
	}
	payload := executeInspectState(t, tool, `{"resource":"report"}`)
	if payload["ok"] != true {
		t.Fatalf("expected ok=true, got %#v", payload)
	}
	if payload["grounded_block_count"] != float64(1) {
		t.Fatalf("expected grounded_block_count=1, got %#v", payload["grounded_block_count"])
	}
	ungroundedBlocks, ok := payload["ungrounded_blocks"].([]interface{})
	if !ok || len(ungroundedBlocks) != 1 || ungroundedBlocks[0] != "blk_ungrounded" {
		t.Fatalf("unexpected ungrounded_blocks: %#v", payload["ungrounded_blocks"])
	}
	ungroundedCharts, ok := payload["ungrounded_charts"].([]interface{})
	if !ok || len(ungroundedCharts) != 1 || ungroundedCharts[0] != "c_ungrounded" {
		t.Fatalf("unexpected ungrounded_charts: %#v", payload["ungrounded_charts"])
	}
	blocks, ok := payload["blocks"].([]interface{})
	if !ok || len(blocks) != 2 {
		t.Fatalf("expected 2 block snapshots, got %#v", payload["blocks"])
	}
	first := blocks[0].(map[string]interface{})
	if first["source_count"] != float64(2) {
		t.Fatalf("expected source_count=2 on grounded block, got %#v", first)
	}
}
