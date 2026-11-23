<template>
  <aside class="history-panel">
    <!-- Panel Header: Title & New Analysis Button -->
    <div class="panel-header">
      <div class="header-title-row">
        <span class="panel-title">历史分析对话</span>
        <span class="count-pill">{{ sessions.length }}</span>
      </div>

      <button type="button" class="btn-new-chat" @click="handleCreateSession">
        <span class="icon">+</span>
        <span>新建分析</span>
      </button>

      <!-- Search Input -->
      <div class="search-box">
        <span class="search-icon">🔍</span>
        <input
          v-model="searchQuery"
          class="search-input"
          placeholder="搜索会话..."
        />
      </div>
    </div>

    <!-- Session List -->
    <div class="session-list-container">
      <div v-if="filteredSessions.length === 0" class="empty-sessions">
        <span class="empty-icon">💬</span>
        <p>暂无关联会话</p>
      </div>

      <div v-else class="session-list">
        <div
          v-for="session in filteredSessions"
          :key="session.id"
          class="session-item-wrapper"
        >
          <!-- Editing Title Mode -->
          <div
            v-if="editingSessionId === session.id"
            class="session-item editing"
          >
            <span class="item-icon">💬</span>
            <input
              ref="editInput"
              class="edit-input"
              v-model="editingTitle"
              @blur="saveRename(session.id)"
              @keyup.enter="saveRename(session.id)"
              @keyup.escape="cancelRename"
            />
          </div>

          <!-- Normal Item -->
          <div
            v-else
            class="session-item"
            role="button"
            tabindex="0"
            :class="{ active: session.id === currentSessionId }"
            @click="handleSessionClick(session.id)"
            @keydown.enter="handleSessionClick(session.id)"
          >
            <span class="item-icon">💬</span>
            <span class="session-title" :title="session.title || session.id">
              {{ session.title || session.id }}
            </span>

            <div class="hover-actions" @click.stop>
              <button
                type="button"
                class="action-btn"
                aria-label="重命名会话"
                @click.stop="startRename(session)"
                title="重命名"
              >
                ✏️
              </button>
              <button
                type="button"
                class="action-btn delete"
                aria-label="删除会话"
                @click.stop="confirmDelete(session.id)"
                title="删除"
              >
                🗑️
              </button>
            </div>
          </div>
        </div>
      </div>

      <div v-if="store.sessionsHasMore && !searchQuery.trim()" class="load-more-wrap">
        <button
          type="button"
          class="load-more-btn"
          :disabled="loadingMore"
          @click="handleLoadMore"
        >
          {{ loadingMore ? "加载中..." : "加载更多会话" }}
        </button>
      </div>
    </div>

    <!-- In-component delete confirmation -->
    <div
      v-if="pendingDeleteId"
      class="confirm-overlay"
      @click.self="pendingDeleteId = ''"
    >
      <div
        class="confirm-box"
        role="dialog"
        aria-modal="true"
        aria-labelledby="delete-session-title"
      >
        <p id="delete-session-title" class="confirm-message">
          确定要删除这条历史会话吗？关联记录将不可恢复。
        </p>
        <div class="confirm-actions">
          <button
            type="button"
            class="confirm-cancel-btn"
            :disabled="deleting"
            @click="pendingDeleteId = ''"
          >
            取消
          </button>
          <button
            type="button"
            class="confirm-delete-btn"
            :disabled="deleting"
            @click="executeDelete"
          >
            {{ deleting ? "删除中..." : "确定删除" }}
          </button>
        </div>
      </div>
    </div>

    <!-- Workspace Selector Footer -->
    <div class="panel-footer">
      <div class="ws-pill" v-if="workspaceOptions.length > 0">
        <span class="ws-label">工作区</span>
        <select
          class="ws-select"
          :value="workspaceId"
          @change="handleWorkspaceChange"
        >
          <option
            v-for="item in workspaceOptions"
            :key="item.id"
            :value="item.id"
          >
            🏢 {{ item.name }}
          </option>
        </select>
      </div>
    </div>
  </aside>
</template>

<script setup>
import { computed, ref, nextTick } from "vue";
import { useAgentTransport } from "../../composables/useAgentTransport.js";
import { useAgentStore } from "../../stores/agent.js";

const {
  createNewSession,
  switchWorkspace,
  openSession,
  renameSession,
  deleteSession,
  loadSessions,
} = useAgentTransport();
const store = useAgentStore();

const searchQuery = ref("");
const editingSessionId = ref("");
const editingTitle = ref("");
const editInput = ref(null);
const loadingMore = ref(false);
const pendingDeleteId = ref("");
const deleting = ref(false);

