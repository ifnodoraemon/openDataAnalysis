-- +goose Up
-- File-upload sources are session scoped: an upload is visible only to the
-- session that performed it. Connection sources keep the empty session_id and
-- stay workspace shared. Rows written before this migration also keep the empty
-- default, which is read as "visible to every session".
alter table data_sources
  add column if not exists session_id varchar(64) not null default '';

create index if not exists idx_data_sources_workspace_session
  on data_sources(workspace_id, session_id);

-- +goose Down
drop index if exists idx_data_sources_workspace_session;
alter table data_sources drop column if exists session_id;
