<template>
  <div class="input-bar">
    <!-- Worksheet picker for multi-sheet Excel uploads -->
    <div v-if="pendingWorksheet" class="worksheet-bar">
      <span class="worksheet-label">
        📊 {{ pendingWorksheet.filename }} 包含
        {{ pendingWorksheet.sheets.length }} 个工作表，请选择要导入的表：
      </span>
      <div class="worksheet-options">
        <button
          v-for="sheet in pendingWorksheet.sheets"
          :key="sheet"
          type="button"
          class="worksheet-chip"
          :disabled="isImportingSheet"
          @click="pickWorksheet(sheet)"
        >
          {{ sheet }}
        </button>
        <button
          type="button"
          class="worksheet-chip"
          :disabled="isImportingSheet"
          @click="handoffToAgent(pendingWorksheet)"
        >
          🤖 交给智能体处理
        </button>
        <button
          type="button"
          class="worksheet-chip cancel"
          :disabled="isImportingSheet"
          @click="dismissPendingWorksheet"
        >
          取消
        </button>
      </div>
    </div>

    <!-- Handoff bar for uploads whose structure the strict importer rejects -->
    <div v-if="pendingAgent" class="worksheet-bar">
      <span class="worksheet-label">
        📎 {{ pendingAgent.filename }} 已上传，但结构不符合直接导入要求（{{
          pendingAgent.reason
        }}）
      </span>
      <div class="worksheet-options">
        <button
          type="button"
          class="worksheet-chip"
          @click="handoffToAgent(pendingAgent)"
        >
          🤖 让智能体读懂并导入
        </button>
        <button
          type="button"
          class="worksheet-chip cancel"
          @click="dismissPendingAgent"
        >
          暂不处理
        </button>
      </div>
    </div>

    <!-- Active Data Sources Tag Bar -->
    <div class="upload-area" v-if="dataSourceStore.sessionSources.length > 0">
      <span
        v-for="src in dataSourceStore.sessionSources"
        :key="src.source_object_key"
        class="source-tag"
      >
        <span class="tag-icon">🔗</span>
        <span class="tag-name">{{ sessionSourceTagLabel(src) }}</span>
        <span class="source-meta" v-if="src.row_count"
          >({{ src.row_count }} 行)</span
        >
      </span>
    </div>

    <!-- Report Quote Context Bar -->
    <div v-if="reportQuote && !isWaitingUserInput" class="quote-context">
      <div class="quote-main">
        <span class="quote-kicker">📌 引用研报段落编辑</span>
        <span class="quote-title">{{
          reportQuote.blockLabel || reportQuote.blockId || "选区"
        }}</span>
        <p>{{ quotePreview }}</p>
      </div>
      <button
        class="quote-clear"
        type="button"
        aria-label="取消引用"
        title="取消引用"
        @click="store.clearReportQuote()"
      >
        ×
      </button>
    </div>

    <!-- Input Box Card -->
    <div
      class="input-box-card"
      :class="{ focused: isFocused, disabled: inputDisabled }"
    >
      <!-- User Request Options -->
      <div
        v-if="requestOptions.length > 0"
        class="request-options"
        :class="{ 'multi-select': isMultiSelect }"
      >
        <button
          v-for="option in requestOptions"
          :key="option.id"
          type="button"
          class="request-option-btn"
          :class="{ selected: selectedOptionIds.includes(option.id) }"
          :aria-pressed="selectedOptionIds.includes(option.id)"
          @click="toggleOption(option.id)"
        >
          <span>{{ option.label }}</span>
          <small v-if="option.hint">{{ option.hint }}</small>
        </button>
      </div>

      <textarea
        v-model="input"
        class="input-field"
        :placeholder="inputPlaceholder"
        @keydown.enter.exact.prevent="handleSend"
        @focus="isFocused = true"
        @blur="isFocused = false"
        rows="2"
        :disabled="inputDisabled"
      ></textarea>

      <div class="input-actions-bar">
        <div class="left-tools">
          <label
            class="action-icon-btn"
            :class="{ disabled: isUploading }"
            title="上传 CSV / Excel 数据表"
          >
            <span class="btn-icon">📁</span>
            <span class="btn-label" v-if="!isUploading">上传文件</span>
            <span class="btn-label" v-else>{{
              uploadProgressLabel
            }}</span>
            <input
              type="file"
              accept=".csv,.xlsx"
              multiple
              @change="handleFile"
              :disabled="isUploading"
              hidden
            />
          </label>

          <button
            v-if="isUploading"
            type="button"
            class="action-icon-btn cancel-upload-btn"
            @click="dataSourceStore.cancelUpload()"
            title="取消当前上传"
          >
            <span>取消上传</span>
          </button>

          <button
            type="button"
            class="action-icon-btn"
            @click="dataSourceStore.openModal()"
            title="关联数据源"
          >
            <span class="btn-icon">🔗</span>
            <span class="btn-label">数据源</span>
          </button>
        </div>

        <div class="right-tools">
          <button
            v-if="canSkip"
            type="button"
            class="stop-btn skip-btn"
            @click="handleSkip"
            title="跳过这个问题，让智能体继续"
          >
            跳过
          </button>
          <button
            v-if="isWaitingUserInput"
            type="button"
            class="stop-btn abandon-btn"
            @click="handleStop"
            title="放弃本次提问，结束该任务"
          >
            ✕ 放弃提问
          </button>
          <button
            v-if="isRunning && !isWaitingUserInput"
            type="button"
            class="stop-btn"
            @click="handleStop"
          >
            ■ 中断分析
          </button>
          <button
            type="button"
            class="send-submit-btn"
            @click="handleSend"
            :disabled="isUploading || !canSubmit"
          >
            <span>{{
              isWaitingUserInput
                ? "提交回复"
                : isRunning
                  ? "补充说明"
                  : "发送分析"
            }}</span>
            <span class="shortcut-hint">⏎</span>
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup>
import { ref, computed, watch } from "vue";
import { useAgentTransport } from "../../composables/useAgentTransport.js";
import { useAgentStore } from "../../stores/agent.js";
import { useDataSourceStore } from "../../stores/datasource.js";
import { inputSuggestion } from "../agent/inputSuggestion.js";

