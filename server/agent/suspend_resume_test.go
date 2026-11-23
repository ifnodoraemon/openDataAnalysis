package agent

import (
	"encoding/json"
	"testing"
)

// askSuspendedEngine builds an engine whose history ends with an unanswered
// user_request_input call, exactly as the suspend path leaves it.
func askSuspendedEngine(t *testing.T) *Engine {
	t.Helper()
	return askSuspendedEngineWithArgs(t, `{"question":"采用哪个口径？","required":true,"selection_mode":"single","allow_custom":true}`)
}

// askSuspendedEngineWithArgs builds the same suspended state for a question
// whose arguments vary (required, options, ...).
func askSuspendedEngineWithArgs(t *testing.T, args string) *Engine {
	t.Helper()
	calls := []LLMToolCall{{
		ID: "call_ask",
		Function: LLMFunctionCall{
			Name:      "user_request_input",
			Arguments: args,
		},
	}}
	engine := &Engine{
		registry:             askUserTestRegistry(),
		confirmationReceipts: make(map[string]*ConfirmationReceipt),
		history:              []ConversationItem{{Role: LLMRoleAssistant, ToolCalls: calls}},
	}
	engine.pendingSuspensionID = "call_ask"
	return engine
}

// The run that suspends ends through the same deferred path that repairs
// dangling tool calls. Repair must not answer the pending question, otherwise
// the user's reply is rejected as a duplicate.
func TestRepairKeepsPendingSuspensionUnanswered(t *testing.T) {
	t.Parallel()

	engine := askSuspendedEngine(t)
	engine.repairDanglingToolCalls()

	if len(engine.history) != 1 {
		t.Fatalf("a pending suspension must not gain a synthetic result, got %#v", engine.history)
	}

	answer := `{"response_type":"selection","selected_option_ids":[],"custom_response":"用毛利口径"}`
	if _, err := engine.ProvideAskUserResult(answer, "user_1"); err != nil {
		t.Fatalf("resuming a suspended run must accept the answer: %v", err)
	}
	if len(engine.history) != 2 || engine.history[1].Role != LLMRoleTool || engine.history[1].ToolCallID != "call_ask" {
		t.Fatalf("expected the answer to be recorded as the tool result, got %#v", engine.history)
	}
	if engine.pendingSuspensionID != "" {
		t.Fatalf("a supplied answer must clear the pending suspension, got %q", engine.pendingSuspensionID)
	}
}

// An abandoned suspension is repaired: the model is told the outcome is
// unknown instead of the conversation carrying an unanswered call forever.
func TestAbandonedSuspensionGetsUnknownOutcome(t *testing.T) {
	t.Parallel()

	engine := askSuspendedEngine(t)
	engine.clearAbandonedSuspension()

	if len(engine.history) != 2 || engine.history[1].Role != LLMRoleTool {
		t.Fatalf("expected the abandoned call to be paired, got %#v", engine.history)
	}
	if engine.pendingSuspensionID != "" {
		t.Fatalf("the abandoned mark must be cleared, got %q", engine.pendingSuspensionID)
	}
}

// A dangling call that is not a suspension still gets a synthetic outcome, so
// the tool-call protocol stays valid for the next request.
func TestDanglingNonSuspensionCallIsRepaired(t *testing.T) {
	t.Parallel()

	engine := &Engine{
		registry: askUserTestRegistry(),
		history: []ConversationItem{{
			Role:      LLMRoleAssistant,
			ToolCalls: []LLMToolCall{{ID: "call_x", Function: LLMFunctionCall{Name: "data_query_sql", Arguments: `{}`}}},
		}},
	}
	engine.repairDanglingToolCalls()

	if len(engine.history) != 2 || engine.history[1].Role != LLMRoleTool {
		t.Fatalf("expected the dangling call to be paired, got %#v", engine.history)
	}
}

// Cold start: the question is the last thing in the log and was never
// answered. A rebuilt history must keep it pending so the answer sent to a
// restarted process is accepted instead of rejected as a duplicate.
func TestRebuiltHistoryAcceptsAnswerForPendingQuestion(t *testing.T) {
	t.Parallel()

	log := (&messageLog{}).
		add("r1", "user", "分析销售数据").
		add("r1", EventAssistantStatus, "需要确认口径").
		addTool("r1", EventUserRequestInput, "", "call_ask",
			`{"question":"采用哪个口径？","tool_call_id":"call_ask"}`)

	items, _, _, err := RebuildHistoryFromMessages(log.messages)
	if err != nil {
		t.Fatalf("RebuildHistoryFromMessages: %v", err)
	}
	for _, item := range items {
		if item.Role == LLMRoleTool {
			t.Fatalf("a pending question must not be answered by rebuild: %#v", items)
		}
	}

	engine := &Engine{
		registry:             askUserTestRegistry(),
		confirmationReceipts: make(map[string]*ConfirmationReceipt),
	}
	engine.SetHistory(items, 0)
	answer := `{"response_type":"selection","selected_option_ids":[],"custom_response":"用毛利口径"}`
	if _, err := engine.ProvideAskUserResult(answer, "user_1"); err != nil {
		t.Fatalf("a restarted process must accept the answer: %v", err)
	}
	if last := engine.history[len(engine.history)-1]; last.Role != LLMRoleTool || last.ToolCallID != "call_ask" {
		t.Fatalf("expected the answer recorded against the pending call, got %#v", last)
	}
}

