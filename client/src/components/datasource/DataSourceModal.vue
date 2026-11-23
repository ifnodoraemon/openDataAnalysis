<template>
  <div v-if="open" class="modal-overlay" @click.self="$emit('close')">
    <div
      class="modal-container"
      role="dialog"
      aria-modal="true"
      aria-labelledby="ds-modal-title"
    >
      <!-- Modal Header -->
      <div class="modal-header">
        <div class="header-title">
          <span class="icon">📁</span>
          <h2 id="ds-modal-title">数据源中心</h2>
        </div>
        <button
          type="button"
          class="close-btn"
          aria-label="关闭数据源中心"
          @click="$emit('close')"
        >
          &times;
        </button>
      </div>

      <!-- Modal Body with Sidebar -->
      <div class="modal-body">
        <aside class="modal-sidebar">
          <button
            class="nav-item"
            :class="{ active: currentTab === 'active' }"
            @click="currentTab = 'active'"
          >
            <span class="nav-icon">🟢</span>
            当前会话数据源
          </button>
          <button
            class="nav-item"
            :class="{ active: currentTab === 'workspace' }"
            @click="currentTab = 'workspace'"
          >
            <span class="nav-icon">🏢</span>
            工作区数据库
          </button>
          <button
            class="nav-item"
            :class="{ active: currentTab === 'upload' }"
            @click="currentTab = 'upload'"
          >
            <span class="nav-icon">📤</span>
            上传 Excel / CSV
          </button>
        </aside>

        <main class="modal-content-area">
          <!-- Handoff panel for uploads the strict importer rejects.
               NOTE: InputBar.vue implements the same pending-worksheet/agent
               handoff contract; keep them in sync. -->
          <div
            v-if="pendingAgent && currentTab === 'active'"
            class="worksheet-picker"
          >
            <div class="worksheet-picker-header" :title="pendingAgent.reason">
              <strong>{{ pendingAgent.filename }}</strong>
              <span
                >已上传，但结构不符合直接导入要求。可让智能体读取原始文件、理解结构后清洗导入。</span
              >
            </div>
            <div class="worksheet-list">
              <button
                class="worksheet-btn"
                :disabled="isImportingSheet"
                @click="handoffToAgent(pendingAgent)"
              >
                🤖 让智能体处理
              </button>
              <button
                class="worksheet-btn"
                :disabled="isImportingSheet"
                @click="dismissPendingAgent"
              >
                暂不处理
              </button>
            </div>
          </div>

          <!-- Worksheet picker for multi-sheet Excel uploads -->
          <div
            v-if="pendingWorksheet && currentTab === 'active'"
            class="worksheet-picker"
          >
            <div class="worksheet-picker-header">
              <strong>{{ pendingWorksheet.filename }}</strong>
              <span
                >包含 {{ pendingWorksheet.sheets.length }} 个工作表，请选择要导入的一个：</span
              >
              <button
                class="btn-text"
                :disabled="isImportingSheet"
                @click="cancelWorksheetSelection"
              >
                取消
              </button>
            </div>
            <div class="worksheet-list">
              <button
                v-for="sheet in pendingWorksheet.sheets"
                :key="sheet"
                class="worksheet-btn"
                :disabled="isImportingSheet"
                @click="handleSelectWorksheet(sheet)"
              >
                {{ isImportingSheet ? "导入中..." : sheet }}
              </button>
              <button
                class="worksheet-btn"
                :disabled="isImportingSheet"
                @click="handoffToAgent(pendingWorksheet)"
              >
                🤖 交给智能体处理
              </button>
            </div>
          </div>

          <!-- Tab: Active Session Sources -->
          <div v-if="currentTab === 'active'" class="tab-pane">
            <div class="section-header">
              <h3>当前会话已关联的数据</h3>
              <p class="subtitle">这些数据源已进入当前会话的可查询范围。</p>
            </div>

            <div v-if="sessionSources.length === 0" class="empty-state">
              <div class="empty-icon">📭</div>
              <p>当前会话暂无数据源，请从工作区绑定数据库或上传文件。</p>
            </div>

            <div class="grid-list">
              <div
                v-for="source in sessionSources"
                :key="source.source_object_key"
                class="source-card"
              >
                <div class="card-header">
                  <span class="card-title">{{
                    source.mode === "live" && source.upstream_object
                      ? `${source.display_name} · ${
                          source.upstream_schema
                            ? `${source.upstream_schema}.`
                            : ""
                        }${source.upstream_object}`
                      : source.display_name
                  }}</span>
                  <button
                    type="button"
                    class="btn-text danger"
                    :disabled="busySourceId === source.source_object_key"
                    @click="handleRemoveSessionSource(source)"
                  >
                    {{
                      busySourceId === source.source_object_key
                        ? "移除中..."
                        : "移除"
                    }}
                  </button>
                </div>
                <div class="card-body">
                  <span class="type-badge">{{
                    sourceTypeLabel(source.source_type)
                  }}</span>
                  <span v-if="source.mode === 'live'" class="meta-item live-badge"
                    >实时直连</span
                  >
                  <span v-if="source.row_count" class="meta-item"
                    >{{ source.row_count.toLocaleString() }}{{ source.mode === 'live' ? ' 行（估算）' : ' 行' }}</span
                  >
                  <span :class="['status-badge', source.snapshot_status]">{{
                    snapshotStatusLabel(source.snapshot_status)
                  }}</span>
                </div>
              </div>
            </div>
          </div>

          <!-- Tab: Workspace Databases -->
          <div v-if="currentTab === 'workspace'" class="tab-pane">
            <div class="section-header">
              <h3>工作区数据库连接</h3>
              <button
                type="button"
                class="btn-primary"
                @click="toggleCreateForm"
              >
                {{ showCreateForm ? (editingSourceId ? "取消编辑" : "取消新增") : "+ 新增数据库链接" }}
              </button>
            </div>

            <!-- Create / Edit DB Form -->
            <div v-if="showCreateForm" class="form-card">
              <h4>{{ editingSourceId ? "编辑关系型数据库连接" : "新增关系型数据库连接" }}</h4>
              <div class="form-grid">
                <input
                  v-model="newSource.name"
                  placeholder="连接名称"
                  class="input-base"
                />
                <select
                  v-model="newSource.source_type"
                  class="input-base"
                  :disabled="Boolean(editingSourceId)"
                  @change="resetSourceTypeFields"
                >
                  <option disabled value="">选择数据库类型</option>
                  <option
                    v-for="type in configurableSQLSourceTypes"
                    :key="type.source_type"
                    :value="type.source_type"
                  >
                    {{ type.label }}
                  </option>
                </select>
                <input
                  v-model="newSource.host"
                  placeholder="主机地址"
                  class="input-base"
                />
                <input
                  v-model.number="newSource.port"
                  type="number"
                  placeholder="端口"
                  class="input-base"
                />
                <input
                  v-model="newSource.database_name"
                  placeholder="数据库名"
                  class="input-base"
                />
                <input
                  v-model="newSource.username"
                  placeholder="用户名"
                  class="input-base"
                />
                <input
                  v-model="newSource.password"
                  type="password"
                  :placeholder="editingSourceId ? '留空则保持原密码不变' : '密码'"
                  class="input-base"
                />
                <select
                  v-if="selectedSourceType?.security_mode_options?.length"
                  v-model="newSource.security_mode"
                  class="input-base"
                >
                  <option disabled value="">选择传输安全模式</option>
                  <option
                    v-for="mode in selectedSourceType.security_mode_options"
                    :key="mode.value"
                    :value="mode.value"
                  >
                    {{ mode.label }}
                  </option>
                </select>
              </div>

              <div class="allowlist-box">
                <div class="allowlist-header">
                  <h5>白名单配置（可绑定的表）</h5>
                  <button
                    type="button"
                    class="btn-text"
                    :disabled="isDiscovering"
                    @click="handleDiscoverObjects"
                  >
                    {{ isDiscovering ? "探测中..." : "🔍 探测库表并勾选" }}
                  </button>
                </div>
                <div v-if="discoverError" class="error-banner">
                  {{ discoverError }}
                </div>
                <div v-if="discoveredObjects.length > 0" class="discover-picker">
                  <div class="discover-toolbar">
                    <input
                      v-model="discoverSearch"
                      type="text"
                      placeholder="筛选表名或 schema..."
                      class="input-base sm"
                    />
                    <span class="discover-count">
                      共 {{ filteredDiscoveredObjects.length }} 项
                    </span>
                  </div>
                  <div class="discover-list">
                    <label
                      v-for="obj in filteredDiscoveredObjects"
                      :key="`${obj.schema}.${obj.name}#${obj.kind}`"
                      class="discover-item"
                    >
                      <input
                        type="checkbox"
                        :checked="isInAllowlist(obj)"
                        @change="toggleAllowlistObject(obj)"
                      />
                      <span class="discover-name">{{ obj.schema }}.{{ obj.name }}</span>
                      <span class="discover-kind">{{ obj.kind === "view" ? "视图" : "表" }}</span>
                    </label>
                  </div>
                </div>
                <div
                  v-for="(entry, idx) in newSource.allowlist"
                  :key="idx"
                  class="allowlist-row"
                >
                  <input
                    v-model="entry.schema"
                    placeholder="数据库模式"
                    class="input-base sm"
                  />
                  <input
                    v-model="entry.name"
                    placeholder="表名"
                    class="input-base sm"
                  />
                  <select v-model="entry.kind" class="input-base sm">
                    <option disabled value="">选择类型</option>
                    <option value="table">表</option>
                    <option value="view">视图</option>
                  </select>
                  <button
                    type="button"
                    class="btn-icon danger"
                    aria-label="删除白名单行"
                    @click="newSource.allowlist.splice(idx, 1)"
                  >
                    &times;
                  </button>
                </div>
                <button
                  type="button"
                  class="btn-text"
                  @click="
                    newSource.allowlist.push({ schema: '', name: '', kind: '' })
                  "
                >
                  + 添加表
                </button>
              </div>

              <div v-if="createError" class="error-banner">
                {{ createError }}
              </div>

              <div class="form-actions">
                <button
                  type="button"
                  class="btn-primary"
                  @click="handleSaveSource"
                  :disabled="creating"
                >
                  {{ creating ? "保存中..." : editingSourceId ? "保存修改" : "保存连接" }}
                </button>
              </div>
            </div>

            <div
              v-if="sqlWorkspaceDataSources.length === 0 && !showCreateForm"
              class="empty-state"
            >
              <div class="empty-icon">🗄️</div>
              <p>暂无配置的数据库连接，点击右上角新增。</p>
            </div>

            <div class="db-list">
              <div
                v-for="ds in sqlWorkspaceDataSources"
                :key="ds.id"
                class="db-card"
              >
                <div class="db-card-header">
                  <div>
                    <h4>{{ ds.name }}</h4>
                    <span class="db-url"
                      >{{ ds.config?.host }}:{{ ds.config?.port }}/{{
                        ds.config?.database_name
                      }}</span
                    >
                  </div>
                  <div class="db-actions">
                    <button
                      type="button"
                      class="btn-text"
                      :disabled="busySourceId === ds.id"
                      @click="handleTestSource(ds)"
                    >
                      {{ busySourceId === ds.id ? "测试中..." : "测试连接" }}
                    </button>
                    <button
                      type="button"
                      class="btn-text"
                      @click="openEditSource(ds)"
                    >
                      编辑
                    </button>
                    <button
                      type="button"
                      class="btn-text"
                      @click="openImportFor(ds)"
                    >
                      绑定到会话
                    </button>
                    <button
                      type="button"
                      class="btn-text danger"
                      :disabled="busySourceId === ds.id"
                      @click="handleDeleteWorkspaceSource(ds)"
                    >
                      删除
                    </button>
                  </div>
                </div>
              </div>
            </div>

            <!-- Import Catalog View -->
            <div v-if="importingSource" class="import-overlay">
              <div class="import-dialog">
                <h4>绑定表到当前会话（实时只读直连）- {{ importingSource.name }}</h4>
                <div v-if="importError" class="error-banner">
                  {{ importError }}
                </div>
                <div v-if="loadingCatalog" class="catalog-loading">
                  正在加载可绑定表目录...
                </div>
                <div v-else-if="importCatalog.length === 0 && !importError" class="catalog-empty">
                  未找到可绑定的表或视图，请检查白名单配置。
                </div>
                <div v-else class="table-list">
                  <div
                    v-for="obj in importCatalog"
                    :key="obj.schema + '.' + obj.name"
                    class="table-item"
                  >
                    <span class="table-name"
                      >{{ obj.schema }}.{{ obj.name }}</span
                    >
                    <button
                      type="button"
                      class="btn-primary sm"
                      @click="
                        handleImport(importingSource.id, obj.schema, obj.name)
                      "
                      :disabled="isImporting"
                    >
                      {{ isImporting ? "绑定中..." : "实时绑定" }}
                    </button>
                  </div>
                </div>
                <button
                  type="button"
                  class="btn-default mt-4"
                  @click="
                    importingSource = null;
                    importCatalog = [];
                    importError = '';
                  "
                >
                  关闭
                </button>
              </div>
            </div>
          </div>

          <!-- Tab: File Upload -->
          <div v-if="currentTab === 'upload'" class="tab-pane">
            <div class="section-header">
              <h3>本地文件上传</h3>
              <p class="subtitle">
                支持 .csv、.xlsx 格式。文件将按原始字段和值转入分析引擎。
              </p>
            </div>

            <div class="upload-dropzone" @dragover.prevent @drop.prevent="handleDrop">
              <div class="upload-icon">📄</div>
              <h4>点击或拖拽文件到此处上传</h4>
              <p>单文件最大支持 50MB</p>
              <div v-if="isUploading && store.uploadProgress.active" class="upload-progress-box">
                <div class="upload-progress-meta">
                  <span>正在上传 {{ store.uploadProgress.filename }}</span>
                  <span>{{ store.uploadProgress.percent }}%</span>
                </div>
                <div class="upload-progress-track">
                  <div
                    class="upload-progress-fill"
                    :style="{ width: store.uploadProgress.percent + '%' }"
                  ></div>
                </div>
              </div>
              <div class="upload-btn-row">
                <label
                  class="btn-primary upload-btn"
                  :class="{ disabled: isUploading }"
                >
                  {{ isUploading ? "上传解析中..." : "选择文件" }}
                  <input
                    type="file"
                    accept=".csv,.xlsx"
                    multiple
                    @change="handleFileUpload"
                    :disabled="isUploading"
                    hidden
                  />
                </label>
                <button
                  v-if="isUploading"
                  type="button"
                  class="btn-default"
                  @click="store.cancelUpload()"
                >
                  取消上传
                </button>
              </div>
            </div>
          </div>
        </main>
      </div>
    </div>

    <!-- In-component confirm dialog -->
    <div v-if="confirmDialog" class="confirm-overlay" @click.self="confirmDialogCancel">
      <div class="confirm-box">
        <p class="confirm-message">{{ confirmDialog.message }}</p>
        <div class="confirm-actions">
          <button class="btn-default" @click="confirmDialogCancel">取消</button>
          <button class="btn-primary" @click="confirmDialogAccept">确定</button>
        </div>
      </div>
    </div>

    <!-- In-component toast notification -->
    <Transition name="fade">
      <div v-if="toastMessage" class="toast-banner" :class="toastType">
        <span>{{ toastMessage }}</span>
        <button class="toast-close" @click="toastMessage = ''">&times;</button>
      </div>
    </Transition>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useDataSourceStore } from "../../stores/datasource";