const { sendMessage, stop, ensureSession } = useAgentTransport();
const store = useAgentStore();
const dataSourceStore = useDataSourceStore();

const input = ref("");

// 智能体接管请求（本组件或数据源弹窗发起）：预填一条引导消息，由用户确认发送。
// 追加而非覆盖，避免吞掉用户正在输入的草稿。
watch(
  () => store.agentHandoff,
  (req) => {
    if (!req) return;
    const prompt = `请读取数据源 ${req.sourceId}（文件：${req.filename}）的原始文件，先向我说明你识别到的表结构（各工作表的表头与示例数据），我确认后你再清洗数据并导入为可查询的数据表。`;
    input.value = input.value.trim()
      ? `${input.value.trim()}\n${prompt}`
      : prompt;
    store.agentHandoff = null;
  },
);

// Frame card click fills the input with the card's description text.
watch(
  inputSuggestion,
  (text) => {
    if (!text) return;
    input.value = text;
    inputSuggestion.value = null;
  },
);
const isFocused = ref(false);
const isUploading = ref(false);

function sessionSourceTagLabel(src) {
  if (!src) return "";
  if (src.mode === "live" && src.upstream_object) {
    return src.upstream_schema
      ? `${src.upstream_schema}.${src.upstream_object}`
      : src.upstream_object;
  }
  return src.analysis_table_name || src.display_name || "";
}

const uploadProgressLabel = computed(() => {
  const p = dataSourceStore.uploadProgress;
  if (!p?.active) return "上传中...";
  return p.percent > 0 ? `上传中 ${p.percent}%` : "上传中...";
});

const isRunning = computed(() => store.isRunning);
const reportQuote = computed(() => store.reportQuote);
const selectedRun = computed(() => store.getRun(store.selectedRunId) || null);
const activeRun = computed(() => store.getRun(store.activeRunId) || null);
const isWaitingUserInput = computed(
  () => activeRun.value?.status === "waiting_user_input",
);
// A running task accepts supplements, so the composer stays usable: the
// message is queued for the engine's next step instead of starting a new run.
// When allow_custom is false and options exist, disable the text area to
// guide users toward the provided options.
const isCustomDisabled = computed(() => {
  if (!isWaitingUserInput.value) return false;
  const request = userInputRequestMessage.value;
  if (!request) return false;
  return request.allow_custom === false && requestOptions.value.length > 0;
});

