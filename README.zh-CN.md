# 数据分析智能体

[English](README.md)

面向表格数据的交互式智能分析工具。用户上传 CSV/Excel 或导入 SQL source snapshot 后，Agent 通过 SQL、Python 和报告工具完成探索、分析、图表和研报生成。

![数据分析智能体界面](docs/images/screenshot.png)

## 当前能力

- Agent 自主决定工具调用顺序，不使用隐藏 DAG。
- 支持鉴权、工作区、会话、run、文件归属和报告恢复。
- 支持 CSV/Excel 上传，以及 PostgreSQL/MySQL 工作区数据源的 bounded snapshot import。
- 支持 workspace 级语义资产沉淀、通用治理事实巡检和关键数据操作审计。
- 开发模式下使用 Go 后端、Vue 3 前端、SQLite 元数据库和 session-scoped SQLite 分析工作库。
- 文件和报告通过存储抽象管理，并对 S3-compatible 迁移设定生产模式守卫。

## 快速开始

本地调试统一使用 Docker Compose。

```bash
cp server/.env.example server/.env
cp .env.example .env
# 显式填写 LLM_PROVIDER / LLM_API_PROTOCOL / LLM_API_ENDPOINT / LLM_API_KEY / LLM_MODEL / AUTH_SECRET
docker compose up -d --build
```

浏览器访问 `http://localhost`；80 被占用时用 `ODA_HTTP_PORT=8090` 指定其他端口。

栈内共七个服务容器：PostgreSQL、S3 兼容对象存储（RustFS）、一次性建桶容器（`object-store-init`）、Go 服务端、nginx 后面的 Vue 前端、Python 执行器与报告渲染执行器。服务端在 bucket 缺失时会直接启动失败，所以建桶是栈的一部分，而不是安装后的手工步骤。

对象存储从 MinIO 换成 RustFS：MinIO 的镜像已从 Docker Hub 撤下、无法再拉取，
RustFS 使用同一套 S3 API。变量名仍沿用 `MINIO_ROOT_USER` / `MINIO_ROOT_PASSWORD`，
以兼容已有的 `.env`。

当 `LLM_PROVIDER=openai` 时，必须显式选择 `LLM_API_PROTOCOL=responses` 或
`LLM_API_PROTOCOL=chat_completions`。运行时不会根据兼容服务的域名或模型名猜测、改写协议和 endpoint。

常用命令：

```bash
docker compose up -d --build --force-recreate
docker compose logs -f server
docker compose logs -f client
docker compose logs -f python-executor
docker compose down
```

## 部署模式

仓库提供两套 compose：

- `docker-compose.yml`：完整栈，PostgreSQL 管元数据、RustFS 管对象存储，
  Python 执行器与报告渲染执行器各自独立成容器。
- `docker-compose.dev.yml`：不含对象存储的轻量变体，元数据仍走 PostgreSQL，
  产物落本地目录，并默认预置一个账号，空库起来就能登录。
  该文件的头部写了"先用宿主网络构建镜像"的命令。

两者都是进程内 run 执行，分析工作库存放于 session 级 SQLite。

> **注意：** 在当前单节点二进制中，`DEPLOYMENT_MODE=production` 仅作为 fail-closed 配置门禁，而非可直接运行的生产模式。由于当前仅实现了 `RUN_BACKEND=inprocess` 与 `ANALYSIS_STORE=session_sqlite`，单节点部署（包括使用 PostgreSQL 与 RustFS 的 `docker-compose.yml`）目前仅支持 `DEPLOYMENT_MODE=development` 模式。

当显式设置 `DEPLOYMENT_MODE=production` 时，只要仍选择以下本地或单进程后端，服务会拒绝启动：

- `METADATA_STORE=sqlite`
- `STORAGE_PROVIDER=local`
- `RUN_BACKEND=inprocess`
- `ANALYSIS_STORE=session_sqlite`
- wildcard 或 localhost `CORS_ALLOWED_ORIGINS`

MaaS 目标架构契约见 [`docs/maas-production-architecture.md`](docs/maas-production-architecture.md)。共享本地卷和进程内事件订阅不被视为生产扩展方案。

## 架构概览

