global.localStorage = {
  getItem: () => null,
  setItem: () => {},
  removeItem: () => {},
  clear: () => {},
};

import { createPinia, setActivePinia } from "pinia";
import { beforeEach, describe, expect, it } from "vitest";
import { useAgentStore } from "../stores/agent.js";
import {
  applyRuntimeState,
  deserializeRunMessages,
  formatUserAnswerDisplay,
  handleEvent,
} from "./runtimeEventDispatch.js";

describe("runtimeEventDispatch", () => {
  beforeEach(() => {
    setActivePinia(createPinia());
  });

  it("applies the canonical run_started event", () => {
    const store = useAgentStore();
    store.setSession("session-1");

    handleEvent(
      {
        type: "run_started",
        sessionId: "session-1",
        runId: "run-1",
        data: { runId: "run-1" },
      },
      store,
    );

    expect(store.activeRunId).toBe("run-1");
    expect(store.getRun("run-1")).toMatchObject({
      id: "run-1",
      sessionId: "session-1",
      status: "running",
    });
  });

  it("preserves the authorization payload on user_request_input", () => {
    const store = useAgentStore();
    store.setSession("session-1");

    const authorization = {
      action: "execute_sql",
      resource_ref: "workspace/demo/orders",
      risk: "write",
    };

    handleEvent(
      {
        type: "user_request_input",
        sessionId: "session-1",
        runId: "run-1",
        data: {
          question: "是否执行该写操作？",
          reason: "涉及数据修改",
          scope: "workspace",
          context_ref: "ctx-1",
          input_hint: "确认或取消",
          required: true,
          selection_mode: "single",
          allow_custom: false,
          options: [{ id: "approve", label: "同意执行" }],
          authorization,
        },
      },
      store,
    );

    const message = store.messages.at(-1);
    expect(message).toMatchObject({
      type: "user_request_input",
      question: "是否执行该写操作？",
      reason: "涉及数据修改",
      scope: "workspace",
      context_ref: "ctx-1",
      input_hint: "确认或取消",
      required: true,
      selection_mode: "single",
      allow_custom: false,
      options: [{ id: "approve", label: "同意执行" }],
    });
    expect(message.authorization).toEqual(authorization);
  });

  it("maps persisted tool messages without guessing fields", () => {
    const messages = deserializeRunMessages([
      {
        id: "message-1",
        type: "tool_result",
        name: "data_query_sql",
        toolCallId: "call-1",
        content: '{"ok":true,"ui_summary":"查询完成"}',
        success: true,
        duration: 12,
        createdAt: "2026-08-11T00:00:00Z",
      },
    ]);

    expect(messages).toHaveLength(1);
    expect(messages[0]).toMatchObject({
      id: "message-1",
      type: "tool_result",
      tool_call_id: "call-1",
      result: '{"ok":true,"ui_summary":"查询完成"}',
      parsedResult: { ok: true, ui_summary: "查询完成" },
    });
  });

  it("restores structured fields from a persisted user_request_input message", () => {
    const [message] = deserializeRunMessages([
      {
        id: "message-2",
        type: "user_request_input",
        content: JSON.stringify({
          question: "请选择统计口径",
          reason: "口径不同结果不同",
          scope: "metric_scope",
          context_ref: "sales 表",
          input_hint: "也可以直接描述",
          required: true,
          selection_mode: "single",
          allow_custom: false,
          options: [{ id: "gmv", label: "GMV" }],
          authorization: null,
          tool_call_id: "call-9",
        }),
        createdAt: "2026-08-11T00:00:00Z",
      },
    ]);

    expect(message).toMatchObject({
      type: "user_request_input",
      question: "请选择统计口径",
      reason: "口径不同结果不同",
      context_ref: "sales 表",
      input_hint: "也可以直接描述",
      required: true,
      selection_mode: "single",
      allow_custom: false,
      options: [{ id: "gmv", label: "GMV" }],
      authorization: null,
    });
    expect(message.content).toContain("请选择统计口径");
  });

  it("restores the authorization payload of a persisted question", () => {
    const [message] = deserializeRunMessages([
      {
        id: "message-3",
        type: "user_request_input",
        content: JSON.stringify({
          question: "是否提交画像补丁",
          required: true,
          selection_mode: "single",
          allow_custom: false,
          options: [
            { id: "approve", label: "批准" },
            { id: "reject", label: "拒绝" },
          ],
          authorization: {
            action: "profile_patch_commit",
            resource_ref: "profile_1",
            payload_json: "{}",
          },
        }),
      },
    ]);

    expect(message.authorization).toMatchObject({
      action: "profile_patch_commit",
      resource_ref: "profile_1",
    });
    expect(message.options).toHaveLength(2);
  });

  it("renders a structured authorization answer as a readable label", () => {
    const [message] = deserializeRunMessages([
      {
        id: "user-1",
        type: "user",
        content: JSON.stringify({
          response_type: "authorization",
          authorization_decision: "approve",
          action: "profile_patch_commit",
          resource_ref: "profile_1",
        }),
      },
    ]);

    expect(message.displayContent).toBe(
      "已批准：profile_patch_commit · profile_1",
    );
    // The exact wire payload is still kept for audit/debug rendering.
    expect(message.content).toContain("response_type");
  });

  it("renders a skipped answer as a readable label", () => {
    const [message] = deserializeRunMessages([
      {
        id: "user-2",
        type: "user",
        content: JSON.stringify({ response_type: "skip" }),
      },
    ]);

    expect(message.displayContent).toBe("跳过此问题");
  });

  it("leaves an ordinary user message untouched", () => {
    const [message] = deserializeRunMessages([
      { id: "user-3", type: "user", content: "分析一下销售数据" },
    ]);

    expect(message.displayContent).toBeUndefined();
    expect(message.content).toBe("分析一下销售数据");
  });

  it("renders a structured selection with the question's labels", () => {
    const messages = deserializeRunMessages([
      {
        id: "q-1",
        type: "user_request_input",
        content: JSON.stringify({
          question: "选择口径",
          required: true,
          selection_mode: "multiple",
          allow_custom: true,
          options: [
            { id: "gmv", label: "GMV" },
            { id: "roi", label: "ROI" },
          ],
        }),
      },
      {
        id: "u-1",
        type: "user",
        content: JSON.stringify({
          response_type: "selection",
          selected_option_ids: ["gmv", "roi"],
          custom_response: "按季度看",
        }),
      },
    ]);

    expect(messages[1].displayContent).toBe(
      '选择："GMV"、"ROI"\n按季度看',
    );
  });

  it("falls back to option ids when the question's options are unavailable", () => {
    expect(
      formatUserAnswerDisplay(
        '{"response_type":"selection","selected_option_ids":["a"],"custom_response":""}',
      ),
    ).toBe('选择："a"');
    expect(formatUserAnswerDisplay('{"foo":"bar"}')).toBeNull();
    expect(formatUserAnswerDisplay("not json")).toBeNull();
  });

  it("keeps an unparsable persisted question readable", () => {
    const [message] = deserializeRunMessages([
      {
        id: "message-4",
        type: "user_request_input",
        content: "not json",
      },
    ]);

    expect(message.type).toBe("user_request_input");
    expect(message.content).toBe("not json");
    expect(message.question).toBeUndefined();
  });

  it("isolates reportHTML by runId and does not hijack selectedRunId on report_final", () => {
    const store = useAgentStore();
    store.setSession("session-1");
    store.upsertRun({ id: "run-1", sessionId: "session-1", status: "completed" });
    store.upsertRun({ id: "run-2", sessionId: "session-1", status: "running" });
    store.setSelectedRun("run-1");

    handleEvent(
      {
        type: "report_update",
        sessionId: "session-1",
        runId: "run-1",
        data: { html: "<h1>Report 1</h1>" },
      },
      store,
    );
    expect(store.reportHTML).toBe("<h1>Report 1</h1>");

    handleEvent(
      {
        type: "report_final",
        sessionId: "session-1",
        runId: "run-2",
        data: {
          html: "<h1>Report 2</h1>",
          title: "Second Report",
          reportFileId: "rf_2",
        },
      },
      store,
    );

    // Viewing run-1 stays untouched; run-2 report is isolated under run-2.
    expect(store.selectedRunId).toBe("run-1");
    expect(store.reportHTML).toBe("<h1>Report 1</h1>");
    expect(store.getReportHTML("run-2")).toBe("<h1>Report 2</h1>");

    store.setSelectedRun("run-2");
    expect(store.reportHTML).toBe("<h1>Report 2</h1>");
    expect(store.getRun("run-2")?.reportFileId).toBe("rf_2");
  });

  it("handles run_completed, run_cancelled, and error lifecycle events", () => {
    const store = useAgentStore();
    store.setSession("session-1");
    store.startRun("run-1");
    store.upsertRun({ id: "run-1", sessionId: "session-1", status: "running" });

    handleEvent(
      {
        type: "run_completed",
        sessionId: "session-1",
        runId: "run-1",
        data: { summary: "分析已结束" },
      },
      store,
    );
    expect(store.getRun("run-1")?.status).toBe("completed");
    expect(store.isRunning).toBe(false);
    expect(store.messages.at(-1)).toMatchObject({
      type: "complete",
      content: "分析已结束",
    });

    store.startRun("run-2");
    store.upsertRun({ id: "run-2", sessionId: "session-1", status: "running" });
    handleEvent(
      {
        type: "run_cancelled",
        sessionId: "session-1",
        runId: "run-2",
        data: { message: "用户手动中止" },
      },
      store,
    );
    expect(store.getRun("run-2")?.status).toBe("cancelled");
    expect(store.messages.at(-1)).toMatchObject({
      type: "cancelled",
      content: "用户手动中止",
    });

    store.startRun("run-3");
    store.upsertRun({ id: "run-3", sessionId: "session-1", status: "running" });
    handleEvent(
      {
        type: "error",
        sessionId: "session-1",
        runId: "run-3",
        data: { message: "执行失败" },
      },
      store,
    );
    expect(store.getRun("run-3")?.status).toBe("failed");
    expect(store.messages.at(-1)).toMatchObject({
      type: "error",
      content: "执行失败",
    });
  });

  it("applies state_*_updated events to subgoals, memory, edit state, and child runs", () => {
    const store = useAgentStore();
    store.setSession("session-1");
    store.upsertRun({ id: "run-1", sessionId: "session-1", status: "running" });

    handleEvent(
      {
        type: "state_subgoals_updated",
        sessionId: "session-1",
        data: { goals: [{ id: "g1", title: "检查数据", status: "done" }] },
      },
      store,
    );
    expect(store.subgoals).toHaveLength(1);

    handleEvent(
      {
        type: "state_memory_updated",
        sessionId: "session-1",
        data: { entries: { k1: { value: "v1" } } },
      },
      store,
    );
    expect(store.memoryEntries).toEqual({ k1: { value: "v1" } });

    handleEvent(
      {
        type: "state_child_runs_updated",
        sessionId: "session-1",
        data: { parentRunId: "run-1", childRuns: [{ id: "child-1", status: "running" }] },
      },
      store,
    );
    expect(store.getRun("run-1")?.childRuns).toHaveLength(1);

    handleEvent(
      {
        type: "state_report_edit_updated",
        sessionId: "session-1",
        data: {
          active: true,
          scopeKind: "partial_selection",
          editContext: { selectionText: "关键结论" },
        },
      },
      store,
    );
    expect(store.reportEditState?.active).toBe(true);

    const snapshot = {
      title: "渠道归因报告",
      blocks: [{ id: "blk_1", kind: "markdown", title: "摘要", sources: [{ kind: "result", result_id: "res_1" }] }],
      charts: [],
      results: {
        res_1: { id: "res_1", columns: ["channel", "roi"], rows: [{ channel: "search", roi: 3.2 }], row_count: 1 },
      },
    };
    handleEvent(
      {
        type: "report_final",
        sessionId: "session-1",
        runId: "run-1",
        data: { html: "<h1>报告</h1>", report_snapshot: snapshot },
      },
      store,
    );
    store.setSelectedRun("run-1");
    expect(store.getReportSnapshot("run-1")?.title).toBe("渠道归因报告");
    expect(store.reportSnapshot?.results?.res_1?.row_count).toBe(1);

    applyRuntimeState(
      {
        report_html: "<h1>恢复</h1>",
        report_snapshot: { ...snapshot, title: "恢复快照" },
      },
      store,
      "run-restore",
    );
    expect(store.getReportSnapshot("run-restore")?.title).toBe("恢复快照");
  });

  it("filters internal events and normalizes run_completed/run_cancelled in deserializeRunMessages", () => {
    const messages = deserializeRunMessages([
      { id: "m0", type: "run_started", content: '{"runId":"r1"}' },
      { id: "m1", type: "user", content: "分析销售额" },
      { id: "m2", type: "assistant_status", content: "   " },
      { id: "m3", type: "assistant_status", content: "先检查表结构" },
      { id: "m4", type: "llm_request_started", content: "{}" },
      { id: "m5", type: "llm_request_finished", content: "{}" },
      { id: "m6", type: "state_subgoals_updated", content: "{}" },
      { id: "m7", type: "state_memory_updated", content: "{}" },
      { id: "m8", type: "state_report_edit_updated", content: "{}" },
      { id: "m9", type: "state_child_runs_updated", content: "{}" },
      { id: "m10", type: "report_update", content: '{"html":"<!DOCTYPE html>"}' },
      { id: "m11", type: "report_final", content: '{"html":"<!DOCTYPE html>"}' },
      { id: "m12", type: "run_usage", content: "{}" },
      { id: "m13", type: "history_compacted", content: "{}" },
      { id: "m14", type: "system_feedback", content: "{}" },
      { id: "m15", type: "approval_denied", content: "{}" },
      { id: "m16", type: "child_run_tokens", content: "{}" },
      { id: "m17", type: "run_completed", content: "已完成销售趋势与毛利分析。" },
      { id: "m18", type: "run_cancelled", content: '{"message":"用户停止了分析"}' },
      { id: "m19", type: "run_cancelled", content: "" },
    ]);

    expect(messages.map((m) => ({ id: m.id, type: m.type, content: m.content }))).toEqual([
      { id: "m1", type: "user", content: "分析销售额" },
      { id: "m3", type: "assistant_status", content: "先检查表结构" },
      { id: "m17", type: "complete", content: "已完成销售趋势与毛利分析。" },
      { id: "m18", type: "cancelled", content: "用户停止了分析" },
      { id: "m19", type: "cancelled", content: "任务已取消" },
    ]);
  });
});
