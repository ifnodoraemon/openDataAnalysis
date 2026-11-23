package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

// timeoutTestError implements net.Error so isTimeoutError can be exercised
// without a real socket.
type timeoutTestError struct{}

func (timeoutTestError) Error() string   { return "i/o timeout" }
func (timeoutTestError) Timeout() bool   { return true }
func (timeoutTestError) Temporary() bool { return true }

func TestRunBudgetFactReportsRemainingBudget(t *testing.T) {
	previous := config.Cfg
	t.Cleanup(func() { config.Cfg = previous })
	config.Cfg = &config.Config{RunBudgetSeconds: 600, LLMContextWindowTokens: 128000}

	fact, ok := runBudgetFact(time.Now().Add(-30 * time.Second))
	if !ok {
		t.Fatal("expected a run budget fact when RUN_BUDGET_SECONDS is set")
	}
	if fact.Name != "run_budget" {
		t.Fatalf("expected block name run_budget, got %q", fact.Name)
	}
	var payload struct {
		BudgetSeconds       int  `json:"budget_seconds"`
		ElapsedSeconds      int  `json:"elapsed_seconds"`
		RemainingSeconds    int  `json:"remaining_seconds"`
		Exhausted           bool `json:"exhausted"`
		ContextWindowTokens int  `json:"context_window_tokens"`
	}
	if err := json.Unmarshal([]byte(fact.Content), &payload); err != nil {
		t.Fatalf("decode budget fact: %v", err)
	}
	if payload.ContextWindowTokens != 128000 {
		t.Fatalf("expected context_window_tokens 128000, got %d", payload.ContextWindowTokens)
	}
	if payload.BudgetSeconds != 600 {
		t.Fatalf("expected budget 600, got %d", payload.BudgetSeconds)
	}
	if payload.ElapsedSeconds < 30 {
		t.Fatalf("expected at least 30 elapsed seconds, got %d", payload.ElapsedSeconds)
	}
	if payload.RemainingSeconds > 570 || payload.RemainingSeconds < 0 {
		t.Fatalf("unexpected remaining seconds: %d", payload.RemainingSeconds)
	}
	if payload.Exhausted {
		t.Fatal("a run with time left must not report exhaustion")
	}
}

func TestRunBudgetFactAbsentWhenUnset(t *testing.T) {
	previous := config.Cfg
	t.Cleanup(func() { config.Cfg = previous })
	config.Cfg = &config.Config{}

	if _, ok := runBudgetFact(time.Now()); ok {
		t.Fatal("an unset budget must not inject a runtime fact")
	}
}

func TestRunBudgetFactClampsExhaustedRuns(t *testing.T) {
	previous := config.Cfg
	t.Cleanup(func() { config.Cfg = previous })
	config.Cfg = &config.Config{RunBudgetSeconds: 10}

	fact, ok := runBudgetFact(time.Now().Add(-90 * time.Second))
	if !ok {
		t.Fatal("expected a run budget fact")
	}
	var payload struct {
		RemainingSeconds int  `json:"remaining_seconds"`
		Exhausted        bool `json:"exhausted"`
	}
	if err := json.Unmarshal([]byte(fact.Content), &payload); err != nil {
		t.Fatalf("decode budget fact: %v", err)
	}
	if payload.RemainingSeconds != 0 || !payload.Exhausted {
		t.Fatalf("expected exhausted clamp, got remaining=%d exhausted=%v", payload.RemainingSeconds, payload.Exhausted)
	}
}

func TestLLMErrorClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code string
	}{
		{name: "deadline", err: fmt.Errorf("call failed: %w", context.DeadlineExceeded), code: "llm_timeout"},
		{name: "net timeout", err: timeoutTestError{}, code: "llm_timeout"},
		{name: "cancel", err: context.Canceled, code: "llm_cancelled"},
		{name: "other", err: errors.New("provider rejected request"), code: "llm_request_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, message := llmErrorClassification(tc.err)
			if code != tc.code {
				t.Fatalf("expected code %q, got %q", tc.code, code)
			}
			if strings.TrimSpace(message) == "" {
				t.Fatal("expected a non-empty user-facing message")
			}
		})
	}
}

