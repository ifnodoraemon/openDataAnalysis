# 运行时耗时归因与预算

更新日期：2026-11-06

本文档描述运行时长如何被观测、如何归因，以及部署方如何向模型暴露运行预算。它服务于 `docs/benchmark.zh-CN.md` 的稳定性评测，不改变 agent 的判断路径。

## 1. 为什么需要

此前一次 run 变慢或超时，事件流里只有 `tool_call` / `tool_result`，模型调用耗时只能靠两个工具事件之间的时间差反推。实测 19 个超时 run 中，最后一个事件到超时之间空了 344–555 秒，但无法判断是模型调用挂起、报告渲染还是持久化造成的。

现在每次模型请求都会产生两条运营事件，与业务事件分开、不进入模型对话历史：

| 事件 | 时机 | 关键字段 |
| --- | --- | --- |
| `llm_request_started` | 一次请求发出前 | `call_id`、`provider`、`model` |
| `llm_request_finished` | 每次尝试结束 | `call_id`、`attempt`、`duration_ms`、`status`、`error_code`、`prompt_tokens`、`completion_tokens`、`content_chars`、`tool_calls` |

重试会为同一次请求产生多条 `llm_request_finished`，`attempt` 从 1 递增。`call_id` 用于把 started 与所有 finished 关联起来。

这两条事件不参与历史重建（`RebuildHistoryFromMessages` 会忽略未知类型），只用于运维归因，因此不是“给模型看的上下文”。

## 2. 超时与重试边界

默认值已收紧，避免一次挂起的模型调用吃掉整个 run 预算：

| 配置 | 默认值 | 说明 |
| --- | --- | --- |
| `LLM_HTTP_TIMEOUT_SECONDS` | 120 | 单次模型请求的 HTTP 超时 |
| `LLM_RETRY_BUDGET_SECONDS` | 150 | 一次请求（含重试）的总预算 |

重试退避为 1 秒、3 秒（最多两次重试）。超时失败会以 `error_code=llm_timeout` 返回，和 `llm_request_failed`（请求被拒绝）区分开，模型能看到“慢”与“坏”是不同事实。

## 3. 运行预算事实

`RUN_BUDGET_SECONDS` 为正数时，运行时会在每次模型请求前注入一条运行时事实（`name=run_budget`）：

```json
{"budget_seconds":600,"elapsed_seconds":240,"remaining_seconds":360,"exhausted":false}
```

这是事实而非指令：运行时不会在边界处杀死 run，也不会替模型决定“现在该收尾”。调用方自己的超时（例如场景 runner 的 300/420/600 秒）仍然拥有最终裁决权。建议把它设置为略小于调用方超时的值，让模型有余量先交付一份部分报告。

不设置（默认 0）时不注入任何内容。

## 4. 归因脚本

```bash
python3 scripts/run_timing_report.py
python3 scripts/run_timing_report.py --runs-dir tmp/scenario-runs --limit 20
python3 scripts/run_timing_report.py --json > tmp/timing-report.json
```

脚本只读 `events.ndjson`，不会启动会话或调用模型。输出每个 run 的总时长、LLM 调用次数与耗时、最长单次、重试次数、工具耗时、最大事件空档及空档两端的操作，以及“未归因”时长。

读法：

- **LLM 耗时占比高**：优先看 `llm_max_s` 与重试次数，判断是单次慢还是反复重试。
- **最大空档后接 `scenario_timeout`**：收尾阶段（最后一次模型调用或报告生成）没有返回。
- **未归因偏大**：报告渲染、截图捕获、事件持久化与调度开销；若旧录制没有 `llm_request_*` 事件，该列会等于总时长，这是“没有遥测”，不是“没有耗时”。

## 5. 已知限制

- 2026-10-22 之前的场景录制没有 LLM 遥测，只能作为历史基线；新基线必须用带遥测的版本重新录制。
- 遥测事件会写入 `run_messages`，因此每个 run 会多出约 2×（模型调用次数）条事件；这是可观测性的成本，不影响模型上下文。
