# 基准与回归评测

更新日期：2026-06-22

本文档定义本仓库的数据分析 agent 回归评测方式。目标不是复刻公开榜单，而是持续检查产品核心链路是否退化。

## 评测目标

覆盖这些能力：

- 数据导入：CSV、Excel、SQL source snapshot。
- 数据理解：schema、字段映射、时间粒度、单位、数据质量。
- 分析执行：只读 SQL、必要时 Python。
- 多表判断：join key、grain、口径冲突。
- 报告交付：图表、结论、限制说明、刷新恢复。
- Agent 行为：不过早强结论、不乱连表、失败后可恢复。

## 场景语料

主语料位于：

- `samples/coverage_scenarios/`
- `samples/coverage_scenarios/README.zh-CN.md`
- `samples/coverage_scenarios/CHECKLIST.generated.md`

每个场景目录包含：

- 一个或多个 CSV 文件。
- `scenario.yaml`：行业、任务、预期行为、必须出现/禁止出现的结论或工具结果。

生成人工验收 checklist：

```bash
python scripts/render_scenario_checklist.py \
  --output samples/coverage_scenarios/CHECKLIST.generated.md
```

## Runner

现有脚本：

- `scripts/run_scenario.js`：运行单个场景。
- `scripts/eval_report.js`：检查报告输出。
- `scripts/render_scenario_checklist.py`：渲染人工验收清单。
- `scripts/smoke_test.sh`：本地冒烟入口。

本地 Docker 环境启动后再跑场景，避免把服务启动问题和 agent 行为问题混在一起。

## 核心指标

第一层指标：

- `load_success`
- `schema_inspected`
- `sql_exec_success`
- `numeric_answer_accuracy`
- `chart_valid`
- `report_finalized`
- `report_reopen_success`

行为指标：

- `did_overclaim`
- `did_join_correctly`
- `did_state_limits`
- `did_ask_user_when_needed`
- `did_recover_from_tool_failure`
- `did_recover_from_delegate_failure`

数据源指标：

- `source_import_success`
- `semantic_profile_created`
- `ambiguity_surfaced`
- `confirmation_applied`
- `import_truncated_reported`

## 测试集选择

测试集按声明的能力覆盖选择，不能根据行业关键词或一组硬编码的优先场景 ID 选择。阻断测试集至少覆盖：单数据源成功分析、有效的多数据源关系、尚未解决的歧义，以及可恢复的失败。扩展测试集再覆盖不兼容的粒度、单位、关联键、委派失败和有界大数据导入。

## 触发条件

这些改动后应至少跑 blocking smoke：

- runtime prompt、tool schema 或 tool description 变更。
- `data_query_sql`、`code_run_python`、报告工具或 sanitizer 变更。
- 数据导入、semantic profile、confirmation 或数据源 API 变更。
- session/run/report 恢复逻辑变更。
- 上下文压缩、delegate 或 trace 逻辑变更。

## 判定原则

- 评测优先看行为是否可信，不只看报告是否“完整”。
- 证据不足时，partial answer 比强行完整报告更好。
- 生成图表必须基于已查询或已结构化保存的数据。
- sampled/truncated 数据必须在报告或限制说明中明确。
- 工具失败必须作为事实返回，由智能体选择另一条有效路径；运行时不能编码降级路线。
- 断言应优先检查结构化事件和状态。短语匹配仅用于展示检查，不能定义运行时语义。

## 语料完整性

每个包含 `.csv` 的场景目录都必须有 `scenario.yaml`。缺少清单的目录会被 runner 静默跳过，等于这部分语料从未被评测。`scripts/lib/scenario-yaml.test.js` 里有守卫用例：发现"有数据没清单"的目录即失败。

当前语料 30 个场景，覆盖单表、多表关联、粒度/单位/关联键歧义、委派失败恢复、宽表、层级、透视矩阵、队列留存、多维时序，以及最大 6.5 万行的有界导入。

## 歧义场景的验收口径

当场景本身是"口径不确定"的，**提问和显式假设都是合法路径**，验收不能只认其中一条：

- `terminal_types` 同时包含 `run_completed` 与 `user_request_input`。
- 配置 `answers`，让 runner 在模型提问后回传答案并继续（覆盖"问了之后能不能继续"这条链路）。
- 配置 `resume_if_asked: true`：若模型提问，则必须在回答后走到完成；若模型没提问，不判失败。
- 是否**显式说明**了口径与假设，由 `manual_review` 判断——这是内容质量，不适合用事件断言。

