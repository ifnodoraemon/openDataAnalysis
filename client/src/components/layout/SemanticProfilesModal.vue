<template>
  <div v-if="open" class="modal-overlay" @click.self="$emit('close')">
    <div
      class="modal-card"
      role="dialog"
      aria-modal="true"
      aria-labelledby="semantic-modal-title"
    >
      <div class="modal-header">
        <h2 id="semantic-modal-title">🧠 数据事实与用户补丁</h2>
        <button
          type="button"
          class="close-btn"
          aria-label="关闭数据事实弹窗"
          @click="$emit('close')"
        >
          ✕
        </button>
      </div>

      <div class="modal-body">
        <p class="description">
          展示当前会话已采集的数据结构与测量事实，以及经您确认的可复用语义补丁。运行时不会凭空推测业务口径。
        </p>

        <div v-if="summaries.length === 0" class="empty-state">
          <p>当前会话暂无已生成画像的数据源，请先上传或绑定数据表。</p>
        </div>

        <div v-else class="profile-layout">
          <!-- Profile List -->
          <div class="profile-list">
            <button
              v-for="item in enrichedSummaries"
              :key="item.profile_id"
              type="button"
              class="profile-item"
              :class="{ active: item.profile_id === selectedProfileId }"
              @click="selectProfile(item.profile_id)"
            >
              <div class="profile-item-main">
                <span class="profile-table" :title="item.displayTitle">{{
                  item.displayTitle
                }}</span>
                <span class="profile-sub" :title="item.subTitle">{{
                  item.subTitle
                }}</span>
              </div>
              <span
                class="status-pill"
                :class="item.profile_status === 'confirmed' ? 'confirmed' : 'profiled'"
              >
                {{ statusLabel(item.profile_status) }}
              </span>
            </button>
          </div>

          <!-- Profile Detail -->
          <div class="profile-detail">
            <div v-if="loadingDetail" class="state-hint">正在加载数据画像详情...</div>
            <div v-else-if="detailError" class="error-banner">{{ detailError }}</div>
            <template v-else-if="activeDetail">
              <div class="detail-meta">
                <div class="meta-chip">
                  <span class="label">数据源名称</span>
                  <span class="val" :title="activeSourceDisplayName">{{
                    activeSourceDisplayName
                  }}</span>
                </div>
                <div class="meta-chip">
                  <span class="label">查询表名</span>
                  <span class="val mono" :title="activeQueryTableName">{{
                    activeQueryTableName
                  }}</span>
                </div>
                <div class="meta-chip">
                  <span class="label">采集模式</span>
                  <span class="val">{{ profileModeLabel }}</span>
                </div>
                <div class="meta-chip" v-if="resolvedRowCount !== null">
                  <span class="label">总行数</span>
                  <span class="val"
                    >{{ Number(resolvedRowCount).toLocaleString()
                    }}<span v-if="isLiveMode" class="meta-hint">（估算）</span></span
                  >
                </div>
                <div class="meta-chip">
                  <span class="label">字段数</span>
                  <span class="val">{{ resolvedColumnCount }}</span>
                </div>
                <div class="meta-chip">
                  <span class="label">状态</span>
                  <span class="val"
                    >{{ statusLabel(activeDetail.profile_status)
                    }}<span v-if="activeConfirmations.length > 0" class="meta-hint">
                      （{{ activeConfirmations.length }} 条补丁）</span
                    ></span
                  >
                </div>
              </div>

              <div v-if="profileWarnings.length > 0" class="warnings-box">
                <div v-for="(warn, idx) in profileWarnings" :key="idx" class="warning-line">
                  ⚠️ {{ warn }}
                </div>
              </div>

              <div v-if="profileColumns.length > 0" class="columns-table-wrap">
                <table class="columns-table">
                  <thead>
                    <tr>
                      <th>字段名</th>
                      <th>声明类型</th>
                      <th>非空率 / 空值</th>
                      <th>唯一值数</th>
                      <th>样本值 (前 5 项)</th>
                      <th class="col-action-head">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="col in profileColumns" :key="col.name">
                      <td class="mono">
                        <span>{{ col.name }}</span>
                        <span v-if="isPrimaryKeyCol(col.name)" class="col-key-badge pk">主键</span>
                        <span v-if="isPartitionKeyCol(col.name)" class="col-key-badge pt">分区键</span>
                        <span v-if="isIndexedCol(col.name) && !isPrimaryKeyCol(col.name)" class="col-key-badge idx">索引</span>
                      </td>
                      <td>{{ columnDeclaredType(col) }}</td>
                      <td>{{ columnNullSummary(col) }}</td>
                      <td>{{ columnUniqueSummary(col) }}</td>
                      <td class="sample-vals" :title="columnSamplesText(col)">
                        {{ columnSamplesText(col) }}
                      </td>
                      <td class="col-action-cell">
                        <button
                          type="button"
                          class="btn-inline-annotate"
                          @click="annotateColumn(col.name)"
                        >
                          标注字段
                        </button>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>

              <div v-if="activeConfirmations.length > 0" class="assets-box">
                <h4>已确认口径与补丁记录 ({{ activeConfirmations.length }})</h4>
                <div
                  v-for="conf in activeConfirmations"
                  :key="conf.id || conf.createdAt"
                  class="asset-item-card"
                >
                  <div class="asset-item-top">
                    <span
                      class="match-badge"
                      :class="conf.scope === 'workspace' ? 'exact' : 'overlap'"
                    >
                      {{
                        conf.scope === "workspace"
                          ? "工作区复用 (workspace)"
                          : "仅当前会话 (session)"
                      }}
                    </span>
                    <span v-if="conf.createdAt" class="shared-cols">{{
                      formatTimestamp(conf.createdAt)
                    }}</span>
                  </div>
                  <pre class="asset-val-pre">{{ formatPatchDisplay(conf.overridesJSON) }}</pre>
                </div>
              </div>

              <div v-if="matchedAssets.length > 0" class="assets-box">
                <h4>可复用语义资产匹配 ({{ matchedAssets.length }})</h4>
                <div
                  v-for="item in matchedAssets"
                  :key="item.id || item.assetKey"
                  class="asset-item-card"
                >
                  <div class="asset-item-top">
                    <span class="mono">{{ item.assetKey }}</span>
                    <span
                      class="match-badge"
                      :class="item.matchType === 'exact_schema' ? 'exact' : 'overlap'"
                    >
                      {{
                        item.matchType === "exact_schema"
                          ? "精确表结构匹配"
                          : `跨表字段重叠复用 (${Math.round((item.overlapRatio || 0) * 100)}%)`
                      }}
                    </span>
                    <button
                      v-if="item.id"
                      type="button"
                      class="btn-link-danger"
                      :disabled="deletingAssetId === item.id"
                      @click="handleDeleteAsset(item.id)"
                    >
                      {{ deletingAssetId === item.id ? "删除中..." : "删除" }}
                    </button>
                  </div>
                  <div v-if="item.matchType === 'column_overlap' && item.sharedColumns.length > 0" class="shared-cols">
                    共享字段：{{ item.sharedColumns.join("、") }}
                  </div>
                  <div class="asset-val">{{ item.assetValueJSON }}</div>
                </div>
              </div>

              <div class="confirm-box">
                <h4>确认画像 / 添加语义补丁</h4>
                <p class="confirm-guide">
                  请核对上方字段结构与统计事实；若有智能体无法从列名推断的业务口径（如金额单位、指标定义、主时间列或需剔除的测试数据），可点上方「标注字段」或下方快捷模板补充，然后提交确认；若结构无误且无需额外说明，可直接点击「确认结构无误」。
                </p>
                <div class="template-chips">
                  <button
                    type="button"
                    class="template-chip"
                    @click="applyPatchTemplate('field_definitions')"
                  >
                    + 字段含义/单位
                  </button>
                  <button
                    type="button"
                    class="template-chip"
                    @click="applyPatchTemplate('metric_definitions')"
                  >
                    + 指标计算公式
                  </button>
                  <button
                    type="button"
                    class="template-chip"
                    @click="applyPatchTemplate('time_dimension')"
                  >
                    + 主时间列与粒度
                  </button>
                  <button
                    type="button"
                    class="template-chip"
                    @click="applyPatchTemplate('data_filters')"
                  >
                    + 数据过滤说明
                  </button>
                </div>
                <div class="confirm-row">
                  <label class="field-inline">
                    <span>作用域</span>
                    <select v-model="confirmScope" class="input-select">
                      <option value="session">仅当前会话 (session)</option>
                      <option value="workspace">工作区按签名复用 (workspace)</option>
                    </select>
                  </label>
                </div>
                <textarea
                  ref="overridesTextareaRef"
                  v-model="overridesInput"
                  class="overrides-input"
                  rows="4"
                  placeholder="可选：直接输入业务口径文本（如：revenue 单位为元，仅分析已支付订单），或 JSON 补丁；留空直接确认即表示表结构无误。"
                ></textarea>
                <div v-if="confirmFeedback" :class="['feedback-msg', confirmFeedbackType]">
                  {{ confirmFeedback }}
                </div>
                <div class="confirm-actions">
                  <button
                    type="button"
                    class="btn-primary"
                    :disabled="confirming"
                    @click="handleConfirm"
                  >
                    {{
                      confirming
                        ? "提交中..."
                        : overridesInput.trim()
                          ? "提交口径补丁并确认"
                          : "确认结构无误"
                    }}
                  </button>
                </div>
              </div>
            </template>
          </div>
        </div>

        <div v-if="workspaceAssets.length > 0" class="assets-box workspace-assets-box">
          <h4>工作区语义资产管理 ({{ workspaceAssets.length }})</h4>
          <div
            v-for="asset in workspaceAssets"
            :key="asset.id || asset.asset_key"
            class="asset-item-card"
          >
            <div class="asset-item-top">
              <span class="mono">{{ asset.asset_key || asset.id }}</span>
              <span class="shared-cols">签名 {{ (asset.schema_signature || "").slice(0, 12) }}</span>
              <button
                v-if="asset.id"
                type="button"
                class="btn-link-danger"
                :disabled="deletingAssetId === asset.id"
                @click="handleDeleteAsset(asset.id)"
              >
                {{ deletingAssetId === asset.id ? "删除中..." : "删除资产" }}
              </button>
            </div>
            <div class="asset-val">{{ asset.asset_value_json }}</div>
          </div>
        </div>
      </div>

      <div class="modal-footer">
        <button type="button" class="btn-default" @click="$emit('close')">
          关闭
        </button>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, ref, watch } from "vue";
