package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

// ——————————————————————————————————————————————
// retryableToolExec 测试
// ——————————————————————————————————————————————

type scriptedRetryTool struct {
	name    string
	cap     tools.ToolCapability
	calls   int
	results []struct {
		result string
		err    error
	}
}

func (t *scriptedRetryTool) Name() string        { return t.name }
func (t *scriptedRetryTool) Description() string { return "scripted retry test tool" }
func (t *scriptedRetryTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *scriptedRetryTool) Capability() tools.ToolCapability { return t.cap }
func (t *scriptedRetryTool) Execute(json.RawMessage) (string, error) {
	idx := t.calls
	t.calls++
	if idx < len(t.results) {
		return t.results[idx].result, t.results[idx].err
	}
	return `{"ok":true}`, nil
}

func TestRetryableToolExecRetriesOnlyIdempotentTransientFailures(t *testing.T) {
	t.Parallel()

	observeTool := &scriptedRetryTool{
		name: "observe_tool",
		cap:  tools.ToolCapability{Mode: "observe"},
		results: []struct {
			result string
			err    error
		}{
			{err: &httpStatusError{StatusCode: 503}},
			{result: `{"ok":true}`},
		},
	}
	reg := tools.NewRegistry()
	reg.Register(observeTool)

	got, err := retryableToolExec(context.Background(), reg, "observe_tool", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("expected transient failure on observe tool to retry and succeed, got %v", err)
	}
	if got != `{"ok":true}` || observeTool.calls != 2 {
		t.Fatalf("expected 2 calls and ok result, got calls=%d result=%q", observeTool.calls, got)
	}

	nonIdempotentAction := &scriptedRetryTool{
		name: "action_tool",
		cap:  tools.ToolCapability{Mode: "action", Idempotent: false},
		results: []struct {
			result string
			err    error
		}{
			{err: &httpStatusError{StatusCode: 503}},
			{result: `{"ok":true}`},
		},
	}
	reg2 := tools.NewRegistry()
	reg2.Register(nonIdempotentAction)
	if _, err := retryableToolExec(context.Background(), reg2, "action_tool", json.RawMessage(`{}`)); err == nil || nonIdempotentAction.calls != 1 {
		t.Fatalf("expected non-idempotent action tool not to retry, calls=%d err=%v", nonIdempotentAction.calls, err)
	}
}

func TestIsRetryableToolError(t *testing.T) {
	t.Parallel()

	retryable := []error{
		io.EOF,
		&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED},
		&net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET},
	}
	for _, err := range retryable {
		if !isRetryableToolError(err) {
			t.Errorf("expected retryable for: %v", err)
		}
	}

	notRetryable := []string{
		"invalid arguments: missing field",
		"tool not found",
		"permission denied",
		"json unmarshal error",
	}
	for _, msg := range notRetryable {
		if isRetryableToolError(errors.New(msg)) {
			t.Errorf("expected non-retryable for: %q", msg)
		}
	}

	if isRetryableToolError(nil) {
		t.Fatal("nil error should not be retryable")
	}
}

func TestRetryableToolExecAbortsOnCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 立即取消

	reg := tools.NewRegistry()
	_, err := retryableToolExec(ctx, reg, "some_tool", json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("expected error for cancelled context")
	}
}

// ——————————————————————————————————————————————
// compactWorkerMessages 测试
// ——————————————————————————————————————————————

func TestCompactWorkerBundleNoOpBelowThreshold(t *testing.T) {
	t.Parallel()

	bundle := &PromptBundle{
		Policy: "system",
		Task:   "user task",
		History: []ConversationItem{
			{Role: LLMRoleAssistant, Content: "ok"},
		},
	}
	compactWorkerBundle(bundle, contextCompactTriggerTokens()-1, 0)
	if len(bundle.History) != 1 {
		t.Fatalf("expected no compaction below threshold, got %d messages in history", len(bundle.History))
	}
}

func TestCompactWorkerBundleNoOpShortHistory(t *testing.T) {
	t.Parallel()

	bundle := &PromptBundle{
		Policy:  "system",
		Task:    "user task",
		History: []ConversationItem{},
	}
	compactWorkerBundle(bundle, contextCompactTriggerTokens()+1, 0)
	if len(bundle.History) != 0 {
		t.Fatalf("expected empty history to be untouched, got %d", len(bundle.History))
	}
}

func TestCompactWorkerBundleCompactsLongHistory(t *testing.T) {
	t.Parallel()

	bundle := &PromptBundle{
		Policy:  "system",
		Task:    "user task instruction",
		History: []ConversationItem{},
	}
	for i := 0; i < 20; i++ {
		bundle.History = append(bundle.History,
			ConversationItem{Role: LLMRoleAssistant, Content: strings.Repeat("a", 200)},
			ConversationItem{Role: LLMRoleTool, Content: "tool result"},
		)
	}
	originalLen := len(bundle.History)

	compactWorkerBundle(bundle, contextCompactTriggerTokens()+1, 0)

	if len(bundle.History) >= originalLen {
		t.Fatalf("expected history to be compacted, got %d (original %d)", len(bundle.History), originalLen)
	}
	if len(bundle.RuntimeContext) == 0 || bundle.RuntimeContext[0].Name != "history_window" {
		t.Fatalf("expected structural history-window fact in runtime context")
	}
	if bundle.RuntimeContext[0].Role != "user" {
		t.Fatalf("expected history-window role=user, got %q", bundle.RuntimeContext[0].Role)
	}
}

func TestCompactWorkerBundlePreservesExistingRuntimeContext(t *testing.T) {
	t.Parallel()

	bundle := &PromptBundle{
		Policy: "system",
		Task:   "user task",
		RuntimeContext: []RuntimeContextBlock{
			{Name: "existing_fact", Role: "user", Content: `{"fact":"retained"}`},
		},
		History: []ConversationItem{},
	}
	for i := 0; i < 15; i++ {
		bundle.History = append(bundle.History,
			ConversationItem{Role: LLMRoleAssistant, Content: "assistant turn"},
			ConversationItem{Role: LLMRoleTool, Content: "tool result"},
		)
	}
	originalLen := len(bundle.History)

	compactWorkerBundle(bundle, contextCompactTriggerTokens()+1, 0)

	if len(bundle.History) >= originalLen {
		t.Fatalf("expected compaction with existing digest, got %d", len(bundle.History))
	}
	if len(bundle.RuntimeContext) == 0 {
		t.Fatal("expected runtime context blocks")
	}
	if bundle.RuntimeContext[0].Role != "user" {
		t.Fatalf("expected preserved runtime-context role=user, got %q", bundle.RuntimeContext[0].Role)
	}
	if bundle.RuntimeContext[0].Content != `{"fact":"retained"}` || bundle.RuntimeContext[len(bundle.RuntimeContext)-1].Name != "history_window" {
		t.Fatalf("expected existing facts plus structural compaction fact, got %#v", bundle.RuntimeContext)
	}
}
