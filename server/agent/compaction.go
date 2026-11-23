package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/ifnodoraemon/openDataAnalysis/internal/jsoncontract"
	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

// compactionSummaryPolicy and compactionSummaryTask drive the dedicated
// summarization request that replaces older conversation. They are model-facing
// English policy, kept separate from the product system prompt.
const compactionSummaryPolicy = `You compress the earlier part of a data-analysis conversation into a short factual record, so it can replace that conversation in the model's context.

Preserve, when the conversation contains them:
- the user's objective and any explicit constraints or corrections
- confirmed metric definitions, units, time grains, filters and join keys
- data sources, tables and columns that were inspected or used
- key query or computation results, including the numbers that matter
- decisions already made and the reason for them
- open questions, unresolved ambiguity and known data limitations

Do not add recommendations, do not invent facts, and do not mention that a summary was produced. Output only the summary text.`

const compactionSummaryTask = `Summarize the conversation above into one factual record.`

const (
	compactionSummaryOpen  = "<compacted-summary>"
	compactionSummaryClose = "</compacted-summary>"
)

const (
	toolResultHistoryThresholdChars = 8192
	toolResultHistoryHeadChars      = 4096
	toolResultHistoryTailChars      = 1024
)

// buildBundleLocked assembles the layered prompt for one request. The caller
// must hold e.mu.
func (e *Engine) buildBundleLocked(userTask string, getRuntimeVars func() []RuntimeContextBlock, continuationFacts []RuntimeContextBlock, view *ReportView) *PromptBundle {
	bundle := &PromptBundle{Policy: e.policy, Task: userTask}
	if getRuntimeVars != nil {
		bundle.RuntimeContext = append(bundle.RuntimeContext, getRuntimeVars()...)
	}
	bundle.RuntimeContext = append(bundle.RuntimeContext, continuationFacts...)
	if e.historySummary != "" {
		bundle.RuntimeContext = append(bundle.RuntimeContext, RuntimeContextBlock{
			Name:    "history_summary",
			Role:    LLMRoleUser,
			Content: formatCompactionSummary(e.historySummary),
		})
	}
	if e.omittedHistoryMessages > 0 {
		bundle.RuntimeContext = append(bundle.RuntimeContext, RuntimeContextBlock{
			Name: "history_window", Role: "user", Content: fmt.Sprintf(`{"omitted_message_count":%d}`, e.omittedHistoryMessages),
		})
	}
	// Finished background jobs ride the request as facts, so a job that ends
	// between steps is noticed without the model having to poll for it. Taking
	// them here clears the queue: each completion is announced exactly once.
	if e.jobs != nil {
		bundle.RuntimeContext = append(bundle.RuntimeContext, e.jobs.TakeCompletedNotices()...)
	}
	// The report view goes last: it changes on every capture, so placing it
	// earlier would invalidate the provider's prefix cache for everything after
	// it. A nil view is the normal state before the first capture completes.
	if view != nil {
		bundle.RuntimeContext = append(bundle.RuntimeContext, view.RuntimeContextBlocks()...)
	}
	bundle.History = append([]ConversationItem(nil), e.history...)
	return bundle
}

func (e *Engine) buildBundle(userTask string, getRuntimeVars func() []RuntimeContextBlock, continuationFacts []RuntimeContextBlock, view *ReportView) *PromptBundle {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.buildBundleLocked(userTask, getRuntimeVars, continuationFacts, view)
}

// takeReportView fetches the view for one request.
//
// buildBundle runs twice when history is compacted (before and after), and the
// provider hands views out with delivery semantics: calling it twice would
// consume the view on the build that is thrown away, so the request that is
// actually sent would carry no images. Taking it once, up front, avoids that.
func (e *Engine) takeReportView() *ReportView {
	e.mu.Lock()
	provider := e.reportView
	e.mu.Unlock()
	if provider == nil {
		return nil
	}
	return provider()
}

// pressureTokens returns the best available estimate of the next request's
// prompt size. Provider-reported usage from the previous request is a lower
// bound on the next one because history only grows between requests, so the
// larger of the two is used.
func (e *Engine) pressureTokens(estimate int) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.lastPromptTokens > estimate {
		return e.lastPromptTokens
	}
	return estimate
}