| 层 | 说明 |
|---|---|
| Frontend | Vue 3 + Vite + Pinia |
| Backend | Go + Chi + SSE |
| Agent Runtime | Tool-calling ReAct loop，状态和工具由 runtime 暴露，路径由模型判断 |
| Analysis DB | 开发模式：每个 session 一个 SQLite 分析工作库。生产目标：worker 可重建 scratch state，事实来自 durable snapshot manifest |
| Metadata DB | 开发模式：SQLite。生产目标：通过 repository 接口接入 PostgreSQL |
| Python Executor | 独立服务，用于 SQL 不适合的高级分析 |
| Storage | 开发模式：本地对象存储。生产目标：S3-compatible 对象存储 |
| Semantic Assets | workspace 级可复用资产，保存用户授权的精确补丁及其数据结构签名 |
| Audit | 关键数据导入、语义确认和资产变更写入审计事件 |

开发模式运行期目录都收敛到 `data/`：

- `data/metadata/`：元数据库
- `data/cache/`：session SQLite
- `data/storage/`：源文件和报告对象
- `data/tmp/`：临时文件
- `data/llm-debug/`：LLM trace

## 数据源边界

| 类型 | 当前状态 |
|---|---|
| CSV | 流式批量导入，原样保留观测到的表头和单元格文本 |
| Excel | 单 sheet `.xlsx` 工作簿直接流式导入；多 sheet 工作簿支持通过 `worksheet` 参数显式选择目标工作表（未指定时上传/导入返回 `ingest_status: "worksheet_selection_required"` 与可见 `worksheets` 列表，隐藏 sheet 会被排除；原样保留表头和单元格文本） |
| PostgreSQL / MySQL | 只读实时直连：查询直接在源库执行（只读事务 + 语句超时 + 200 行上限）；默认拒绝私网（RFC1918/ULA/CGNAT）地址，如需访问内网库需通过 `SOURCE_ALLOWED_CIDRS` 显式配置精确 CIDR 白名单；loopback、link-local（含 `169.254.0.0/16` 与 `fe80::/10`）、未指定地址及多播地址始终拒绝 |
| Live upstream query | 支持通过 `data_query_sql` 对白名单对象执行有界只读查询（200 行上限）；不做全表流式同步 |

每次导入都会写入 snapshot-scoped 分析表。只有 schema 事实和 profile 状态均已持久化后，当前 binding 才会切换；替换导入失败时，旧快照仍然可读。持久化 profile 对导入快照做精确结构观察；`data_inspect_schema`（`view=table`）是否使用 bounded sample 由模型通过 `sample_rows` 显式指定，运行时不按规模替模型选择。

## 主要 API

健康检查、监控、认证与初始化：

- `GET /api/health`
- `GET /metrics`（`METRICS_EXPOSE=true` 时暴露）
- `POST /api/auth/login`
- `POST /api/auth/register`
- `POST /api/auth/logout`
- `POST /api/auth/switch-workspace`
- `GET /api/bootstrap`

会话、运行、SSE 与报告：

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

文件、上传、语义画像与数据源：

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

Agent observation tools 统一为 `state_inspect`，其 `resource=governance` 视图用于读取当前 session 的通用数据治理事实，不触发固定 workflow。

创建 connector-backed SQL source 使用公开 `config` 加加密 `credential`：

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

除 `/api/auth/login`、`/api/auth/register`、`/api/auth/logout`、`/api/health`（以及非生产模式下未配置 `METRICS_AUTH_TOKEN` 时的 `/metrics`）外，其余接口默认需要认证。

## 开发检查

```bash
cd server && go test ./...
cd client && npm run test
cd client && npm run build
cd client && npm run format:check
cd python-executor && python -m pytest test_sandbox.py
```

## 文档索引

- `AGENTS.md`：仓库级 agent 约束和提示分层规则。
- `docs/product-first-principles.zh-CN.md`：产品第一性原则。
- `docs/agentic-principles.zh-CN.md`：智能体运行时设计原则。
- `docs/maas-production-architecture.md`：生产 MaaS 后端契约和迁移顺序。
- `docs/building-agent-lessons.zh-CN.md`：Agent runtime 实践经验。
- `docs/database-source-mvp.zh-CN.md`：数据库数据源当前实现和边界。
- `docs/benchmark.zh-CN.md`：回归评测方案。
- `samples/coverage_scenarios/README.zh-CN.md`：覆盖场景说明。

## 许可证

MIT，详见 [LICENSE](LICENSE)。