import { useDataSourceStore } from "../../stores/datasource.js";
import { useAgentStore } from "../../stores/agent.js";

const props = defineProps({
  open: { type: Boolean, default: false },
});
const emit = defineEmits(["close"]);

const dataSourceStore = useDataSourceStore();
const agentStore = useAgentStore();

const selectedProfileId = ref("");
const loadingDetail = ref(false);
const detailError = ref("");
const confirmScope = ref("session");
const overridesInput = ref("");
const overridesTextareaRef = ref(null);
const confirming = ref(false);
const confirmFeedback = ref("");
const confirmFeedbackType = ref("success");

const summaries = computed(() =>
  (dataSourceStore.semanticProfileSummaries || []).filter((p) => p?.profile_id),
);

const sessionSources = computed(() => dataSourceStore.sessionSources || []);

function findSourceForProfile(item) {
  if (!item) return null;
  return (
    sessionSources.value.find(
      (s) => s.profile_id && item.profile_id && s.profile_id === item.profile_id,
    ) ||
    sessionSources.value.find(
      (s) =>
        s.analysis_table_name &&
        item.analysis_table_name &&
        s.analysis_table_name === item.analysis_table_name,
    ) ||
    sessionSources.value.find(
      (s) => s.source_id && item.source_id && s.source_id === item.source_id,
    ) ||
    null
  );
}