// An optional question (required=false) can really be skipped: the model gets a
// structured skip fact instead of a fabricated answer.
func TestOptionalQuestionSkipIsStructured(t *testing.T) {
	t.Parallel()

	engine := askSuspendedEngineWithArgs(t, `{"question":"补充说明？","required":false,"selection_mode":"single","allow_custom":true}`)
	if _, err := engine.ProvideAskUserResult(`{"response_type":"skip"}`, "user_1"); err != nil {
		t.Fatalf("optional question must accept a skip: %v", err)
	}
	if len(engine.history) != 2 {
		t.Fatalf("expected the skip recorded as the tool result, got %#v", engine.history)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(engine.history[1].Content), &payload); err != nil {
		t.Fatalf("expected structured tool result: %v", err)
	}
	if payload["skipped"] != true || payload["response_json"] != true {
		t.Fatalf("expected skipped response facts, got %#v", payload)
	}
	response, ok := payload["response"].(map[string]interface{})
	if !ok || response["response_type"] != "skip" {
		t.Fatalf("expected parsed skip response, got %#v", payload["response"])
	}
}

// A required question must reject the skip sentinel. Otherwise "required" would
// mean nothing and the model would read a non-answer as a decision.
func TestRequiredQuestionRejectsSkip(t *testing.T) {
	t.Parallel()

	engine := askSuspendedEngine(t)
	if _, err := engine.ProvideAskUserResult(`{"response_type":"skip"}`, "user_1"); err == nil {
		t.Fatal("expected a required question to reject the skip response")
	}
	if len(engine.history) != 1 {
		t.Fatalf("a rejected skip must not answer the call, got %#v", engine.history)
	}
}

// A structured selection answer is validated against the options the model
// actually offered. Prose answers stay valid, so scenario fixtures and other
// clients are unaffected.
func TestStructuredSelectionValidation(t *testing.T) {
	t.Parallel()

	args := `{"question":"口径？","required":true,"selection_mode":"single","allow_custom":false,"options":[{"id":"gmv","label":"GMV"},{"id":"roi","label":"ROI"}]}`
	cases := []struct{ name, answer string }{
		{"unknown option", `{"response_type":"selection","selected_option_ids":["hacked"],"custom_response":""}`},
		{"two options in a single-choice question", `{"response_type":"selection","selected_option_ids":["gmv","roi"],"custom_response":""}`},
		{"custom text when allow_custom is false", `{"response_type":"selection","selected_option_ids":["gmv"],"custom_response":"补充说明"}`},
		{"duplicated option", `{"response_type":"selection","selected_option_ids":["gmv","gmv"],"custom_response":""}`},
		{"required question left unanswered", `{"response_type":"selection","selected_option_ids":[],"custom_response":""}`},
	}
	for _, tc := range cases {
		engine := askSuspendedEngineWithArgs(t, args)
		if _, err := engine.ProvideAskUserResult(tc.answer, "user_1"); err == nil {
			t.Fatalf("%s: expected the answer to be rejected", tc.name)
		}
		if len(engine.history) != 1 {
			t.Fatalf("%s: a rejected answer must not be recorded", tc.name)
		}
	}
}

func TestStructuredSelectionAcceptsValidMultipleChoice(t *testing.T) {
	t.Parallel()

	engine := askSuspendedEngineWithArgs(t, `{"question":"口径？","required":true,"selection_mode":"multiple","allow_custom":true,"options":[{"id":"gmv","label":"GMV"},{"id":"roi","label":"ROI"}]}`)
	answer := `{"response_type":"selection","selected_option_ids":["gmv","roi"],"custom_response":"按季度看"}`
	if _, err := engine.ProvideAskUserResult(answer, "user_1"); err != nil {
		t.Fatalf("valid selection must be accepted: %v", err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(engine.history[1].Content), &payload); err != nil {
		t.Fatalf("expected structured tool result: %v", err)
	}
	response, ok := payload["response"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected parsed response object, got %#v", payload["response"])
	}
	ids, ok := response["selected_option_ids"].([]interface{})
	if !ok || len(ids) != 2 {
		t.Fatalf("expected both selected ids in the tool result, got %#v", response["selected_option_ids"])
	}
	if payload["response_json"] != true {
		t.Fatalf("expected response_json=true, got %#v", payload["response_json"])
	}
}

func TestProseAnswerRemainsAccepted(t *testing.T) {
	t.Parallel()

	engine := askSuspendedEngineWithArgs(t, `{"question":"口径？","required":true,"selection_mode":"single","allow_custom":true,"options":[{"id":"gmv","label":"GMV"}]}`)
	if _, err := engine.ProvideAskUserResult("用毛利口径", "user_1"); err != nil {
		t.Fatalf("prose answer must stay accepted: %v", err)
	}
	if len(engine.history) != 2 {
		t.Fatalf("expected prose answer recorded, got %#v", engine.history)
	}
}