import { useAgentStore } from "../../stores/agent";
import { useAgentTransport } from "../../composables/useAgentTransport";

const props = defineProps({
  open: Boolean,
  sessionSources: { type: Array, default: () => [] },
  workspaceDataSources: { type: Array, default: () => [] },
  sessionId: { type: String, default: "" },
});

const emit = defineEmits(["close"]);
const store = useDataSourceStore();
const agentStore = useAgentStore();
const { ensureSession } = useAgentTransport();

const currentTab = ref("active");
const showCreateForm = ref(false);
const editingSourceId = ref("");
const creating = ref(false);
const importingSource = ref(null);
const importCatalog = ref([]);
const loadingCatalog = ref(false);
const isImporting = ref(false);
const importError = ref("");
const createError = ref("");
const busySourceId = ref("");
const discoveredObjects = ref([]);
const discoverSearch = ref("");
const isDiscovering = ref(false);
const discoverError = ref("");
const filteredDiscoveredObjects = computed(() => {
  const q = discoverSearch.value.trim().toLowerCase();
  if (!q) return discoveredObjects.value;
  return discoveredObjects.value.filter((obj) =>
    `${obj.schema}.${obj.name}`.toLowerCase().includes(q),
  );
});
// In-component confirm dialog state (replaces native confirm())
const confirmDialog = ref(null); // { message, resolve }
// In-component toast notification
const toastMessage = ref("");
const toastType = ref("error"); // "error" | "success"
let toastTimer = null;