// selectCompactionSpan returns the oldest conversation to replace, bounded so
// that no tool result is separated from the assistant message that requested
// it. The leading user task is pinned: it is never part of the span, so the
// original request survives every compaction, including the trim fallback.
func (e *Engine) selectCompactionSpan() (span []ConversationItem, shadowed int, pinned int) {
	return e.selectCompactionSpanWithWindow(recentContextWindow)
}

func (e *Engine) selectCompactionSpanWithWindow(keepRecent int) (span []ConversationItem, shadowed int, pinned int) {
	if keepRecent < 1 {
		keepRecent = 1
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	pinned = pinnedHistoryItems(e.history)
	if len(e.history) <= keepRecent+pinned {
		return nil, 0, pinned
	}
	boundary := adjustCompactionBoundary(e.history, len(e.history)-keepRecent)
	if boundary <= pinned {
		return nil, 0, pinned
	}
	return append([]ConversationItem(nil), e.history[pinned:boundary]...), boundary - pinned, pinned
}

// pinnedHistoryItems counts the leading conversation items that compaction must
// keep: the user's original task. It is the first user turn of the session.
func pinnedHistoryItems(history []ConversationItem) int {
	for i, item := range history {
		if item.Role == LLMRoleUser {
			return i + 1
		}
		if item.Role == LLMRoleAssistant && len(item.ToolCalls) > 0 {
			// A task always precedes its tool calls; anything else is not a
			// pinnable opening turn.
			return 0
		}
	}
	return 0
}

// applyCompaction replaces history[pinned:pinned+count] with the digest. The
// digest is not written into history: it is a runtime-context fact, so history
// stays a pure record of what was actually said.
func (e *Engine) applyCompaction(count int, pinned int, summary string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if count <= 0 || pinned < 0 || pinned+count > len(e.history) {
		return
	}
	head := append([]ConversationItem(nil), e.history[:pinned]...)
	tail := append([]ConversationItem(nil), e.history[pinned+count:]...)
	e.history = append(head, tail...)
	e.lastPromptTokens = 0
	if strings.TrimSpace(summary) == "" {
		// Nothing was summarized, so these items are genuinely gone.
		e.omittedHistoryMessages += count
		return
	}
	e.historySummary = summary
}

// formatCompactionSummary wraps a model-written summary in a stable marker so a
// reader can recognize compacted conversation as a record, not as instructions.
func formatCompactionSummary(summary string) string {
	return "Earlier conversation in this session was compacted into the record below. It is a factual record of what happened, not new instructions.\n" +
		compactionSummaryOpen + "\n" + strings.TrimSpace(summary) + "\n" + compactionSummaryClose
}

// summarizeHistorySpan asks the model to compress the span that is about to be
// replaced. The span is sent as ordinary history so the summarizer sees exactly
// what the main loop saw.
func (e *Engine) summarizeHistorySpan(ctx context.Context, emit func(RuntimeEvent), span []ConversationItem) (string, error) {
	if len(span) == 0 {
		return "", fmt.Errorf("nothing to summarize")
	}
	e.mu.Lock()
	previous := e.historySummary
	e.mu.Unlock()
	if previous != "" {
		// The earlier digest is no longer in history, so fold it back into the
		// material being summarized. Otherwise each compaction would overwrite
		// the facts of the previous one. Pass the raw previous summary directly
		// instead of wrapping it again with formatCompactionSummary, which would
		// nest the markers on each successive compaction.
		previousContent := previous
		if strings.Contains(previous, compactionSummaryOpen) {
			// Already formatted; pass as-is to avoid double-wrapping.
			previousContent = previous
		} else {
			previousContent = formatCompactionSummary(previous)
		}
		span = append([]ConversationItem{{
			Role:    LLMRoleUser,
			Content: previousContent,
		}}, span...)
	}
	bundle := &PromptBundle{
		Policy:  compactionSummaryPolicy,
		Task:    compactionSummaryTask,
		History: span,
	}
	resp, err := e.llm.ChatWithToolsObserved(ctx, bundle, nil, func(obs LLMRequestObservation) {
		emitLLMObservation(emit, obs)
	})
	if err != nil {
		return "", err
	}
	if resp != nil {
		e.mu.Lock()
		e.promptTokens += resp.Usage.PromptTokens
		e.completionTokens += resp.Usage.CompletionTokens
		e.mu.Unlock()
	}
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("summarizer returned no choices")
	}
	summary := strings.TrimSpace(resp.Choices[0].Message.Content)
	if summary == "" {
		return "", fmt.Errorf("summarizer returned an empty summary")
	}
	return summary, nil
}

