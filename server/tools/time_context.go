package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

type InspectTimeContextTool struct {
	SessionSourcesProvider SessionSourcesProvider
	Now                    func() time.Time
	parentCtx              context.Context
}

func (t *InspectTimeContextTool) SetExecutionContext(ctx context.Context) { t.parentCtx = ctx }

func (t *InspectTimeContextTool) Execute(args json.RawMessage) (string, error) {
	if err := ValidateNoArgs(args); err != nil {
		return toolFailure("state_time_context_inspect", "invalid_parameters", fmt.Sprintf("failed to parse parameters: %v", err), nil), nil
	}
	if t.parentCtx == nil {
		return toolFailure("state_time_context_inspect", "missing_execution_context", "tool execution context is not initialized", nil), nil
	}
	if t.Now == nil {
		return toolFailure("state_time_context_inspect", "provider_not_initialized", "wall-clock provider is not initialized", nil), nil
	}
	now := t.Now()
	current := now
	zoneName, zoneOffset := current.Zone()

	sourceFacts := []map[string]interface{}{}
	sourceCount := 0
	if t.SessionSourcesProvider != nil {
		sources, err := t.SessionSourcesProvider(t.parentCtx)
		if err != nil {
			return "", err
		}
		sourceCount = len(sources)
		for _, source := range sources {
			item := map[string]interface{}{
				"source_id":           source.SourceID,
				"display_name":        source.DisplayName,
				"source_type":         source.SourceType,
				"analysis_table_name": source.AnalysisTableName,
			}
			if !source.LastImportedAt.IsZero() {
				item["last_imported_at"] = source.LastImportedAt.Format(time.RFC3339)
			}
			sourceFacts = append(sourceFacts, item)
		}
	}

	payload := map[string]interface{}{
		"current_date":            current.Format("2006-01-02"),
		"current_datetime":        current.Format(time.RFC3339),
		"timezone":                current.Location().String(),
		"timezone_abbreviation":   zoneName,
		"timezone_offset_seconds": zoneOffset,
		"source_count":            sourceCount,
		"sources":                 sourceFacts,
		"ui_summary":              fmt.Sprintf("当前日期：%s；会话数据源：%d 个", current.Format("2006-01-02"), sourceCount),
	}
	return toolSuccess("state_time_context_inspect", payload), nil
}
