package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/ifnodoraemon/openDataAnalysis/internal/jsoncontract"
)

// Chart request enums and field names, reported as facts when a chart spec is
// rejected. They mirror the Parameters schema and the dimension validator.
var (
	chartRequiredFields = []string{"chart_id", "option"}
	chartAllowedFields  = []string{"chart_id", "title", "option", "width", "height", "sources"}
	chartDimensionUnits = []string{"px", "%", "em", "rem", "vh", "vw"}
	chartEvidenceKinds  = []string{"result", "artifact", "chart"}
)

// ChartData 图表数据结构
type ChartData struct {
	ID      string          `json:"id"`
	Title   string          `json:"title,omitempty"`
	Option  json.RawMessage `json:"option"` // ECharts option JSON
	Width   string          `json:"width,omitempty"`
	Height  string          `json:"height,omitempty"`
	Sources []EvidenceRef   `json:"sources,omitempty"`
}

func init() {
	RegisterGlobalTool(func(ctx ToolContext) Tool {
		return &CreateChartTool{ReportState: ctx.ReportState, EditState: ctx.EditState}
	})
}

type createChartParams struct {
	ChartID string          `json:"chart_id"`
	Title   string          `json:"title"`
	Option  json.RawMessage `json:"option"`
	Width   string          `json:"width"`
	Height  string          `json:"height"`
	Sources []EvidenceRef   `json:"sources"`
}

// CreateChartTool 创建 ECharts 图表
type CreateChartTool struct {
	ReportState *ReportState
	EditState   *ReportEditState
}

func (t *CreateChartTool) Name() string { return "report_create_chart" }
func (t *CreateChartTool) Capability() ToolCapability {
	return ToolCapability{Mode: "action", RuntimeEnabled: true, EmitsReportPreview: true}
}

func (t *CreateChartTool) Strict() bool { return false }

// Note: never claim OpenAI strict function calling here. Strict mode requires
// every schema property to be listed in "required", but chart_id/option are
// the only required fields (title/width/height/sources are optional). Sending
// "strict": true with a non-compliant schema makes vLLM/GPUStack constrained
// decoding emit an empty option object — verified against deepseek-v4-flash
// and glm-5.3. Parameter strictness is enforced server-side by decodeToolArgs.

func (t *CreateChartTool) Description() string {
	return "Create or update an ECharts chart from an explicit native option object. Accepts source citations and optional container dimensions; returns chart_id, chart_ref, and delivery_state facts. Modifies report chart state but does not infer a chart type, series mapping, title, or content block. To embed it inline, use `{{chart:chart_id}}` in a markdown/html block. When a partial edit scope is active, only the authorized chart_id can be modified."
}

func (t *CreateChartTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"chart_id": {"type": "string", "description": "Unique chart identifier."},
			"title": {"type": "string", "description": "Caller-provided display title; the runtime does not derive it from option."},
			"option": {"type": "object", "description": "Complete native ECharts option object."},
			"width": {"type": "string", "description": "Optional chart container width."},
			"height": {"type": "string", "description": "Optional chart container height."},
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
			"required": ["chart_id", "option"]
		}`)
}

func (t *CreateChartTool) Execute(args json.RawMessage) (string, error) {
	if t.ReportState == nil {
		return "", fmt.Errorf("report state is not initialized")
	}
	var params createChartParams
	if err := jsoncontract.Validate(args); err != nil {
		// A malformed JSON body is an argument transport problem, not a chart
		// spec problem, so it keeps the same execution-error path as any other
		// malformed call. Decoded-but-wrong arguments get structured facts.
		return "", fmt.Errorf("failed to parse parameters: %w", err)
	}
	if err := decodeToolArgs(args, &params); err != nil {
		return chartArgumentFeedback(err), nil
	}

	t.ReportState.Lock()
	result, err := applyReportChartMutation(t.ReportState, t.EditState, params)
	t.ReportState.Unlock()
	if err != nil {
		var validationErr reportChartValidationError
		if errors.As(err, &validationErr) {
			return chartValidationFeedback("invalid_chart_spec", validationErr), nil
		}
		var scopeErr reportChartScopeError
		if errors.As(err, &scopeErr) {
			return reportEditScopeFailure("report_create_chart", "chart_id", scopeErr.ChartID, "chart", fmt.Sprintf("chart %s is outside current partial edit scope", scopeErr.ChartID), nil, t.EditState), nil
		}
		return "", err
	}

	return reportDraftSuccess("report_create_chart", t.ReportState, map[string]interface{}{
		"chart_id":   result.ChartID,
		"title":      result.Title,
		"chart_ref":  result.ChartRef,
		"ui_summary": fmt.Sprintf("图表 %s 已%s报告，当前仍为草稿。", result.ChartID, map[bool]string{true: "更新到", false: "写入"}[result.Replaced]),
	}), nil
}

// chartValidationFeedback reports a rejected chart definition as facts: which
// field failed, which required fields were absent and which values an
// enumerated field accepts. It states no remedy.
func chartValidationFeedback(code string, failure reportChartValidationError) string {
	payload := map[string]interface{}{
		"chart_id":        failure.ChartID,
		"title":           failure.Title,
		"required_fields": chartRequiredFields,
	}
	if failure.Detail != "" {
		payload["detail"] = failure.Detail
	}
	if failure.Field != "" {
		payload["invalid_field"] = failure.Field
	}
	if len(failure.MissingFields) > 0 {
		payload["missing_fields"] = failure.MissingFields
	}
	if len(failure.AllowedValues) > 0 {
		payload["allowed_values"] = failure.AllowedValues
	}
	return toolFailure("report_create_chart", code, "invalid chart definition", payload)
}

// chartArgumentFeedback reports arguments that decoded but do not match the
// chart contract: the offending field, the accepted field names and the
// required ones.
func chartArgumentFeedback(err error) string {
	payload := map[string]interface{}{
		"detail":          err.Error(),
		"required_fields": chartRequiredFields,
		"allowed_fields":  chartAllowedFields,
	}
	if field := chartInvalidArgumentField(err.Error()); field != "" {
		payload["invalid_field"] = field
	}
	return toolFailure("report_create_chart", "invalid_chart_spec", "chart parameters do not match the tool contract", payload)
}

// The standard library's decode errors name the offending key, either as an
// unknown field or as a struct field path using the JSON tag.
var (
	unknownChartFieldPattern = regexp.MustCompile(`unknown field "([^"]+)"`)
	chartStructFieldPattern  = regexp.MustCompile(`Go struct field [^.]+\.([A-Za-z0-9_]+)`)
)

func chartInvalidArgumentField(detail string) string {
	if match := unknownChartFieldPattern.FindStringSubmatch(detail); match != nil {
		return match[1]
	}
	if match := chartStructFieldPattern.FindStringSubmatch(detail); match != nil {
		return match[1]
	}
	return ""
}
