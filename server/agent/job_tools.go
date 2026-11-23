package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/internal/jsoncontract"
	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

func init() {
	tools.RegisterGlobalTool(func(ctx tools.ToolContext) tools.Tool {
		if ctx.Jobs == nil {
			return nil
		}
		manager, ok := ctx.Jobs.(*JobManager)
		if !ok {
			return nil
		}
		return &SubmitJobTool{Jobs: manager}
	})
}

// SubmitJobTool starts a long analysis tool in the background.
type SubmitJobTool struct {
	Jobs *JobManager
	ctx  context.Context
}

// SetExecutionContext receives the current run's context from the engine. The
// job inherits it, so its tool calls run with the same session, workspace and
// user facts as the turn that submitted them.
func (t *SubmitJobTool) SetExecutionContext(ctx context.Context) { t.ctx = ctx }

func (t *SubmitJobTool) CloneForRun() tools.Tool {
	if t == nil {
		return nil
	}
	clone := *t
	clone.ctx = nil
	return &clone
}

func (t *SubmitJobTool) Name() string { return "job_submit" }

func (t *SubmitJobTool) Capability() tools.ToolCapability {
	return tools.ToolCapability{Mode: "action", RuntimeEnabled: true}
}

func (t *SubmitJobTool) Description() string {
	return "Start a long-running analysis tool in the background and return its job id immediately. The job keeps running after the current turn ends. Its state is read with state_inspect (resource=job), which can wait up to 30 seconds for a terminal status; the id of its retained result payload is readable in pages with state_inspect (resource=tool_result). Jobs do not survive a process restart, so an id from an earlier process reports an unknown outcome. Returns job_id, status, and the start time."
}

func (t *SubmitJobTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"tool": {
				"type": "string",
				"enum": ["code_run_python", "data_query_sql"],
				"description": "The analysis tool to run in the background."
			},
			"arguments": {
				"type": "object",
				"description": "Arguments for that tool, exactly as they would be passed to it directly."
			}
		},
		"required": ["tool", "arguments"]
	}`)
}

func (t *SubmitJobTool) Execute(args json.RawMessage) (string, error) {
	if t.Jobs == nil {
		return "", fmt.Errorf("background jobs are not initialized")
	}
	var payload struct {
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := jsoncontract.Decode(args, &payload); err != nil {
		return "", fmt.Errorf("invalid arguments: %v", err)
	}
	ctx := t.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	job, err := t.Jobs.Submit(ctx, payload.Tool, payload.Arguments)
	if err != nil {
		return "", err
	}
	return marshalToolPayload(map[string]interface{}{
		"ok":         true,
		"tool":       "job_submit",
		"job_id":     job.ID,
		"job_tool":   job.Tool,
		"status":     job.Status,
		"started_at": job.StartedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		"ui_summary": fmt.Sprintf("已在后台启动 %s，任务编号 %s。", job.Tool, job.ID),
	})
}

// InspectJobStatusTool reports the state of one background job.
type InspectJobStatusTool struct {
	Jobs *JobManager
	ctx  context.Context
}

// SetExecutionContext receives the current run's context. A wait is bounded by
// that context, so a cancelled run does not keep an observation call open.
func (t *InspectJobStatusTool) SetExecutionContext(ctx context.Context) { t.ctx = ctx }

func (t *InspectJobStatusTool) Execute(args json.RawMessage) (string, error) {
	if t.Jobs == nil {
		return "", fmt.Errorf("background jobs are not initialized")
	}
	var payload struct {
		JobID       string `json:"job_id"`
		WaitSeconds int    `json:"wait_seconds"`
	}
	if err := jsoncontract.Decode(args, &payload); err != nil {
		return "", fmt.Errorf("invalid arguments: %v", err)
	}
	if payload.WaitSeconds < 0 || payload.WaitSeconds > maxJobWaitSeconds {
		return marshalToolPayload(map[string]interface{}{
			"ok":            false,
			"tool":          "state_job_inspect",
			"job_id":        payload.JobID,
			"error_code":    "invalid_arguments",
			"message":       fmt.Sprintf("wait_seconds must be an integer between 0 and %d", maxJobWaitSeconds),
			"invalid_field": "wait_seconds",
			"minimum":       0,
			"maximum":       maxJobWaitSeconds,
			"ui_summary":    "读取后台任务失败。",
		})
	}
	ctx := t.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	job, waited, err := t.Jobs.StatusUntil(ctx, payload.JobID, time.Duration(payload.WaitSeconds)*time.Second)
	if err != nil {
		return "", err
	}
	result := map[string]interface{}{
		"ok":            true,
		"tool":          "state_job_inspect",
		"job_id":        job.ID,
		"job_tool":      job.Tool,
		"status":        job.Status,
		"terminal":      jobStatusTerminal(job.Status),
		"waited_ms":     waited.Milliseconds(),
		"duration_ms":   job.Duration().Milliseconds(),
		"result_chars":  job.ResultChars,
		"result_id":     job.ResultID,
		"has_result":    job.ResultID != "",
		"error_message": job.ErrorMessage,
	}
	switch job.Status {
	case JobStatusRunning:
		result["ui_summary"] = fmt.Sprintf("后台任务 %s 仍在运行。", job.ID)
	case JobStatusSucceeded:
		result["ui_summary"] = fmt.Sprintf("后台任务 %s 已完成。", job.ID)
	case JobStatusCancelled:
		result["ui_summary"] = fmt.Sprintf("后台任务 %s 已取消。", job.ID)
	default:
		result["ui_summary"] = fmt.Sprintf("后台任务 %s 失败。", job.ID)
	}
	return marshalToolPayload(result)
}