function sourceDisplayTitle(source, fallbackId = "") {
  if (!source) return fallbackId || "未命名数据表";
  if (source.mode === "live" && source.upstream_object) {
    const qualified = source.upstream_schema
      ? `${source.upstream_schema}.${source.upstream_object}`
      : source.upstream_object;
    return source.display_name ? `${source.display_name} (${qualified})` : qualified;
  }
  return (
    source.display_name ||
    source.upstream_object ||
    source.analysis_table_name ||
    fallbackId ||
    "未命名数据表"
  );
}

const enrichedSummaries = computed(() =>
  summaries.value.map((item) => {
    const src = findSourceForProfile(item);
    const displayTitle = sourceDisplayTitle(
      src,
      item.analysis_table_name || item.source_id,
    );
    const tableTag =
      src?.mode === "live"
        ? [src.upstream_schema, src.upstream_object].filter(Boolean).join(".")
        : item.analysis_table_name || src?.analysis_table_name || item.source_id;
    const shapeParts = [];
    if (src?.row_count != null) {
      shapeParts.push(
        `${Number(src.row_count).toLocaleString()} 行${src.mode === "live" ? "（估算）" : ""}`,
      );
    }
    if (src?.column_count != null) {
      shapeParts.push(`${src.column_count} 列`);
    }
    const subTitle = [tableTag, shapeParts.join(" · ")].filter(Boolean).join(" · ");
    return {
      ...item,
      displayTitle,
      subTitle,
    };
  }),
);

