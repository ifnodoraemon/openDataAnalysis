package agent

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

type raceTestContextTool struct {
	name    string
	ctx     context.Context
	started chan struct{}
	release chan struct{}
}

func (t *raceTestContextTool) Name() string        { return t.name }
func (t *raceTestContextTool) Description() string { return "context-injected test tool" }
func (t *raceTestContextTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *raceTestContextTool) Capability() tools.ToolCapability {
	return tools.ToolCapability{Mode: "observe", RuntimeEnabled: true, Delegable: true}
}
func (t *raceTestContextTool) SetExecutionContext(ctx context.Context) {
	t.ctx = ctx
}
func (t *raceTestContextTool) CloneForRun() tools.Tool {
	clone := *t
	clone.ctx = nil
	return &clone
}
func (t *raceTestContextTool) Execute(json.RawMessage) (string, error) {
	if t.started != nil {
		select {
		case t.started <- struct{}{}:
		default:
		}
	}
	if t.release != nil {
		<-t.release
	}
	if err := t.ctx.Err(); err != nil {
		return "", err
	}
	return `{"ok":true,"tool":"` + t.name + `"}`, nil
}

// Reproduces the P1 data race between a background JobManager job and a
// concurrent foreground Engine.Run sharing the same session *tools.Registry.
func TestConcurrentJobManagerAndForegroundRunDoNotRace(t *testing.T) {
	previous := config.Cfg
	config.Cfg = &config.Config{TempDir: t.TempDir()}
	t.Cleanup(func() { config.Cfg = previous })

	server, _ := scriptedLLMServer(t, []string{
		responsesAPIToolCallBody(t, "data_query_sql"),
		responsesAPITextBody(t, "完成"),
	})
	installTestLLMConfig(t, server)

	started := make(chan struct{}, 4)
	release := make(chan struct{})
	sharedTool := &raceTestContextTool{
		name:    "data_query_sql",
		started: started,
		release: release,
	}
	registry := tools.NewRegistry()
	registry.Register(sharedTool)

	jobs := NewJobManager()
	jobs.SetRegistry(registry)
	job, err := jobs.Submit(context.Background(), "data_query_sql", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	<-started

	engine := NewEngine(registry)
	engine.llm = NewLLMClient()
	engine.SetJobManager(jobs)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		engine.Run(context.Background(), "run query", nil, func(RuntimeEvent) {})
	}()

	// Wait for the foreground call to also enter Execute, then release both.
	<-started
	close(release)
	wg.Wait()
	waitForJobStatus(t, jobs, job.ID, JobStatusSucceeded)
}

func TestCommitWithConfirmationReceiptDoesNotHoldEngineLockDuringCallback(t *testing.T) {
	t.Parallel()

	engine, _ := newReceiptEngine(t)
	engine.putReceipt(validReceipt(nil))

	inCallback := make(chan struct{})
	releaseCallback := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(1)
	var firstErr error
	go func() {
		defer wg.Done()
		firstErr = engine.CommitWithConfirmationReceipt("ucr_test", "gated_action", "res_1", `{"a":1}`, func(actor string) error {
			close(inCallback)
			<-releaseCallback
			return nil
		})
	}()

	<-inCallback
	// Reading engine history acquires e.mu; if CommitWithConfirmationReceipt
	// held e.mu across the callback, this would deadlock.
	done := make(chan struct{})
	go func() {
		_ = engine.History()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		close(releaseCallback)
		t.Fatal("engine lock remained held while commit callback was running")
	}

	// Concurrent commit for the same in-flight receipt must be rejected.
	if err := engine.CommitWithConfirmationReceipt("ucr_test", "gated_action", "res_1", `{"a":1}`, func(string) error { return nil }); err == nil {
		close(releaseCallback)
		t.Fatal("expected concurrent commit on in-flight receipt to fail")
	}

	close(releaseCallback)
	wg.Wait()
	if firstErr != nil {
		t.Fatalf("first commit failed: %v", firstErr)
	}
}

type parallelDrainTestTool struct {
	name     string
	safe     bool
	started  chan struct{}
	finished chan struct{}
}

func (t *parallelDrainTestTool) Name() string        { return t.name }
func (t *parallelDrainTestTool) Description() string { return "drain test tool" }
func (t *parallelDrainTestTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *parallelDrainTestTool) IsConcurrencySafe(json.RawMessage) bool { return t.safe }
func (t *parallelDrainTestTool) Execute(json.RawMessage) (string, error) {
	if t.started != nil {
		close(t.started)
	}
	if t.finished != nil {
		time.Sleep(30 * time.Millisecond)
		close(t.finished)
	}
	return `{"ok":true}`, nil
}

func TestExecutePlannedBatchDrainsPrefetchedGoroutinesOnEarlyReturn(t *testing.T) {
	t.Parallel()

	first := &parallelDrainTestTool{name: "first_safe", safe: true}
	second := &parallelDrainTestTool{
		name:     "second_safe",
		safe:     true,
		started:  make(chan struct{}),
		finished: make(chan struct{}),
	}
	registry := tools.NewRegistry()
	registry.Register(first)
	registry.Register(second)

	engine := NewEngine(registry)
	ctx, cancel := context.WithCancel(context.Background())

	plan := []plannedToolCall{
		{
			call:      LLMToolCall{ID: "c1", Type: LLMToolTypeFunction, Function: LLMFunctionCall{Name: "first_safe", Arguments: `{}`}},
			tool:      first,
			admission: tools.Admission{Kind: tools.AdmissionAllow},
			safe:      true,
		},
		{
			call:      LLMToolCall{ID: "c2", Type: LLMToolTypeFunction, Function: LLMFunctionCall{Name: "second_safe", Arguments: `{}`}},
			tool:      second,
			admission: tools.Admission{Kind: tools.AdmissionAllow},
			safe:      true,
		},
	}

	// Cancel right after second_safe starts so first_safe returns early via ctx.Err().
	go func() {
		<-second.started
		cancel()
	}()

	done := engine.executePlannedBatch(ctx, registry, plan, nil, func(RuntimeEvent) {})
	if !done {
		t.Fatal("expected cancelled batch to return done=true")
	}
	select {
	case <-second.finished:
	default:
		t.Fatal("expected executePlannedBatch to wait for prefetched second_safe goroutine before returning")
	}
}
