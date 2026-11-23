global.localStorage = {
  getItem: () => null,
  setItem: () => {},
  removeItem: () => {},
  clear: () => {},
};

import { setActivePinia, createPinia } from "pinia";
import { useAgentTransport } from "./useAgentTransport";
import { useAgentStore } from "../stores/agent";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";

function flush(ms = 5) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

describe("useAgentTransport", () => {
  let originalEventSource;

  beforeEach(() => {
    setActivePinia(createPinia());
    originalEventSource = global.EventSource;
  });

  afterEach(() => {
    try {
      const { disconnect } = useAgentTransport();
      disconnect();
    } catch {}
    global.EventSource = originalEventSource;
    global.fetch = undefined;
    vi.restoreAllMocks();
  });

  it("connects to the canonical event stream", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("sess-1");
    store.setMessages([]);

    class MockEventSource {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      constructor(url) {
        this.url = url;
        this.readyState = 1; // OPEN
        setTimeout(() => this.onopen?.(), 1);
      }
      close() {}
    }

    global.EventSource = MockEventSource;
    const { connect } = useAgentTransport();
    await connect();

    expect(store.connectionState).toBe("connected");
  });

  it("rebinds the event stream when the session changes", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("sess-1");

    const sources = [];
    class MockEventSource {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      constructor(url) {
        this.url = url;
        this.readyState = 1;
        this.closed = false;
        sources.push(this);
        setTimeout(() => this.onopen?.(), 1);
      }
      close() {
        this.closed = true;
      }
    }

    global.EventSource = MockEventSource;
    const { connect } = useAgentTransport();
    await connect();

    expect(sources).toHaveLength(1);
    expect(sources[0].url).toBe("/api/sse?session_id=sess-1");

    store.setSession("sess-2");
    await flush();

    expect(sources[0].closed).toBe(true);
    expect(sources).toHaveLength(2);
    expect(sources[1].url).toBe("/api/sse?session_id=sess-2");
    expect(store.connectionState).toBe("connected");
  });

  it("does not open the event stream without a session", async () => {
    const store = useAgentStore();
    store.setToken("test-token");

    let constructed = 0;
    class MockEventSource {
      constructor() {
        constructed += 1;
      }
      close() {}
    }

    global.EventSource = MockEventSource;
    const { connect } = useAgentTransport();
    const result = await connect();

    expect(result).toBeNull();
    expect(constructed).toBe(0);
    expect(store.connectionState).toBe("disconnected");
  });

  it("reconnects with backoff after a permanent stream failure", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("sess-1");

    const sources = [];
    class FlakyEventSource {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      constructor(url) {
        this.url = url;
        this.readyState = 1;
        sources.push(this);
        setTimeout(() => this.onopen?.(), 1);
        if (sources.length === 1) {
          setTimeout(() => {
            this.readyState = 2;
            this.onerror?.();
          }, 3);
        }
      }
      close() {}
    }

    global.EventSource = FlakyEventSource;
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({}),
    });

    const { connect } = useAgentTransport();
    await connect();
    expect(store.connectionState).toBe("connected");

    await flush(20);
    expect(store.connectionState).toBe("reconnecting");

    await flush(1300);
    expect(sources.length).toBeGreaterThanOrEqual(2);
    expect(store.connectionState).toBe("connected");
  }, 5000);

  it("logs out when the auth probe reports 401 after a stream failure", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("sess-1");

    class FlakyEventSource {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      constructor() {
        this.readyState = 1;
        setTimeout(() => this.onopen?.(), 1);
        setTimeout(() => {
          this.readyState = 2;
          this.onerror?.();
        }, 3);
      }
      close() {}
    }

    global.EventSource = FlakyEventSource;
    global.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 401,
      text: async () => "登录凭证无效或已过期",
    });

    const { connect } = useAgentTransport();
    await connect();

    await flush(20);
    expect(store.token).toBe("");
    expect(store.connectionState).toBe("disconnected");
  }, 5000);

  it("records the exact run id returned by chat", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("sess-1");
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ status: "started", run_id: "run-1" }),
    });

    const { sendMessage } = useAgentTransport();
    expect(await sendMessage("分析上传的数据")).toBe(true);
    expect(store.activeRunId).toBe("run-1");
    expect(store.selectedRunId).toBe("run-1");
    expect(store.getRun("run-1")).toMatchObject({
      id: "run-1",
      sessionId: "sess-1",
      status: "running",
    });
  });

  it("rejects an initial event stream failure", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("sess-1");

    class FailedEventSource {
      constructor() {
        setTimeout(() => this.onerror?.(), 1);
      }
      close() {}
    }

    global.EventSource = FailedEventSource;
    const { connect } = useAgentTransport();
    await expect(connect()).rejects.toThrow("事件流连接失败");
    expect(store.connectionState).toBe("disconnected");
  });

  it("does not regress a run status that SSE already advanced past waiting", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("sess-1");
    store.setMessages([]);

    // A run waiting for user input (option chips visible).
    store.startRun("run-1");
    store.upsertRun({
      id: "run-1",
      sessionId: "sess-1",
      status: "waiting_user_input",
      createdAt: new Date().toISOString(),
    });

    // Slow POST /runs/run-1/input so the SSE event can land first.
    let resolveInput;
    global.fetch = vi.fn((url) => {
      if (String(url).includes("/api/runs/run-1/input")) {
        return new Promise((resolve) => {
          resolveInput = resolve;
        });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });

    const { sendMessage } = useAgentTransport();
    const sent = sendMessage("选项 A");
    // Let the input POST actually go out before the SSE event lands —
    // the race being guarded is "SSE advances the run after the POST was
    // sent but before its response is processed".
    await flush(1);

    // The SSE lifecycle event (separate connection) completes the run
    // before the fetch continuation runs.
    store.patchRun("run-1", { status: "completed" });
    await flush();

    resolveInput({ ok: true, json: async () => ({}), text: async () => "" });
    await sent;
    await flush();

    // The local "running" patch must not overwrite the newer terminal
    // status; otherwise the run is displayed as running forever.
    expect(store.getRun("run-1")?.status).toBe("completed");
  });

  it("queues a supplement when a run is already active", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("sess-1");
    store.setMessages([]);
    store.startRun("run-1");
    store.upsertRun({ id: "run-1", sessionId: "sess-1", status: "running" });

    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      status: 202,
      json: async () => ({ status: "queued", run_id: "run-1" }),
      text: async () => "",
    });

    const { sendMessage } = useAgentTransport();
    expect(await sendMessage("只用毛利口径")).toBe(true);

    // The supplement targets the running task; no second run is started.
    expect(store.activeRunId).toBe("run-1");
    expect(store.getRun("run-1")?.status).toBe("running");
    const ack = store.messages.find((m) => m.type === "assistant_status");
    expect(ack?.content).toContain("已排队");
  });

  it("keeps a rejected answer retryable instead of clearing the waiting run", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("sess-1");
    store.setMessages([]);
    store.startRun("run-1");
    store.upsertRun({
      id: "run-1",
      sessionId: "sess-1",
      status: "waiting_user_input",
    });

    // The server rejects the answer (e.g. it is no longer waiting for this run).
    global.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 400,
      text: async () => "恢复任务失败",
    });

    const { sendMessage } = useAgentTransport();
    expect(await sendMessage('选择："批准"')).toBe(false);

    // The question is still open server-side, so the client must stay in the
    // waiting state: otherwise the option chips and the abandon action vanish
    // and the only recovery is a page reload.
    expect(store.activeRunId).toBe("run-1");
    expect(store.getRun("run-1")?.status).toBe("waiting_user_input");
    expect(store.isRunning).toBe(false);
  });

  it("keeps bootstrap resilient when data source fetches fail and restores active waiting run", async () => {
    const store = useAgentStore();
    store.setToken("test-token");

    global.EventSource = class {
      constructor() {
        setTimeout(() => this.onopen?.(), 1);
      }
      close() {}
    };

    global.fetch = vi.fn(async (url) => {
      const u = String(url);
      if (u.startsWith("/api/bootstrap")) {
        return {
          ok: true,
          json: async () => ({
            user: { id: "u1", name: "Alice", email: "a@example.com" },
            workspace: { id: "w1", name: "Demo" },
            workspaces: [{ id: "w1", name: "Demo" }],
            sessions: [{ id: "sess-1", title: "Session 1" }],
            sessions_has_more: true,
            session: { id: "sess-1", title: "Session 1" },
            runs: [
              {
                id: "run-wait",
                sessionId: "sess-1",
                status: "waiting_user_input",
                createdAt: "2026-11-20T00:00:00Z",
              },
            ],
          }),
        };
      }
      if (u.includes("/sources") || u.includes("/api/data-sources")) {
        return { ok: false, status: 500, text: async () => "db error" };
      }
      if (u.includes("/api/runs/run-wait")) {
        return {
          ok: true,
          json: async () => ({
            run: { id: "run-wait", status: "waiting_user_input" },
            messages: [],
            runtimeState: {},
          }),
        };
      }
      throw new Error(`unexpected fetch: ${u}`);
    });

    const { bootstrap } = useAgentTransport();
    await bootstrap();

    expect(store.sessionId).toBe("sess-1");
    expect(store.sessionsHasMore).toBe(true);
    expect(store.activeRunId).toBe("run-wait");
    expect(store.selectedRunId).toBe("run-wait");
    expect(store.isRunning).toBe(false);
  });

  it("does not fail initializeApp when initial SSE connect fails", async () => {
    const store = useAgentStore();
    store.setToken("test-token");

    global.EventSource = class {
      constructor() {
        setTimeout(() => this.onerror?.(), 1);
      }
      close() {}
    };

    global.fetch = vi.fn(async (url) => {
      const u = String(url);
      if (u.startsWith("/api/bootstrap")) {
        return {
          ok: true,
          json: async () => ({
            user: { id: "u1", name: "Alice" },
            workspace: { id: "w1", name: "Demo" },
            workspaces: [],
            sessions: [],
            session: null,
            runs: [],
          }),
        };
      }
      return { ok: true, text: async () => "{}", json: async () => ({}) };
    });

    const { initializeApp } = useAgentTransport();
    await initializeApp();
    expect(store.bootstrapState).toBe("idle");
  });

  it("guards openSession against stale out-of-order responses", async () => {
    const store = useAgentStore();
    store.setToken("test-token");

    let resolveSess1;
    let resolveSess2;
    global.EventSource = class {
      constructor() {
        setTimeout(() => this.onopen?.(), 1);
      }
      close() {}
    };

    global.fetch = vi.fn((url) => {
      const u = String(url);
      if (u === "/api/sessions/s1") {
        return new Promise((resolve) => {
          resolveSess1 = resolve;
        });
      }
      if (u === "/api/sessions/s2") {
        return new Promise((resolve) => {
          resolveSess2 = resolve;
        });
      }
      if (u.includes("/sources")) {
        return Promise.resolve({
          ok: true,
          text: async () => JSON.stringify({ sources: [] }),
        });
      }
      throw new Error(`unexpected fetch: ${u}`);
    });

    const { openSession } = useAgentTransport();
    const p1 = openSession("s1");
    const p2 = openSession("s2");

    resolveSess2({
      ok: true,
      json: async () => ({
        session: { id: "s2", title: "Second" },
        runs: [],
        runtimeState: {},
      }),
    });
    await p2;
    expect(store.sessionId).toBe("s2");

    // Stale s1 arrives later and must be ignored.
    resolveSess1({
      ok: true,
      json: async () => ({
        session: { id: "s1", title: "First" },
        runs: [],
        runtimeState: {},
      }),
    });
    await p1;
    expect(store.sessionId).toBe("s2");
  });

  it("switches to next available session after deleting current session and supports paginated loadSessions", async () => {
    const store = useAgentStore();
    store.setToken("test-token");
    store.setSession("s1");

    global.EventSource = class {
      constructor() {
        setTimeout(() => this.onopen?.(), 1);
      }
      close() {}
    };

    let deleted = false;
    global.fetch = vi.fn(async (url, opts) => {
      const u = String(url);
      if (u === "/api/sessions/s1" && opts?.method === "DELETE") {
        deleted = true;
        return { ok: true, json: async () => ({}) };
      }
      if (u.startsWith("/api/sessions?limit=20&offset=0")) {
        return {
          ok: true,
          json: async () => ({
            sessions: deleted
              ? [{ id: "s2", title: "Session 2" }]
              : [
                  { id: "s1", title: "Session 1" },
                  { id: "s2", title: "Session 2" },
                ],
            has_more: true,
          }),
        };
      }
      if (u.startsWith("/api/sessions?limit=20&offset=1")) {
        return {
          ok: true,
          json: async () => ({
            sessions: [{ id: "s3", title: "Session 3" }],
            has_more: false,
          }),
        };
      }
      if (u === "/api/sessions/s2") {
        return {
          ok: true,
          json: async () => ({
            session: { id: "s2", title: "Session 2" },
            runs: [],
            runtimeState: {},
          }),
        };
      }
      if (u.includes("/sources")) {
        return { ok: true, text: async () => JSON.stringify({ sources: [] }) };
      }
      throw new Error(`unexpected fetch: ${u}`);
    });

    const { deleteSession, loadSessions } = useAgentTransport();
    await deleteSession("s1");
    expect(store.sessionId).toBe("s2");
    expect(store.sessionsHasMore).toBe(true);

    await loadSessions({ append: true });
    expect(store.sessions.map((s) => s.id)).toEqual(["s2", "s3"]);
    expect(store.sessionsHasMore).toBe(false);
  });
});