function showToast(message, type = "error") {
  toastMessage.value = message;
  toastType.value = type;
  if (toastTimer) clearTimeout(toastTimer);
  toastTimer = setTimeout(() => {
    toastMessage.value = "";
    toastTimer = null;
  }, 4000);
}

function showConfirm(message) {
  return new Promise((resolve) => {
    confirmDialog.value = { message, resolve };
  });
}

function confirmDialogAccept() {
  if (confirmDialog.value) {
    confirmDialog.value.resolve(true);
    confirmDialog.value = null;
  }
}

function confirmDialogCancel() {
  if (confirmDialog.value) {
    confirmDialog.value.resolve(false);
    confirmDialog.value = null;
  }
}
// Shared FIFO queues on dataSourceStore so DataSourceModal and InputBar
// stay synchronized when the modal is closed or reopened.
const pendingWorksheet = computed(() => store.pendingWorksheets[0] || null);
const pendingAgent = computed(() => store.pendingAgents[0] || null);

function handoffToAgent(pending) {
  if (!pending?.sourceId) return;
  agentStore.agentHandoff = {
    sourceId: pending.sourceId,
    filename: pending.filename,
  };
  store.removePendingBySourceId(pending.sourceId);
  emit("close");
}

function dismissPendingAgent() {
  store.shiftPendingAgent();
}
const isImportingSheet = ref(false);
const isUploading = ref(false);

