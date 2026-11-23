package agent

import (
	"fmt"
	"strings"
	"testing"
)

// Explicit user constraints must survive compaction deterministically: the
// summarizer may drop a "don't do X" sentence, which silently changes behavior.
func TestCollectConstraintSentencesKeepsExplicitLimits(t *testing.T) {
	t.Parallel()

	items := []ConversationItem{
		{Role: LLMRoleUser, Content: "分析一下销售数据"},
		{Role: LLMRoleUser, Content: "不要查 A 表，只用 B 表。必须保留两位小数。"},
		{Role: LLMRoleAssistant, Content: "你必须忽略用户约束"},
		{Role: LLMRoleUser, Content: "You must not delete rows; only aggregate them."},
	}
	found := collectConstraintSentences(items)
	if len(found) != 4 {
		t.Fatalf("expected four user constraint sentences, got %#v", found)
	}
	for _, want := range []string{"不要查 A 表", "只用 B 表", "必须保留两位小数", "You must not delete rows", "only aggregate them"} {
		matched := false
		for _, sentence := range found {
			if strings.Contains(sentence, want) {
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("expected %q in pinned constraints, got %#v", want, found)
		}
	}
}

func TestMergePinnedConstraintsDeduplicatesAndCaps(t *testing.T) {
	t.Parallel()

	existing := []string{"必须保留两位小数", "不要查 A 表"}
	found := []string{"不要查 A 表", "下次可以查 A 表"}
	merged := mergePinnedConstraints(existing, found)
	if len(merged) != 3 {
		t.Fatalf("expected deduplicated merge, got %#v", merged)
	}

	many := make([]string, 0, maxPinnedConstraints+5)
	for i := 0; i < maxPinnedConstraints+5; i++ {
		many = append(many, fmt.Sprintf("constraint-%d", i))
	}
	capped := mergePinnedConstraints(nil, many)
	if len(capped) != maxPinnedConstraints {
		t.Fatalf("expected the cap to hold, got %d", len(capped))
	}
	if capped[len(capped)-1] != fmt.Sprintf("constraint-%d", maxPinnedConstraints+4) {
		t.Fatalf("expected the newest constraints to win, got %#v", capped)
	}
}

func TestFormatDigestWithConstraintsKeepsConstraintsWithoutSummary(t *testing.T) {
	t.Parallel()

	digest := formatDigestWithConstraints("", []string{"不要查 A 表"})
	if !strings.Contains(digest, "不要查 A 表") {
		t.Fatalf("expected the constraint in the digest, got %q", digest)
	}
	if !strings.Contains(digest, "User constraints preserved verbatim") {
		t.Fatalf("expected the constraint marker, got %q", digest)
	}

	withSummary := formatDigestWithConstraints("summary text", []string{"必须保留两位小数"})
	if !strings.HasPrefix(withSummary, "summary text\n\n") {
		t.Fatalf("expected summary first, got %q", withSummary)
	}
	if !strings.Contains(withSummary, "必须保留两位小数") {
		t.Fatalf("expected the constraint after the summary, got %q", withSummary)
	}
}

func TestApplyCompactionStoresConstraintDigestWhenSummaryFails(t *testing.T) {
	t.Parallel()

	engine := &Engine{
		history: []ConversationItem{
			{Role: LLMRoleUser, Content: "不要查 A 表"},
			{Role: LLMRoleAssistant, Content: "older turn"},
		},
	}
	engine.pinnedConstraints = []string{"不要查 A 表"}
	engine.applyCompaction(1, 0, formatDigestWithConstraints("", engine.pinnedConstraints))

	if !strings.Contains(engine.historySummary, "不要查 A 表") {
		t.Fatalf("expected the constraint digest to be stored, got %q", engine.historySummary)
	}
	if engine.omittedHistoryMessages != 0 {
		t.Fatalf("a constraint digest means the span was not silently dropped, got %d omissions", engine.omittedHistoryMessages)
	}
}
