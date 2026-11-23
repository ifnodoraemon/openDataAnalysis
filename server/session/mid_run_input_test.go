package session

import (
	"context"
	"testing"
)

func TestQueueUserMessageRequiresRunningRun(t *testing.T) {
	sess, err := New("s_mid", "w_1", "u_1", t.TempDir(), nil, nil)
	if err != nil {
		t.Fatalf("new session: %v", err)
	}

	if _, err := sess.QueueUserMessageToActiveRun("补充"); err == nil {
		t.Fatal("a supplement without a running task must be rejected")
	}

	ctx := context.Background()
	runID, _, err := sess.StartRun(ctx)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if got, ok := sess.RunningRunID(); !ok || got != runID {
		t.Fatalf("expected running run %s, got %q ok=%t", runID, got, ok)
	}
	if queuedRunID, err := sess.QueueUserMessageToActiveRun("只用毛利口径"); err != nil || queuedRunID != runID {
		t.Fatalf("expected the supplement to target %s, got %q err=%v", runID, queuedRunID, err)
	}

	// Once the run is no longer running it must not accept supplements.
	sess.FinishRun(runID, "completed")
	if _, err := sess.QueueUserMessageToActiveRun("迟到的补充"); err == nil {
		t.Fatal("a finished run must not accept supplements")
	}
}