const configurableSQLSourceTypes = computed(() =>
  store.sourceTypes.filter(
    (type) => type.category === "sql" && type.configurable,
  ),
);
const selectedSourceType = computed(() =>
  configurableSQLSourceTypes.value.find(
    (type) => type.source_type === newSource.value.source_type,
  ),
);
const sqlSourceTypeSet = computed(
  () =>
    new Set(configurableSQLSourceTypes.value.map((type) => type.source_type)),
);
const sqlWorkspaceDataSources = computed(() =>
  props.workspaceDataSources.filter((ds) =>
    sqlSourceTypeSet.value.has(ds.source_type),
  ),
);

function sourceTypeLabel(sourceType) {
  return (
    store.sourceTypes.find((item) => item.source_type === sourceType)?.label ||
    "数据源"
  );
}

function snapshotStatusLabel(status) {
  return (
    {
      creating: "创建中",
      ready: "就绪",
      failed: "失败",
    }[status] || "状态未知"
  );
}

const defaultSQLSourceForm = (sourceType = "") => {
  return {
    name: "",
    source_type: sourceType,
    host: "",
    port: 0,
    database_name: "",
    security_mode: "",
    username: "",
    password: "",
    allowlist: [{ schema: "", name: "", kind: "" }],
  };
};

const newSource = ref(defaultSQLSourceForm());

function handleKeydown(event) {
  if (event.key !== "Escape" || !props.open) return;
  if (confirmDialog.value) {
    confirmDialogCancel();
    return;
  }
  if (importingSource.value) {
    importingSource.value = null;
    importCatalog.value = [];
    importError.value = "";
    return;
  }
  emit("close");
}

watch(
  () => props.open,
  async (open) => {
    if (open) {
      window.addEventListener("keydown", handleKeydown);
      if (store.sourceTypes.length === 0) {
        try {
          await store.fetchSourceTypes();
        } catch (err) {
          showToast("加载数据源类型失败：" + (err?.message || "请稍后重试"));
        }
      }
    } else {
      window.removeEventListener("keydown", handleKeydown);
      isImportingSheet.value = false;
    }
  },
);

onBeforeUnmount(() => {
  window.removeEventListener("keydown", handleKeydown);
  if (toastTimer) clearTimeout(toastTimer);
});

function clearDiscoveryState() {
  discoveredObjects.value = [];
  discoverSearch.value = "";
  discoverError.value = "";
  isDiscovering.value = false;
}

function objectIdentityKey(entry) {
  return `${String(entry?.schema || "").toLowerCase()}.${String(entry?.name || "").toLowerCase()}#${String(entry?.kind || "table").toLowerCase()}`;
}

function isInAllowlist(entry) {
  const targetKey = objectIdentityKey(entry);
  return newSource.value.allowlist.some(
    (item) => objectIdentityKey(item) === targetKey,
  );
}

function toggleAllowlistObject(entry) {
  const targetKey = objectIdentityKey(entry);
  const cleaned = newSource.value.allowlist.filter(
    (item) => item.schema || item.name || item.kind,
  );
  const idx = cleaned.findIndex(
    (item) => objectIdentityKey(item) === targetKey,
  );
  if (idx >= 0) {
    cleaned.splice(idx, 1);
  } else {
    cleaned.push({
      schema: entry.schema,
      name: entry.name,
      kind: entry.kind || "table",
    });
  }
  newSource.value.allowlist =
    cleaned.length > 0 ? cleaned : [{ schema: "", name: "", kind: "" }];
}

