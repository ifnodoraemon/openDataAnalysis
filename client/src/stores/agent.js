import { defineStore } from "pinia";
import { computed, ref, shallowRef } from "vue";
import { useDataSourceStore } from "./datasource.js";

const MAX_MESSAGES = 5000;

export const useAgentStore = defineStore("agent", () => {
  const messages = shallowRef([]);
  const reportHTMLByRun = ref({});
  const isRunning = ref(false);
  const token = ref(localStorage.getItem("oda_token") || "");
  const sessionId = ref("");
  const activeRunId = ref("");
  const selectedRunId = ref("");
  const connectionState = ref("disconnected");
  const bootstrapState = ref("idle");
  const bootstrapError = ref("");
  const user = ref(null);
  const workspace = ref(null);
  const workspaces = ref([]);
  const sessions = ref([]);
  const sessionsHasMore = ref(false);
  const runs = shallowRef([]);
  const subgoals = ref([]);
  const memoryEntries = ref({});
  const reportQuote = ref(null);
  const reportEditState = ref(null);
  const reportSnapshotByRun = ref({});
  // 交给智能体处理的数据源请求（source_id + 文件名），由 InputBar 消费后清空
  const agentHandoff = ref(null);

  const reportHTML = computed(() => {
    const targetId = selectedRunId.value || activeRunId.value || "";
    if (
      targetId &&
      Object.prototype.hasOwnProperty.call(reportHTMLByRun.value, targetId)
    ) {
      return reportHTMLByRun.value[targetId] || "";
    }
    return reportHTMLByRun.value.__default__ || "";
  });

  const reportSnapshot = computed(() => {
    const targetId = selectedRunId.value || activeRunId.value || "";
    if (
      targetId &&
      Object.prototype.hasOwnProperty.call(reportSnapshotByRun.value, targetId)
    ) {
      return reportSnapshotByRun.value[targetId] || null;
    }
    return reportSnapshotByRun.value.__default__ || null;
  });

  function findRunById(items, runId) {
    for (const item of items || []) {
      if (item.id === runId) return item;
      const nested = findRunById(item.childRuns || [], runId);
      if (nested) return nested;
    }
    return null;
  }

  function patchRunInTree(items, runId, patch) {
    if (!items || !items.length) return items;
    let changed = false;
    const newItems = items.map((item) => {
      if (item.id === runId) {
        changed = true;
        return { ...item, ...patch };
      }
      if (item.childRuns?.length) {
        const nextChildren = patchRunInTree(item.childRuns, runId, patch);
        if (nextChildren !== item.childRuns) {
          changed = true;
          return { ...item, childRuns: nextChildren };
        }
      }
      return item;
    });
    return changed ? newItems : items;
  }

  function replaceRunInTree(items, nextRun) {
    if (!items || !items.length) return items;
    let changed = false;
    const newItems = items.map((item) => {
      if (item.id === nextRun.id) {
        changed = true;
        return { ...item, ...nextRun };
      }
      if (item.childRuns?.length) {
        const nextChildren = replaceRunInTree(item.childRuns, nextRun);
        if (nextChildren !== item.childRuns) {
          changed = true;
          return { ...item, childRuns: nextChildren };
        }
      }
      return item;
    });
    return changed ? newItems : items;
  }

  function setChildRunsInTree(items, parentRunId, childRuns) {
    if (!items || !items.length) return items;
    let changed = false;
    const newItems = items.map((item) => {
      if (item.id === parentRunId) {
        changed = true;
        return { ...item, childRuns: childRuns || [] };
      }
      if (item.childRuns?.length) {
        const nextChildren = setChildRunsInTree(
          item.childRuns,
          parentRunId,
          childRuns,
        );
        if (nextChildren !== item.childRuns) {
          changed = true;
          return { ...item, childRuns: nextChildren };
        }
      }
      return item;
    });
    return changed ? newItems : items;
  }

  function insertRunUnderParent(items, parentRunId, run) {
    if (!items || !items.length) return items;
    let changed = false;
    const newItems = items.map((item) => {
      if (item.id === parentRunId) {
        changed = true;
        const existingChildren = item.childRuns || [];
        return { ...item, childRuns: [...existingChildren, run] };
      }
      if (item.childRuns?.length) {
        const nextChildren = insertRunUnderParent(
          item.childRuns,
          parentRunId,
          run,
        );
        if (nextChildren !== item.childRuns) {
          changed = true;
          return { ...item, childRuns: nextChildren };
        }
      }
      return item;
    });
    return changed ? newItems : items;
  }

  let _msgSeq = 0;

  function addMessage(msg) {
    const newMsg = {
      ...msg,
      id: `msg_${Date.now()}_${++_msgSeq}`,
      timestamp: new Date().toLocaleTimeString(),
    };
    let nextMessages = [...messages.value, newMsg];
    if (nextMessages.length > MAX_MESSAGES) {
      nextMessages = nextMessages.slice(-MAX_MESSAGES);
    }
    messages.value = nextMessages;
  }

  function updateReport(html, runId = "", snapshot = undefined) {
    const key = runId || selectedRunId.value || activeRunId.value || "__default__";
    reportHTMLByRun.value = {
      ...reportHTMLByRun.value,
      [key]: html || "",
    };
    if (snapshot !== undefined) {
      reportSnapshotByRun.value = {
        ...reportSnapshotByRun.value,
        [key]: snapshot && typeof snapshot === "object" ? snapshot : null,
      };
    }
  }

  function getReportHTML(runId = "") {
    if (!runId) return reportHTML.value;
    return reportHTMLByRun.value[runId] || "";
  }

  function getReportSnapshot(runId = "") {
    if (!runId) return reportSnapshot.value;
    return reportSnapshotByRun.value[runId] || null;
  }

  function setReportQuote(quote) {
    if (!quote || !String(quote.selectionText || "").trim()) {
      reportQuote.value = null;
      return;
    }
    reportQuote.value = {
      scopeKind: quote.scopeKind || "",
      targetRunId: quote.targetRunId || "",
      blockId: quote.blockId || "",
      blockLabel: quote.blockLabel || "",
      selectionText: String(quote.selectionText || "").trim(),
      selectionStart: Number.isInteger(quote.selectionStart)
        ? quote.selectionStart
        : null,
      selectionEnd: Number.isInteger(quote.selectionEnd)
        ? quote.selectionEnd
        : null,
      selectionRangeSet: quote.selectionRangeSet === true,
    };
  }

  function clearReportQuote() {
    reportQuote.value = null;
  }

  function setReportEditState(state) {
    if (!state || state.active !== true || !state.editContext) {
      reportEditState.value = null;
      reportQuote.value = null;
      return;
    }
    reportEditState.value = {
      active: true,
      scopeKind: state.scopeKind || "",
      editContext: { ...state.editContext },
    };
    if (
      !isRunning.value &&
      state.scopeKind === "partial_selection" &&
      String(state.editContext.selectionText || "").trim()
    ) {
      setReportQuote(state.editContext);
      return;
    }
    reportQuote.value = null;
  }

  function setRunning(val) {
    isRunning.value = val;
  }

  function setSession(id) {
    sessionId.value = id;
  }

  function setSelectedRun(runId) {
    selectedRunId.value = runId || "";
  }

  function setIdentity(nextUser, nextWorkspace) {
    user.value = nextUser;
    workspace.value = nextWorkspace;
  }

  function setWorkspace(nextWorkspace) {
    workspace.value = nextWorkspace;
  }

  function setToken(nextToken) {
    token.value = nextToken || "";
    if (nextToken) {
      localStorage.setItem("oda_token", nextToken);
    } else {
      localStorage.removeItem("oda_token");
    }
  }

  function setWorkspaces(items) {
    workspaces.value = items || [];
  }

  function setSessions(items, hasMore = false) {
    sessions.value = items || [];
    sessionsHasMore.value = Boolean(hasMore);
  }

  function appendSessions(items, hasMore = false) {
    const existingIds = new Set(sessions.value.map((s) => s.id));
    const additions = (items || []).filter((s) => s?.id && !existingIds.has(s.id));
    sessions.value = [...sessions.value, ...additions];
    sessionsHasMore.value = Boolean(hasMore);
  }

  function upsertSession(session) {
    if (!session?.id) return;
    const index = sessions.value.findIndex((item) => item.id === session.id);
    if (index >= 0) {
      sessions.value.splice(index, 1, { ...sessions.value[index], ...session });
      return;
    }
    sessions.value.unshift(session);
  }

  function upsertRun(run) {
    if (!run?.id) return;
    if (findRunById(runs.value, run.id)) {
      runs.value = replaceRunInTree(runs.value, run);
      return;
    }
    if (run.parentRunId && findRunById(runs.value, run.parentRunId)) {
      runs.value = insertRunUnderParent(runs.value, run.parentRunId, run);
      return;
    }
    runs.value = [run, ...runs.value];
  }

  function setRuns(items) {
    runs.value = items || [];
  }

  function setRunChildren(parentRunId, items) {
    if (!parentRunId) return;
    runs.value = setChildRunsInTree(runs.value, parentRunId, items || []);
  }

  function updateActiveRunStatus(status) {
    if (activeRunId.value) {
      const activeRun = getRun(activeRunId.value);
      if (activeRun) {
        runs.value = replaceRunInTree(runs.value, { ...activeRun, status });
      }
    }
  }

  function patchRun(runId, patch) {
    if (!runId) return false;
    if (!findRunById(runs.value, runId)) return false;
    runs.value = patchRunInTree(runs.value, runId, patch);
    return true;
  }

  function appendRunPreview(runId, preview, limit = 3) {
    if (!runId || !preview?.summary) return false;
    const run = findRunById(runs.value, runId);
    if (!run) return false;
    const nextPreview = [...(run.previewMessages || []), preview].slice(-limit);
    runs.value = patchRunInTree(runs.value, runId, {
      previewMessages: nextPreview,
      updatedAt: new Date().toISOString(),
    });
    return true;
  }

  function getRun(runId) {
    if (!runId) return null;
    return findRunById(runs.value, runId);
  }

  function setMessages(items) {
    messages.value = items || [];
  }

  function setSubgoals(items) {
    subgoals.value = items || [];
  }

  function setMemoryEntries(items) {
    memoryEntries.value = items || {};
  }

  function setConnectionState(state) {
    connectionState.value = state;
  }

  function setBootstrapState(state, error = "") {
    bootstrapState.value = state;
    bootstrapError.value = error;
  }

  function startRun(runId) {
    activeRunId.value = runId;
    selectedRunId.value = runId;
    isRunning.value = true;
  }

  function finishRun(runId = "") {
    if (!runId || !activeRunId.value || activeRunId.value === runId) {
      activeRunId.value = "";
      isRunning.value = false;
    }
  }

  function resetAnalysis() {
    messages.value = [];
    reportHTMLByRun.value = {};
    reportSnapshotByRun.value = {};
    isRunning.value = false;
    activeRunId.value = "";
    selectedRunId.value = "";
    sessionId.value = "";
    runs.value = [];
    subgoals.value = [];
    memoryEntries.value = {};
    reportQuote.value = null;
    reportEditState.value = null;
    agentHandoff.value = null;
    try {
      useDataSourceStore().$reset();
    } catch { /* datasource store may not be initialized yet */ }
  }

  function logout() {
    setToken("");
    user.value = null;
    workspace.value = null;
    workspaces.value = [];
    sessions.value = [];
    sessionsHasMore.value = false;
    agentHandoff.value = null;
    resetAnalysis();
    connectionState.value = "disconnected";
    bootstrapState.value = "idle";
    bootstrapError.value = "";
    _msgSeq = 0;
  }

  return {
    messages,
    reportHTML,
    reportHTMLByRun,
    reportSnapshot,
    reportSnapshotByRun,
    isRunning,
    token,
    sessionId,
    activeRunId,
    selectedRunId,
    connectionState,
    bootstrapState,
    bootstrapError,
    user,
    workspace,
    workspaces,
    sessions,
    sessionsHasMore,
    runs,
    subgoals,
    memoryEntries,
    reportQuote,
    reportEditState,
    agentHandoff,
    addMessage,
    updateReport,
    getReportHTML,
    getReportSnapshot,
    setReportQuote,
    clearReportQuote,
    setReportEditState,
    setRunning,
    setSession,
    setSelectedRun,
    setIdentity,
    setWorkspace,
    setToken,
    setWorkspaces,
    setSessions,
    appendSessions,
    upsertSession,
    upsertRun,
    updateActiveRunStatus,
    setRuns,
    setRunChildren,
    patchRun,
    appendRunPreview,
    getRun,
    setMessages,
    setSubgoals,
    setMemoryEntries,
    setConnectionState,
    setBootstrapState,
    startRun,
    finishRun,
    resetAnalysis,
    logout,
  };
});