const activeDetail = computed(() =>
  selectedProfileId.value
    ? dataSourceStore.semanticProfileDetails?.[selectedProfileId.value] || null
    : null,
);

const activeSourceSummary = computed(() =>
  findSourceForProfile(activeDetail.value),
);

const profileFacts = computed(() => {
  const raw = activeDetail.value?.profile_json;
  if (!raw) return {};
  if (typeof raw === "string") {
    try {
      return JSON.parse(raw);
    } catch {
      return {};
    }
  }
  return raw;
});

const profileSchema = computed(() => profileFacts.value?.schema || {});
const profileColumns = computed(() => profileSchema.value?.columns || []);
const primaryKeySet = computed(() => {
  const list = profileSchema.value?.primaryKeys || profileSchema.value?.primary_keys || [];
  return new Set(Array.isArray(list) ? list.map((x) => String(x).toLowerCase()) : []);
});
const partitionKeySet = computed(() => {
  const list = profileSchema.value?.partitionKeys || profileSchema.value?.partition_keys || [];
  return new Set(Array.isArray(list) ? list.map((x) => String(x).toLowerCase()) : []);
});
const indexedColSet = computed(() => {
  const list = profileSchema.value?.indexedColumns || profileSchema.value?.indexed_columns || [];
  return new Set(Array.isArray(list) ? list.map((x) => String(x).toLowerCase()) : []);
});

function isPrimaryKeyCol(name) {
  return primaryKeySet.value.has(String(name || "").toLowerCase());
}

function isPartitionKeyCol(name) {
  return partitionKeySet.value.has(String(name || "").toLowerCase());
}

function isIndexedCol(name) {
  return indexedColSet.value.has(String(name || "").toLowerCase());
}
const profileWarnings = computed(() => profileFacts.value?.warnings || []);
const semanticAssets = computed(() => activeDetail.value?.semantic_assets || []);
const workspaceAssets = computed(
  () => dataSourceStore.workspaceSemanticAssets || [],
);
const deletingAssetId = ref("");

const profileMode = computed(
  () =>
    profileFacts.value?.profile_mode ||
    activeSourceSummary.value?.profile_mode ||
    (activeSourceSummary.value?.mode === "live" ? "live" : "exact"),
);

const isLiveMode = computed(
  () =>
    profileMode.value === "live" ||
    activeSourceSummary.value?.mode === "live",
);

const profileModeLabel = computed(() => {
  if (profileMode.value === "live") return "实时目录估算";
  if (profileMode.value === "sampled") return "抽样估计";
  return "全量精确";
});

const activeQueryTableName = computed(
  () =>
    activeDetail.value?.analysis_table_name ||
    profileSchema.value?.tableName ||
    profileSchema.value?.table_name ||
    [
      activeSourceSummary.value?.upstream_schema,
      activeSourceSummary.value?.upstream_object,
    ]
      .filter(Boolean)
      .join(".") ||
    "-",
);

const activeSourceDisplayName = computed(() =>
  sourceDisplayTitle(activeSourceSummary.value, activeQueryTableName.value),
);

const resolvedRowCount = computed(() => {
  const raw =
    profileSchema.value?.rowCount ??
    profileSchema.value?.row_count ??
    activeSourceSummary.value?.row_count;
  return raw == null ? null : Number(raw);
});

const resolvedColumnCount = computed(
  () =>
    profileColumns.value.length ||
    Number(activeSourceSummary.value?.column_count || 0),
);