async function handleDiscoverObjects() {
  if (!newSource.value.source_type) {
    discoverError.value = "请先选择数据库类型";
    return;
  }
  isDiscovering.value = true;
  discoverError.value = "";
  try {
    const securityField = selectedSourceType.value?.security_mode_field || "";
    const result = await store.discoverSourceObjects({
      sourceId: editingSourceId.value || "",
      sourceType: newSource.value.source_type,
      config: {
        ...newSource.value,
        security_mode_field: securityField,
      },
    });
    const objects = Array.isArray(result?.data?.objects)
      ? result.data.objects
      : [];
    discoveredObjects.value = objects;
    if (objects.length === 0) {
      discoverError.value =
        "连接成功，但未探测到当前账号有读取权限的非系统表或视图";
    }
  } catch (err) {
    discoverError.value =
      "探测失败：" + (err?.message || "请检查连接参数与网络权限");
  } finally {
    isDiscovering.value = false;
  }
}

function toggleCreateForm() {
  clearDiscoveryState();
  if (showCreateForm.value) {
    showCreateForm.value = false;
    editingSourceId.value = "";
    createError.value = "";
    newSource.value = defaultSQLSourceForm();
    return;
  }
  editingSourceId.value = "";
  createError.value = "";
  newSource.value = defaultSQLSourceForm();
  showCreateForm.value = true;
}

function openEditSource(ds) {
  clearDiscoveryState();
  const typeMeta = configurableSQLSourceTypes.value.find(
    (t) => t.source_type === ds.source_type,
  );
  const secField = typeMeta?.security_mode_field || "";
  const rawAllowlist = Array.isArray(ds.config?.allowlist)
    ? ds.config.allowlist
    : [];
  editingSourceId.value = ds.id;
  createError.value = "";
  newSource.value = {
    name: ds.name || "",
    source_type: ds.source_type || "",
    host: ds.config?.host || "",
    port: ds.config?.port || 0,
    database_name: ds.config?.database_name || "",
    security_mode: secField ? ds.config?.[secField] || "" : "",
    username: ds.config?.username || "",
    password: "",
    allowlist:
      rawAllowlist.length > 0
        ? rawAllowlist.map((entry) => ({
            schema: entry.schema || "",
            name: entry.name || "",
            kind: entry.kind || "",
          }))
        : [{ schema: "", name: "", kind: "" }],
  };
  showCreateForm.value = true;
}

function resetSourceTypeFields() {
  if (editingSourceId.value) return;
  clearDiscoveryState();
  newSource.value = defaultSQLSourceForm(newSource.value.source_type);
}

async function handleSaveSource() {
  creating.value = true;
  createError.value = "";
  const securityField = selectedSourceType.value?.security_mode_field || "";
  try {
    if (editingSourceId.value) {
      await store.updateSQLSource(editingSourceId.value, newSource.value.name, {
        ...newSource.value,
        security_mode_field: securityField,
      });
      showToast("数据库连接已更新", "success");
    } else {
      await store.createSQLSource(
        newSource.value.name,
        newSource.value.source_type,
        {
          ...newSource.value,
          security_mode_field: securityField,
        },
      );
      showToast("数据库连接已保存", "success");
    }
    showCreateForm.value = false;
    editingSourceId.value = "";
    newSource.value = defaultSQLSourceForm();
    clearDiscoveryState();
  } catch (err) {
    // Keep the form open with the entered values so the failure is visible
    // and fixable instead of silently discarding the input.
    createError.value =
      (editingSourceId.value ? "更新连接失败：" : "创建连接失败：") +
      (err?.message || "请检查连接配置后重试");
  } finally {
    creating.value = false;
  }
}

async function handleRemoveSessionSource(source) {
  const confirmed = await showConfirm(`确定要移除 ${source.display_name} 吗？`);
  if (!confirmed) return;
  busySourceId.value = source.source_object_key;
  try {
    await store.removeSessionSource(
      props.sessionId,
      source.source_id,
      source.source_object_key,
    );
  } catch (err) {
    showToast("移除数据源失败：" + (err?.message || "请稍后重试"));
  } finally {
    busySourceId.value = "";
  }
}

async function handleDeleteWorkspaceSource(ds) {
  const confirmed = await showConfirm(`确定要删除连接 ${ds.name} 吗？`);
  if (!confirmed) return;
  busySourceId.value = ds.id;
  try {
    await store.deleteWorkspaceSource(ds.id);
  } catch (err) {
    showToast("删除连接失败：" + (err?.message || "请稍后重试"));
  } finally {
    busySourceId.value = "";
  }
}

async function handleTestSource(ds) {
  busySourceId.value = ds.id;
  try {
    const result = await store.testConnection(ds.id);
    if (!result?.success) {
      showToast(
        result?.error || result?.ui_summary || "连接测试失败",
        "error",
      );
    } else {
      const missingObjects = Array.isArray(result.objects)
        ? result.objects.filter((obj) => obj && obj.exists === false)
        : [];
      if (missingObjects.length > 0) {
        const names = missingObjects
          .map((obj) =>
            obj.schema ? `${obj.schema}.${obj.name}` : obj.name,
          )
          .filter(Boolean)
          .join("、");
        showToast(
          `连接已连通，但以下白名单对象不存在或无权限：${names}`,
          "error",
        );
      } else {
        showToast(result.ui_summary || "连接测试成功", "success");
      }
    }
    store.fetchWorkspaceDataSources().catch(() => {});
  } catch (err) {
    showToast("连接测试失败：" + (err?.message || "请稍后重试"));
  } finally {
    busySourceId.value = "";
  }
}

