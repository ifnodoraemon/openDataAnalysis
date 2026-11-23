<template>
  <div v-if="open" class="modal-overlay" @click.self="$emit('close')">
    <div
      class="modal-card"
      role="dialog"
      aria-modal="true"
      aria-labelledby="ws-modal-title"
    >
      <div class="modal-header">
        <h2 id="ws-modal-title">⚙️ 工作区信息（只读）</h2>
        <button
          type="button"
          class="close-btn"
          aria-label="关闭工作区信息"
          @click="$emit('close')"
        >
          ✕
        </button>
      </div>

      <div class="modal-body">
        <div class="info-section">
          <h3>当前工作区</h3>
          <div class="info-grid">
            <div class="info-item">
              <span class="label">工作区名称</span>
              <span class="value font-semibold">{{
                workspace?.name || "未设置"
              }}</span>
            </div>
            <div class="info-item">
              <span class="label">工作区标识</span>
              <span class="value code">{{ workspace?.id || "-" }}</span>
            </div>
            <div class="info-item">
              <span class="label">当前用户</span>
              <span class="value">{{
                user?.name || user?.email || "未知用户"
              }}</span>
            </div>
            <div class="info-item">
              <span class="label">当前角色</span>
              <span class="value badge-role">{{ userRole }}</span>
            </div>
          </div>
        </div>

        <div v-if="workspaces.length > 0" class="workspaces-section">
          <h3>可访问工作区 ({{ workspaces.length }})</h3>
          <div class="workspace-list">
            <div
              v-for="ws in workspaces"
              :key="ws.id"
              class="workspace-item"
              :class="{ current: ws.id === workspace?.id }"
            >
              <span class="ws-name">{{ ws.name || ws.id }}</span>
              <span class="ws-id code">{{ ws.id }}</span>
            </div>
          </div>
        </div>

        <p class="readonly-note">
          当前界面仅展示服务端返回的当前登录账号与工作区只读信息；成员权限与限流配额由服务端策略控制。
        </p>
      </div>

      <div class="modal-footer">
        <button type="button" class="btn-primary" @click="$emit('close')">
          关闭
        </button>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, watch } from "vue";
import { useAgentStore } from "../../stores/agent";

const props = defineProps({
  open: { type: Boolean, default: false },
});
const emit = defineEmits(["close"]);

const store = useAgentStore();
const workspace = computed(() => store.workspace);
const workspaces = computed(() => store.workspaces || []);
const user = computed(() => store.user);

const userRole = computed(() => {
  const role = user.value?.role || workspace.value?.role;
  if (role === "owner") return "所有者";
  if (role === "admin") return "管理员";
  if (role) return role;
  return "已授权成员（只读）";
});

function handleKeydown(event) {
  if (event.key === "Escape" && props.open) {
    emit("close");
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) {
      window.addEventListener("keydown", handleKeydown);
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
  width: min(520px, 100%);
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 16px;
  padding: 24px;
  box-shadow: 0 20px 50px rgba(0, 0, 0, 0.15);
  display: flex;
  flex-direction: column;
  gap: 18px;
}

.modal-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.modal-header h2 {
  font-size: 1.15rem;
  font-weight: 600;
  color: var(--text-main);
  display: flex;
  align-items: center;
  gap: 8px;
}

.close-btn {
  background: transparent;
  border: none;
  font-size: 1.2rem;
  color: var(--text-muted);
  cursor: pointer;
}

.modal-body {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.info-section h3,
.workspaces-section h3 {
  font-size: 0.82rem;
  color: var(--text-muted);
  margin-bottom: 10px;
  letter-spacing: 0.04em;
}

.info-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
  background: var(--bg-app);
  padding: 16px;
  border-radius: 12px;
  border: 1px solid var(--border-subtle);
}

.info-item {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.info-item .label {
  font-size: 0.75rem;
  color: var(--text-muted);
}

.info-item .value {
  font-size: 0.88rem;
  color: var(--text-main);
}

.code {
  font-family: monospace;
  font-size: 0.8rem !important;
}

.badge-role {
  color: var(--primary-blue) !important;
  font-weight: 600;
}

.workspace-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 160px;
  overflow-y: auto;
}

.workspace-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 12px;
  background: var(--bg-app);
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  font-size: 0.84rem;
}

.workspace-item.current {
  border-color: var(--primary-blue);
  background: rgba(37, 99, 235, 0.06);
}

.ws-name {
  font-weight: 500;
  color: var(--text-main);
}

.ws-id {
  color: var(--text-muted);
}

.readonly-note {
  font-size: 0.78rem;
  color: var(--text-muted);
  line-height: 1.5;
}

.modal-footer {
  display: flex;
  justify-content: flex-end;
}

.btn-primary {
  padding: 8px 18px;
  background: var(--primary-blue);
  color: white;
  border: none;
  border-radius: 8px;
  font-weight: 600;
  cursor: pointer;
}
</style>