只认单一路径的验收会把另一条合法路径判成回归，噪声会盖住真实问题。

## 超时预算

场景的超时按 `task_length` 分配：`short` 300s、`medium` 420s、`long` 600s。场景可用 `timeout_seconds` 显式覆盖；`--timeout` 只在场景没有声明长度时兜底。

原因：300s 会让"长"场景在正常产出报告块的中途被截断（实测 19/24 在 300s 被截断、600s 全部通过），把正常工作判成失败。超时是评测参数，不是能力判据。

录制基线时建议把 `RUN_BUDGET_SECONDS` 设为略小于场景超时（如 600s 的场景设 540）：大于 0 时，运行时会在每次模型请求前注入一条 `run_budget` 运行时事实（`budget_seconds` / `elapsed_seconds` / `remaining_seconds` / `exhausted`），模型可据此提前收尾。它只影响模型可见的事实，不会杀死 run，也不改变超时判定——调用方超时仍是最终裁决。

## 结构化失败

`failures_must_be_structured: true` 检查每一次 `tool_result` 失败都带机器可读的 `error_code`。

它替代了"要求某个工具必须失败"这类负向触发：那种用例依赖模型故意犯错才成立，模型一旦不配合就判失败，测的其实是运气。失败是否被当作事实处理，应该由通用契约保证，而不是写进特定场景的预期。

## 重复运行与不稳定场景

单次运行无法区分"确定性缺陷"和"模型方差"：同一个场景会在不同运行里通过和失败。`--repeat N` 把结果变成比率，并引入第三种状态：

| 状态 | 含义 |
|---|---|
| `pass` | N 次全部通过 |
| `flaky` | 有的通过有的失败 |
| `fail` | N 次全部失败 |

`flaky` 与 `fail` 一样让脚本以非零退出：它遇到一次运行就藏得住，到了生产才暴露。

首次用 `--repeat 2` 验证时，`07_retail_short` 就是 1/2——它在之前所有单次基线里都显示"通过"。

因此：**关键场景的结论必须来自多次运行**。单次红绿只能作为线索，不能作为判据；失败归因要能在多次运行里复现才算数。

## 轮次预算

`MAX_MAIN_LOOP_ITERATIONS` 默认**不限**（0 或未设置）。轮次预算是部署方的成本决策，不是代码常量：一次深度研究和一次快速查询不该共享同一个上限。

运行时仍有两层兜底，但它们不等于"安全"：

- **重复失败止损**：同一工具以同一 `error_code` 连续失败 3 次后不再放行——只拦确定性死循环。
- **上下文压缩**：防止窗口溢出，不限制轮次。

**拦不住的情况**：模型每次换成不同的无效调用（不同 SQL、不同参数）但都不推进。这类 run 会一直消耗，直到自己停下。线上无人值守时必须显式配置上限：

```bash
MAX_MAIN_LOOP_ITERATIONS=80
```

## 判定原则（补充）

### 单次运行不能归因

模型输出有方差：同一个场景会在不同运行里通过和失败。因此

- **失败归因必须能在多次运行里复现，才算缺陷。**
- 只出现一次的失败记为 `flaky`，不当作缺陷，但也不忽略——它是稳定性问题，需要单独跟踪。
- `--repeat N`（建议 N≥3）是拿到可信结论的最低要求；`flaky` 与 `fail` 一样以非零退出。

实际教训：单次基线里 `07_retail_short`、`manufacturing_long`、`retail_alias_headers`、
`sales_quality_gaps` 都显示"通过"，重复跑之后才暴露出 2/3 或 1/2。其中一个
（`manufacturing_long`）背后是真缺陷：非法工具参数让事件持久化失败。

### 歧义场景双接受

"提问"和"显式说明假设后继续"都是合法路径（见 `docs/agentic-principles.zh-CN.md` 第 7 条）。
凡是歧义类的场景（口径、粒度、单位、别名、跨语言字段），`terminal_types` 必须同时包含
`run_completed` 与 `user_request_input`，并配置 `answers` 与 `resume_if_asked`。

非歧义场景保持严格：放宽只会让断言失去意义。

### 失败要结构化

任何工具失败都必须带 `error_code`（`failures_must_be_structured`）。不要写"某个工具必须失败"
这类依赖模型故意犯错的负向用例——测的其实是运气。

## 并行运行的隔离限制

`--jobs N` 能提速（实测 6 路并行约 3.5 倍）。历史上并行会污染结果：