async function openImportFor(ds) {
  importingSource.value = ds;
  importCatalog.value = [];
  importError.value = "";
  loadingCatalog.value = true;
  try {
    const result = await store.fetchSourceCatalog(ds.id);
    if (result?.ok === false) {
      importError.value = result.error || "加载可绑定对象失败";
    } else {
      const objects = result?.data?.objects;
      importCatalog.value = Array.isArray(objects)
        ? objects
        : Array.isArray(result?.data)
          ? result.data
          : [];
    }
  } catch (err) {
    importError.value = err?.message || "加载可绑定对象失败";
  } finally {
    loadingCatalog.value = false;
  }
}

async function handleImport(sourceId, schema, name) {
  isImporting.value = true;
  importError.value = "";
  try {
    const sessionId = props.sessionId || (await ensureSession());
    const result = await store.importFromSource(
      sourceId,
      sessionId,
      schema,
      name,
    );
    if (result?.ok === false) {
      throw new Error(result.error || "绑定失败");
    }
    const objectLabel = schema ? `${schema}.${name}` : name;
    const sourceName = importingSource.value?.name || "实时数据源";
    agentStore.addMessage({
      type: "user",
      content: `🔗 已绑定实时数据源: ${sourceName} (${objectLabel})`,
    });
    importingSource.value = null;
    currentTab.value = "active";
    emit("close");
  } catch (err) {
    importError.value = "绑定失败：" + (err?.message || "绑定失败");
  } finally {
    isImporting.value = false;
  }
}

const MAX_FILE_SIZE = 50 * 1024 * 1024;

function formatFileSize(bytes) {
  if (bytes < 1024) return bytes + " B";
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + " KB";
  return (bytes / (1024 * 1024)).toFixed(1) + " MB";
}

async function handleFileUpload(e) {
  const files = Array.from(e.target.files || []);
  if (files.length === 0) return;
  const uploadableFiles = files.filter((file) => file.size <= MAX_FILE_SIZE);
  const rejectedFiles = files.filter((file) => file.size > MAX_FILE_SIZE);
  if (rejectedFiles.length > 0) {
    const names = rejectedFiles.map((file) => file.name).join("、");
    showToast(
      `以下文件超过 ${MAX_FILE_SIZE / 1024 / 1024} MB 上限，已被跳过：${names}`,
    );
  }
  if (uploadableFiles.length === 0) return;

  isUploading.value = true;
  try {
    const sessionId = await ensureSession();
    const failures = [];
    for (const file of uploadableFiles) {
      // Per-file errors must not abort the remaining uploads; report each
      // file's outcome independently.
      try {
        const data = await store.uploadFile(sessionId, file);
        if (data?.ingest_status === "worksheet_selection_required") {
          store.enqueuePendingWorksheet({
            sourceId: data.source_id,
            sessionId,
            filename: file.name,
            sheets: data.worksheets || [],
          });
          agentStore.addMessage({
            type: "user",
            content: `📎 ${file.name} 已上传（包含多个工作表，请选择要导入的表）`,
          });
          currentTab.value = "active";
          continue;
        }
        if (data?.ingest_status === "needs_agent") {
          store.enqueuePendingAgent({
            sourceId: data.source_id,
            filename: file.name,
            reason: data.import_error || "结构较复杂",
          });
          agentStore.addMessage({
            type: "user",
            content: `📎 ${file.name} 已上传（结构较复杂，无法直接导入）`,
          });
          currentTab.value = "active";
          continue;
        }
        if (data?.ingest_status === "failed") {
          // Upload succeeded; only the import failed — do not label this
          // "上传失败".
          throw new Error(data.message || "文件已上传，但导入失败");
        }
        agentStore.addMessage({
          type: "user",
          content: `📎 已添加数据源: ${file.name} (${formatFileSize(file.size)})`,
        });
      } catch (err) {
        failures.push(`${file.name}: ${err.message}`);
      }
    }
    if (pendingWorksheet.value === null && pendingAgent.value === null) {
      await store.fetchSessionSources(sessionId);
      currentTab.value = "active";
    }
    if (failures.length > 0) {
      showToast(`以下文件未能导入：\n${failures.join("\n")}`);
    } else if (pendingWorksheet.value === null && pendingAgent.value === null) {
      showToast("文件已成功导入当前会话", "success");
    }
  } catch (err) {
    showToast(`上传失败：${err.message}`);
  } finally {
    isUploading.value = false;
    e.target.value = "";
  }
}

async function handleSelectWorksheet(sheet) {
  const pending = pendingWorksheet.value;
  if (!pending || !sheet) return;
  isImportingSheet.value = true;
  try {
    const result = await store.importFromSource(
      pending.sourceId,
      pending.sessionId,
      "",
      "",
      sheet,
    );
    if (result?.ok === false) {
      throw new Error(result.error || "导入失败");
    }
    if (result?.ingest_status === "needs_agent") {
      store.enqueuePendingAgent({
        sourceId: pending.sourceId,
        filename: pending.filename,
        reason: result.import_error || "结构较复杂",
      });
      store.shiftPendingWorksheet();
      return;
    }
    if (result?.ingest_status !== "success") {
      // Only an explicit success status means the sheet was imported.
      throw new Error(result?.message || "导入失败");
    }
    agentStore.addMessage({
      type: "user",
      content: `📎 已导入工作表「${sheet}」（${pending.filename}）`,
    });
    store.shiftPendingWorksheet();
    // importFromSource refreshes session sources on its success path; no
    // second identical GET is needed here.
  } catch (err) {
    showToast("导入工作表失败：" + err.message);
  } finally {
    isImportingSheet.value = false;
  }
}