const inputDisabled = computed(() => isUploading.value || isCustomDisabled.value);

const inputPlaceholder = computed(() => {
  if (isWaitingUserInput.value) {
    if (pendingAuthorization.value) return "请选择「批准」或「拒绝」后提交...";
    if (isCustomDisabled.value) return "请从上方选项中选择";
    return "请直接在此回复，或选择上方卡片中的选项...";
  }
  if (isRunning.value)
    return "任务运行中，可补充说明或纠正口径（将在下一步生效）...";
  if (reportQuote.value) return "说明希望如何修改引用区域...";
  return "输入目标、上下文、约束或完成标准 (按 Enter 发送)...";
});

const quotePreview = computed(() => {
  const text = reportQuote.value?.selectionText || "";
  return text.length > 120 ? `${text.slice(0, 120)}...` : text;
});

const userInputRequestMessage = computed(() => {
  if (!isWaitingUserInput.value) return null;
  const msgs = store.messages;
  for (let i = msgs.length - 1; i >= 0; i--) {
    const m = msgs[i];
    if (m.type === "user_request_input") return m;
  }
  return null;
});

const requestOptions = computed(() => {
  const msg = userInputRequestMessage.value;
  if (!msg) return [];
  const opts = msg.options || [];
  return opts
    .map((o) => ({
      id: String(o?.id || "").trim(),
      label: String(o?.label || "").trim(),
      hint: String(o?.hint || "").trim(),
    }))
    .filter((o) => o.id && o.label);
});

const isMultiSelect = computed(() => {
  const msg = userInputRequestMessage.value;
  if (!msg) return false;
  return msg.selection_mode === "multiple";
});

const selectedOptionIds = ref([]);

function toggleOption(id) {
  if (isMultiSelect.value) {
    const idx = selectedOptionIds.value.indexOf(id);
    if (idx >= 0) selectedOptionIds.value.splice(idx, 1);
    else selectedOptionIds.value.push(id);
  } else {
    selectedOptionIds.value = [id];
  }
}

// An authorization question is answered by exactly one approve/reject option;
// the client turns that selection into the exact JSON decision the runtime
// verifies. Free text alone cannot be a valid answer, so it is not submittable.
const pendingAuthorization = computed(
  () => userInputRequestMessage.value?.authorization || null,
);

const canSubmit = computed(() => {
  const request = userInputRequestMessage.value;
  if (!isWaitingUserInput.value || !request) {
    return Boolean(input.value.trim()) || selectedOptionIds.value.length > 0;
  }
  if (request.authorization) return selectedOptionIds.value.length === 1;
  if (requestOptions.value.length > 0) {
    if (selectedOptionIds.value.length > 0) return true;
    // Text alone is only a valid answer when the question accepts custom input.
    return request.allow_custom === true && Boolean(input.value.trim());
  }
  return Boolean(input.value.trim());
});

// Only a question the model declared optional may be skipped.
const canSkip = computed(
  () =>
    isWaitingUserInput.value &&
    userInputRequestMessage.value?.required === false,
);

async function handleSkip() {
  const request = userInputRequestMessage.value;
  if (!request || request.required !== false) return;
  const sent = await sendMessage("跳过此问题", {
    payloadContent: JSON.stringify({ response_type: "skip" }),
  });
  if (sent) {
    input.value = "";
    selectedOptionIds.value = [];
    store.clearReportQuote();
  }
}

const MAX_FILE_SIZE = 50 * 1024 * 1024;

// Shared FIFO queues stored on dataSourceStore so DataSourceModal and InputBar
// stay synchronized even when the modal is closed and reopened.
const pendingWorksheet = computed(
  () => dataSourceStore.pendingWorksheets[0] || null,
);
const pendingAgent = computed(() => dataSourceStore.pendingAgents[0] || null);
const isImportingSheet = ref(false);

function handoffToAgent(pending) {
  if (!pending?.sourceId) return;
  store.agentHandoff = {
    sourceId: pending.sourceId,
    filename: pending.filename,
  };
  dataSourceStore.removePendingBySourceId(pending.sourceId);
}

