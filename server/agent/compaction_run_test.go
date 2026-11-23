package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

// seedOversizedHistory fills the engine with enough conversation to exceed a
// small context window.
func seedOversizedHistory(engine *Engine, items int, size int) {
	for i := 0; i < items; i++ {
		role := LLMRoleUser
		if i%2 == 1 {
			role = LLMRoleAssistant
		}
		engine.history = append(engine.history, ConversationItem{
			Role:    role,
			Content: strings.Repeat("a", size),
		})
	}
}

// Context pressure must be resolved before the request is sent, and the
// replaced conversation must be summarized rather than dropped.
func TestRunCompactsAndSummarizesBeforeRequest(t *testing.T) {
	server, snapshot := scriptedLLMServer(t, []string{
		responsesAPITextBody(t, "用户先确认了数据源，随后反复检查销售额口径。"),
		responsesAPITextBody(t, "结论：销售额为 100。"),
	})
	installTestLLMConfig(t, server)
	config.Cfg.LLMContextWindowTokens = 8000

	engine := &Engine{
		llm:      NewLLMClient(),
		registry: tools.NewRegistry(),
		policy:   "system",
	}
	seedOversizedHistory(engine, 20, 2000)

	var events []RuntimeEvent
	engine.Run(context.Background(), "分析数据", nil, func(ev RuntimeEvent) { events = append(events, ev) })

	var compacted *HistoryCompactedData
	for _, ev := range events {
		if ev.Type == EventHistoryCompacted {
			data, ok := ev.Data.(HistoryCompactedData)
			if !ok {
				t.Fatalf("unexpected compaction payload %#v", ev.Data)
			}
			compacted = &data
		}
	}
	if compacted == nil {
		t.Fatalf("expected a history_compacted event, got %#v", events)
	}
	if compacted.Method != HistoryCompactionMethodSummary {
		t.Fatalf("expected a summary checkpoint, got method %q", compacted.Method)
	}
	if compacted.ShadowedItems != 7 {
		t.Fatalf("expected 7 shadowed items (the opening task is pinned), got %d", compacted.ShadowedItems)
	}
	if compacted.PinnedItems != 1 {
		t.Fatalf("expected the opening task to be recorded as pinned, got %d", compacted.PinnedItems)
	}
	if compacted.ContextWindow != 8000 {
		t.Fatalf("expected the checkpoint to record the window, got %d", compacted.ContextWindow)
	}

	history := engine.History()
	// The pinned task, the recent window, then the user task and the final
	// answer that the run appends around the request.
	if want := 20 - compacted.ShadowedItems + 2; len(history) != want {
		t.Fatalf("expected %d items, got %d", want, len(history))
	}
	if history[0].Content != strings.Repeat("a", 2000) {
		t.Fatalf("expected the pinned opening task first, got %q", history[0].Content)
	}
	// The digest is a runtime fact, not a conversation turn.
	for _, item := range history {
		if strings.Contains(item.Content, "<compacted-summary>") {
			t.Fatalf("the digest must not be replayed as a history item")
		}
	}
	if engine.historySummary != "用户先确认了数据源，随后反复检查销售额口径。" {
		t.Fatalf("expected the model-written summary beside history, got %q", engine.historySummary)
	}
	if engine.omittedHistoryMessages != 0 {
		t.Fatalf("a summary replaces the omitted count, got %d", engine.omittedHistoryMessages)
	}

	// One request for the summary, one for the analysis itself.
	if got := len(snapshot()); got != 2 {
		t.Fatalf("expected the summarizer call plus the main request, got %d", got)
	}
}