function cancelWorksheetSelection() {
  store.shiftPendingWorksheet();
}

function handleDrop(e) {
  const files = e.dataTransfer?.files;
  if (!files || files.length === 0) return;
  // Create a synthetic event matching the handleFileUpload signature
  handleFileUpload({ target: { files, value: "" } });
}
</script>

<style scoped>
.worksheet-picker {
  margin: 0 0 16px;
  padding: 16px;
  border: 1px solid var(--border-subtle);
  border-radius: 12px;
  background: var(--bg-card);
}

.worksheet-picker-header {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 10px;
  flex-wrap: wrap;
}

.worksheet-list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.worksheet-btn {
  padding: 6px 14px;
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  background: var(--bg-app);
  color: var(--text-primary);
  cursor: pointer;
}

.worksheet-btn:hover:not(:disabled) {
  border-color: var(--accent);
}

.worksheet-btn:disabled {
  opacity: 0.6;
  cursor: wait;
}

.modal-overlay {
  position: fixed;
  top: 0;
  left: 0;
  width: 100vw;
  height: 100vh;
  background: rgba(17, 24, 39, 0.4);
  backdrop-filter: blur(4px);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 1000;
}

.modal-container {
  width: 900px;
  max-width: 95vw;
  height: 650px;
  max-height: 90vh;
  background: var(--bg-app);
  border-radius: 16px;
  box-shadow: 0 20px 40px rgba(0, 0, 0, 0.1);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  border: 1px solid var(--border-subtle);
}

.modal-header {
  padding: 16px 24px;
  border-bottom: 1px solid var(--border-subtle);
  display: flex;
  justify-content: space-between;
  align-items: center;
  background: var(--bg-card);
}

.header-title {
  display: flex;
  align-items: center;
  gap: 10px;
}

.header-title h2 {
  font-size: 1.15rem;
  font-weight: 600;
  color: var(--text-main);
  margin: 0;
}

.close-btn {
  background: transparent;
  border: none;
  font-size: 1.5rem;
  color: var(--text-muted);
  cursor: pointer;
  transition: color var(--transition-fast);
}

.close-btn:hover {
  color: var(--text-main);
}

.modal-body {
  display: flex;
  flex: 1;
  overflow: hidden;
}

.modal-sidebar {
  width: 220px;
  background: var(--bg-rail);
  border-right: 1px solid var(--border-subtle);
  padding: 16px 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.nav-item {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 14px;
  border: none;
  background: transparent;
  border-radius: 8px;
  color: var(--text-sub);
  font-size: 0.9rem;
  font-weight: 500;
  cursor: pointer;
  transition: all var(--transition-fast);
  text-align: left;
}

.nav-item:hover {
  background: var(--bg-card-hover);
  color: var(--text-main);
}

.nav-item.active {
  background: var(--primary-glow);
  color: var(--primary-blue);
  font-weight: 600;
}

.nav-icon {
  font-size: 1.1rem;
}

.modal-content-area {
  flex: 1;
  padding: 24px;
  overflow-y: auto;
  background: var(--bg-workspace);
}

.section-header {
  margin-bottom: 24px;
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
}

.section-header h3 {
  font-size: 1.25rem;
  font-weight: 700;
  color: var(--text-main);
  margin: 0 0 6px 0;
}

.subtitle {
  color: var(--text-sub);
  font-size: 0.9rem;
  margin: 0;
}

/* UI Elements */
.btn-primary {
  background: var(--primary-blue);
  color: white;
  border: none;
  padding: 8px 16px;
  border-radius: 8px;
  font-weight: 600;
  cursor: pointer;
  transition: opacity var(--transition-fast);
}

.btn-primary:hover {
  opacity: 0.9;
}

.btn-primary.sm {
  padding: 4px 10px;
  font-size: 0.8rem;
}

.btn-default {
  background: var(--bg-card-hover);
  color: var(--text-main);
  border: 1px solid var(--border-strong);
  padding: 8px 16px;
  border-radius: 8px;
  font-weight: 500;
  cursor: pointer;
}

.btn-text {
  background: transparent;
  border: none;
  color: var(--primary-blue);
  cursor: pointer;
  font-size: 0.85rem;
  font-weight: 500;
}

.btn-text.danger {
  color: var(--accent-rose);
}

.input-base {
  width: 100%;
  padding: 8px 12px;
  border: 1px solid var(--border-strong);
  border-radius: 6px;
  background: var(--bg-input);
  color: var(--text-main);
  font-size: 0.9rem;
  outline: none;
}

.input-base:focus {
  border-color: var(--primary-blue);
  box-shadow: 0 0 0 2px var(--primary-glow);
}

.input-base.sm {
  padding: 6px 8px;
  font-size: 0.85rem;
}

/* Empty States */
.empty-state {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: 60px 20px;
  text-align: center;
  color: var(--text-muted);
}

.empty-icon {
  font-size: 3rem;
  margin-bottom: 16px;
  opacity: 0.5;
}

/* Grids & Cards */
.grid-list {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
  gap: 16px;
}

.source-card,
.db-card {
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 10px;
  padding: 16px;
  box-shadow: var(--shadow-panel);
}

.card-header,
.db-card-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  margin-bottom: 12px;
}

.card-title {
  font-weight: 600;
  color: var(--text-main);
  font-size: 1rem;
}

.db-url {
  display: block;
  font-size: 0.8rem;
  color: var(--text-muted);
  margin-top: 4px;
}

