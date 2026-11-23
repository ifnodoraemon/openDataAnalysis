package agent

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ifnodoraemon/openDataAnalysis/internal/jsoncontract"
	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

func init() {
	tools.RegisterGlobalTool(func(ctx tools.ToolContext) tools.Tool {
		return newInspectStateTool(ctx)
	})
}

// InspectStateTool is the single observation entry point: resource selects the
// fact view. Every view is read-only, runtime-enabled and delegable, so they
// share one capability contract and one model-facing name. The per-resource
// readers stay separate implementations behind the router, so each keeps its
// own validation, payload shape and unit tests.
//
// This router is deliberately limited to observations. Action tools keep their
// own names: ToolCapability is per tool, and delivery boundaries, run-control
// suspension and non-delegable admission cannot vary by parameter.
type InspectStateTool struct {
	Sources    *tools.InspectSourcesTool
	Time       *tools.InspectTimeContextTool
	Ledger     *tools.InspectAnalysisLedgerTool
	Report     *InspectReportStateTool
	Goals      *InspectGoalsTool
	Memory     *InspectMemoryTool
	Job        *InspectJobStatusTool
	ToolResult *InspectToolResultTool
}

// routedObservation is the shared shape of every fact reader.
type routedObservation interface {
	Execute(json.RawMessage) (string, error)
}

func newInspectStateTool(ctx tools.ToolContext) *InspectStateTool {
	tool := &InspectStateTool{}
	if ctx.SessionSourcesProvider != nil && ctx.ProfileDetailProvider != nil && ctx.GovernanceProvider != nil {
		tool.Sources = &tools.InspectSourcesTool{
			Sources:    ctx.SessionSourcesProvider,
			Pending:    ctx.PendingFileSourcesProvider,
			Profile:    ctx.ProfileDetailProvider,
			Governance: ctx.GovernanceProvider,
		}
	}
	if ctx.Now != nil {
		tool.Time = &tools.InspectTimeContextTool{
			SessionSourcesProvider: ctx.SessionSourcesProvider,
			Now:                    ctx.Now,
		}
	}
	if ctx.ReportState != nil {
		tool.Ledger = &tools.InspectAnalysisLedgerTool{ReportState: ctx.ReportState}
		tool.Report = &InspectReportStateTool{
			ReportState: ctx.ReportState,
			EditState:   ctx.EditState,
			Subgoals:    ctx.Subgoals,
		}
	}
	if ctx.Subgoals != nil {
		if manager, ok := ctx.Subgoals.(*SubgoalManager); ok {
			tool.Goals = &InspectGoalsTool{Subgoals: manager}
		}
	}
	if ctx.Memory != nil {
		if memory, ok := ctx.Memory.(*WorkingMemory); ok {
			tool.Memory = &InspectMemoryTool{Memory: memory}
		}
	}
	if ctx.Jobs != nil {
		if manager, ok := ctx.Jobs.(*JobManager); ok {
			tool.Job = &InspectJobStatusTool{Jobs: manager}
		}
	}
	tool.ToolResult = &InspectToolResultTool{}
	return tool
}

func (t *InspectStateTool) Name() string { return "state_inspect" }
func (t *InspectStateTool) Capability() tools.ToolCapability {
	return tools.ToolCapability{Mode: "observe", RuntimeEnabled: true, Delegable: true}
}

func (t *InspectStateTool) Description() string {
	return "Read session facts; resource selects the view. sources: session data sources with analysis table, import mode, profile status and patch count, plus pending uploads. governance: source, snapshot, import, profile, warning, reusable-patch and observation-error facts with no severity ranking or issue classification. profile: one stored structural profile with its confirmations and reusable workspace patches; requires profile_id. time: wall-clock facts and operational import timestamps; it does not infer time columns, periods, grains or field meanings. report: report blocks, charts, reference relationships, delivery_state, finalize completeness and the active edit scope. goals: goal tree facts. memory: typed working-memory entries with provenance. job: one background job's status, elapsed time, terminal flag and retained result id; requires job_id, and optional wait_seconds (0-30) waits up to that long for a terminal status, reporting waited_ms; a wait that ends without one returns the current status and is not an error. ledger: the run's analysis-result and artifact ledger, or one exact record by result_id/artifact_id. tool_result: a window of a spilled tool result; requires result_id. Every view returns facts only and does not modify state."
}