function dismissPendingWorksheet() {
  dataSourceStore.shiftPendingWorksheet();
}

function dismissPendingAgent() {
  dataSourceStore.shiftPendingAgent();
}

async function pickWorksheet(sheet) {
  const pending = pendingWorksheet.value;
  if (!pending || !sheet) return;
  isImportingSheet.value = true;
  try {
    const result = await dataSourceStore.importFromSource(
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
      dataSourceStore.enqueuePendingAgent({
        sourceId: pending.sourceId,
        filename: pending.filename,
        reason: result.import_error || "结构较复杂",
      });
      dataSourceStore.shiftPendingWorksheet();
      return;
    }
    if (result?.ingest_status !== "success") {
      // Only an explicit success status means the sheet was imported; a
      // drifted contract must not render a false 已导入 message.
      throw new Error(result?.message || "导入失败");
    }
    store.addMessage({
      type: "user",
      content: `📎 已导入工作表「${sheet}」（${pending.filename}）`,
    });
    dataSourceStore.shiftPendingWorksheet();
    // importFromSource refreshes session sources on its success path; no
    // second identical GET is needed here.
  } catch (err) {
    store.addMessage({
      type: "error",
      content: `导入工作表失败（${sheet}）: ${err.message}`,
    });
  } finally {
    isImportingSheet.value = false;
  }
}

async function handleFile(e) {
  const files = Array.from(e.target.files || []);
  if (files.length === 0) return;

  const oversized = files.filter((file) => file.size > MAX_FILE_SIZE);
  if (oversized.length > 0) {
    for (const file of oversized) {
      store.addMessage({
        type: "error",
        content: `文件过大（${file.name}，${formatSize(file.size)}），最大支持 ${formatSize(MAX_FILE_SIZE)}`,
      });
    }
  }

  const uploadableFiles = files.filter((file) => file.size <= MAX_FILE_SIZE);
  if (uploadableFiles.length === 0) {
    e.target.value = "";
    return;
  }

  try {
    isUploading.value = true;
    const sessionId = await ensureSession();

    for (const file of uploadableFiles) {
      try {
        const data = await dataSourceStore.uploadFile(sessionId, file);
        if (data?.ingest_status === "worksheet_selection_required") {
          dataSourceStore.enqueuePendingWorksheet({
            sourceId: data.source_id,
            sessionId,
            filename: file.name,
            sheets: data.worksheets || [],
          });
          store.addMessage({
            type: "user",
            content: `📎 ${file.name} 已上传（包含多个工作表，请选择要导入的表）`,
          });
          continue;
        }
        if (data?.ingest_status === "needs_agent") {
          dataSourceStore.enqueuePendingAgent({
            sourceId: data.source_id,
            filename: file.name,
            reason: data.import_error || "结构较复杂",
          });
          store.addMessage({
            type: "user",
            content: `📎 ${file.name} 已上传（结构较复杂，无法直接导入）`,
          });
          continue;
        }
        if (data?.ingest_status === "failed") {
          throw new Error(data.message || "文件已上传，但导入失败");
        }
        store.addMessage({
          type: "user",
          content: `📎 已添加数据源: ${file.name} (${formatSize(file.size)})`,
        });
      } catch (err) {
        store.addMessage({
          type: "error",
          content: `数据源添加失败（${file.name}）: ${err.message}`,
        });
      }
    }

    await dataSourceStore.fetchSessionSources(sessionId);
  } catch (err) {
    store.addMessage({
      type: "error",
      content: `数据源添加失败: ${err.message}`,
    });
  } finally {
    isUploading.value = false;
    e.target.value = "";
  }
}