// A failed summarization must not stall the run: the span is dropped instead and
// the checkpoint records that the facts were lost rather than summarized.
func TestRunFallsBackToTrimWhenSummarizationFails(t *testing.T) {
	server, snapshot := scriptedLLMServer(t, []string{
		responsesAPITextBody(t, ""),
		responsesAPITextBody(t, "结论：继续。"),
	})
	installTestLLMConfig(t, server)
	config.Cfg.LLMContextWindowTokens = 8000

	engine := &Engine{
		llm:      NewLLMClient(),
		registry: tools.NewRegistry(),
		policy:   "system",
	}
	seedOversizedHistory(engine, 20, 2000)

	var events []RuntimeEvent
	engine.Run(context.Background(), "分析数据", nil, func(ev RuntimeEvent) { events = append(events, ev) })

	var compacted *HistoryCompactedData
	for _, ev := range events {
		if ev.Type == EventHistoryCompacted {
			data := ev.Data.(HistoryCompactedData)
			compacted = &data
		}
	}
	if compacted == nil {
		t.Fatalf("expected a history_compacted event, got %#v", events)
	}
	if compacted.Method != HistoryCompactionMethodTrim {
		t.Fatalf("expected a trim checkpoint after summarization failure, got %q", compacted.Method)
	}
	if compacted.ShadowedItems != 7 {
		t.Fatalf("expected 7 shadowed items (the opening task is pinned), got %d", compacted.ShadowedItems)
	}

	history := engine.History()
	// The pinned task and the recent window survive, plus the user task and the
	// final answer appended around the request.
	if want := 20 - compacted.ShadowedItems + 2; len(history) != want {
		t.Fatalf("expected %d items, got %d", want, len(history))
	}
	if history[0].Content != strings.Repeat("a", 2000) {
		t.Fatalf("expected the pinned opening task to survive a trim, got %q", history[0].Content)
	}
	if strings.Contains(history[0].Content, "<compacted-summary>") {
		t.Fatalf("no summary may be inserted when summarization failed")
	}
	if engine.omittedHistoryMessages != 7 {
		t.Fatalf("the dropped items must be reported as omitted, got %d", engine.omittedHistoryMessages)
	}
	if got := len(snapshot()); got != 2 {
		t.Fatalf("expected two llm calls, got %d", got)
	}
}

// A prompt that fits the window must not trigger compaction or a summarizer
// call.
func TestRunSkipsCompactionBelowThreshold(t *testing.T) {
	server, snapshot := scriptedLLMServer(t, []string{
		responsesAPITextBody(t, "结论：无需压缩。"),
	})
	installTestLLMConfig(t, server)
	config.Cfg.LLMContextWindowTokens = 128000

	engine := &Engine{
		llm:      NewLLMClient(),
		registry: tools.NewRegistry(),
		policy:   "system",
	}
	seedOversizedHistory(engine, 6, 200)

	var events []RuntimeEvent
	engine.Run(context.Background(), "分析数据", nil, func(ev RuntimeEvent) { events = append(events, ev) })

	for _, ev := range events {
		if ev.Type == EventHistoryCompacted {
			t.Fatalf("unexpected compaction below the threshold: %#v", ev)
		}
	}
	if got := len(snapshot()); got != 1 {
		t.Fatalf("expected a single request, got %d", got)
	}
	// The seeded history, the user task and the final answer.
	if len(engine.History()) != 8 {
		t.Fatalf("history must be untouched below the threshold, got %d items", len(engine.History()))
	}
}

// Usage is an operational fact about a run, so it must be reported once the run
// settles rather than only landing in debug traces.
func TestRunEmitsAccumulatedUsage(t *testing.T) {
	server, _ := scriptedLLMServer(t, []string{
		responsesAPITextBody(t, "结论。"),
	})
	installTestLLMConfig(t, server)

	engine := &Engine{llm: NewLLMClient(), registry: tools.NewRegistry(), policy: "system"}
	var events []RuntimeEvent
	engine.Run(context.Background(), "分析数据", nil, func(ev RuntimeEvent) { events = append(events, ev) })

	var usage *RunUsageData
	for _, ev := range events {
		if ev.Type == EventRunUsage {
			data := ev.Data.(RunUsageData)
			usage = &data
		}
	}
	if usage == nil {
		t.Fatalf("expected a run_usage event, got %#v", events)
	}
	// The scripted body reports input_tokens=10 and output_tokens=5.
	if usage.PromptTokens != 10 || usage.CompletionTokens != 5 || usage.TotalTokens != 15 {
		t.Fatalf("unexpected usage: %#v", usage)
	}

	// The usage event must be the last thing the run reports.
	if events[len(events)-1].Type != EventRunUsage {
		t.Fatalf("expected usage to be reported after the run settles, got %q", events[len(events)-1].Type)
	}
}