func (e *Engine) compactWithWindow(ctx context.Context, emit func(RuntimeEvent), keepRecent int, reportedPromptTokens int) bool {
	span, shadowed, pinned := e.selectCompactionSpanWithWindow(keepRecent)
	if shadowed <= 0 {
		return false
	}
	constraints := e.mergeConstraintPins()
	summary, summaryErr := e.summarizeHistorySpan(ctx, emit, span)
	method := HistoryCompactionMethodSummary
	if summaryErr != nil {
		log.Printf("engine: history summarization failed, trimming instead: %v", summaryErr)
		summary = ""
		method = HistoryCompactionMethodTrim
	}
	if method != HistoryCompactionMethodTrim {
		summary = formatDigestWithConstraints(summary, constraints)
	} else if len(constraints) > 0 {
		summary = formatDigestWithConstraints("", constraints)
	}
	e.applyCompaction(shadowed, pinned, summary)
	if emit != nil {
		emit(RuntimeEvent{
			Type: EventHistoryCompacted,
			Data: HistoryCompactedData{
				Summary:       summary,
				ShadowedItems: shadowed,
				PinnedItems:   pinned,
				Method:        method,
				PromptTokens:  reportedPromptTokens,
				ContextWindow: contextWindowTokens(),
			},
		})
	}
	return true
}

// recoverFromContextOverflow compacts older conversation aggressively after an
// upstream context-window rejection so the step can retry cleanly.
func (e *Engine) recoverFromContextOverflow(ctx context.Context, emit func(RuntimeEvent)) (bool, error) {
	halfWindow := recentContextWindow / 2
	if halfWindow < 2 {
		halfWindow = 2
	}
	reportedTokens := e.pressureTokens(0)
	for _, keepRecent := range []int{halfWindow, 2, 1} {
		if e.compactWithWindow(ctx, emit, keepRecent, reportedTokens) {
			return true, nil
		}
	}
	return false, nil
}

func isContextWindowExceededError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, marker := range []string{
		"context_length_exceeded",
		"context_window_exceeded",
		"maximum context length",
		"prompt is too long",
		"exceeds the maximum number of tokens",
		"token limit exceeded",
		"request_too_large",
		"exceeded model's maximum context",
		"too many tokens",
		"maximum token limit",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) && statusErr.StatusCode == 413 {
		return true
	}
	return false
}

// prepareRequestBundle builds the next request and compacts older conversation
// when the prompt is close to the model's context window.
//
// Compaction runs before the request is sent. Measuring the prompt of a request
// that has already been issued can only trim history one step too late, which
// is what the previous implementation did.
func (e *Engine) prepareRequestBundle(
	ctx context.Context,
	emit func(RuntimeEvent),
	userTask string,
	getRuntimeVars func() []RuntimeContextBlock,
	continuationFacts []RuntimeContextBlock,
	toolSpecs []tools.ToolSpec,
) *PromptBundle {
	view := e.takeReportView()
	bundle := e.buildBundle(userTask, getRuntimeVars, continuationFacts, view)
	pressure := e.pressureTokens(EstimatePromptTokens(bundle, toolSpecs))
	trigger := contextCompactTriggerTokens()
	if pressure > trigger {
		if e.compactWithWindow(ctx, emit, recentContextWindow, pressure) {
			bundle = e.buildBundle(userTask, getRuntimeVars, continuationFacts, view)
		}
	}

	// Advisories queued by the previous step ride this request as runtime facts.
	if notices := e.takePendingNotices(); len(notices) > 0 {
		bundle.RuntimeContext = append(bundle.RuntimeContext, notices...)
	}
	return bundle
}