async function handleSend() {
  // Allow sending if there's text OR selected options
  if (!input.value.trim() && selectedOptionIds.value.length === 0) return;
  // An authorization answer is the selected option, never free text.
  if (
    isWaitingUserInput.value &&
    pendingAuthorization.value &&
    selectedOptionIds.value.length !== 1
  )
    return;

  const request = userInputRequestMessage.value;
  const typedText = input.value.trim();
  let payloadContent = typedText;
  let wireResponse = payloadContent;

  if (isWaitingUserInput.value && request) {
    const selectedOpts = requestOptions.value.filter((o) =>
      selectedOptionIds.value.includes(o.id),
    );
    const labels = selectedOpts.map((o) => `"${o.label}"`).join("、");
    if (pendingAuthorization.value) {
      // Authorization is answered by exactly one selected decision.
      payloadContent = `选择：${labels}`;
    } else if (requestOptions.value.length > 0) {
      // Option questions are answered with the structured selection the runtime
      // validates against the offered options; custom text is only included
      // when the question allows it.
      const allowCustom = request.allow_custom === true;
      const custom = allowCustom ? typedText : "";
      payloadContent = labels ? `选择：${labels}` : "";
      if (custom) {
        payloadContent = payloadContent
          ? `${payloadContent}\n${custom}`
          : custom;
      }
      wireResponse = JSON.stringify({
        response_type: "selection",
        selected_option_ids: selectedOptionIds.value.slice(),
        custom_response: custom,
      });
    }
  }

  if (!payloadContent) return;

  // Build turnContext for report editing
  const turnContext =
    selectedRun.value?.id && selectedRun.value?.report
      ? {
          reportTargetRunId: selectedRun.value.id,
          reportTitle: selectedRun.value.report?.title || "",
        }
      : null;

  // Build editContext from quote
  const quote = reportQuote.value;
  const editContext = quote
    ? {
        scopeKind: quote.scopeKind || "",
        targetRunId: quote.targetRunId || "",
        blockId: quote.blockId || "",
        blockLabel: quote.blockLabel || "",
        selectionText: quote.selectionText || "",
        selectionStart: Number.isInteger(quote.selectionStart)
          ? quote.selectionStart
          : undefined,
        selectionEnd: Number.isInteger(quote.selectionEnd)
          ? quote.selectionEnd
          : undefined,
        selectionRangeSet: quote.selectionRangeSet === true,
      }
    : null;

  if (
    isWaitingUserInput.value &&
    request?.authorization &&
    selectedOptionIds.value.length === 1
  ) {
    wireResponse = JSON.stringify({
      response_type: "authorization",
      authorization_decision: selectedOptionIds.value[0],
      action: request.authorization.action,
      resource_ref: request.authorization.resource_ref,
    });
  }

  const sent = await sendMessage(payloadContent, {
    ...(wireResponse !== payloadContent
      ? { payloadContent: wireResponse }
      : {}),
    ...(editContext ? { editContext } : {}),
    ...(turnContext ? { turnContext } : {}),
  });

  if (sent) {
    input.value = "";
    selectedOptionIds.value = [];
    store.clearReportQuote();
  } else {
    // Restore input if send failed
    input.value = payloadContent;
  }
}

function handleStop() {
  stop();
}

function formatSize(bytes) {
  if (bytes < 1024) return bytes + " B";
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + " KB";
  return (bytes / (1024 * 1024)).toFixed(1) + " MB";
}
</script>

<style scoped>
.input-bar {
  display: flex;
  flex-direction: column;
  gap: 8px;
  background: transparent;
  flex-shrink: 0;
}

