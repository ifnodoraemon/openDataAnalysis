// @vitest-environment jsdom
import { createPinia, setActivePinia } from "pinia";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { createApp, nextTick } from "vue";

const transport = vi.hoisted(() => ({
  sendMessage: vi.fn(),
  stop: vi.fn(),
}));
vi.mock("../../composables/useAgentTransport.js", () => ({
  useAgentTransport: () => ({
    sendMessage: transport.sendMessage,
    stop: transport.stop,
    ensureSession: vi.fn(async () => "sess_test"),
  }),
}));
vi.mock("../datasource/DataSourceModal.vue", () => ({
  default: { name: "DataSourceModal", template: "<div />" },
}));

import InputBar from "./InputBar.vue";
import { useAgentStore } from "../../stores/agent.js";
import { useDataSourceStore } from "../../stores/datasource.js";

global.localStorage = {
  getItem: () => "test-token",
  setItem: () => {},
  removeItem: () => {},
  clear: () => {},
};

function jsonResponse(body, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: async () => JSON.stringify(body),
    json: async () => body,
  };
}

function mockFetch(routes) {
  global.fetch = vi.fn(async (url) => {
    const u = String(url);
    for (const [pattern, responder] of routes) {
      if (u.includes(pattern)) return responder();
    }
    throw new Error(`unexpected fetch: ${u}`);
  });
}

function mountInputBar() {
  const el = document.createElement("div");
  document.body.appendChild(el);
  const app = createApp(InputBar);
  const pinia = createPinia();
  // One pinia for both the app and this test file's useAgentStore() calls.
  setActivePinia(pinia);
  app.use(pinia);
  app.mount(el);
  return {
    el,
    unmount() {
      app.unmount();
      el.remove();
    },
  };
}

async function flush() {
  await Promise.resolve();
  await new Promise((resolve) => setTimeout(resolve, 0));
  await nextTick();
  await nextTick();
}

async function uploadFile(el, name) {
  const fileInput = el.querySelector('input[type="file"]');
  Object.defineProperty(fileInput, "files", {
    value: [new File(["data"], name, { type: "application/octet-stream" })],
    configurable: true,
  });
  fileInput.dispatchEvent(new Event("change"));
  await flush();
}

function messageTexts(store) {
  return store.messages.map((m) => `${m.type}:${m.content}`).join("\n");
}