.card-body {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.type-badge {
  background: rgba(0, 0, 0, 0.05);
  padding: 2px 8px;
  border-radius: 12px;
  font-size: 0.75rem;
  color: var(--text-sub);
}

.live-badge {
  background: rgba(34, 197, 94, 0.12);
  color: #16a34a;
  padding: 2px 8px;
  border-radius: 12px;
  font-size: 0.75rem;
}

.status-badge {
  padding: 2px 8px;
  border-radius: 12px;
  font-size: 0.75rem;
  font-weight: 600;
}

.status-badge.ready {
  background: rgba(5, 150, 105, 0.1);
  color: var(--accent-emerald);
}

.db-actions {
  display: flex;
  gap: 12px;
}

/* Form Styles */
.form-card {
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 12px;
  padding: 20px;
  margin-bottom: 24px;
}

.form-card h4 {
  margin: 0 0 16px 0;
  color: var(--text-main);
}

.form-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
  margin-bottom: 20px;
}

.allowlist-box {
  background: var(--bg-rail);
  padding: 16px;
  border-radius: 8px;
  margin-bottom: 20px;
}

.allowlist-box h5 {
  margin: 0 0 10px 0;
  font-size: 0.85rem;
  color: var(--text-sub);
}

.allowlist-row {
  display: flex;
  gap: 8px;
  margin-bottom: 8px;
}

/* Upload Dropzone */
.upload-dropzone {
  border: 2px dashed var(--border-strong);
  border-radius: 16px;
  padding: 60px 20px;
  text-align: center;
  background: var(--bg-card);
  transition: border-color var(--transition-fast);
}

.upload-dropzone:hover {
  border-color: var(--primary-blue);
  background: var(--primary-glow);
}

.upload-icon {
  font-size: 3rem;
  margin-bottom: 16px;
}

.upload-dropzone h4 {
  margin: 0 0 8px 0;
  color: var(--text-main);
}

.upload-dropzone p {
  color: var(--text-muted);
  font-size: 0.9rem;
  margin-bottom: 24px;
}

/* Import Overlay */
.import-overlay {
  position: absolute;
  top: 0;
  left: 0;
  width: 100%;
  height: 100%;
  background: rgba(255, 255, 255, 0.9);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 10;
}

.import-dialog {
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 12px;
  padding: 24px;
  width: 500px;
  max-width: 90%;
  box-shadow: var(--shadow-panel);
}

.table-list {
  max-height: 300px;
  overflow-y: auto;
  margin-top: 16px;
}

.table-item {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 10px;
  border-bottom: 1px solid var(--border-subtle);
}

.mt-4 {
  margin-top: 16px;
}

.confirm-overlay {
  position: fixed;
  top: 0;
  left: 0;
  width: 100vw;
  height: 100vh;
  background: rgba(17, 24, 39, 0.5);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 1100;
}

.confirm-box {
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 12px;
  padding: 24px;
  max-width: 400px;
  width: 90%;
  box-shadow: 0 20px 40px rgba(0, 0, 0, 0.15);
}

.confirm-message {
  font-size: 0.95rem;
  color: var(--text-main);
  margin: 0 0 20px 0;
  line-height: 1.5;
}

.confirm-actions {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
}

.toast-banner {
  position: fixed;
  top: 16px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 1200;
  padding: 10px 20px;
  border-radius: 10px;
  font-size: 0.85rem;
  display: flex;
  align-items: center;
  gap: 12px;
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.12);
  max-width: 600px;
  word-break: break-word;
}

.toast-banner.error {
  background: #fef2f2;
  border: 1px solid rgba(239, 68, 68, 0.3);
  color: #b91c1c;
}

.toast-banner.success {
  background: #f0fdf4;
  border: 1px solid rgba(34, 197, 94, 0.3);
  color: #15803d;
}

.toast-close {
  background: transparent;
  border: none;
  font-size: 1.1rem;
  cursor: pointer;
  color: inherit;
  opacity: 0.6;
  padding: 0 2px;
}

.toast-close:hover {
  opacity: 1;
}

.error-banner {
  background: #fef2f2;
  border: 1px solid rgba(239, 68, 68, 0.3);
  color: #b91c1c;
  padding: 10px 14px;
  border-radius: 8px;
  font-size: 0.85rem;
  margin-bottom: 12px;
}

.upload-progress-box {
  max-width: 340px;
  margin: 0 auto 18px;
  text-align: left;
}

.upload-progress-meta {
  display: flex;
  justify-content: space-between;
  font-size: 0.8rem;
  color: var(--text-sub);
  margin-bottom: 6px;
}

.upload-progress-track {
  height: 8px;
  background: var(--border-subtle);
  border-radius: 999px;
  overflow: hidden;
}

.upload-progress-fill {
  height: 100%;
  background: var(--primary-blue);
  transition: width 0.15s ease;
}

.upload-btn-row {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}

.catalog-loading,
.catalog-empty {
  padding: 24px 0;
  text-align: center;
  color: var(--text-muted);
  font-size: 0.88rem;
}

.allowlist-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}

.allowlist-header h5 {
  margin: 0;
}

.discover-picker {
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  padding: 10px;
  margin-bottom: 10px;
  background: var(--bg-app);
}

.discover-toolbar {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 8px;
}

.discover-count {
  font-size: 0.78rem;
  color: var(--text-muted);
  white-space: nowrap;
}

.discover-list {
  max-height: 180px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.discover-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 4px 6px;
  border-radius: 6px;
  cursor: pointer;
  font-size: 0.84rem;
}

.discover-item:hover {
  background: var(--bg-card-hover);
}

.discover-name {
  flex: 1;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.discover-kind {
  font-size: 0.72rem;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--border-subtle);
  color: var(--text-sub);
}
</style>