const activeConfirmations = computed(() => {
  const list = activeDetail.value?.confirmations;
  if (!Array.isArray(list)) return [];
  return list.map((item) => ({
    id: item.id || item.ID || "",
    scope: item.scope || item.Scope || "session",
    overridesJSON: item.overrides_json || item.OverridesJSON || "{}",
    createdAt: item.created_at || item.CreatedAt || "",
  }));
});

function columnDeclaredType(col) {
  return (
    col?.declaredType ||
    col?.declared_type ||
    col?.type ||
    col?.inferred_type ||
    "-"
  );
}

function isLiveWithoutColStats(col) {
  const samples = col?.sampleValues || col?.sample_values;
  return (
    isLiveMode.value &&
    (!Array.isArray(samples) || samples.length === 0) &&
    Number(col?.nonEmptyRate ?? 0) === 0 &&
    Number(col?.uniqueCount ?? 0) === 0
  );
}

function columnNullSummary(col) {
  if (isLiveWithoutColStats(col)) {
    return "实时源不预扫";
  }
  const nonEmptyRate = col?.nonEmptyRate ?? col?.non_empty_rate;
  if (nonEmptyRate != null) {
    const rate = Math.max(0, Math.min(1, Number(nonEmptyRate)));
    const pct = `${(rate * 100).toFixed(1).replace(/\.0$/, "")}%`;
    if (resolvedRowCount.value != null && !isLiveMode.value) {
      const nullCount = Math.max(
        0,
        Math.round(resolvedRowCount.value * (1 - rate)),
      );
      return `${pct}（空值 ${nullCount.toLocaleString()}）`;
    }
    return pct;
  }
  if (col?.null_count != null) {
    return `空值 ${Number(col.null_count).toLocaleString()}`;
  }
  return "-";
}

function columnUniqueSummary(col) {
  if (isLiveWithoutColStats(col)) {
    return "—";
  }
  const unique = col?.uniqueCount ?? col?.unique_count ?? col?.distinct_count;
  return unique == null ? "-" : Number(unique).toLocaleString();
}

function columnSamplesText(col) {
  const samples = col?.sampleValues || col?.sample_values;
  if (!Array.isArray(samples) || samples.length === 0) return "—";
  return samples.slice(0, 5).join("、");
}

function formatPatchDisplay(raw) {
  if (!raw) return "{}";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return String(raw);
  }
}

function formatTimestamp(ts) {
  if (!ts) return "";
  const date = new Date(ts);
  if (Number.isNaN(date.getTime())) return String(ts);
  return date.toLocaleString();
}

function mergePatchObject(patchUpdater) {
  const trimmed = String(overridesInput.value || "").trim();
  let current = {};
  if (trimmed) {
    try {
      const parsed = JSON.parse(trimmed);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        current = parsed;
      } else {
        current = { note: trimmed };
      }
    } catch {
      current = { note: trimmed };
    }
  }
  const next = patchUpdater(current);
  overridesInput.value = JSON.stringify(next, null, 2);
  nextTick(() => {
    overridesTextareaRef.value?.focus();
  });
}

function annotateColumn(colName) {
  if (!colName) return;
  mergePatchObject((current) => {
    const existingDefs =
      current.field_definitions &&
      typeof current.field_definitions === "object" &&
      !Array.isArray(current.field_definitions)
        ? { ...current.field_definitions }
        : {};
    if (!existingDefs[colName]) {
      existingDefs[colName] = "请补充业务含义与单位（例如：成交金额，单位元）";
    }
    return {
      ...current,
      field_definitions: existingDefs,
    };
  });
}

function applyPatchTemplate(kind) {
  mergePatchObject((current) => {
    const next = { ...current };
    if (kind === "field_definitions") {
      if (!next.field_definitions) {
        const firstCol = profileColumns.value[0]?.name || "amount";
        next.field_definitions = {
          [firstCol]: "字段业务含义与计量单位说明",
        };
      }
    } else if (kind === "metric_definitions") {
      if (!next.metric_definitions) {
        next.metric_definitions = {
          指标名称: "例如：净收入 = revenue - refund_amount",
        };
      }
    } else if (kind === "time_dimension") {
      if (!next.time_dimension) {
        const firstCol = profileColumns.value[0]?.name || "created_at";
        next.time_dimension = {
          column: firstCol,
          grain: "day",
          timezone: "Asia/Shanghai",
        };
      }
    } else if (kind === "data_filters") {
      if (!next.data_filters) {
        next.data_filters = "例如：剔除测试账号、已取消订单（status != 'cancelled'）";
      }
    }
    return next;
  });
}

