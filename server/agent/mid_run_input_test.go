package agent

import (
	"fmt"
	"testing"
)

// Mid-run supplements are delivered at the next iteration boundary, not as a
// new task. The queue is bounded so a flood cannot grow memory without limit.
func TestQueueUserMessageIsBoundedAndDrains(t *testing.T) {
	t.Parallel()

	engine := &Engine{}
	if err := engine.QueueUserMessage("   "); err == nil {
		t.Fatal("empty supplement must be rejected")
	}
	for i := 0; i < maxQueuedUserInputs; i++ {
		if err := engine.QueueUserMessage(fmt.Sprintf("supplement-%d", i)); err != nil {
			t.Fatalf("queue supplement %d: %v", i, err)
		}
	}
	if err := engine.QueueUserMessage("overflow"); err == nil {
		t.Fatal("expected the queue cap to reject further supplements")
	}

	queued := engine.takeQueuedUserInputs()
	if len(queued) != maxQueuedUserInputs {
		t.Fatalf("expected all queued supplements, got %#v", queued)
	}
	if queued[0] != "supplement-0" || queued[len(queued)-1] != fmt.Sprintf("supplement-%d", maxQueuedUserInputs-1) {
		t.Fatalf("unexpected order: %#v", queued)
	}
	if again := engine.takeQueuedUserInputs(); again != nil {
		t.Fatalf("a drained queue must stay empty, got %#v", again)
	}
}

func TestClearQueuedUserInputsDropsLeftovers(t *testing.T) {
	t.Parallel()

	engine := &Engine{}
	if err := engine.QueueUserMessage("late supplement"); err != nil {
		t.Fatalf("queue: %v", err)
	}
	engine.clearQueuedUserInputs()
	if queued := engine.takeQueuedUserInputs(); queued != nil {
		t.Fatalf("supplements must not leak into the next task, got %#v", queued)
	}
}