describe("InputBar upload / worksheet-picker branches", () => {
  let store;
  let mounted;

  beforeEach(() => {
    store = null;
    mounted = null;
  });

  afterEach(() => {
    if (mounted) mounted.unmount();
    global.fetch = undefined;
    vi.restoreAllMocks();
  });

  it("worksheet_selection_required queues the picker and imports on click", async () => {
    mockFetch([
      [
        "/api/upload",
        () =>
          jsonResponse({
            ingest_status: "worksheet_selection_required",
            source_id: "src_1",
            worksheets: ["Sheet1", "Sheet2"],
          }),
      ],
      ["/import", () => jsonResponse({ ingest_status: "success" })],
      ["/api/sessions/sess_test/sources", () => jsonResponse({ sources: [] })],
    ]);
    mounted = mountInputBar();
    store = useAgentStore();
    await uploadFile(mounted.el, "book.xlsx");

    // worksheet bar rendered with both sheets
    const chips = [...mounted.el.querySelectorAll(".worksheet-chip")];
    expect(chips.map((c) => c.textContent.trim())).toContain("Sheet1");
    expect(messageTexts(store)).toContain(
      "user:📎 book.xlsx 已上传（包含多个工作表，请选择要导入的表）",
    );

    // pick Sheet1 → server imports it → success message, queue drained
    chips.find((c) => c.textContent.trim() === "Sheet1").click();
    await flush();
    expect(messageTexts(store)).toContain(
      "user:📎 已导入工作表「Sheet1」（book.xlsx）",
    );
    expect(mounted.el.querySelector(".worksheet-bar")).toBeNull();
  });

  it("pickWorksheet rejects a 2xx response without an explicit success status", async () => {
    mockFetch([
      [
        "/api/upload",
        () =>
          jsonResponse({
            ingest_status: "worksheet_selection_required",
            source_id: "src_1",
            worksheets: ["Sheet1"],
          }),
      ],
      // drifted contract: 200 OK but no ingest_status → must NOT show 已导入
      ["/import", () => jsonResponse({ message: "weird status" })],
      ["/api/sessions/sess_test/sources", () => jsonResponse({ sources: [] })],
    ]);
    mounted = mountInputBar();
    store = useAgentStore();
    await uploadFile(mounted.el, "book.xlsx");

    const chip = [...mounted.el.querySelectorAll(".worksheet-chip")].find(
      (c) => c.textContent.trim() === "Sheet1",
    );
    chip.click();
    await flush();

    const texts = messageTexts(store);
    expect(texts).not.toContain("user:📎 已导入工作表「Sheet1」（book.xlsx）");
    expect(texts).toContain("error:导入工作表失败（Sheet1）: weird status");
    // picker stays for retry
    expect(mounted.el.querySelector(".worksheet-bar")).not.toBeNull();
  });

  it("needs_agent uploads queue the agent handoff bar", async () => {
    mockFetch([
      [
        "/api/upload",
        () =>
          jsonResponse({
            ingest_status: "needs_agent",
            source_id: "src_9",
            import_error: "Excel row 7 has 5 cells; header has 4",
          }),
      ],
      ["/api/sessions/sess_test/sources", () => jsonResponse({ sources: [] })],
    ]);
    mounted = mountInputBar();
    store = useAgentStore();
    await uploadFile(mounted.el, "messy.xlsx");

    const texts = messageTexts(store);
    expect(texts).toContain(
      "user:📎 messy.xlsx 已上传（结构较复杂，无法直接导入）",
    );
    // handoff + dismiss buttons rendered
    const buttons = [...mounted.el.querySelectorAll(".worksheet-chip")];
    expect(buttons.some((b) => b.textContent.includes("让智能体"))).toBe(true);
  });

  it("failed ingest_status surfaces the server message as an error", async () => {
    mockFetch([
      [
        "/api/upload",
        () =>
          jsonResponse({
            ingest_status: "failed",
            message: "文件已上传，但导入失败",
          }),
      ],
      ["/api/sessions/sess_test/sources", () => jsonResponse({ sources: [] })],
    ]);
    mounted = mountInputBar();
    store = useAgentStore();
    await uploadFile(mounted.el, "broken.csv");

    expect(messageTexts(store)).toContain(
      "error:数据源添加失败（broken.csv）: 文件已上传，但导入失败",
    );
  });

  it("a plain successful upload adds the data-source message", async () => {
    mockFetch([
      ["/api/upload", () => jsonResponse({ source_id: "src_2" })],
      ["/api/sessions/sess_test/sources", () => jsonResponse({ sources: [] })],
    ]);
    mounted = mountInputBar();
    store = useAgentStore();
    await uploadFile(mounted.el, "clean.csv");

    expect(messageTexts(store)).toContain(
      "user:📎 已添加数据源: clean.csv (4 B)",
    );
  });

  it("agentHandoff appends to an in-progress draft instead of replacing it", async () => {
    mockFetch([]);
    mounted = mountInputBar();
    store = useAgentStore();
    const textarea = mounted.el.querySelector("textarea");
    textarea.value = "我的草稿";
    textarea.dispatchEvent(new Event("input"));
    await nextTick();

    store.agentHandoff = { sourceId: "src_1", filename: "book.xlsx" };
    await nextTick();

    expect(textarea.value).toContain("我的草稿");
    expect(textarea.value).toContain("请读取数据源 src_1");
    expect(store.agentHandoff).toBeNull();
  });
});

