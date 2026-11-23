package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

type runtimeAwareTestTool struct {
	ctx  context.Context
	emit func(RuntimeEvent)
}

func (t *runtimeAwareTestTool) Name() string { return "runtime_aware_test_tool" }
func (t *runtimeAwareTestTool) Capability() tools.ToolCapability {
	return tools.ToolCapability{Mode: "observe", RuntimeEnabled: true, Delegable: true}
}
func (t *runtimeAwareTestTool) Description() string {
	return "test runtime-aware tool"
}
func (t *runtimeAwareTestTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t *runtimeAwareTestTool) Execute(json.RawMessage) (string, error) {
	return `{"ok":true}`, nil
}
func (t *runtimeAwareTestTool) SetEventEmitter(emit func(RuntimeEvent)) {
	t.emit = emit
}
func (t *runtimeAwareTestTool) SetExecutionContext(ctx context.Context) {
	t.ctx = ctx
}

func fixedRegistryFactory(registry *tools.Registry) tools.RegistryFactory {
	return func(ctx context.Context, allowed []string) *tools.Registry {
		return registry.CloneFiltered(allowed)
	}
}

func TestDelegateTaskToolReturnsStructuredFailureWhenAllowedToolsUnresolved(t *testing.T) {
	t.Parallel()

	tool := &DelegateTaskTool{
		RegistryFactory: fixedRegistryFactory(tools.NewRegistry()),
	}

	result, err := tool.Execute(json.RawMessage(`{
		"role_name":"researcher",
		"task_instruction":"检查销售异常",
		"allowed_tools":["missing_tool"]
	}`))
	if err != nil {
		t.Fatalf("expected structured failure instead of error, got %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected json payload: %v", err)
	}
	if payload["tool"] != "task_delegate" || payload["ok"] != false {
		t.Fatalf("unexpected delegate failure payload: %#v", payload)
	}
	if payload["error_code"] != "tools_not_delegable" {
		t.Fatalf("unexpected error_code: %#v", payload["error_code"])
	}
	if payload["delegate_role"] != "researcher" {
		t.Fatalf("expected delegate_role in payload: %#v", payload)
	}
}

func TestDelegateTaskToolReturnsStructuredFailureForMissingRoleName(t *testing.T) {
	t.Parallel()

	tool := &DelegateTaskTool{
		RegistryFactory: fixedRegistryFactory(tools.NewRegistry()),
	}

	result, err := tool.Execute(json.RawMessage(`{
		"task_instruction":"检查销售异常",
		"allowed_tools":["data_query_sql"]
	}`))
	if err != nil {
		t.Fatalf("expected structured failure instead of error, got %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected json payload: %v", err)
	}
	if payload["error_code"] != "missing_role_name" {
		t.Fatalf("unexpected error_code: %#v", payload["error_code"])
	}
	if payload["tool"] != "task_delegate" {
		t.Fatalf("unexpected tool: %#v", payload["tool"])
	}
}

