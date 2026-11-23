# OpenDataAnalysis

[中文说明](README.zh-CN.md)

Interactive data analysis for tabular data. Users upload CSV/Excel files or import SQL source snapshots, then an agent inspects data, runs SQL/Python when needed, creates charts, and produces reports.

![OpenDataAnalysis UI](docs/images/screenshot.png)

## Current Capabilities

- Agent runtime with tool calling and self-directed planning, not a fixed DAG.
- Auth, workspaces, sessions, runs, file ownership, and resumable reports.
- CSV/Excel upload plus PostgreSQL/MySQL workspace sources imported as bounded snapshots.
- Workspace semantic assets, general governance fact inspection, and audit events for critical data operations.
- Go backend, Vue 3 frontend, SQLite metadata DB, and per-session SQLite analysis DBs in development mode.
- Local object storage abstraction with explicit production guardrails for the S3-compatible migration.

## Quick Start

Local development is standardized on Docker Compose.

```bash
cp server/.env.example server/.env
cp .env.example .env
# Configure LLM_PROVIDER / LLM_API_PROTOCOL / LLM_API_ENDPOINT / LLM_API_KEY / LLM_MODEL / AUTH_SECRET.
docker compose up -d --build
```

Open `http://localhost` (set `ODA_HTTP_PORT=8090` when port 80 is taken).

The stack brings up seven services: postgres, the S3-compatible object store
(RustFS), a one-shot bucket init container (`object-store-init`), the Go server,
the Vue client behind nginx, the Python executor, and the headless report-render
executor. The server fails closed if its bucket is missing, which is why the
init container is part of the stack rather than a manual step.

MinIO images were withdrawn from Docker Hub, so the object store is RustFS. It
speaks the same S3 API; `MINIO_ROOT_USER` / `MINIO_ROOT_PASSWORD` are still the
variable names, for compatibility with existing `.env` files.

For `LLM_PROVIDER=openai`, select `LLM_API_PROTOCOL=responses` or
`LLM_API_PROTOCOL=chat_completions` explicitly. Compatible-provider hostnames and
model names are not used to guess or rewrite the protocol or endpoint.

Common commands:

```bash
docker compose up -d --build --force-recreate
docker compose logs -f server
docker compose logs -f client
docker compose logs -f python-executor
docker compose down
```

## Deployment Modes

Two compose profiles are provided:

- `docker-compose.yml` — the full stack: PostgreSQL for metadata, RustFS for
  objects, plus the Python and headless-render executors as separate containers.
- `docker-compose.dev.yml` — the same services without object storage: PostgreSQL
  for metadata, the local filesystem for artifacts, and a seeded default account
  so a fresh database is usable immediately. Build its images with host networking
  first; the file header documents the commands.

In both cases run execution is in-process, and analysis scratch data lives in
per-session SQLite files.

> **Important:** In the current single-node binary, `DEPLOYMENT_MODE=production` acts strictly as a fail-closed configuration gate, not an available runtime mode. Because `RUN_BACKEND=inprocess` and `ANALYSIS_STORE=session_sqlite` are the only backends currently shipped, single-node deployments (including `docker-compose.yml` with PostgreSQL and RustFS) currently support `DEPLOYMENT_MODE=development` only.

`DEPLOYMENT_MODE=production` fails closed whenever any local or single-process backend is selected:

- `METADATA_STORE=sqlite`
- `STORAGE_PROVIDER=local`
- `RUN_BACKEND=inprocess`
- `ANALYSIS_STORE=session_sqlite`
- wildcard or localhost `CORS_ALLOWED_ORIGINS`

The target MaaS contract is documented in [`docs/maas-production-architecture.md`](docs/maas-production-architecture.md). Shared local volumes and process-local event subscriptions are not considered a production scaling strategy.

## Architecture

| Layer | Notes |
|---|---|
| Frontend | Vue 3 + Vite + Pinia |
| Backend | Go + Chi + SSE |
| Agent Runtime | Tool-calling ReAct loop; runtime exposes state/tools, model judges the path |
| Analysis DB | Development: one SQLite scratch DB per session. Production target: rebuildable worker scratch state from durable snapshot manifests |
| Metadata DB | Development: SQLite. Production target: PostgreSQL behind repository interfaces |
| Python Executor | Separate service for advanced analysis that SQL does not fit |
| Storage | Development: local object storage. Production target: S3-compatible object storage |
| Semantic Assets | Workspace-level reusable assets containing exact user-authorized patches and their schema signatures |
| Audit | Critical data imports, semantic confirmations, and semantic asset changes are persisted as audit events |

Development runtime data lives under `data/`:

- `data/metadata/`: metadata SQLite
- `data/cache/`: session SQLite DBs
- `data/storage/`: uploaded files and report objects
- `data/tmp/`: temp files
- `data/llm-debug/`: LLM traces