describe("InputBar waiting-input answers", () => {
  let store;
  let mounted;

  function waitingRun(question) {
    store.startRun("run_wait");
    store.upsertRun({
      id: "run_wait",
      sessionId: "sess_test",
      status: "waiting_user_input",
    });
    store.setMessages([question]);
  }

  function buttonWithText(text) {
    return [...mounted.el.querySelectorAll("button")].find((b) =>
      b.textContent.includes(text),
    );
  }

  beforeEach(() => {
    transport.sendMessage.mockReset();
    transport.stop.mockReset();
    transport.sendMessage.mockResolvedValue(true);
    mounted = mountInputBar();
    store = useAgentStore();
  });

  afterEach(() => {
    if (mounted) mounted.unmount();
    mounted = null;
  });

  it("requires a selected option before submitting an authorization answer", async () => {
    waitingRun({
      type: "user_request_input",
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
      },
    });
    await flush();

    const send = buttonWithText("提交回复");
    expect(send.disabled).toBe(true);

    // Free text is not a valid authorization answer: it must not enable submit.
    const textarea = mounted.el.querySelector("textarea");
    textarea.value = "approve";
    textarea.dispatchEvent(new Event("input"));
    await flush();
    expect(send.disabled).toBe(true);

    [...mounted.el.querySelectorAll(".request-option-btn")]
      .find((b) => b.textContent.includes("批准"))
      .click();
    await flush();
    expect(send.disabled).toBe(false);

    send.click();
    await flush();
    expect(transport.sendMessage).toHaveBeenCalledTimes(1);
    const [content, options] = transport.sendMessage.mock.calls[0];
    expect(JSON.parse(options.payloadContent)).toEqual({
      response_type: "authorization",
      authorization_decision: "approve",
      action: "profile_patch_commit",
      resource_ref: "profile_1",
    });
    // Typed text is dropped from the wire answer; the display text is the choice.
    expect(content).not.toContain("approve");
  });

  it("sends a structured selection answer for an option question", async () => {
    waitingRun({
      type: "user_request_input",
      question: "选择口径",
      required: true,
      selection_mode: "multiple",
      allow_custom: true,
      options: [
        { id: "gmv", label: "GMV" },
        { id: "roi", label: "ROI" },
      ],
    });
    await flush();

    const textarea = mounted.el.querySelector("textarea");
    textarea.value = "按季度看";
    textarea.dispatchEvent(new Event("input"));
    await flush();

    const optionButtons = () => [
      ...mounted.el.querySelectorAll(".request-option-btn"),
    ];
    optionButtons()
      .find((b) => b.textContent.includes("GMV"))
      .click();
    optionButtons()
      .find((b) => b.textContent.includes("ROI"))
      .click();
    await flush();

    buttonWithText("提交回复").click();
    await flush();

    expect(transport.sendMessage).toHaveBeenCalledTimes(1);
    const [content, options] = transport.sendMessage.mock.calls[0];
    expect(JSON.parse(options.payloadContent)).toEqual({
      response_type: "selection",
      selected_option_ids: ["gmv", "roi"],
      custom_response: "按季度看",
    });
    expect(content).toContain('选择："GMV"、"ROI"');
  });

  it("rejects free text when the question forbids custom answers", async () => {
    waitingRun({
      type: "user_request_input",
      question: "选择口径",
      required: true,
      selection_mode: "single",
      allow_custom: false,
      options: [{ id: "gmv", label: "GMV" }],
    });
    await flush();

    const send = buttonWithText("提交回复");
    expect(send.disabled).toBe(true);

    const textarea = mounted.el.querySelector("textarea");
    textarea.value = "随便写点什么";
    textarea.dispatchEvent(new Event("input"));
    await flush();
    // Text alone is not a valid answer when allow_custom is false.
    expect(send.disabled).toBe(true);

    [...mounted.el.querySelectorAll(".request-option-btn")]
      .find((b) => b.textContent.includes("GMV"))
      .click();
    await flush();
    expect(send.disabled).toBe(false);
  });

  it("offers skip only for an optional question and sends the skip sentinel", async () => {
    waitingRun({
      type: "user_request_input",
      question: "补充说明？",
      required: false,
      selection_mode: "single",
      allow_custom: true,
      options: [],
    });
    await flush();

    const skip = buttonWithText("跳过");
    expect(skip).toBeTruthy();
    skip.click();
    await flush();

    expect(transport.sendMessage).toHaveBeenCalledTimes(1);
    const [content, options] = transport.sendMessage.mock.calls[0];
    expect(content).toBe("跳过此问题");
    expect(JSON.parse(options.payloadContent)).toEqual({
      response_type: "skip",
    });
  });

  it("does not offer skip for a required question", async () => {
    waitingRun({
      type: "user_request_input",
      question: "选择口径",
      required: true,
      selection_mode: "single",
      allow_custom: false,
      options: [{ id: "gmv", label: "GMV" }],
    });
    await flush();

    expect(buttonWithText("跳过")).toBeUndefined();
  });

  it("accepts a supplement while a task is running", async () => {
    store.startRun("run_live");
    store.upsertRun({
      id: "run_live",
      sessionId: "sess_test",
      status: "running",
    });
    await flush();

    const textarea = mounted.el.querySelector("textarea");
    expect(textarea.disabled).toBe(false);
    expect(textarea.placeholder).toContain("补充");

    textarea.value = "只用毛利口径";
    textarea.dispatchEvent(new Event("input"));
    await flush();

    const send = buttonWithText("补充说明");
    expect(send).toBeTruthy();
    expect(send.disabled).toBe(false);
    send.click();
    await flush();

    expect(transport.sendMessage).toHaveBeenCalledTimes(1);
    expect(transport.sendMessage.mock.calls[0][0]).toBe("只用毛利口径");
  });

  it("offers an abandon action for a waiting run", async () => {
    waitingRun({
      type: "user_request_input",
      question: "选择口径",
      required: true,
      selection_mode: "single",
      allow_custom: false,
      options: [{ id: "gmv", label: "GMV" }],
    });
    await flush();

    const abandon = buttonWithText("放弃提问");
    expect(abandon).toBeTruthy();
    abandon.click();
    await flush();
    expect(transport.stop).toHaveBeenCalledTimes(1);
  });

  it("disables textarea when allow_custom is false while keeping submit usable after selection", async () => {
    waitingRun({
      type: "user_request_input",
      question: "选择口径",
      required: true,
      selection_mode: "single",
      allow_custom: false,
      options: [{ id: "gmv", label: "GMV" }],
    });
    await flush();

    const textarea = mounted.el.querySelector("textarea");
    expect(textarea.disabled).toBe(true);
    expect(textarea.placeholder).toContain("请从上方选项中选择");

    const send = buttonWithText("提交回复");
    expect(send).toBeTruthy();
    expect(send.disabled).toBe(true);

    [...mounted.el.querySelectorAll(".request-option-btn")]
      .find((b) => b.textContent.includes("GMV"))
      .click();
    await flush();
    expect(send.disabled).toBe(false);
  });

  it("opens the singleton data source modal via dataSourceStore", async () => {
    const dataSourceStore = useDataSourceStore();
    expect(dataSourceStore.modalOpen).toBe(false);

    buttonWithText("数据源").click();
    await flush();
    expect(dataSourceStore.modalOpen).toBe(true);
  });

  it("renders upstream schema.object for live session source tags and analysis_table_name for imported ones", async () => {
    const dataSourceStore = useDataSourceStore();
    dataSourceStore.sessionSources = [
      {
        source_object_key: "ds_live::public.orders",
        mode: "live",
        display_name: "Prod PG",
        upstream_schema: "public",
        upstream_object: "orders",
        analysis_table_name: "",
      },
      {
        source_object_key: "ds_csv::sales",
        mode: "snapshot",
        display_name: "sales.csv",
        analysis_table_name: "sales_tbl",
      },
    ];
    await flush();

    const tags = [...mounted.el.querySelectorAll(".source-tag .tag-name")].map(
      (el) => el.textContent.trim(),
    );
    expect(tags).toEqual(["public.orders", "sales_tbl"]);
  });
});