func TestRunOmitsUsageWhenTheProviderReportsNone(t *testing.T) {
	// A gateway that omits the usage block entirely.
	body := `{"id":"resp_text","status":"completed","model":"gpt-test","output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"结论。"}]}]}`
	server, _ := scriptedLLMServer(t, []string{body})
	installTestLLMConfig(t, server)

	engine := &Engine{llm: NewLLMClient(), registry: tools.NewRegistry(), policy: "system"}
	var sawUsage bool
	engine.Run(context.Background(), "分析数据", nil, func(ev RuntimeEvent) {
		if ev.Type == EventRunUsage {
			sawUsage = true
		}
	})
	if sawUsage {
		t.Fatalf("a run with no provider-reported usage must not emit a zero usage event")
	}
	if prompt, completion := engine.runTokens(); prompt != 0 || completion != 0 {
		t.Fatalf("expected no accumulated usage, got %d/%d", prompt, completion)
	}
}

func TestContextWindowExceededErrorDetectionAndTokenReset(t *testing.T) {
	if !isContextWindowExceededError(&httpStatusError{StatusCode: 400, Body: `{"error":{"code":"context_length_exceeded"}}`}) {
		t.Fatal("expected context_length_exceeded to be detected")
	}
	if !isContextWindowExceededError(errors.New("prompt is too long: 210000 tokens > 200000 maximum")) {
		t.Fatal("expected anthropic prompt-too-long error to be detected")
	}
	if !isContextWindowExceededError(&httpStatusError{StatusCode: 413, Body: "request entity too large"}) {
		t.Fatal("expected HTTP 413 to be detected")
	}
	if isContextWindowExceededError(&httpStatusError{StatusCode: 400, Body: `{"error":{"message":"invalid model"}}`}) {
		t.Fatal("unexpected detection on unrelated 400 error")
	}

	engine := &Engine{lastPromptTokens: 45000}
	seedOversizedHistory(engine, recentContextWindow+3, 12)
	engine.applyCompaction(2, 1, "digest")
	if engine.lastPromptTokens != 0 {
		t.Fatalf("expected applyCompaction to reset lastPromptTokens to 0, got %d", engine.lastPromptTokens)
	}
}

func TestEngineRecoversOnceOnContextWindowExceeded(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		callNum := calls
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch callNum {
		case 1:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"context_length_exceeded","message":"maximum context length exceeded"}}`))
		case 2:
			// Summarization request during recoverFromContextOverflow
			_, _ = w.Write([]byte(responsesAPITextBody(t, "compressed earlier turns")))
		default:
			_, _ = w.Write([]byte(responsesAPITextBody(t, "recovered completion")))
		}
	}))
	defer server.Close()
	installTestLLMConfig(t, server)
	config.Cfg.LLMContextWindowTokens = 200000

	engine := &Engine{
		llm:              NewLLMClient(),
		registry:         tools.NewRegistry(),
		policy:           "system",
		lastPromptTokens: 1000,
	}
	seedOversizedHistory(engine, recentContextWindow+2, 16)

	var compacted, errored bool
	var completedContent string
	engine.Run(context.Background(), "继续完成报告", nil, func(ev RuntimeEvent) {
		switch ev.Type {
		case EventHistoryCompacted:
			compacted = true
		case EventError:
			errored = true
		case EventRunCompleted:
			if data, ok := ev.Data.(CompleteData); ok {
				completedContent = data.Summary
			}
		}
	})

	if calls != 3 {
		t.Fatalf("expected 3 LLM calls (overflow, summarize, retry), got %d", calls)
	}
	if !compacted {
		t.Fatal("expected EventHistoryCompacted during overflow recovery")
	}
	if errored {
		t.Fatal("expected single overflow to recover without EventError")
	}
	if completedContent != "recovered completion" {
		t.Fatalf("expected recovered completion, got %q", completedContent)
	}
}