const workspaceOptions = computed(() => store.workspaces || []);
const workspaceId = computed(() => store.workspace?.id || "");
const sessions = computed(() => store.sessions || []);
const currentSessionId = computed(() => store.sessionId || "");

async function handleCreateSession() {
  try {
    await createNewSession();
  } catch (err) {
    store.addMessage({ type: "error", content: "新建分析会话失败" });
    console.error("新建分析会话失败：", err);
  }
}

const filteredSessions = computed(() => {
  const query = searchQuery.value.trim().toLowerCase();
  if (!query) return sessions.value;
  return sessions.value.filter(
    (s) =>
      (s.title || "").toLowerCase().includes(query) ||
      (s.id || "").toLowerCase().includes(query),
  );
});

async function handleSessionClick(sessionId) {
  if (!sessionId || sessionId === currentSessionId.value) return;
  if (editingSessionId.value === sessionId) return;
  try {
    await openSession(sessionId);
  } catch (err) {
    store.addMessage({ type: "error", content: "打开历史会话失败" });
    console.error("打开历史会话失败：", err);
  }
}

async function handleWorkspaceChange(event) {
  const nextWorkspaceId = event.target.value;
  if (!nextWorkspaceId || nextWorkspaceId === workspaceId.value) return;
  try {
    await switchWorkspace(nextWorkspaceId);
  } catch (err) {
    store.addMessage({ type: "error", content: "切换工作区失败" });
    console.error("切换工作区失败：", err);
  }
}

function startRename(session) {
  editingSessionId.value = session.id;
  editingTitle.value = session.title || "";
  nextTick(() => {
    if (editInput.value && editInput.value.length > 0) {
      editInput.value[0].focus();
    } else if (editInput.value && editInput.value.focus) {
      editInput.value.focus();
    }
  });
}

function cancelRename() {
  editingSessionId.value = "";
  editingTitle.value = "";
}

async function saveRename(sessionId) {
  if (!editingSessionId.value || editingSessionId.value !== sessionId) return;
  const newTitle = editingTitle.value.trim();
  const oldTitle = sessions.value.find((s) => s.id === sessionId)?.title || "";

  editingSessionId.value = "";
  editingTitle.value = "";

  if (newTitle && newTitle !== oldTitle) {
    try {
      await renameSession(sessionId, newTitle);
    } catch (err) {
      store.addMessage({ type: "error", content: "重命名会话失败" });
      console.error("重命名会话失败：", err);
    }
  }
}

function confirmDelete(sessionId) {
  pendingDeleteId.value = sessionId;
}

async function executeDelete() {
  const sessionId = pendingDeleteId.value;
  if (!sessionId || deleting.value) return;
  deleting.value = true;
  try {
    await deleteSession(sessionId);
    pendingDeleteId.value = "";
  } catch (err) {
    store.addMessage({ type: "error", content: "删除会话失败" });
    console.error("删除会话失败：", err);
  } finally {
    deleting.value = false;
  }
}

async function handleLoadMore() {
  if (loadingMore.value || !store.sessionsHasMore) return;
  loadingMore.value = true;
  try {
    await loadSessions({ append: true });
  } catch (err) {
    store.addMessage({ type: "error", content: "加载更多会话失败" });
    console.error("加载更多会话失败：", err);
  } finally {
    loadingMore.value = false;
  }
}
</script>

<style scoped>
.history-panel {
  width: var(--history-width);
  height: 100%;
  background-color: var(--bg-history);
  border-right: 1px solid var(--border-subtle);
  display: flex;
  flex-direction: column;
  flex-shrink: 0;
  overflow: hidden;
  user-select: none;
}