## Data Source Boundaries

| Type | Current status |
|---|---|
| CSV | Streaming batch import; observed headers and cell text are preserved exactly |
| Excel | Streaming batch import for single-sheet `.xlsx` workbooks directly, and multi-sheet workbooks via explicit `worksheet` selection (omitting `worksheet` on a multi-sheet workbook returns `ingest_status: "worksheet_selection_required"` with visible `worksheets`; hidden sheets are excluded; observed headers and cell text are preserved exactly) |
| PostgreSQL / MySQL | Read-only live connection; queries run directly against the upstream database (read-only transaction, statement timeout, 200-row cap); private network targets are rejected unless explicitly listed in `SOURCE_ALLOWED_CIDRS` (loopback, link-local including `169.254.0.0/16` and `fe80::/10`, unspecified, and multicast are always blocked) |
| Live upstream query | Supported as bounded read-only SQL queries via `data_query_sql` against allowlisted objects (`200`-row cap); full-table streaming sync is not used |

Every import is written to a snapshot-scoped analysis table. The current binding
changes only after schema facts and profile state have been persisted; a failed
replacement therefore leaves the previous snapshot readable. Persisted profiles
observe the imported snapshot exactly. The model explicitly selects `sample_rows`
when calling `data_inspect_schema` with `view=table`; the runtime does not choose sampling from a
dataset-size tier.

## Main API Surface

Health, metrics, auth, and bootstrap:

- `GET /api/health`
- `GET /metrics` (exposed when `METRICS_EXPOSE=true`)
- `POST /api/auth/login`
- `POST /api/auth/register`
- `POST /api/auth/logout`
- `POST /api/auth/switch-workspace`
- `GET /api/bootstrap`

Sessions, runs, SSE, and reports:

- `POST /api/sessions`
- `GET /api/sessions`
- `GET /api/sessions/{sessionID}`
- `PUT /api/sessions/{sessionID}`
- `DELETE /api/sessions/{sessionID}`
- `POST /api/sessions/{sessionID}/chat`
- `GET /api/runs`
- `GET /api/runs/{runID}`
- `POST /api/runs/{runID}/cancel`
- `POST /api/runs/{runID}/input`
- `GET /api/runs/{runID}/report`
- `POST /api/sessions/{sessionID}/report/view`
- `POST /api/report-exports/docx`
- `GET /api/sse?session_id=...`

Files, uploads, semantic profiles, and data sources:

- `POST /api/upload?session_id=...`
- `GET /api/files/{fileID}`
- `GET /api/sessions/{sessionID}/sources`
- `DELETE /api/sessions/{sessionID}/sources/{sourceID}`
- `GET /api/semantic-profiles/{profileID}`
- `POST /api/semantic-profiles/{profileID}/confirm`
- `GET /api/data-source-types`
- `POST /api/data-sources`
- `GET /api/data-sources`
- `PUT /api/data-sources/{sourceID}`
- `DELETE /api/data-sources/{sourceID}`
- `POST /api/data-sources/{sourceID}/test`
- `GET /api/data-sources/{sourceID}/catalog`
- `POST /api/data-sources/{sourceID}/import`

Agent observation tools are unified behind `state_inspect`: its `resource=governance` view returns general data governance facts in the current session. It does not trigger a fixed workflow.

Connector-backed SQL source creation uses public `config` plus encrypted `credential`:

```json
{
  "name": "Analytics SQL",
  "source_type": "mysql_connection",
  "config": {
    "host": "db.example.com",
    "port": 3306,
    "database_name": "analytics",
    "tls_mode": "verify_identity",
    "username": "reader",
    "allowlist": [{ "schema": "analytics", "name": "orders", "kind": "table" }]
  },
  "credential": { "password": "secret" }
}
```

All APIs except `/api/auth/login`, `/api/auth/register`, `/api/auth/logout`, `/api/health` (and `/metrics` when `METRICS_AUTH_TOKEN` is unset outside production) require authentication.

## Development Checks

```bash
cd server && go test ./...
cd client && npm run test
cd client && npm run build
cd client && npm run format:check
cd python-executor && python -m pytest test_sandbox.py
```

## Documentation

- `AGENTS.md`: repository-level agent constraints and prompt layering rules.
- `docs/product-first-principles.zh-CN.md`: product first principles.
- `docs/agentic-principles.md`: agent runtime design principles.
- `docs/maas-production-architecture.md`: production MaaS backend contract and migration order.
- `docs/building-agent-lessons.zh-CN.md`: concise agent runtime lessons, Chinese.
- `docs/database-source-mvp.md`: database source implementation and boundaries.
- `docs/benchmark.md`: regression evaluation plan.
- `samples/coverage_scenarios/README.zh-CN.md`: coverage scenario guide.

## License

MIT — see [LICENSE](LICENSE).
