import { ref, watch } from "vue";
import { useAgentStore } from "../stores/agent.js";
import { useDataSourceStore } from "../stores/datasource.js";
import { formatHttpErrorText } from "../utils/httpError.js";
import {
  applyRuntimeState,
  deserializeRunMessages,
  handleEvent,
} from "./runtimeEventDispatch.js";

const RECONNECT_BASE_DELAY_MS = 1000;
const RECONNECT_MAX_DELAY_MS = 30000;
const DEFAULT_REQUEST_TIMEOUT_MS = 30000;
const AUTH_EXEMPT_PATHS = new Set(["/api/auth/login", "/api/auth/register"]);

const connected = ref(false);
let eventSourceInstance = null;
let eventSourceSessionId = "";
let connectPromise = null;
let reconnectTimer = null;
let reconnectDelay = RECONNECT_BASE_DELAY_MS;
// Last SSE event id received for the current session; carried into manual
// reconnects as last_event_id so the server replays anything missed.
let lastEventId = "";
let watchedSessionStore = null;
let openSessionSeq = 0;
let openRunSeq = 0;

export function useAgentTransport() {
  const store = useAgentStore();
  const dataSourceStore = useDataSourceStore();

  bindSessionWatcher(store);

  function authHeaders() {
    return store.token ? { Authorization: `Bearer ${store.token}` } : {};
  }

  async function request(url, options = {}) {
    const { timeoutMs = DEFAULT_REQUEST_TIMEOUT_MS, defaultMessage, ...fetchOpts } =
      options;
    let controller = null;
    let timerId = null;
    if (!fetchOpts.signal && typeof AbortController !== "undefined" && timeoutMs > 0) {
      controller = new AbortController();
      fetchOpts.signal = controller.signal;
      timerId = setTimeout(() => controller.abort(), timeoutMs);
    }
    try {
      const res = await fetch(url, { credentials: "include", ...fetchOpts });
      if (!res.ok) {
        if (res.status === 401 && !AUTH_EXEMPT_PATHS.has(url)) {
          disconnect();
          store.logout();
        }
        const raw = await res.text().catch(() => "");
        throw new Error(
          formatHttpErrorText(raw, res.status, defaultMessage || "请求失败"),
        );
      }
      return res;
    } catch (err) {
      if (err?.name === "AbortError") {
        throw new Error("请求超时，请稍后重试");
      }
      throw err;
    } finally {
      if (timerId !== null) clearTimeout(timerId);
    }
  }

  function closeEventSource() {
    if (eventSourceInstance) {
      eventSourceInstance.close();
      eventSourceInstance = null;
    }
    eventSourceSessionId = "";
    connectPromise = null;
  }

  function scheduleReconnect() {
    if (reconnectTimer) return;
    const delay = reconnectDelay;
    reconnectDelay = Math.min(reconnectDelay * 2, RECONNECT_MAX_DELAY_MS);
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      if (!store.token || !store.sessionId) {
        store.setConnectionState("disconnected");
        return;
      }
      connect();
    }, delay);
  }

  async function verifyAuthAndReconnect() {
    const sessionBefore = store.sessionId;
    let unauthorized = false;
    try {
      const res = await fetch("/api/bootstrap?limit=1", {
        headers: authHeaders(),
        credentials: "include",
      });
      unauthorized = res.status === 401;
    } catch {
      unauthorized = false;
    }
    if (unauthorized) {
      disconnect();
      store.logout();
      return;
    }
    if (!store.token || store.sessionId !== sessionBefore) {
      return;
    }
    scheduleReconnect();
  }

  function connect() {
    if (!store.token) return Promise.reject(new Error("未登录"));
    if (!store.sessionId) return Promise.resolve(null);
    if (
      eventSourceInstance &&
      eventSourceSessionId === store.sessionId &&
      eventSourceInstance.readyState === EventSource.OPEN
    ) {
      return Promise.resolve(eventSourceInstance);
    }
    // Dedupe in-flight connects for the same session before tearing anything
    // down; closing the source first would leave the pending promise dangling.
    if (connectPromise && eventSourceSessionId === store.sessionId) {
      return connectPromise;
    }
    if (eventSourceInstance) closeEventSource();

    store.setConnectionState("connecting");
    connected.value = false;

    let url = `/api/sse?session_id=${encodeURIComponent(store.sessionId)}`;
    if (lastEventId) {
      url += `&last_event_id=${encodeURIComponent(lastEventId)}`;
    }
    const pending = new Promise((resolve, reject) => {
      const es = new EventSource(url);
      eventSourceInstance = es;
      eventSourceSessionId = store.sessionId;
      let opened = false;

      es.onopen = () => {
        opened = true;
        reconnectDelay = RECONNECT_BASE_DELAY_MS;
        connected.value = true;
        store.setConnectionState("connected");
        connectPromise = null;
        if (lastEventId) {
          // This open is a reconnect: replayed events already restore most
          // state, but run status persisted server-side is the source of
          // truth for isRunning.
          resyncSessionState().catch((err) => {
            console.error("重连后状态同步失败", err);
          });
        }
        resolve(es);
      };

      es.onmessage = (e) => {
        if (e.lastEventId) lastEventId = e.lastEventId;
        try {
          const data = JSON.parse(e.data);
          if (
            !data ||
            typeof data !== "object" ||
            typeof data.type !== "string"
          )
            throw new Error("事件不符合运行事件协议");
          handleEvent(data, store);
        } catch (err) {
          console.error("事件流消息解析失败", err);
        }
      };

      // Named events carry protocol-level signals rather than run events, so
      // they are bound separately from onmessage. The guard keeps minimal
      // EventSource implementations (and test doubles) working.
      const onNamedEvent = (name, handler) => {
        if (typeof es.addEventListener === "function")
          es.addEventListener(name, handler);
      };

      onNamedEvent("resync_required", () => {
        // The server could not locate our cursor, so replayed events cannot be
        // trusted to fill the gap. Reload state from the authoritative endpoint.
        lastEventId = "";
        resyncSessionState().catch((err) => {
          console.error("游标失效后重新同步失败", err);
        });
      });

      onNamedEvent("overflow", (e) => {
        // The server dropped events under backpressure and closes the stream.
        // Reconnect from the last acknowledged cursor so the gap is replayed.
        console.warn("事件流溢出，将重连补齐", e.data);
      });

      es.onerror = () => {
        connected.value = false;
        if (!opened) {
          closeEventSource();
          store.setConnectionState("disconnected");
          reject(new Error("事件流连接失败"));
          return;
        }
        store.setConnectionState("reconnecting");
        if (es.readyState === EventSource.CLOSED) {
          closeEventSource();
          verifyAuthAndReconnect();
        }
      };
    });

    connectPromise = pending;
    pending.catch(() => {
      if (connectPromise === pending) connectPromise = null;
    });
    return pending;
  }

  async function resyncSessionState() {
    const targetSessionId = store.sessionId;
    if (!targetSessionId) return;
    const res = await request(`/api/sessions/${targetSessionId}`, {
      headers: authHeaders(),
    });
    if (store.sessionId !== targetSessionId) return;
    const data = await res.json();
    store.setRuns(data.runs || []);
    const targetRunId = store.selectedRunId || store.activeRunId || "";
    applyRuntimeState(data.runtimeState, store, targetRunId);
    if (targetRunId) {
      await openRun(targetRunId).catch((err) => {
        console.warn("重连后补齐任务消息失败", err);
      });
    }
    const activeRun = store.getRun(store.activeRunId);
    if (
      activeRun &&
      ["completed", "failed", "cancelled"].includes(activeRun.status)
    ) {
      store.finishRun();
    }
  }

  function disconnect() {
    if (reconnectTimer) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    reconnectDelay = RECONNECT_BASE_DELAY_MS;
    lastEventId = "";
    closeEventSource();
    connected.value = false;
    store.setConnectionState("disconnected");
  }

  function bindSessionWatcher(currentStore) {
    if (watchedSessionStore === currentStore) return;
    watchedSessionStore = currentStore;
    watch(
      () => [currentStore.token, currentStore.sessionId],
      ([nextToken, nextSessionId]) => {
        if (!nextToken) {
          // Token cleared (logout): the event stream must not stay open.
          disconnect();
          return;
        }
        if (!nextSessionId) {
          disconnect();
          return;
        }
        if (eventSourceSessionId === nextSessionId && eventSourceInstance)
          return;
        disconnect();
        connect();
      },
    );
  }

  async function initializeApp() {
    store.setBootstrapState("loading");
    try {
      await bootstrap();
      connect().catch(err => console.warn('SSE initial connect failed, will retry:', err));
      store.setBootstrapState("idle");
    } catch (error) {
      store.setBootstrapState(
        "error",
        "无法连接工作区，请检查服务状态后重试。",
      );
      throw error;
    }
  }

  async function bootstrap() {
    if (!store.token) throw new Error("未登录");
    const res = await request("/api/bootstrap?limit=20&offset=0", {
      headers: authHeaders(),
    });
    const data = await res.json();
    store.setIdentity(data.user, data.workspace);
    store.setWorkspaces(data.workspaces);
    if (Array.isArray(data.sessions)) {
      store.setSessions(
        data.sessions,
        Boolean(data.sessions_has_more ?? data.has_more),
      );
    }
    if (data.session?.id) {
      store.setSession(data.session.id);
      await Promise.allSettled([
        dataSourceStore.fetchSessionSources(data.session.id),
        dataSourceStore.fetchWorkspaceDataSources(),
      ]);
      if (!Array.isArray(data.sessions)) {
        await loadSessions().catch((err) => {
          console.warn("加载会话列表失败", err);
        });
      }
      // Restore the latest conversation so a page reload shows history.
      if (data.runs?.length) {
        store.setRuns(data.runs || []);
        await restoreLatestRunMessages(data.runs);
        restoreActiveRunState(data.runs);
      }
    } else if (!Array.isArray(data.sessions)) {
      await loadSessions().catch((err) => {
        console.warn("加载会话列表失败", err);
      });
    }
  }

  function restoreActiveRunState(runs) {
    const latestRun = latestRunOf(runs || []);
    if (
      latestRun &&
      (latestRun.status === "running" || latestRun.status === "waiting_user_input")
    ) {
      store.activeRunId = latestRun.id;
      store.selectedRunId = latestRun.id;
      store.setRunning(latestRun.status === "running");
    }
  }

  async function login(email, password, workspaceId = "") {
    const res = await request("/api/auth/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ email, password, workspaceId }),
    });
    const data = await res.json();
    store.setToken(data.token);
    store.setIdentity(data.user, data.workspace);
    store.setWorkspaces(data.workspaces);
    store.resetAnalysis();
    store.setSessions([]);
    store.setBootstrapState("idle");
  }

  async function register(name, email, password, workspaceName) {
    const res = await request("/api/auth/register", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name, email, password, workspaceName }),
    });
    const data = await res.json();
    store.setToken(data.token);
    store.setIdentity(data.user, data.workspace);
    store.setWorkspaces(data.workspaces);
    store.resetAnalysis();
    store.setSessions([]);
    store.setBootstrapState("idle");
  }

  async function switchWorkspace(workspaceId) {
    const res = await request("/api/auth/switch-workspace", {
      method: "POST",
      headers: { "Content-Type": "application/json", ...authHeaders() },
      body: JSON.stringify({ workspaceId }),
    });
    const data = await res.json();
    disconnect();
    store.setToken(data.token);
    store.setWorkspace(data.workspace);
    store.resetAnalysis();
    store.setSessions([]);
    store.setBootstrapState("idle");
    await initializeApp();
  }

  async function createSession(options = {}) {
    const res = await request("/api/sessions", {
      method: "POST",
      headers: { "Content-Type": "application/json", ...authHeaders() },
      body: JSON.stringify({ title: options.title || "" }),
    });
    const data = await res.json();
    if (!data.session?.id) throw new Error("创建会话响应缺少会话 ID");
    store.setSession(data.session.id);
    store.upsertSession(data.session);
    return data.session;
  }

  async function ensureSession() {
    if (store.sessionId) return store.sessionId;
    const session = await createSession();
    return session.id;
  }

  async function sendMessage(content, options = {}) {
    const value = String(content || "").trim();
    const wireValue = String(options.payloadContent || value).trim();
    if (!value) return false;

    const sessionId = await ensureSession();
    const waitingRunId = store.activeRunId;
    const waitingRun = waitingRunId ? store.getRun(waitingRunId) : null;
    const isAnsweringUserRequest = waitingRun?.status === "waiting_user_input";

    store.setRunning(true);
    store.addMessage({
      type: "user",
      content: value,
      editContext: isAnsweringUserRequest ? null : options.editContext || null,
      turnContext: isAnsweringUserRequest ? null : options.turnContext || null,
    });

    try {
      if (isAnsweringUserRequest && waitingRunId) {
        await request(`/api/runs/${waitingRunId}/input`, {
          method: "POST",
          headers: { "Content-Type": "application/json", ...authHeaders() },
          body: JSON.stringify({ response: wireValue }),
        });
        // The resumed run does not re-emit run_started, so patch the local
        // status here — otherwise the waiting-input option chips stay
        // rendered for the whole resumed execution. SSE lifecycle events
        // arrive on a separate connection and can already have moved this
        // run to a terminal state before this fetch continuation runs; only
        // patch while the run is still locally waiting.
        if (store.getRun(waitingRunId)?.status === "waiting_user_input") {
          store.patchRun(waitingRunId, {
            status: "running",
            updatedAt: new Date().toISOString(),
          });
        }
      } else {
        const res = await request(`/api/sessions/${sessionId}/chat`, {
          method: "POST",
          headers: { "Content-Type": "application/json", ...authHeaders() },
          body: JSON.stringify({
            content: value,
            turnContext: options.turnContext,
            editContext: options.editContext,
          }),
        });
        const data = await res.json();
        if (data.status === "queued") {
          // A run is already active: this message is a supplement for it and
          // will be delivered at the next step instead of starting a new run.
          store.addMessage({
            type: "assistant_status",
            content: "补充已排队，将在当前任务的下一步生效。",
          });
          return true;
        }
        if (!data.run_id) throw new Error("启动任务响应缺少任务 ID");
        store.startRun(data.run_id);
        store.upsertRun({
          id: data.run_id,
          sessionId,
          status: "running",
          inputMessage: value,
          createdAt: new Date().toISOString(),
        });
      }
      return true;
    } catch (err) {
      // A rejected answer must not clear the active run: the server still holds
      // the question open, and dropping the local waiting state would strand
      // the user with no way to retry or to abandon it.
      if (!isAnsweringUserRequest) store.finishRun();
      store.setRunning(false);
      store.addMessage({
        type: "error",
        content: err instanceof Error ? err.message : "消息发送失败",
      });
      return false;
    }
  }

  async function stop() {
    if (!store.activeRunId) return;
    try {
      await request(`/api/runs/${store.activeRunId}/cancel`, {
        method: "POST",
        headers: authHeaders(),
      });
    } catch (err) {
      store.addMessage({
        type: "error",
        content: "停止任务失败",
      });
      console.error("停止任务失败", err);
    }
  }

  async function loadSessions({ append = false, limit = 20, offset } = {}) {
    const nextOffset =
      typeof offset === "number"
        ? offset
        : append
          ? store.sessions.length
          : 0;
    const params = new URLSearchParams({
      limit: String(limit),
      offset: String(nextOffset),
    });
    const res = await request(`/api/sessions?${params.toString()}`, {
      headers: authHeaders(),
    });
    const data = await res.json();
    const list = data.sessions || [];
    const hasMore = Boolean(data.has_more);
    if (append) {
      store.appendSessions(list, hasMore);
    } else {
      store.setSessions(list, hasMore);
    }
    return data;
  }

  async function fetchSessionRuns(sessionId, { limit = 50, offset = 0 } = {}) {
    if (!sessionId) return { runs: [], has_more: false };
    const params = new URLSearchParams({
      session_id: sessionId,
      limit: String(limit),
      offset: String(offset),
    });
    const res = await request(`/api/runs?${params.toString()}`, {
      headers: authHeaders(),
    });
    return await res.json();
  }

  async function openSession(sessionId) {
    const seq = ++openSessionSeq;
    const res = await request(`/api/sessions/${sessionId}`, {
      headers: authHeaders(),
    });
    if (seq !== openSessionSeq) return null;
    const data = await res.json();
    if (data.session?.id !== sessionId) throw new Error("会话响应与请求不一致");
    const switchingSessions = store.sessionId !== sessionId;
    if (switchingSessions) {
      // Switching sessions must not keep the previous session's chat on
      // screen; the latest run's messages load right below.
      store.setMessages([]);
      store.setSelectedRun("");
      store.finishRun();
    }
    store.setSession(data.session.id);
    store.setRuns(data.runs || []);
    const latestRun = latestRunOf(data.runs || []);
    applyRuntimeState(data.runtimeState, store, latestRun?.id || "");
    try {
      await dataSourceStore.fetchSessionSources(sessionId);
    } catch (err) {
      console.warn("加载会话数据源失败", err);
    }
    if (seq !== openSessionSeq) return null;
    await restoreLatestRunMessages(data.runs || []);
    if (seq !== openSessionSeq) return null;

    restoreActiveRunState(data.runs || []);
    return data.session;
  }

  function latestRunOf(runs) {
    if (!runs.length) return null;
    return [...runs].sort(
      (a, b) => new Date(b.createdAt || 0) - new Date(a.createdAt || 0),
    )[0];
  }

  // Opening a session or reloading the page should show the most recent
  // conversation instead of an empty chat; earlier runs stay reachable via
  // the run tree.
  async function restoreLatestRunMessages(runs) {
    const latest = latestRunOf(runs);
    if (!latest) return;
    try {
      await openRun(latest.id);
    } catch (err) {
      console.error("加载最近对话失败：", err);
      // An unexplained empty chat after a reload or session switch looks
      // broken; surface the failure so the user knows to retry.
      store.addMessage({
        type: "error",
        content: "加载最近对话失败，请刷新页面或从任务列表重新打开",
      });
    }
  }

  async function openRun(runId) {
    const seq = ++openRunSeq;
    const res = await request(`/api/runs/${runId}`, {
      headers: authHeaders(),
    });
    if (seq !== openRunSeq) return null;
    const data = await res.json();
    if (data.run?.id !== runId) throw new Error("任务响应与请求不一致");
    store.setSelectedRun(runId);
    store.setMessages(deserializeRunMessages(data.messages));
    applyRuntimeState(data.runtimeState, store, runId);
    return data.run;
  }

  async function logout() {
    // Revoke the bearer token and session cookie server-side before clearing
    // local state; a purely client-side logout would leave tokens valid.
    try {
      await request("/api/auth/logout", {
        method: "POST",
        headers: authHeaders(),
      });
    } catch (err) {
      console.error("服务端登出失败", err);
    }
    disconnect();
    store.logout();
  }

  async function renameSession(sessionId, title) {
    await request(`/api/sessions/${sessionId}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json", ...authHeaders() },
      body: JSON.stringify({ title }),
    });
    await loadSessions();
  }

  async function deleteSession(sessionId) {
    await request(`/api/sessions/${sessionId}`, {
      method: "DELETE",
      headers: authHeaders(),
    });
    const deletingCurrent = store.sessionId === sessionId;
    await loadSessions();
    if (deletingCurrent) {
      disconnect();
      store.resetAnalysis();
      if (store.sessions.length > 0) {
        await openSession(store.sessions[0].id);
      } else {
        store.addMessage({
          type: "assistant_status",
          content:
            "当前会话已删除。可直接在下方输入分析需求，或点击左侧「新建分析」创建新会话。",
        });
      }
    }
  }

  async function createNewSession() {
    disconnect();
    store.resetAnalysis();
    dataSourceStore.sessionSources = [];
    const session = await createSession();
    await connect().catch((err) => {
      console.warn("SSE connect on new session failed, will retry:", err);
    });
    return session;
  }

  return {
    connected,
    bootstrap,
    initializeApp,
    connect,
    login,
    register,
    switchWorkspace,
    loadSessions,
    fetchSessionRuns,
    openSession,
    openRun,
    disconnect,
    logout,
    sendMessage,
    stop,
    createNewSession,
    ensureSession,
    renameSession,
    deleteSession,
  };
}