.upload-area {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

.worksheet-bar {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 10px;
  padding: 8px 12px;
  font-size: 0.8rem;
}

.worksheet-label {
  color: var(--text-main);
}

.worksheet-options {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}

.worksheet-chip {
  border: 1px solid var(--border-subtle);
  background: var(--bg-app);
  color: var(--text-main);
  border-radius: 20px;
  padding: 3px 12px;
  font-size: 0.78rem;
  cursor: pointer;
}

.worksheet-chip:hover:not(:disabled) {
  border-color: var(--accent);
}

.worksheet-chip:disabled {
  opacity: 0.6;
  cursor: wait;
}

.worksheet-chip.cancel {
  color: var(--text-sub);
}

.source-tag {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 0.76rem;
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  padding: 4px 10px;
  border-radius: 20px;
  color: var(--text-sub);
}

.tag-icon {
  font-size: 0.8rem;
}
.tag-name {
  font-weight: 600;
  color: var(--text-main);
}
.source-meta {
  color: var(--text-muted);
  font-size: 0.7rem;
}

.quote-context {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 10px 14px;
  border: 1px solid rgba(59, 130, 246, 0.3);
  border-left: 4px solid var(--primary-blue);
  border-radius: 10px;
  background: rgba(59, 130, 246, 0.08);
}

.quote-main {
  flex: 1;
  min-width: 0;
}
.quote-kicker {
  font-size: 0.72rem;
  color: var(--primary-blue);
  font-weight: 700;
}
.quote-title {
  font-size: 0.82rem;
  color: var(--text-main);
  font-weight: 600;
}
.quote-context p {
  margin-top: 2px;
  color: var(--text-sub);
  font-size: 0.78rem;
}

.quote-clear {
  width: 22px;
  height: 22px;
  border: none;
  border-radius: 50%;
  background: rgba(0, 0, 0, 0.05);
  color: var(--text-sub);
  cursor: pointer;
}

.quote-clear:hover {
  background: rgba(0, 0, 0, 0.1);
  color: var(--text-main);
}

.input-box-card {
  display: flex;
  flex-direction: column;
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 14px;
  padding: 10px 14px;
  transition: all var(--transition-fast);
  box-shadow: var(--shadow-panel);
}

.input-box-card.focused {
  border-color: var(--border-accent);
  box-shadow: var(--shadow-glow);
}

.input-box-card.disabled {
  opacity: 0.6;
}

.input-field {
  width: 100%;
  background: transparent;
  border: none;
  color: var(--text-main);
  font-size: 0.9rem;
  font-family: inherit;
  resize: none;
  outline: none;
  line-height: 1.5;
}

.input-field::placeholder {
  color: var(--text-muted);
}

.input-actions-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px solid rgba(0, 0, 0, 0.05);
}

.left-tools {
  display: flex;
  align-items: center;
  gap: 8px;
}

.right-tools {
  display: flex;
  align-items: center;
  gap: 8px;
}

.abandon-btn {
  white-space: nowrap;
}

.skip-btn {
  color: var(--text-sub);
  background: transparent;
  border-color: rgba(0, 0, 0, 0.12);
  white-space: nowrap;
}

.action-icon-btn {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 5px 10px;
  background: rgba(0, 0, 0, 0.02);
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  color: var(--text-sub);
  font-size: 0.78rem;
  font-weight: 500;
  cursor: pointer;
  transition: all var(--transition-fast);
}

.action-icon-btn:hover:not(.disabled) {
  background: var(--bg-card-hover);
  color: var(--text-main);
}

.send-submit-btn {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 7px 16px;
  background: linear-gradient(135deg, var(--primary-blue), #2563eb);
  border: none;
  border-radius: 8px;
  color: white;
  font-size: 0.82rem;
  font-weight: 600;
  cursor: pointer;
  transition: all var(--transition-fast);
  box-shadow: 0 2px 8px rgba(37, 99, 235, 0.3);
}

.send-submit-btn:hover:not(:disabled) {
  transform: translateY(-1px);
  box-shadow: 0 4px 12px rgba(37, 99, 235, 0.5);
}

.send-submit-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
  transform: none;
  box-shadow: none;
}

.shortcut-hint {
  font-size: 0.72rem;
  opacity: 0.7;
}

.stop-btn {
  padding: 7px 16px;
  background: rgba(239, 68, 68, 0.05);
  border: 1px solid rgba(239, 68, 68, 0.2);
  border-radius: 8px;
  color: var(--accent-rose);
  font-size: 0.82rem;
  font-weight: 600;
  cursor: pointer;
  transition: all var(--transition-fast);
}

.stop-btn:hover {
  background: rgba(239, 68, 68, 0.1);
}

.request-options {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
  padding-bottom: 12px;
  border-bottom: 1px dashed var(--border-subtle);
}

.request-option-btn {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  background: rgba(0, 0, 0, 0.03);
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  padding: 8px 12px;
  cursor: pointer;
  transition: all var(--transition-fast);
  text-align: left;
}

.request-option-btn:hover {
  background: var(--bg-card-hover);
  border-color: var(--primary-blue);
}

.request-option-btn.selected {
  background: rgba(59, 130, 246, 0.1);
  border-color: var(--primary-blue);
  color: var(--primary-blue);
}

.request-option-btn span {
  font-size: 0.85rem;
  font-weight: 500;
}

.request-option-btn small {
  font-size: 0.7rem;
  color: var(--text-muted);
  margin-top: 4px;
}
</style>
