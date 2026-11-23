package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/data"
	"github.com/ifnodoraemon/openDataAnalysis/service"
)

func TestConfirmSourceProfileToolReturnsFactsWithoutNextActionHint(t *testing.T) {
	t.Parallel()

	tool := &ConfirmSourceProfileTool{
		Confirmer: func(ctx context.Context, profileID, scope, overridesJSON, receiptID string) ([]string, error) {
			if profileID != "profile_1" || scope != "session" || receiptID != "ucr_1" {
				t.Fatalf("unexpected confirmation args: profileID=%q scope=%q receiptID=%q", profileID, scope, receiptID)
			}
			if !strings.Contains(overridesJSON, "annotation") {
				t.Fatalf("expected overrides_json to be passed through, got %q", overridesJSON)
			}
			return nil, nil
		},
	}
	tool.SetExecutionContext(context.Background())

	result, err := tool.Execute(json.RawMessage(`{
		"profile_id":"profile_1",
		"scope":"session",
		"overrides_json":"{\"annotation\":\"user supplied\"}",
		"confirmation_receipt_id":"ucr_1"
	}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var payload struct {
		OK        bool   `json:"ok"`
		Tool      string `json:"tool"`
		ProfileID string `json:"profile_id"`
		Scope     string `json:"scope"`
		ReceiptID string `json:"confirmation_receipt_id"`
		UISummary string `json:"ui_summary"`
	}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected json payload: %v", err)
	}
	if !payload.OK || payload.Tool != "profile_patch_commit" || payload.ProfileID != "profile_1" || payload.Scope != "session" || payload.ReceiptID != "ucr_1" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
	lowerSummary := strings.ToLower(payload.UISummary)
	if strings.Contains(lowerSummary, "run ") || strings.Contains(lowerSummary, "call ") || strings.Contains(payload.UISummary, "state_sources_inspect") {
		t.Fatalf("ui_summary must not contain next-action hints, got %q", payload.UISummary)
	}
}

func TestInspectSourcesToolGovernanceSectionReturnsFactsOnly(t *testing.T) {
	t.Parallel()

	tool := &InspectSourcesTool{
		Governance: func(ctx context.Context) (service.GovernanceInspection, error) {
			return service.GovernanceInspection{
				SourceCount:        1,
				SemanticAssetCount: 0,
				ProfileWarnings: []service.GovernanceProfileWarning{
					{SourceID: "source_1", ProfileID: "profile_1", Warning: "model interpretation is uncertain"},
				},
			}, nil
		},
	}
	tool.SetExecutionContext(context.Background())
	result, err := tool.Execute(json.RawMessage(`{"section":"governance"}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var payload struct {
		OK              bool                               `json:"ok"`
		Tool            string                             `json:"tool"`
		ProfileWarnings []service.GovernanceProfileWarning `json:"profile_warnings"`
		Issues          interface{}                        `json:"issues"`
		SeverityCounts  interface{}                        `json:"severity_counts"`
		UISummary       string                             `json:"ui_summary"`
	}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected json payload: %v", err)
	}
	if !payload.OK || payload.Tool != "state_sources_inspect" || len(payload.ProfileWarnings) != 1 {
		t.Fatalf("unexpected payload: %#v", payload)
	}
	if payload.Issues != nil || payload.SeverityCounts != nil {
		t.Fatalf("runtime must not classify or rank governance facts: %#v", payload)
	}
	lowerSummary := strings.ToLower(payload.UISummary)
	if strings.Contains(lowerSummary, "next") || strings.Contains(lowerSummary, "call ") || strings.Contains(lowerSummary, "should") {
		t.Fatalf("ui_summary must not contain next-action hints, got %q", payload.UISummary)
	}
}

func TestInspectSourcesToolSourcesSectionReturnsSessionFacts(t *testing.T) {
	t.Parallel()

	tool := &InspectSourcesTool{
		Sources: func(ctx context.Context) ([]service.SessionSourceSummary, error) {
			return []service.SessionSourceSummary{
				{SourceID: "ds_1", DisplayName: "sales.csv"},
				{
					SourceID:        "ds_3",
					DisplayName:     "big.csv",
					RowsSkipped:     12,
					ImportRowLimit:  1000,
					ImportTruncated: true,
					ImportUnbounded: false,
				},
			}, nil
		},
		Pending: func(ctx context.Context) ([]service.PendingFileSource, error) {
			return []service.PendingFileSource{{SourceID: "ds_2", DisplayName: "multi.xlsx"}}, nil
		},
	}
	tool.SetExecutionContext(context.Background())
	result, err := tool.Execute(json.RawMessage(`{"section":"sources"}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var payload struct {
		OK             bool                `json:"ok"`
		Tool           string              `json:"tool"`
		SourceCount    int                 `json:"source_count"`
		PendingUploads []map[string]string `json:"pending_file_uploads"`
	}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("expected json payload: %v", err)
	}
	if !payload.OK || payload.Tool != "state_sources_inspect" || payload.SourceCount != 2 {
		t.Fatalf("unexpected payload: %#v", payload)
	}
	if len(payload.PendingUploads) != 1 || payload.PendingUploads[0]["source_id"] != "ds_2" {
		t.Fatalf("expected pending upload facts, got %#v", payload.PendingUploads)
	}
}

// Completeness must be a fact: an import that skipped or truncated rows, or a
// pending upload, means the visible data is not all the data.
func TestInspectSourcesToolReportsInputCompleteness(t *testing.T) {
	t.Parallel()

	tool := &InspectSourcesTool{
		Sources: func(ctx context.Context) ([]service.SessionSourceSummary, error) {
			return []service.SessionSourceSummary{{
				SourceID:        "ds_big",
				RowsSkipped:     7,
				ImportRowLimit:  500,
				ImportTruncated: true,
			}}, nil
		},
		Pending: func(ctx context.Context) ([]service.PendingFileSource, error) { return nil, nil },
	}
	tool.SetExecutionContext(context.Background())
	result, err := tool.Execute(json.RawMessage(`{"section":"sources"}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var payload struct {
		Completeness struct {
			Complete           bool                     `json:"complete"`
			PendingUploadCount int                      `json:"pending_upload_count"`
			TruncatedSources   []map[string]interface{} `json:"truncated_sources"`
		} `json:"input_completeness"`
	}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Completeness.Complete {
		t.Fatal("a truncated import must not be reported as complete input")
	}
	if len(payload.Completeness.TruncatedSources) != 1 {
		t.Fatalf("expected the truncated source, got %#v", payload.Completeness.TruncatedSources)
	}
	if payload.Completeness.TruncatedSources[0]["rows_skipped"] != float64(7) {
		t.Fatalf("expected skipped-row facts, got %#v", payload.Completeness.TruncatedSources[0])
	}

	clean := &InspectSourcesTool{
		Sources: func(ctx context.Context) ([]service.SessionSourceSummary, error) {
			return []service.SessionSourceSummary{{SourceID: "ds_ok"}}, nil
		},
	}
	clean.SetExecutionContext(context.Background())
	result, err = clean.Execute(json.RawMessage(`{"section":"sources"}`))
	if err != nil {
		t.Fatalf("execute clean: %v", err)
	}
	var cleanPayload struct {
		Completeness struct {
			Complete bool `json:"complete"`
		} `json:"input_completeness"`
	}
	if err := json.Unmarshal([]byte(result), &cleanPayload); err != nil {
		t.Fatalf("decode clean: %v", err)
	}
	if !cleanPayload.Completeness.Complete {
		t.Fatal("an untruncated session must be reported as complete input")
	}
}

func TestInspectSourcesToolProfileSectionRequiresProfileID(t *testing.T) {
	t.Parallel()

	tool := &InspectSourcesTool{}
	tool.SetExecutionContext(context.Background())

	missingSection, err := tool.Execute(json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("expected structured failure for missing section, got error: %v", err)
	}
	var missingPayload map[string]interface{}
	if err := json.Unmarshal([]byte(missingSection), &missingPayload); err != nil {
		t.Fatalf("decode missing section result: %v", err)
	}
	if missingPayload["ok"] != false || missingPayload["error_code"] != "unknown_section" {
		t.Fatalf("expected section to be rejected with unknown_section, got %#v", missingPayload)
	}

	missingProfile, err := tool.Execute(json.RawMessage(`{"section":"profile"}`))
	if err != nil {
		t.Fatalf("expected structured failure for missing profile_id, got error: %v", err)
	}
	var profilePayload map[string]interface{}
	if err := json.Unmarshal([]byte(missingProfile), &profilePayload); err != nil {
		t.Fatalf("decode missing profile result: %v", err)
	}
	if profilePayload["ok"] != false || profilePayload["error_code"] != "missing_profile_id" {
		t.Fatalf("expected profile_id to be required for section=profile, got %#v", profilePayload)
	}
}

func TestInspectSourcesToolRejectsUnknownSection(t *testing.T) {
	t.Parallel()

	tool := &InspectSourcesTool{}
	tool.SetExecutionContext(context.Background())
	result, err := tool.Execute(json.RawMessage(`{"section":"everything"}`))
	if err != nil {
		t.Fatalf("expected structured failure for unknown section, got error: %v", err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if payload["ok"] != false || payload["error_code"] != "unknown_section" {
		t.Fatalf("expected unknown section to be rejected with unknown_section, got %#v", payload)
	}
}

func TestInspectSourcesToolPreservesPendingProbeFields(t *testing.T) {
	t.Parallel()

	tool := &InspectSourcesTool{
		Sources: func(context.Context) ([]service.SessionSourceSummary, error) {
			return nil, nil
		},
		Pending: func(context.Context) ([]service.PendingFileSource, error) {
			return []service.PendingFileSource{
				{
					SourceID:                   "ds_sheet",
					DisplayName:                "multi.xlsx",
					FileID:                     "f_1",
					SizeBytes:                  4096,
					Format:                     "xlsx",
					WorksheetSelectionRequired: true,
					Worksheets:                 []string{"SheetA", "SheetB"},
					WorksheetPreviews:          []data.WorksheetPreview{{Name: "SheetA", Columns: []string{"k", "v"}, RowEstimate: 5}},
				},
			}, nil
		},
	}
	tool.SetExecutionContext(context.Background())

	raw, err := tool.Execute(json.RawMessage(`{"section":"sources"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var payload struct {
		OK                 bool                       `json:"ok"`
		PendingFileUploads []service.PendingFileSource `json:"pending_file_uploads"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if !payload.OK || len(payload.PendingFileUploads) != 1 {
		t.Fatalf("unexpected payload: %#v", payload)
	}
	got := payload.PendingFileUploads[0]
	if !got.WorksheetSelectionRequired || got.Format != "xlsx" || len(got.Worksheets) != 2 || len(got.WorksheetPreviews) != 1 {
		t.Fatalf("expected rich probe fields to be preserved, got %#v", got)
	}
}
