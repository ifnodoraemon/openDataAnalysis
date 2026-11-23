# Project Agent Guide

This repository follows an agentic runtime model.

## Core Principles

- The runtime provides tools, state, and guardrails. The model decides the path.
- Do not encode fixed workflows such as `analyze -> write -> finalize`.
- Prefer exposing facts through tools over injecting advice through prompts.
- Keep prompts short and operational. Put durable project guidance here, not in the runtime prompt.
- Keep tool descriptions factual and contract-oriented: what the tool does, when it applies, when it does not, what state it reads/writes, and what it returns.
- Use thin guardrails only to block invalid final output or unsafe execution.
- When a requested analysis depends on ambiguous metric definitions, join keys, time grains, units, or field mappings, do not silently lock in one interpretation. Let the agent inspect facts, then ask the user or make an explicit assumption only when the user has allowed that tradeoff.
- Do not return `next_action`-style advice from tools.
- Do not inject hidden workflow hints such as “first call tool X” into handler-assembled user messages.
- Keep UI summaries separate from fact payloads. Prefer `ui_summary` for display/logging fields; do not introduce new `summary_text` writes.

## Prompt Style

- Prefer short runtime prompts over long behavioral manifestos.
- Task framing should be concrete:
  - Goal
  - Context
  - Constraints
  - Done when
- Avoid repeating the same philosophy in the system prompt and in every tool description.

## Language Boundaries

- User-facing UI, HTTP/SSE status text, `ui_summary`, and operator CLI output use Simplified Chinese.
- Model-facing policy, tool names, tool descriptions, schemas, and structured error contracts use English consistently.
- Machine fields, enum values, protocol names, product names, and library names keep their exact canonical spelling; they are not translated or aliased.
- English documentation uses the canonical `.md` path. Chinese documentation uses a separate `.zh-CN.md` path; do not mix prose languages in one document.

## Tool Design

- Observation tools return facts, not advice.
- Action tools should describe state changes clearly.
- Tool descriptions may be detailed, but they must not prescribe the model's next step.
- Optional structures such as goals or report blocks are scaffolds, not mandatory thinking paths.
- Sub-agents are optional execution units, not separate personalities.
- Prefer pull-based state access through `state_*` tools over automatic prompt injection of large runtime state.
- If a tool needs a human-readable display summary, return it in `ui_summary` and keep model-relevant facts in separate structured fields.

### Tool admission and convergence

Every tool costs context on every request and adds one more choice the model can get wrong. A new tool is not the default answer to a new capability.

Before adding a tool, it must pass all of these:

1. **A question no existing tool answers.** Reusing or extending an existing tool is preferred. Two tools that read the same resource through different views belong in one tool, not two.
2. **One resource, one reader.** Payloads are read through the shared reader for their storage kind (`state_inspect` with `resource=tool_result` for spilled payloads, `resource=ledger` for the analysis ledger). A capability that produces a payload returns its id; it does not add another reader.
3. **Observation and action stay separate.** `state_inspect` reads and never mutates; an action tool mutates. Do not merge the two: the mode is what drives concurrency safety and admission.
4. **Its input cannot be folded into an existing enum.** If the new tool is "same thing with a flag", add the flag instead.

Naming follows the mode: observations are one `state_inspect` router whose `resource` selects the view, and actions are verb-first (`job_submit`, `data_query_sql`, `report_finalize`). A new observation view is a new `resource` value, not a new tool; a new action tool with a different name shape is a defect.

When the tool surface grows, prefer convergence over addition: merge duplicate readers, collapse status/output views of one resource into one tool, and delete tools that no scenario or product flow needs. Current surface: 14 tools, roughly 7.5k characters of descriptions on every request.


## Report Constraints

- Reports may be organized freely by the model.
- Finalize should only succeed when report state is structurally valid.
- Do not silently rewrite the report during finalize.
- Treat successful `report_finalize` as a delivery boundary for the current run. After it returns `ok=true`, `is_finalized=true`, and `delivery_state=finalized`, the runtime may give the model one tools-disabled continuation over the existing history, then complete the run. Do not replace that final response with a hardcoded template or a synthetic summary prompt.
- Report previews run inside a script-enabled iframe. Keep the frontend report sanitizer and CSP as active defenses; do not remove them simply because report HTML is generated by the backend model.
- ECharts report rendering must use trusted external scripts allowed by CSP, not ad hoc inline chart runtime scripts. Prefer same-origin static assets such as `/assets/echarts.min.js` and `/oda-chart-runtime.js`.
- Chart facts should remain structured data on report state or DOM data attributes. Avoid hiding executable chart logic in model-authored HTML blocks.
- Report generation date metadata should come from current wall-clock date facts. The runtime exposes wall-clock and import-timestamp facts only; the analysis data period is decided by the model from observed data facts. Import timestamps are operational facts and must not be presented as the analysis period unless explicitly stated.

## Project References

- Agentic direction details: `docs/agentic-principles.md`
- Product first principles: `docs/product-first-principles.zh-CN.md`

## Prompt Layering & Migration

To maintain predictability and avoid context poisoning, the agent runtime strictly enforces a four-layer prompt model:
1. **Policy (`system`)**: Pure, static behavioral rules and tool boundaries. Never inject temporary facts, user history, or workflow hints here.
2. **Task (`user`)**: The user's direct instruction.
3. **Runtime Context (`runtime`)**: Ephemeral facts necessary for the current turn (e.g., active edit scope, active subgoals). Must be factual, pull-based when possible, and free of "what to do next" advice.
4. **History (`history`)**: The conversational memory, including tool results and compaction summaries (e.g., `history_digest`). Crucially, digests must be injected into the `Runtime Context` layer, taking care never to elevate them to the `Policy` layer.

**Migration Note**: 
- Legacy fields like `task_delegate`'s `system_prompt` must be migrated to `policy_appendix` and used strictly for constraints, not context dumping.
- Legacy trace fields have been updated to separately audit `policy_chars`, `task_chars`, `runtime_context_chars`, and `history_chars`.
