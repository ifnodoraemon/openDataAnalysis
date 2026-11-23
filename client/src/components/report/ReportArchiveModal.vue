<template>
  <div v-if="open" class="modal-overlay" @click.self="$emit('close')">
    <div
      class="modal-card"
      role="dialog"
      aria-modal="true"
      aria-labelledby="archive-modal-title"
    >
      <div class="modal-header">
        <div class="header-title">
          <h2 id="archive-modal-title">📜 分析报告归档</h2>
          <span class="count-pill">{{ filteredEntries.length }}</span>
        </div>
        <button
          type="button"
          class="close-btn"
          aria-label="关闭报告归档"
          @click="$emit('close')"
        >
          ✕
        </button>
      </div>

      <div class="search-row">
        <input
          v-model="query"
          type="text"
          class="search-input"
          placeholder="搜索报告标题、会话或任务 ID..."
        />
        <span v-if="loadingSessions" class="sync-hint">正在检索历史会话报告...</span>
      </div>

      <div class="archive-list">
        <div v-if="filteredEntries.length === 0" class="empty-state">
          <p v-if="loadingSessions">正在加载历史报告...</p>
          <p v-else>暂无已生成的历史报告。</p>
        </div>

        <button
          v-for="item in filteredEntries"
          :key="item.runId"
          type="button"
          class="archive-item"
          :class="{ active: item.runId === store.selectedRunId }"
          :disabled="openingRunId === item.runId"
          @click="openArchivedReport(item)"
        >
          <div class="item-main">
            <span class="item-title">{{ item.title }}</span>
            <span class="item-meta">
              <span>{{ item.sessionTitle }}</span>
              <span v-if="item.author">· {{ item.author }}</span>
              <span v-if="item.updatedAt">· {{ formatTime(item.updatedAt) }}</span>
            </span>
          </div>
          <span class="item-action">
            {{ openingRunId === item.runId ? "打开中..." : "查看" }}
          </span>
        </button>
      </div>

      <div v-if="errorMsg" class="error-banner">{{ errorMsg }}</div>

      <div class="modal-footer">
        <button type="button" class="btn-default" @click="$emit('close')">
          关闭
        </button>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useAgentStore } from "../../stores/agent.js";
import { useAgentTransport } from "../../composables/useAgentTransport.js";

const props = defineProps({
  open: { type: Boolean, default: false },
});
const emit = defineEmits(["close", "opened"]);

const store = useAgentStore();
const { fetchSessionRuns, openSession, openRun } = useAgentTransport();

const query = ref("");
const loadingSessions = ref(false);
const openingRunId = ref("");
const errorMsg = ref("");
const remoteRunsBySession = ref({});

function collectReportRuns(runs, session, out) {
  for (const run of runs || []) {
    if (!run?.id) continue;
    const hasReport = Boolean(
      run.report || run.reportFileId || store.reportHTMLByRun?.[run.id],
    );
    if (hasReport) {
      out.push({
        runId: run.id,
        sessionId: session.id,
        sessionTitle: session.title || session.id,
        title: run.report?.title || run.summary || run.inputMessage || run.id,
        author: run.report?.author || "",
        updatedAt: run.updatedAt || run.createdAt || session.lastSeenAt || "",
      });
    }
    if (Array.isArray(run.childRuns) && run.childRuns.length > 0) {
      collectReportRuns(run.childRuns, session, out);
    }
  }
}

const allEntries = computed(() => {
  const entries = [];
  const seenRunIds = new Set();
  const sessionMap = new Map(
    (store.sessions || []).map((s) => [s.id, s]),
  );

  // Current active session runs from store
  if (store.sessionId) {
    const activeSess = sessionMap.get(store.sessionId) || {
      id: store.sessionId,
      title: store.sessionId,
    };
    const currentEntries = [];
    collectReportRuns(store.runs || [], activeSess, currentEntries);
    for (const item of currentEntries) {
      if (!seenRunIds.has(item.runId)) {
        seenRunIds.add(item.runId);
        entries.push(item);
      }
    }
  }

  // Other loaded sessions' runs fetched when archive opens
  for (const session of store.sessions || []) {
    if (!session?.id || session.id === store.sessionId) continue;
    const runs = remoteRunsBySession.value[session.id] || [];
    const sessionEntries = [];
    collectReportRuns(runs, session, sessionEntries);
    for (const item of sessionEntries) {
      if (!seenRunIds.has(item.runId)) {
        seenRunIds.add(item.runId);
        entries.push(item);
      }
    }
  }

  return entries.sort(
    (a, b) => new Date(b.updatedAt || 0) - new Date(a.updatedAt || 0),
  );
});