func (t *InspectStateTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"resource": {"type": "string", "enum": ["sources", "governance", "profile", "time", "report", "goals", "memory", "job", "ledger", "tool_result"], "description": "Which fact view to read."},
			"profile_id": {"type": "string", "description": "Required for resource=profile: semantic profile ID."},
			"job_id": {"type": "string", "description": "Required for resource=job: job id returned by job_submit."},
			"wait_seconds": {"type": "integer", "minimum": 0, "maximum": 30, "description": "For resource=job: seconds to wait for a terminal status. Defaults to 0, which reads the current status without waiting."},
			"result_id": {"type": "string", "description": "Required for resource=tool_result; optional for resource=ledger: stored result id."},
			"artifact_id": {"type": "string", "description": "For resource=ledger: stored artifact id."},
			"offset": {"type": "integer", "minimum": 0, "description": "For resource=tool_result: rune offset into the payload. Defaults to 0."},
			"limit": {"type": "integer", "minimum": 1, "maximum": 6000, "description": "For resource=tool_result: maximum runes to return. Defaults to 6000."}
		},
		"required": ["resource"]
	}`)
}

func (t *InspectStateTool) SetExecutionContext(ctx context.Context) {
	if t.Sources != nil {
		t.Sources.SetExecutionContext(ctx)
	}
	if t.Time != nil {
		t.Time.SetExecutionContext(ctx)
	}
	if t.Job != nil {
		t.Job.SetExecutionContext(ctx)
	}
}

func (t *InspectStateTool) CloneForRun() tools.Tool {
	if t == nil {
		return nil
	}
	clone := *t
	if t.Sources != nil {
		sourcesCopy := *t.Sources
		sourcesCopy.SetExecutionContext(nil)
		clone.Sources = &sourcesCopy
	}
	if t.Time != nil {
		timeCopy := *t.Time
		timeCopy.SetExecutionContext(nil)
		clone.Time = &timeCopy
	}
	if t.Job != nil {
		jobCopy := *t.Job
		jobCopy.SetExecutionContext(nil)
		clone.Job = &jobCopy
	}
	return &clone
}

type inspectStateParams struct {
	Resource    string `json:"resource"`
	ProfileID   string `json:"profile_id"`
	JobID       string `json:"job_id"`
	WaitSeconds int    `json:"wait_seconds"`
	ResultID    string `json:"result_id"`
	ArtifactID  string `json:"artifact_id"`
	Offset      int    `json:"offset"`
	Limit       int    `json:"limit"`
}

func (t *InspectStateTool) Execute(args json.RawMessage) (string, error) {
	var params inspectStateParams
	if err := jsoncontract.Decode(args, &params); err != nil {
		return "", fmt.Errorf("failed to parse parameters: %w", err)
	}

	switch params.Resource {
	case "sources":
		return t.run("sources", t.Sources, map[string]interface{}{"section": "sources"})
	case "governance":
		return t.run("governance", t.Sources, map[string]interface{}{"section": "governance"})
	case "profile":
		if params.ProfileID == "" {
			return stateInspectFailure("invalid_arguments", "profile_id is required for resource=profile", "profile"), nil
		}
		return t.run("profile", t.Sources, map[string]interface{}{
			"section":    "profile",
			"profile_id": params.ProfileID,
		})
	case "time":
		return t.run("time", t.Time, map[string]interface{}{})
	case "report":
		return t.run("report", t.Report, map[string]interface{}{})
	case "goals":
		return t.run("goals", t.Goals, map[string]interface{}{})
	case "memory":
		return t.run("memory", t.Memory, map[string]interface{}{})
	case "job":
		if params.JobID == "" {
			return stateInspectFailure("invalid_arguments", "job_id is required for resource=job", "job"), nil
		}
		if params.WaitSeconds < 0 || params.WaitSeconds > maxJobWaitSeconds {
			return stateInspectInvalidJobWait(params.JobID), nil
		}
		jobArgs := map[string]interface{}{"job_id": params.JobID}
		if params.WaitSeconds > 0 {
			jobArgs["wait_seconds"] = params.WaitSeconds
		}
		return t.run("job", t.Job, jobArgs)
	case "ledger":
		ledgerArgs := map[string]interface{}{}
		if params.ResultID != "" {
			ledgerArgs["result_id"] = params.ResultID
		}
		if params.ArtifactID != "" {
			ledgerArgs["artifact_id"] = params.ArtifactID
		}
		return t.run("ledger", t.Ledger, ledgerArgs)
	case "tool_result":
		if params.ResultID == "" {
			return stateInspectFailure("invalid_arguments", "result_id is required for resource=tool_result", "tool_result"), nil
		}
		toolResultArgs := map[string]interface{}{"result_id": params.ResultID}
		if params.Offset > 0 {
			toolResultArgs["offset"] = params.Offset
		}
		if params.Limit > 0 {
			toolResultArgs["limit"] = params.Limit
		}
		return t.run("tool_result", t.ToolResult, toolResultArgs)
	default:
		return stateInspectFailure("invalid_arguments", "resource must be one of the advertised views", params.Resource), nil
	}
}

// run executes one view and stamps the router's own name on the payload, so the
// model always sees one tool name and the selected resource.
func (t *InspectStateTool) run(resource string, tool routedObservation, args map[string]interface{}) (string, error) {
	if isNilObservation(tool) {
		return stateInspectFailure("resource_unavailable", "this fact view is not configured for the current session", resource), nil
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		return "", fmt.Errorf("failed to encode %s inspection arguments: %w", resource, err)
	}
	out, err := tool.Execute(rawArgs)
	if err != nil {
		return "", err
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		// A view that breaks the JSON contract is a defect, not user input.
		return "", fmt.Errorf("state_inspect %s view returned invalid JSON: %w", resource, err)
	}
	payload["tool"] = "state_inspect"
	payload["resource"] = resource
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to encode state_inspect %s payload: %w", resource, err)
	}
	return string(encoded), nil
}

func isNilObservation(tool routedObservation) bool {
	switch concrete := tool.(type) {
	case nil:
		return true
	case *tools.InspectSourcesTool:
		return concrete == nil
	case *tools.InspectTimeContextTool:
		return concrete == nil
	case *tools.InspectAnalysisLedgerTool:
		return concrete == nil
	case *InspectReportStateTool:
		return concrete == nil
	case *InspectGoalsTool:
		return concrete == nil
	case *InspectMemoryTool:
		return concrete == nil
	case *InspectJobStatusTool:
		return concrete == nil
	case *InspectToolResultTool:
		return concrete == nil
	default:
		return false
	}
}

func stateInspectFailure(code, message, resource string) string {
	encoded, err := json.Marshal(map[string]interface{}{
		"ok":         false,
		"tool":       "state_inspect",
		"resource":   resource,
		"error_code": code,
		"message":    message,
		"ui_summary": "读取会话事实失败。",
	})
	if err != nil {
		return `{"ok":false,"tool":"state_inspect","error_code":"internal_error"}`
	}
	return string(encoded)
}

// stateInspectInvalidJobWait reports an out-of-range wait_seconds together with
// the accepted interval, so the caller has the fact needed to correct the
// argument instead of guessing it.
func stateInspectInvalidJobWait(jobID string) string {
	encoded, err := json.Marshal(map[string]interface{}{
		"ok":            false,
		"tool":          "state_inspect",
		"resource":      "job",
		"job_id":        jobID,
		"error_code":    "invalid_arguments",
		"message":       fmt.Sprintf("wait_seconds must be an integer between 0 and %d", maxJobWaitSeconds),
		"invalid_field": "wait_seconds",
		"minimum":       0,
		"maximum":       maxJobWaitSeconds,
		"ui_summary":    "读取会话事实失败。",
	})
	if err != nil {
		return `{"ok":false,"tool":"state_inspect","error_code":"internal_error"}`
	}
	return string(encoded)
}