.panel-header {
  padding: 14px 12px;
  border-bottom: 1px solid var(--border-subtle);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.header-title-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.panel-title {
  font-size: 0.85rem;
  font-weight: 700;
  color: var(--text-main);
  letter-spacing: -0.01em;
}

.count-pill {
  font-size: 0.7rem;
  font-weight: 700;
  background: rgba(0, 0, 0, 0.05);
  color: var(--text-sub);
  padding: 1px 6px;
  border-radius: 10px;
}

.btn-new-chat {
  width: 100%;
  padding: 8px 12px;
  background: linear-gradient(135deg, var(--primary-blue), #2563eb);
  border: 1px solid rgba(0, 0, 0, 0.05);
  border-radius: 8px;
  color: white;
  font-size: 0.83rem;
  font-weight: 600;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  cursor: pointer;
  transition: all var(--transition-fast);
  box-shadow: 0 2px 8px rgba(37, 99, 235, 0.3);
}

.btn-new-chat:hover {
  transform: translateY(-1px);
  box-shadow: 0 4px 12px rgba(37, 99, 235, 0.45);
}

.search-box {
  display: flex;
  align-items: center;
  gap: 6px;
  background: var(--bg-app);
  border: 1px solid var(--border-subtle);
  border-radius: 6px;
  padding: 4px 8px;
}

.search-icon {
  font-size: 0.75rem;
  color: var(--text-muted);
}

.search-input {
  width: 100%;
  background: transparent;
  border: none;
  color: var(--text-main);
  font-size: 0.78rem;
  outline: none;
}

.search-input::placeholder {
  color: var(--text-muted);
}

.session-list-container {
  flex: 1;
  overflow-y: auto;
  padding: 8px 6px;
}

.empty-sessions {
  padding: 24px 12px;
  text-align: center;
  color: var(--text-muted);
  font-size: 0.8rem;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
}

.empty-icon {
  font-size: 1.4rem;
  opacity: 0.4;
}

.session-list {
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.session-item {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 10px;
  border: 1px solid transparent;
  background: transparent;
  border-radius: 6px;
  color: var(--text-sub);
  cursor: pointer;
  transition: all var(--transition-fast);
  text-align: left;
}

.session-item:hover {
  background: var(--bg-card-hover);
  color: var(--text-main);
}

.session-item.active {
  background: var(--primary-glow);
  border-color: var(--border-accent);
  color: var(--primary-blue);
  font-weight: 600;
}

.item-icon {
  font-size: 0.85rem;
  opacity: 0.7;
}

.session-title {
  flex: 1;
  font-size: 0.82rem;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.hover-actions {
  display: none;
  align-items: center;
  gap: 2px;
  margin-left: auto;
}

.session-item:hover .hover-actions {
  display: flex;
}

.session-item:focus-visible .hover-actions {
  display: flex;
}

.session-item:focus-visible {
  outline: 2px solid var(--primary-blue);
  outline-offset: -2px;
}

.action-btn {
  background: transparent;
  border: none;
  color: var(--text-muted);
  cursor: pointer;
  padding: 2px 4px;
  border-radius: 4px;
  font-size: 0.78rem;
  transition: all var(--transition-fast);
}

.action-btn:hover {
  background: rgba(0, 0, 0, 0.08);
  color: var(--text-main);
}

.action-btn:focus-visible {
  outline: 2px solid var(--primary-blue);
  outline-offset: 1px;
  background: rgba(0, 0, 0, 0.08);
  color: var(--text-main);
}

.action-btn.delete:hover {
  color: var(--accent-rose);
  background: rgba(244, 63, 94, 0.15);
}

.session-item.editing {
  background: var(--bg-app);
  border-color: var(--primary-blue);
}

.edit-input {
  flex: 1;
  border: none;
  background: transparent;
  outline: none;
  color: var(--text-main);
  font-size: 0.82rem;
  width: 100%;
}

.panel-footer {
  padding: 10px 12px;
  border-top: 1px solid var(--border-subtle);
}

.ws-pill {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.ws-label {
  font-size: 0.65rem;
  color: var(--text-muted);
  font-weight: 600;
  text-transform: uppercase;
}

.ws-select {
  width: 100%;
  padding: 5px 8px;
  background: var(--bg-app);
  border: 1px solid var(--border-subtle);
  border-radius: 6px;
  color: var(--text-main);
  font-size: 0.78rem;
  outline: none;
  cursor: pointer;
}

.load-more-wrap {
  padding: 8px 4px 4px;
}

.load-more-btn {
  width: 100%;
  padding: 6px 10px;
  border-radius: 6px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-card);
  color: var(--text-sub);
  font-size: 0.76rem;
  cursor: pointer;
}

.load-more-btn:hover:not(:disabled) {
  background: var(--bg-card-hover);
  color: var(--text-main);
}

.load-more-btn:disabled {
  opacity: 0.6;
  cursor: wait;
}

.confirm-overlay {
  position: fixed;
  inset: 0;
  background: rgba(17, 24, 39, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 1200;
}

.confirm-box {
  width: min(360px, 90vw);
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 12px;
  padding: 20px;
  box-shadow: 0 16px 36px rgba(0, 0, 0, 0.14);
}

.confirm-message {
  font-size: 0.88rem;
  color: var(--text-main);
  line-height: 1.5;
  margin-bottom: 16px;
}

.confirm-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

.confirm-cancel-btn {
  padding: 6px 14px;
  border-radius: 6px;
  border: 1px solid var(--border-strong);
  background: var(--bg-card);
  color: var(--text-sub);
  cursor: pointer;
  font-size: 0.82rem;
}

.confirm-delete-btn {
  padding: 6px 14px;
  border-radius: 6px;
  border: none;
  background: var(--accent-rose);
  color: white;
  cursor: pointer;
  font-size: 0.82rem;
  font-weight: 600;
}
</style>