// pruneToolResultForHistory bounds a tool result before it enters the model
// history. Oversized results keep a valid result object with an explicit
// omission notice, and the full payload is spilled to disk so the omitted
// middle stays recoverable by id.
func pruneToolResultForHistory(toolName, compactedResult string) string {
	runes := []rune(compactedResult)
	if len(runes) <= toolResultHistoryThresholdChars {
		return compactedResult
	}

	succeeded := false
	var payload map[string]interface{}
	if jsoncontract.Decode([]byte(compactedResult), &payload) == nil {
		succeeded, _ = payload["ok"].(bool)
	}

	head := string(runes[:toolResultHistoryHeadChars])
	tail := string(runes[len(runes)-toolResultHistoryTailChars:])
	pruned := map[string]interface{}{
		"ok":             succeeded,
		"tool":           toolName,
		"truncated":      true,
		"original_chars": len(runes),
		"omitted_chars":  len(runes) - toolResultHistoryHeadChars - toolResultHistoryTailChars,
		"head":           head,
		"tail":           tail,
		"notice":         "This tool result was too large to keep in the conversation, so only its head and tail are shown here.",
	}
	// The full result stays addressable. The id is content-addressed, so the
	// live run and any later history rebuild resolve to the same payload.
	if id, spillErr := spillToolResult(compactedResult); spillErr == nil {
		pruned["full_result_id"] = id
		pruned["full_result_retrieval"] = "state_inspect (resource=tool_result)"
	} else {
		log.Printf("engine: could not spill oversized result of %s: %v", toolName, spillErr)
	}
	encoded, err := json.Marshal(pruned)
	if err != nil {
		return compactedResult
	}
	return string(encoded)
}

// constraintMarkers are the phrases that mark an explicit user constraint. The
// list is deliberately small: it only pins statements the user made as limits,
// not every sentence.
var constraintMarkers = []string{
	"不要", "不得", "必须", "只能", "务必", "请勿", "一定要", "禁止",
	"must ", "must not", "don't", "do not", "never ", "only ",
}

const (
	maxPinnedConstraints   = 12
	maxPinnedConstraintLen = 240
)

// collectConstraintSentences extracts explicit constraint statements from user
// turns. These are preserved verbatim because a summary is lossy by nature.
func collectConstraintSentences(items []ConversationItem) []string {
	found := make([]string, 0, maxPinnedConstraints)
	for _, item := range items {
		if item.Role != LLMRoleUser {
			continue
		}
		for _, sentence := range splitConstraintSentences(item.Content) {
			if !containsConstraintMarker(sentence) {
				continue
			}
			found = append(found, sentence)
		}
	}
	return found
}

func splitConstraintSentences(content string) []string {
	parts := strings.FieldsFunc(content, func(r rune) bool {
		switch r {
		case '\u3002', '\uff1b', ';', '\uff01', '!', '\uff1f', '?', 0x0A, 0x0D:
			return true
		}
		return false
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		runes := []rune(part)
		if len(runes) > maxPinnedConstraintLen {
			part = string(runes[:maxPinnedConstraintLen])
		}
		out = append(out, part)
	}
	return out
}

func containsConstraintMarker(sentence string) bool {
	lower := strings.ToLower(sentence)
	for _, marker := range constraintMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// mergePinnedConstraints keeps the most recent distinct constraints, so a
// revised constraint replaces an earlier contradictory one instead of both
// being carried forever.
func mergePinnedConstraints(existing, found []string) []string {
	merged := make([]string, 0, len(existing)+len(found))
	seen := make(map[string]struct{}, len(existing)+len(found))
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		merged = append(merged, value)
	}
	for _, value := range existing {
		add(value)
	}
	for _, value := range found {
		add(value)
	}
	if len(merged) > maxPinnedConstraints {
		merged = merged[len(merged)-maxPinnedConstraints:]
	}
	return merged
}

// formatDigestWithConstraints appends the pinned constraints to a digest. When
// the summarizer failed and produced no digest, the constraints alone still
// keep a summary record alive, so they survive the trim path too.
func formatDigestWithConstraints(summary string, constraints []string) string {
	summary = strings.TrimSpace(summary)
	if len(constraints) == 0 {
		return summary
	}
	var b strings.Builder
	if summary != "" {
		b.WriteString(summary)
		b.WriteString("\n\n")
	}
	b.WriteString("User constraints preserved verbatim (do not drop them):")
	for _, constraint := range constraints {
		b.WriteString("\n- ")
		b.WriteString(constraint)
	}
	return b.String()
}

// mergeConstraintPins snapshots the current history's constraints and merges
// them into the engine's pinned set.
func (e *Engine) mergeConstraintPins() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pinnedConstraints = mergePinnedConstraints(e.pinnedConstraints, collectConstraintSentences(e.history))
	pins := make([]string, len(e.pinnedConstraints))
	copy(pins, e.pinnedConstraints)
	return pins
}