const matchedAssets = computed(() => {
  const matched = activeDetail.value?.matched_semantic_assets;
  if (Array.isArray(matched) && matched.length > 0) {
    return matched.map((item) => {
      const asset = item?.asset || {};
      return {
        id: asset.id || "",
        assetKey: asset.asset_key || asset.AssetKey || asset.id || "",
        assetValueJSON: asset.asset_value_json || asset.AssetValueJSON || "",
        matchType: item.match_type || "exact_schema",
        overlapRatio: Number(item.overlap_ratio || 0),
        sharedColumns: Array.isArray(item.shared_columns)
          ? item.shared_columns
          : [],
      };
    });
  }
  return semanticAssets.value.map((asset) => ({
    id: asset.id || "",
    assetKey: asset.asset_key || asset.AssetKey || asset.id || "",
    assetValueJSON: asset.asset_value_json || asset.AssetValueJSON || "",
    matchType: "exact_schema",
    overlapRatio: 1,
    sharedColumns: [],
  }));
});

async function handleDeleteAsset(assetId) {
  if (!assetId) return;
  deletingAssetId.value = assetId;
  confirmFeedback.value = "";
  try {
    await dataSourceStore.deleteSemanticAsset(
      assetId,
      agentStore.sessionId || "",
    );
    await Promise.allSettled([
      selectedProfileId.value
        ? dataSourceStore.fetchProfileDetail(selectedProfileId.value)
        : Promise.resolve(),
      dataSourceStore.fetchWorkspaceSemanticAssets(),
    ]);
    confirmFeedbackType.value = "success";
    confirmFeedback.value = "语义资产已删除";
  } catch (err) {
    confirmFeedbackType.value = "error";
    confirmFeedback.value = err?.message || "删除语义资产失败";
  } finally {
    deletingAssetId.value = "";
  }
}

function statusLabel(status) {
  return status === "confirmed" ? "已确认" : "已采集";
}

async function selectProfile(profileId) {
  if (!profileId) return;
  selectedProfileId.value = profileId;
  detailError.value = "";
  confirmFeedback.value = "";
  loadingDetail.value = true;
  try {
    await dataSourceStore.fetchProfileDetail(profileId);
  } catch (err) {
    detailError.value = err?.message || "加载数据画像详情失败";
  } finally {
    loadingDetail.value = false;
  }
}

function parseOverrides(rawText) {
  const trimmed = String(rawText || "").trim();
  if (!trimmed) return {};
  if (trimmed.startsWith("{")) {
    try {
      const parsed = JSON.parse(trimmed);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        return parsed;
      }
    } catch {
      throw new Error("JSON 补丁格式无效，请检查大括号与引号");
    }
  }
  return { note: trimmed };
}

async function handleConfirm() {
  if (!selectedProfileId.value) return;
  confirmFeedback.value = "";
  let overrides;
  try {
    overrides = parseOverrides(overridesInput.value);
  } catch (err) {
    confirmFeedbackType.value = "error";
    confirmFeedback.value = err.message;
    return;
  }
  confirming.value = true;
  try {
    await dataSourceStore.confirmProfile(
      selectedProfileId.value,
      confirmScope.value,
      overrides,
      agentStore.sessionId || "",
    );
    await Promise.allSettled([
      dataSourceStore.fetchProfileDetail(selectedProfileId.value),
      dataSourceStore.fetchWorkspaceSemanticAssets(),
      agentStore.sessionId
        ? dataSourceStore.fetchSessionSources(agentStore.sessionId)
        : Promise.resolve(),
    ]);
    confirmFeedbackType.value = "success";
    confirmFeedback.value = "画像确认已保存";
    overridesInput.value = "";
  } catch (err) {
    confirmFeedbackType.value = "error";
    confirmFeedback.value = err?.message || "确认失败";
  } finally {
    confirming.value = false;
  }
}

