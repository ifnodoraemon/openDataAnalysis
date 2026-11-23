package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCreateChartToolRequiresExplicitOption(t *testing.T) {
	t.Parallel()

	tool := &CreateChartTool{ReportState: &ReportState{}}
	result, err := tool.Execute(json.RawMessage(`{"chart_id":"chart_1","title":"Observed values"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(result, "call report_create_chart again") {
		t.Fatalf("expected factual validation feedback, got %q", result)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected JSON feedback: %v", err)
	}
	if payload["ok"] != false || payload["error_code"] != "invalid_chart_spec" {
		t.Fatalf("unexpected validation payload: %#v", payload)
	}
}

func TestCreateChartToolRejectsNonObjectOption(t *testing.T) {
	t.Parallel()

	tool := &CreateChartTool{ReportState: &ReportState{}}
	result, err := tool.Execute(json.RawMessage(`{"chart_id":"chart_1","option":[{"type":"line"}]}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected JSON feedback: %v", err)
	}
	if payload["error_code"] != "invalid_chart_spec" || payload["detail"] == "" {
		t.Fatalf("unexpected validation payload: %#v", payload)
	}
}

func TestCreateChartToolPreservesExplicitOptionAndDimensions(t *testing.T) {
	t.Parallel()

	tool := &CreateChartTool{ReportState: &ReportState{}}
	result, err := tool.Execute(json.RawMessage(`{
		"chart_id":"chart_custom",
		"title":"Observed values",
		"width":"90%",
		"height":"360px",
		"option":{"xAxis":{"data":["A","B"]},"series":[{"type":"scatter","data":[1,2]}]}
	}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected JSON feedback: %v", err)
	}
	if payload["ok"] != true || payload["chart_ref"] != "{{chart:chart_custom}}" {
		t.Fatalf("unexpected success payload: %#v", payload)
	}
	if len(tool.ReportState.Charts) != 1 || !tool.ReportState.NeedsFinalize {
		t.Fatalf("unexpected report state: %#v", tool.ReportState)
	}
	chart := tool.ReportState.Charts[0]
	if chart.Width != "90%" || chart.Height != "360px" {
		t.Fatalf("explicit dimensions were not preserved: %#v", chart)
	}
	var option map[string]interface{}
	if err := json.Unmarshal(chart.Option, &option); err != nil {
		t.Fatalf("unmarshal option: %v", err)
	}
	if option["tooltip"] != nil || option["legend"] != nil || option["title"] != nil {
		t.Fatalf("runtime injected presentation defaults: %#v", option)
	}
	series := option["series"].([]interface{})[0].(map[string]interface{})
	if series["type"] != "scatter" {
		t.Fatalf("runtime rewrote chart type: %#v", option)
	}
}

func TestCreateChartToolRejectsStringifiedOption(t *testing.T) {
	t.Parallel()

	tool := &CreateChartTool{ReportState: &ReportState{}}
	result, err := tool.Execute(json.RawMessage(`{"chart_id":"chart_1","option":"{\"series\":[]}"}`))
	if err != nil {
		t.Fatalf("expected structured validation failure, got %v", err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("parse validation payload: %v", err)
	}
	if payload["ok"] != false || payload["error_code"] != "invalid_chart_spec" {
		t.Fatalf("expected exact object contract to reject stringified JSON: %#v", payload)
	}
}

func TestCreateChartPreservesGeneralIdentifierAndDimensions(t *testing.T) {
	t.Parallel()

	state := &ReportState{}
	result, err := applyReportChartMutation(state, nil, createChartParams{
		ChartID: "chart.revenue-1", Option: json.RawMessage(`{"series":[]}`), Width: "75%", Height: "24rem",
	})
	if err != nil {
		t.Fatalf("apply chart mutation: %v", err)
	}
	if result.ChartRef != "{{chart:chart.revenue-1}}" || len(state.Charts) != 1 || state.Charts[0].Width != "75%" || state.Charts[0].Height != "24rem" {
		t.Fatalf("chart facts were rewritten: result=%#v state=%#v", result, state.Charts)
	}
	state.Blocks = []ReportBlock{{ID: "analysis", Kind: "markdown", Content: result.ChartRef}}
	html := RenderReportHTML("Report", "", state)
	if !strings.Contains(html, `data-chart-id="chart.revenue-1"`) || !strings.Contains(html, `style="width:75%;height:24rem;"`) {
		t.Fatalf("general chart reference was not rendered exactly: %s", html)
	}
}

// parseChartFeedback decodes one report_create_chart failure payload.
func parseChartFeedback(t *testing.T, result string) map[string]interface{} {
	t.Helper()
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected JSON feedback, got %q: %v", result, err)
	}
	if payload["ok"] != false || payload["error_code"] != "invalid_chart_spec" {
		t.Fatalf("unexpected failure payload: %#v", payload)
	}
	return payload
}

func containsStringValue(values interface{}, want string) bool {
	list, ok := values.([]interface{})
	if !ok {
		return false
	}
	for _, value := range list {
		if value == want {
			return true
		}
	}
	return false
}

// A missing required field is reported as the exact absence, not only as prose.
func TestCreateChartToolReportsMissingRequiredFields(t *testing.T) {
	t.Parallel()

	tool := &CreateChartTool{ReportState: &ReportState{}}
	result, err := tool.Execute(json.RawMessage(`{"chart_id":"chart_1"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	payload := parseChartFeedback(t, result)
	if payload["invalid_field"] != "option" || !containsStringValue(payload["missing_fields"], "option") {
		t.Fatalf("expected the missing option to be named, got %#v", payload)
	}

	// The mirror case: option present, chart_id absent.
	result, err = tool.Execute(json.RawMessage(`{"option":{"series":[]}}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	payload = parseChartFeedback(t, result)
	if payload["invalid_field"] != "chart_id" || !containsStringValue(payload["missing_fields"], "chart_id") {
		t.Fatalf("expected the missing chart_id to be named, got %#v", payload)
	}
}

// An enumerated field reports its accepted values.
func TestCreateChartToolReportsAllowedDimensionValues(t *testing.T) {
	t.Parallel()

	tool := &CreateChartTool{ReportState: &ReportState{}}
	result, err := tool.Execute(json.RawMessage(`{"chart_id":"chart_1","option":{"series":[]},"width":"12furlongs"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	payload := parseChartFeedback(t, result)
	if payload["invalid_field"] != "width" {
		t.Fatalf("expected width to be the invalid field, got %#v", payload)
	}
	for _, unit := range []string{"px", "%", "em", "rem", "vh", "vw"} {
		if !containsStringValue(payload["allowed_values"], unit) {
			t.Fatalf("expected allowed_values to contain %q, got %#v", unit, payload["allowed_values"])
		}
	}
}

// A malformed evidence reference names the array element and the accepted
// evidence kinds.
func TestCreateChartToolReportsInvalidSourceFieldAndKinds(t *testing.T) {
	t.Parallel()

	tool := &CreateChartTool{ReportState: &ReportState{}}
	result, err := tool.Execute(json.RawMessage(`{"chart_id":"chart_1","option":{"series":[]},"sources":[{"kind":"dataset","result_id":"result_1"}]}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	payload := parseChartFeedback(t, result)
	if payload["invalid_field"] != "sources[0]" {
		t.Fatalf("expected sources[0] to be the invalid field, got %#v", payload)
	}
	for _, kind := range []string{"result", "artifact", "chart"} {
		if !containsStringValue(payload["allowed_values"], kind) {
			t.Fatalf("expected allowed_values to contain %q, got %#v", kind, payload["allowed_values"])
		}
	}
}

// Arguments that decode but do not match the contract report the offending
// field name and the accepted field names instead of a bare execution error.
func TestCreateChartToolReportsUnknownAndMistypedFields(t *testing.T) {
	t.Parallel()

	tool := &CreateChartTool{ReportState: &ReportState{}}

	result, err := tool.Execute(json.RawMessage(`{"chart_id":"chart_1","option":{"series":[]},"chart_type":"line"}`))
	if err != nil {
		t.Fatalf("a decodable but unknown field must return structured facts, got error: %v", err)
	}
	payload := parseChartFeedback(t, result)
	if payload["invalid_field"] != "chart_type" {
		t.Fatalf("expected chart_type to be the invalid field, got %#v", payload)
	}
	for _, field := range []string{"chart_id", "title", "option", "width", "height", "sources"} {
		if !containsStringValue(payload["allowed_fields"], field) {
			t.Fatalf("expected allowed_fields to contain %q, got %#v", field, payload["allowed_fields"])
		}
	}

	result, err = tool.Execute(json.RawMessage(`{"chart_id":12,"option":{"series":[]}}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	payload = parseChartFeedback(t, result)
	if payload["invalid_field"] != "chart_id" || !containsStringValue(payload["required_fields"], "option") {
		t.Fatalf("expected the mistyped chart_id to be named, got %#v", payload)
	}
}

// The failure states facts only: it must not prescribe what to do next.
func TestCreateChartValidationFeedbackIsFactualOnly(t *testing.T) {
	t.Parallel()

	tool := &CreateChartTool{ReportState: &ReportState{}}
	result, err := tool.Execute(json.RawMessage(`{"chart_id":"chart_1","option":{"series":[]},"height":"tall"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	parseChartFeedback(t, result)
	lowered := strings.ToLower(result)
	for _, forbidden := range []string{"next_action", "you should", "try again", "please ", "suggestion"} {
		if strings.Contains(lowered, forbidden) {
			t.Fatalf("chart validation feedback prescribes a path (%q): %s", forbidden, result)
		}
	}
}
