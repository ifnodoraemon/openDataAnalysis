package repository_test

import (
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/repository"
)

func TestWorkspaceScopedSourcesExcludesSessionUploads(t *testing.T) {
	t.Parallel()

	sources := []domain.DataSource{
		{ID: "ds_connection", SourceType: domain.SourceTypePostgresConnection},
		{ID: "ds_legacy", SourceType: domain.SourceTypeFileUpload},
		{ID: "ds_session_a", SourceType: domain.SourceTypeFileUpload, SessionID: "s_a"},
		{ID: "ds_session_b", SourceType: domain.SourceTypeFileUpload, SessionID: "s_b"},
	}

	scoped := repository.WorkspaceScopedSources(sources)
	if len(scoped) != 2 {
		t.Fatalf("expected 2 workspace-scoped sources, got %d (%#v)", len(scoped), scoped)
	}
	for _, ds := range scoped {
		if ds.SessionID != "" {
			t.Errorf("workspace view leaked session source %s (session %q)", ds.ID, ds.SessionID)
		}
	}
	if got := repository.WorkspaceScopedSources(nil); got != nil {
		t.Fatalf("expected nil for an empty listing, got %#v", got)
	}
}