function handleKeydown(event) {
  if (event.key === "Escape" && props.open) {
    emit("close");
  }
}

watch(
  () => props.open,
  async (open) => {
    if (open) {
      window.addEventListener("keydown", handleKeydown);
      confirmFeedback.value = "";
      if (agentStore.sessionId) {
        try {
          await dataSourceStore.fetchSessionSources(agentStore.sessionId);
        } catch {
          // handled via store.lastError if needed
        }
      }
      dataSourceStore.fetchWorkspaceSemanticAssets().catch(() => {});
      const firstId = summaries.value[0]?.profile_id || "";
      const hasSelected = summaries.value.some(
        (s) => s.profile_id === selectedProfileId.value,
      );
      if (firstId && !hasSelected) {
        await selectProfile(firstId);
      } else if (hasSelected && selectedProfileId.value) {
        await selectProfile(selectedProfileId.value);
      } else {
        selectedProfileId.value = "";
      }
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
  width: min(980px, 100%);
  max-height: 85vh;
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  border-radius: 16px;
  padding: 24px;
  box-shadow: 0 20px 50px rgba(0, 0, 0, 0.15);
  display: flex;
  flex-direction: column;
  gap: 16px;
  overflow: hidden;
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
  gap: 14px;
  overflow-y: auto;
  flex: 1;
}

.description {
  font-size: 0.85rem;
  color: var(--text-sub);
  line-height: 1.5;
}

.empty-state {
  padding: 36px 16px;
  text-align: center;
  color: var(--text-muted);
  background: var(--bg-app);
  border: 1px dashed var(--border-subtle);
  border-radius: 12px;
  font-size: 0.88rem;
}

.profile-layout {
  display: grid;
  grid-template-columns: 220px 1fr;
  gap: 16px;
  min-height: 320px;
}

.profile-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  border-right: 1px solid var(--border-subtle);
  padding-right: 12px;
}

.profile-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-app);
  color: var(--text-main);
  cursor: pointer;
  text-align: left;
  font-size: 0.84rem;
}

.profile-item.active {
  border-color: var(--primary-blue);
  background: rgba(37, 99, 235, 0.08);
}

.profile-item-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  flex: 1;
}