func TestDelegateTaskToolReturnsStructuredFailureForMissingRegistryResult(t *testing.T) {
	t.Parallel()

	tool := &DelegateTaskTool{
		RegistryFactory: func(context.Context, []string) *tools.Registry { return nil },
	}
	result, err := tool.Execute(json.RawMessage(`{
		"role_name":"researcher",
		"task_instruction":"检查数据事实",
		"allowed_tools":["data_query_sql"]
	}`))
	if err != nil {
		t.Fatalf("expected structured failure instead of error, got %v", err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected JSON payload: %v", err)
	}
	if payload["error_code"] != "delegate_registry_unavailable" {
		t.Fatalf("unexpected error_code: %#v", payload["error_code"])
	}
}

func TestDelegateChildToolFailureReturnsStructuredPayload(t *testing.T) {
	t.Parallel()

	result, err := delegateChildToolFailure("data_query_sql", "boom")
	if err != nil {
		t.Fatalf("encode child tool failure: %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected json payload: %v", err)
	}
	if payload["tool"] != "data_query_sql" || payload["ok"] != false {
		t.Fatalf("unexpected child tool failure payload: %#v", payload)
	}
	if payload["error_code"] != "execution_error" || payload["message"] != "boom" {
		t.Fatalf("unexpected child tool failure fields: %#v", payload)
	}
}

func TestDelegateTaskToolParsesPolicyAppendix(t *testing.T) {
	t.Parallel()

	tool := &DelegateTaskTool{
		RegistryFactory: fixedRegistryFactory(tools.NewRegistry()),
	}
	result, err := tool.Execute(json.RawMessage(`{
		"role_name":"researcher",
		"task_instruction":"检查销售异常",
		"allowed_tools":["missing_tool"],
		"policy_appendix":"仅检查国内数据"
	}`))
	if err != nil {
		t.Fatalf("expected structured failure instead of error, got %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected json payload: %v", err)
	}
	if payload["tool"] != "task_delegate" || payload["ok"] != false {
		t.Fatalf("unexpected delegate failure payload: %#v", payload)
	}
	if payload["error_code"] != "tools_not_delegable" {
		t.Fatalf("unexpected error_code: %#v", payload["error_code"])
	}
}

func TestDelegateTaskToolDoesNotGuessPolicyAppendixSemantics(t *testing.T) {
	t.Parallel()

	tool := &DelegateTaskTool{
		RegistryFactory: fixedRegistryFactory(tools.NewRegistry()),
	}
	result, err := tool.Execute(json.RawMessage(`{
		"role_name":"researcher",
		"task_instruction":"检查销售异常",
		"allowed_tools":["missing_tool"],
		"policy_appendix":"背景: 已知事实如下\nschema: sales(amount, region)"
	}`))
	if err != nil {
		t.Fatalf("expected structured failure instead of error, got %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected json payload: %v", err)
	}
	if payload["error_code"] != "tools_not_delegable" {
		t.Fatalf("unexpected error_code: %#v", payload["error_code"])
	}
}

func TestDelegateTaskToolUsesCapabilityContractForNonDelegableTools(t *testing.T) {
	t.Parallel()

	tool := &DelegateTaskTool{
		RegistryFactory: fixedRegistryFactory(tools.NewRegistry()),
	}
	result, err := tool.Execute(json.RawMessage(`{
		"role_name":"researcher",
		"task_instruction":"需要确认指标口径",
		"allowed_tools":["user_request_input"]
	}`))
	if err != nil {
		t.Fatalf("expected structured failure instead of error, got %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected json payload: %v", err)
	}
	if payload["error_code"] != "tools_not_delegable" {
		t.Fatalf("unexpected error_code: %#v", payload["error_code"])
	}
}

func TestDelegateTaskToolContractUsesCapabilityDiscovery(t *testing.T) {
	t.Parallel()

	tool := &DelegateTaskTool{}
	if got := tool.Description(); !strings.Contains(got, "delegable=true") {
		t.Fatalf("expected description to declare capability discovery, got %q", got)
	}
	if got := string(tool.Parameters()); strings.Contains(got, "user_request_input") || strings.Contains(got, "report_finalize") {
		t.Fatalf("parameter schema must not encode tool-name special cases, got %q", got)
	}
}

func TestDelegateTaskToolRejectsMissingRuntimeInfrastructure(t *testing.T) {
	t.Parallel()

	registry := tools.NewRegistry()
	registry.Register(&runtimeAwareTestTool{})
	tool := &DelegateTaskTool{RegistryFactory: fixedRegistryFactory(registry)}
	args := json.RawMessage(`{
		"role_name":"observer",
		"task_instruction":"Inspect the available facts.",
		"allowed_tools":["runtime_aware_test_tool"]
	}`)
	assertCode := func(expected string) {
		result, err := tool.Execute(args)
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		var payload map[string]interface{}
		if err := json.Unmarshal([]byte(result), &payload); err != nil {
			t.Fatalf("decode result: %v", err)
		}
		if payload["error_code"] != expected {
			t.Fatalf("expected %s, got %#v", expected, payload)
		}
	}

	assertCode("execution_context_missing")
	tool.SetExecutionContext(context.Background())
	assertCode("event_emitter_missing")
	tool.SetEventEmitter(func(RuntimeEvent) {})
	assertCode("child_run_persistence_missing")
}

func TestDelegateRuntimeHooksStayOnIndependentRegistryInstances(t *testing.T) {
	t.Parallel()

	type ctxKey struct{}

	childEvents := 0
	childEmit := func(RuntimeEvent) { childEvents++ }
	childCtx := context.WithValue(context.Background(), ctxKey{}, "child")

	parentTool := &runtimeAwareTestTool{}
	childTool := &runtimeAwareTestTool{}
	childRegistry := tools.NewRegistry()
	childRegistry.Register(childTool)

	prepareRegistryRuntimeTools(childRegistry, childCtx, childEmit)
	if got := childTool.ctx.Value(ctxKey{}); got != "child" {
		t.Fatalf("expected child context before restore, got %#v", got)
	}
	childTool.emit(RuntimeEvent{})
	if childEvents != 1 {
		t.Fatalf("expected child emitter, got %d events", childEvents)
	}
	if parentTool.ctx != nil || parentTool.emit != nil {
		t.Fatalf("child hook preparation mutated independent parent tool: %#v", parentTool)
	}
}

func TestGlobalToolBuildersRejectInvalidAgentStateTypes(t *testing.T) {
	t.Parallel()

	defer func() {
		if recover() == nil {
			t.Fatal("expected invalid agent state type to panic")
		}
	}()
	registry := tools.NewRegistry()
	registry.LoadGlobalTools(tools.ToolContext{Subgoals: mismatchedSubgoalChecker{}})
}

type mismatchedSubgoalChecker struct{}

func (mismatchedSubgoalChecker) CanFinalize() (bool, []string) { return false, nil }

type childScriptedFailingTool struct {
	calls int
}

func (t *childScriptedFailingTool) Name() string { return "child_scripted_failing_tool" }
func (t *childScriptedFailingTool) Capability() tools.ToolCapability {
	return tools.ToolCapability{Mode: "observe", RuntimeEnabled: true, Delegable: true}
}
func (t *childScriptedFailingTool) Description() string { return "deterministic failure test tool" }
func (t *childScriptedFailingTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"sql":{"type":"string"}}}`)
}
func (t *childScriptedFailingTool) Execute(raw json.RawMessage) (string, error) {
	t.calls++
	return `{"ok":false,"tool":"child_scripted_failing_tool","error_code":"query_failed","message":"column does not exist"}`, nil
}

func TestDelegateTaskToolEmitsLLMTelemetryAndReportDeliveryState(t *testing.T) {
	server, _ := scriptedLLMServer(t, []string{
		responsesAPITextBody(t, "已完成渠道分析结论"),
	})
	installTestLLMConfig(t, server)

	registry := tools.NewRegistry()
	registry.Register(&runtimeAwareTestTool{})

	reportState := &tools.ReportState{
		Blocks: []tools.ReportBlock{
			{ID: "b_summary", Kind: "markdown", Title: "摘要", Content: "初稿正文"},
		},
		NeedsFinalize: true,
	}

	var events []RuntimeEvent
	tool := &DelegateTaskTool{
		RegistryFactory: fixedRegistryFactory(registry),
		Children:        NewChildAgentRegistry(),
		ReportState:     reportState,
		EmitFunc: func(ev RuntimeEvent) {
			events = append(events, ev)
		},
		ParentContext: WithDelegateRunPersistence(context.Background(), &recordingDelegatePersistence{}),
	}

	raw, err := tool.Execute(json.RawMessage(`{
		"action":"start",
		"role_name":"analyst",
		"task_instruction":"核查渠道 ROI",
		"allowed_tools":["runtime_aware_test_tool"]
	}`))
	if err != nil {
		t.Fatalf("execute delegate: %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload["ok"] != true {
		t.Fatalf("expected ok=true, got %#v", payload)
	}
	if affects, ok := payload["affects_report_delivery"].(bool); !ok || affects {
		t.Fatalf("expected affects_report_delivery=false, got %#v", payload["affects_report_delivery"])
	}
	deliveryState, ok := payload["report_delivery_state"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected report_delivery_state object, got %#v", payload["report_delivery_state"])
	}
	if deliveryState["delivery_state"] != "draft" || deliveryState["is_finalized"] != false || deliveryState["needs_finalize"] != true {
		t.Fatalf("unexpected report_delivery_state: %#v", deliveryState)
	}

	var started *LLMRequestStartedData
	var finished []LLMRequestFinishedData
	for _, ev := range events {
		switch ev.Type {
		case EventLLMRequestStarted:
			data, ok := ev.Data.(LLMRequestStartedData)
			if !ok {
				t.Fatalf("started event carries %T", ev.Data)
			}
			started = &data
		case EventLLMRequestFinished:
			data, ok := ev.Data.(LLMRequestFinishedData)
			if !ok {
				t.Fatalf("finished event carries %T", ev.Data)
			}
			finished = append(finished, data)
		}
	}
	if started == nil {
		t.Fatal("expected child delegate to emit llm_request_started")
	}
	if len(finished) != 1 {
		t.Fatalf("expected one child llm_request_finished event, got %d", len(finished))
	}
	if finished[0].CallID != started.CallID || finished[0].Status != "ok" || finished[0].PromptTokens != 10 || finished[0].CompletionTokens != 5 {
		t.Fatalf("unexpected child llm_request_finished telemetry: %#v", finished[0])
	}
}

func TestCompactWorkerBundlePinsInitialUserTask(t *testing.T) {
	history := []ConversationItem{
		{Role: LLMRoleUser, Content: "原始任务约束：必须按自然月对齐 ROI"},
	}
	for i := 0; i < recentContextWindow+4; i++ {
		role := LLMRoleAssistant
		if i%2 == 1 {
			role = LLMRoleUser
		}
		history = append(history, ConversationItem{
			Role:    role,
			Content: strings.Repeat("x", 16),
		})
	}
	bundle := &PromptBundle{History: history}

	omitted := compactWorkerBundle(bundle, contextCompactTriggerTokens()+1, 0)
	if omitted == 0 {
		t.Fatal("expected worker bundle compaction to omit older middle messages")
	}
	if len(bundle.History) != recentContextWindow+1 {
		t.Fatalf("expected pinned initial task + %d recent messages, got %d", recentContextWindow, len(bundle.History))
	}
	if bundle.History[0].Role != LLMRoleUser || bundle.History[0].Content != "原始任务约束：必须按自然月对齐 ROI" {
		t.Fatalf("expected initial user task pinned at index 0, got %#v", bundle.History[0])
	}
}

func TestDelegateTaskToolRejectsInvalidArgsAndBlocksRepeatedDeterministicFailure(t *testing.T) {
	threshold := repeatedToolFailureThreshold()
	responses := []string{
		responsesAPIToolCallBodyWithArgs(t, "child_scripted_failing_tool", `not-valid-json`),
	}
	for i := 0; i <= threshold; i++ {
		responses = append(responses, responsesAPIToolCallBodyWithArgs(t, "child_scripted_failing_tool", `{"sql":"SELECT missing FROM t"}`))
	}
	responses = append(responses, responsesAPITextBody(t, "停止无效查询并总结失败原因"))

	server, requests := scriptedLLMServer(t, responses)
	installTestLLMConfig(t, server)

	failingTool := &childScriptedFailingTool{}
	registry := tools.NewRegistry()
	registry.Register(failingTool)

	tool := &DelegateTaskTool{
		RegistryFactory: fixedRegistryFactory(registry),
		Children:        NewChildAgentRegistry(),
		EmitFunc:        func(RuntimeEvent) {},
		ParentContext:   WithDelegateRunPersistence(context.Background(), &recordingDelegatePersistence{}),
	}

	raw, err := tool.Execute(json.RawMessage(`{
		"action":"start",
		"role_name":"sql_worker",
		"task_instruction":"测试子工具校验与连续失败拦截",
		"allowed_tools":["child_scripted_failing_tool"]
	}`))
	if err != nil {
		t.Fatalf("execute delegate: %v", err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload["ok"] != true {
		t.Fatalf("expected child run to recover with structured tool rejections, got %#v", payload)
	}
	if failingTool.calls != threshold {
		t.Fatalf("expected invalid args and post-threshold call to be blocked before Execute; got %d executions, want %d", failingTool.calls, threshold)
	}

	captured := requests()
	joinedRequests := bytes.Join(captured, []byte("\n"))
	if !bytes.Contains(joinedRequests, []byte("invalid_tool_arguments")) {
		t.Fatalf("expected child history sent to LLM to contain invalid_tool_arguments rejection")
	}
	if !bytes.Contains(joinedRequests, []byte("repeated_failure_blocked")) {
		t.Fatalf("expected child history sent to LLM to contain repeated_failure_blocked rejection")
	}
}