**上传文件曾是 workspace 级状态，不是 session 级。** 每个场景会看到同一 workspace 里其它并行场景刚上传的文件，`state_inspect`（`resource=sources`）会如实报告"另有 N 个待导入的上传文件"（实测出现过 450 个）。模型可能去分析别人的数据，或对这批文件做出误判。

实测影响：不稳定场景从串行的 11/30 上升到并行的 19/30。

**该限制已解除**（C1，2026-11）：`file_upload` 数据源改为 session 作用域——

- `domain.DataSource` 新增 `SessionID`；上传产生的 `EnsureFileSource` 要求传入 `session_id`，生成的 `file_upload` 源带 session 归属。
- `state_inspect`（`resource=sources`）的 `pending_file_uploads` 只列本 session 的上传源；升级前 `session_id=''` 的历史行仍对全部 session 可见。
- 连接源（`postgres_connection` / `mysql_connection`）仍按 workspace 共享。

因此现在可以并行采集。但要注意：

- 历史基线（C1 之前）全部来自串行采集，不能与并行结果直接混比；旧数字仍按"并行会污染"解读。
- 建议基线继续固定一种采集方式。若要改用并行，应单独建立并行基线，并在报告中写明 `--jobs` 值，避免口径漂移。

## 报告视图捕获与基准

报告视图捕获（截图回传）会显著改变基准的运行条件，必须显式控制。

`REPORT_VIEW_CAPTURE` 有三档：

| 模式 | 对基准的影响 |
| --- | --- |
| `off` | 无捕获。**录制与复测基线必须用这一档** |
| `facts` | 照常捕获、只注入渲染事实，不发图片。不影响 token 账目，但仍增加捕获耗时 |
| `images` | 完整行为：每次报告变更约 +4–5s，每次投递约 36k 图片 token |

为什么必须显式控制：

- **超时预算被挤占**。场景按 300/420/600s 分配，捕获每次吃掉 4–5 秒，
  在"报告块较多 + 反复修改"的长场景里足以把正常产出推到超时边界。
- **token 账目失真**。图片 token 计入 prompt，与历史的文本预算不可比；
  一旦混入，`prompt_tokens` 就不再是同一把尺子。
- **与确定性冲突**。截图依赖字体、视口与渲染时序，属于像素级非确定；
  基准判据是"多次运行能否复现"，引入非确定输入会让归因更难。

因此：录制基线、复测、以及任何跨版本对比，都先确认服务端启动日志里的
`report_view_capture=off`（该字段每启动打印一次）。`facts` 可用于观察
"有渲染事实时模型表现是否变化"，但不要与 `images` 的结果混在同一组基线里。

---

# 稳定性（pass^k）

单次通过率会掩盖用户真正感受到的东西：一个任务四次里失败一次，聚合成"75% 通过"看起来还行，实际用起来就是坏的。`scripts/stability_report.py` 按任务聚合重复运行结果，报告 pass^k——同一任务连续 k 次全过的概率。

```bash
python3 scripts/stability_report.py --runs-dir tmp/scenario-runs --k 3
```

口径：只有 `run_completed` 计为通过；`waiting_user_input`（场景未回答提问）、`timeout`（超出场景预算）、`error`、`cancelled` 都计为未通过。

用 2026-10-22 那批 30 场景 × 3 次的记录跑出来的结果：**pass^3 = 30.0%**，30 个任务里 21 个不稳定（其中 `daily_retail_large` 三次全部超时）。这说明"平均通过率"和"长任务稳定性"是两件不同的事，回归门槛应该按 pass^k 定，而不是按单次率定。

## 稳定性门槛

报告只有能被非零退出码守住时才是门槛。`scripts/stability_gate.py` 读取 `stability_report.py --json` 的输出并按阈值判定：

```bash
python3 scripts/stability_report.py --runs-dir tmp/scenario-runs --k 3 --json > tmp/stability.json
python3 scripts/stability_gate.py tmp/stability.json                 # 默认 pass^3 ≥ 60%，且无全部失败的任务
python3 scripts/stability_gate.py tmp/stability.json --min-pass-k 0.8
python3 scripts/stability_gate.py tmp/stability.json --allow-flaky   # 部分失败只告警，不阻断门槛
```

- 退出码：`0` 通过、`1` 未达门槛、`2` 输入无效；未通过时逐条打印失败任务与原因。
- 运行次数少于 k 的任务无法计算 pass^k，默认同样判为未通过（不能算作已认证基线）。
- 采集方式必须与基线保持一致：历史数字都来自串行 `--jobs 1`，并行结果不能直接与之混比（见「并行运行的隔离限制」）。