.profile-table {
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.profile-sub {
  font-size: 0.72rem;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.status-pill {
  font-size: 0.7rem;
  padding: 2px 7px;
  border-radius: 999px;
  flex-shrink: 0;
}

.status-pill.confirmed {
  background: rgba(34, 197, 94, 0.14);
  color: #15803d;
}

.status-pill.profiled {
  background: rgba(245, 158, 11, 0.14);
  color: #b45309;
}

.profile-detail {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.detail-meta {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
  gap: 8px;
}

.meta-chip {
  background: var(--bg-app);
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  padding: 8px 10px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.meta-chip .label {
  font-size: 0.72rem;
  color: var(--text-muted);
}

.meta-chip .val {
  font-size: 0.84rem;
  font-weight: 600;
  color: var(--text-main);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.meta-hint {
  font-size: 0.74rem;
  font-weight: 400;
  color: var(--text-muted);
}

.warnings-box {
  background: #fffbeb;
  border: 1px solid rgba(245, 158, 11, 0.3);
  border-radius: 8px;
  padding: 8px 12px;
  font-size: 0.8rem;
  color: #92400e;
}

.columns-table-wrap {
  max-height: 240px;
  overflow: auto;
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
}

.columns-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.8rem;
}

.columns-table th,
.columns-table td {
  padding: 6px 10px;
  border-bottom: 1px solid var(--border-subtle);
  text-align: left;
  vertical-align: top;
}

.columns-table th {
  background: var(--bg-rail);
  color: var(--text-sub);
  font-weight: 600;
  position: sticky;
  top: 0;
  z-index: 1;
}

.sample-vals {
  max-width: 210px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-sub);
}

.col-action-head,
.col-action-cell {
  white-space: nowrap;
  text-align: right;
}

.btn-inline-annotate {
  border: 1px solid var(--border-subtle);
  background: var(--bg-app);
  color: var(--primary-blue, #2563eb);
  border-radius: 6px;
  padding: 2px 8px;
  font-size: 0.72rem;
  cursor: pointer;
}

.btn-inline-annotate:hover {
  border-color: var(--primary-blue, #2563eb);
  background: rgba(37, 99, 235, 0.08);
}

.asset-val-pre {
  margin: 0;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 0.74rem;
  color: var(--text-sub);
  white-space: pre-wrap;
  word-break: break-word;
  background: var(--bg-app);
  padding: 6px 8px;
  border-radius: 6px;
}

.confirm-guide {
  margin: 0;
  font-size: 0.78rem;
  color: var(--text-sub);
  line-height: 1.5;
}

.template-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.template-chip {
  border: 1px solid var(--border-subtle);
  background: var(--bg-card);
  color: var(--text-sub);
  border-radius: 999px;
  padding: 3px 10px;
  font-size: 0.74rem;
  cursor: pointer;
}

.template-chip:hover {
  border-color: var(--primary-blue, #2563eb);
  color: var(--primary-blue, #2563eb);
}

.mono {
  font-family: monospace;
}

.assets-box,
.confirm-box {
  background: var(--bg-app);
  border: 1px solid var(--border-subtle);
  border-radius: 10px;
  padding: 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.assets-box h4,
.confirm-box h4 {
  font-size: 0.85rem;
  color: var(--text-main);
}

.asset-item {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 0.78rem;
  color: var(--text-sub);
}

.asset-item-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px;
  border-radius: 8px;
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  font-size: 0.78rem;
}

.asset-item-top {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.match-badge {
  font-size: 0.7rem;
  padding: 1px 7px;
  border-radius: 999px;
  font-weight: 600;
}

.match-badge.exact {
  background: rgba(34, 197, 94, 0.14);
  color: #15803d;
}

.match-badge.overlap {
  background: rgba(37, 99, 235, 0.12);
  color: var(--primary-blue, #2563eb);
}

.shared-cols {
  font-size: 0.72rem;
  color: var(--text-muted);
}

.btn-link-danger {
  margin-left: auto;
  border: none;
  background: transparent;
  color: #dc2626;
  cursor: pointer;
  font-size: 0.74rem;
  padding: 2px 4px;
}

.btn-link-danger:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.workspace-assets-box {
  margin-top: 8px;
}

.field-inline {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 0.82rem;
  color: var(--text-sub);
}

.input-select,
.overrides-input {
  border: 1px solid var(--border-strong);
  border-radius: 6px;
  background: var(--bg-input);
  color: var(--text-main);
  padding: 6px 10px;
  font-size: 0.82rem;
}

.overrides-input {
  width: 100%;
  resize: vertical;
  font-family: inherit;
}

.confirm-actions {
  display: flex;
  justify-content: flex-end;
}

.feedback-msg {
  font-size: 0.8rem;
  padding: 6px 10px;
  border-radius: 6px;
}

.feedback-msg.success {
  background: #f0fdf4;
  color: #15803d;
}

.feedback-msg.error,
.error-banner {
  background: #fef2f2;
  color: #b91c1c;
  padding: 8px 12px;
  border-radius: 8px;
  font-size: 0.82rem;
}

.state-hint {
  color: var(--text-muted);
  font-size: 0.86rem;
  padding: 20px 0;
}

.modal-footer {
  display: flex;
  justify-content: flex-end;
}

.btn-primary {
  padding: 8px 16px;
  background: var(--primary-blue);
  color: white;
  border: none;
  border-radius: 8px;
  font-weight: 600;
  cursor: pointer;
}

.btn-primary:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}

.btn-default {
  padding: 8px 16px;
  background: var(--bg-card-hover);
  color: var(--text-main);
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  cursor: pointer;
}

.col-key-badge {
  display: inline-block;
  margin-left: 6px;
  padding: 1px 5px;
  border-radius: 4px;
  font-size: 0.66rem;
  font-family: inherit;
  font-weight: 600;
  vertical-align: middle;
}

.col-key-badge.pk {
  background: rgba(37, 99, 235, 0.12);
  color: #1d4ed8;
}

.col-key-badge.pt {
  background: rgba(16, 185, 129, 0.14);
  color: #047857;
}

.col-key-badge.idx {
  background: rgba(100, 116, 139, 0.14);
  color: #475569;
}
</style>