func TestEngineEmitsLLMRequestTelemetry(t *testing.T) {
	server, _ := scriptedLLMServer(t, []string{responsesAPITextBody(t, "done")})
	installTestLLMConfig(t, server)

	engine := &Engine{
		llm:      NewLLMClient(),
		registry: tools.NewRegistry(),
		policy:   "system",
	}
	var events []RuntimeEvent
	engine.Run(context.Background(), "分析数据", nil, func(ev RuntimeEvent) {
		events = append(events, ev)
	})

	var started *LLMRequestStartedData
	var finished []LLMRequestFinishedData
	for i := range events {
		switch events[i].Type {
		case EventLLMRequestStarted:
			data, ok := events[i].Data.(LLMRequestStartedData)
			if !ok {
				t.Fatalf("started event carries %T", events[i].Data)
			}
			started = &data
		case EventLLMRequestFinished:
			data, ok := events[i].Data.(LLMRequestFinishedData)
			if !ok {
				t.Fatalf("finished event carries %T", events[i].Data)
			}
			finished = append(finished, data)
		}
	}
	if started == nil {
		t.Fatal("expected one llm_request_started event")
	}
	if len(finished) != 1 {
		t.Fatalf("expected one llm_request_finished event, got %d", len(finished))
	}
	got := finished[0]
	if got.CallID != started.CallID {
		t.Fatalf("started/finished call ids differ: %q vs %q", started.CallID, got.CallID)
	}
	if got.Attempt != 1 || got.Status != "ok" {
		t.Fatalf("unexpected attempt/status: %d/%s", got.Attempt, got.Status)
	}
	if got.PromptTokens != 10 || got.CompletionTokens != 5 {
		t.Fatalf("unexpected usage: %d/%d", got.PromptTokens, got.CompletionTokens)
	}
	if got.ContentChars != len([]rune("done")) {
		t.Fatalf("expected content chars 4, got %d", got.ContentChars)
	}
	if got.ErrorCode != "" {
		t.Fatalf("a successful call must not carry an error code, got %q", got.ErrorCode)
	}
}

func TestEngineInjectsRunBudgetFactIntoRequest(t *testing.T) {
	server, requests := scriptedLLMServer(t, []string{responsesAPITextBody(t, "done")})
	installTestLLMConfig(t, server)
	config.Cfg.RunBudgetSeconds = 600

	engine := &Engine{
		llm:      NewLLMClient(),
		registry: tools.NewRegistry(),
		policy:   "system",
	}
	engine.Run(context.Background(), "分析数据", nil, func(RuntimeEvent) {})

	sent := requests()
	if len(sent) == 0 {
		t.Fatal("expected at least one model request")
	}
	if !strings.Contains(string(sent[0]), "name=run_budget") {
		t.Fatalf("request does not carry the run budget fact: %s", string(sent[0]))
	}
	if !strings.Contains(string(sent[0]), "remaining_seconds") {
		t.Fatalf("request does not carry remaining_seconds: %s", string(sent[0]))
	}
}

// timeoutAvailabilityTool reports a timeout rather than a definite negative.
type timeoutAvailabilityTool struct{}

func (timeoutAvailabilityTool) CheckAvailability(context.Context) error {
	return timeoutTestError{}
}

// downAvailabilityTool reports a definite negative.
type downAvailabilityTool struct{}

func (downAvailabilityTool) CheckAvailability(context.Context) error {
	return errors.New("executor is down")
}

func TestProbeToolAvailabilityKeepsToolOnTimeout(t *testing.T) {
	if err := probeToolAvailability(context.Background(), timeoutAvailabilityTool{}); err != nil {
		t.Fatalf("a timed-out probe is inconclusive and must keep the tool, got %v", err)
	}
}

func TestProbeToolAvailabilityReportsDefiniteFailure(t *testing.T) {
	if err := probeToolAvailability(context.Background(), downAvailabilityTool{}); err == nil {
		t.Fatal("a definite negative must deny the tool call")
	}
}