const filteredEntries = computed(() => {
  const q = query.value.trim().toLowerCase();
  if (!q) return allEntries.value;
  return allEntries.value.filter(
    (item) =>
      item.title.toLowerCase().includes(q) ||
      item.sessionTitle.toLowerCase().includes(q) ||
      item.runId.toLowerCase().includes(q),
  );
});

function formatTime(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleString();
}

async function loadCrossSessionReports() {
  const otherSessions = (store.sessions || []).filter(
    (s) => s?.id && s.id !== store.sessionId,
  );
  if (otherSessions.length === 0) return;
  loadingSessions.value = true;
  try {
    const nextMap = { ...remoteRunsBySession.value };
    await Promise.allSettled(
      otherSessions.slice(0, 20).map(async (session) => {
        const data = await fetchSessionRuns(session.id, { limit: 50, offset: 0 });
        nextMap[session.id] = data?.runs || [];
      }),
    );
    remoteRunsBySession.value = nextMap;
  } finally {
    loadingSessions.value = false;
  }
}

async function openArchivedReport(item) {
  if (!item?.runId) return;
  errorMsg.value = "";
  openingRunId.value = item.runId;
  try {
    if (item.sessionId && item.sessionId !== store.sessionId) {
      await openSession(item.sessionId);
    }
    await openRun(item.runId);
    emit("opened");
    emit("close");
  } catch (err) {
    errorMsg.value = err?.message || "打开历史报告失败";
  } finally {
    openingRunId.value = "";
  }
}

function handleKeydown(event) {
  if (event.key === "Escape" && props.open) {
    emit("close");
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) {
      errorMsg.value = "";
      window.addEventListener("keydown", handleKeydown);
      void loadCrossSessionReports();
    } else {
      window.removeEventListener("keydown", handleKeydown);
    }
  },
);

onBeforeUnmount(() => {
  window.removeEventListener("keydown", handleKeydown);
});
</script>

<style scoped>
.modal-overlay {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  backdrop-filter: blur(4px);
  z-index: 1000;
  display: grid;
  place-items: center;
  padding: 16px;
}

.modal-card {
  width: min(640px, 100%);
  max-height: 82vh;
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 16px;
  padding: 22px;
  box-shadow: 0 20px 50px rgba(0, 0, 0, 0.15);
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.modal-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.header-title {
  display: flex;
  align-items: center;
  gap: 8px;
}

.modal-header h2 {
  font-size: 1.15rem;
  font-weight: 600;
  color: var(--text-main);
}

.count-pill {
  font-size: 0.72rem;
  font-weight: 700;
  background: var(--primary-glow);
  color: var(--primary-blue);
  padding: 2px 8px;
  border-radius: 999px;
}

.close-btn {
  background: transparent;
  border: none;
  font-size: 1.2rem;
  color: var(--text-muted);
  cursor: pointer;
}

.search-row {
  display: flex;
  align-items: center;
  gap: 10px;
}

.search-input {
  flex: 1;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: var(--bg-input);
  color: var(--text-main);
  padding: 8px 12px;
  font-size: 0.85rem;
  outline: none;
}

.sync-hint {
  font-size: 0.75rem;
  color: var(--text-muted);
  white-space: nowrap;
}

.archive-list {
  flex: 1;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-height: 200px;
}

.empty-state {
  padding: 40px 16px;
  text-align: center;
  color: var(--text-muted);
  font-size: 0.88rem;
}

.archive-item {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 14px;
  border-radius: 10px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-app);
  cursor: pointer;
  text-align: left;
  transition: all var(--transition-fast);
}

.archive-item:hover:not(:disabled) {
  border-color: var(--primary-blue);
  background: var(--bg-card-hover);
}

.archive-item.active {
  border-color: var(--primary-blue);
  background: rgba(37, 99, 235, 0.06);
}

.item-main {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.item-title {
  font-size: 0.9rem;
  font-weight: 600;
  color: var(--text-main);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.item-meta {
  font-size: 0.75rem;
  color: var(--text-muted);
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.item-action {
  font-size: 0.78rem;
  font-weight: 600;
  color: var(--primary-blue);
  flex-shrink: 0;
}

.error-banner {
  background: #fef2f2;
  color: #b91c1c;
  padding: 8px 12px;
  border-radius: 8px;
  font-size: 0.82rem;
}

.modal-footer {
  display: flex;
  justify-content: flex-end;
}

.btn-default {
  padding: 8px 16px;
  background: var(--bg-card-hover);
  color: var(--text-main);
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  cursor: pointer;
}
</style>
