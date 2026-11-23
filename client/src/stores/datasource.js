import { defineStore } from "pinia";
import { ref } from "vue";
import { useAgentStore } from "./agent.js";
import { formatHttpErrorText } from "../utils/httpError.js";

export const useDataSourceStore = defineStore("dataSource", () => {
  const sessionSources = ref([]);
  const workspaceDataSources = ref([]);
  const sourceTypes = ref([]);
  const semanticProfileSummaries = ref([]);
  const semanticProfileDetails = ref({});
  const workspaceSemanticAssets = ref([]);
  const loading = ref(false);
  const lastError = ref("");
  const modalOpen = ref(false);
  const pendingWorksheets = ref([]);
  const pendingAgents = ref([]);
  const uploadProgress = ref({ active: false, filename: "", percent: 0 });
  let loadingCount = 0;
  let activeUploadXHR = null;

  async function fetchSessionSources(sessionId) {
    if (!sessionId) return { ok: false, error: "缺少会话 ID" };
    return withLoading(async () => {
      const result = await requestJSON(`/api/sessions/${sessionId}/sources`, {
        defaultMessage: "加载会话数据源失败",
      });
      if (!result.ok) return result;

      const data = result.data || {};
      const sources = data.sources || [];
      sessionSources.value = sources;
      const profiles =
        data.profiles ||
        sources.filter((source) => source.profile_id || source.profile_status);
      semanticProfileSummaries.value = profiles.map((p) => ({
        profile_id: p.profile_id,
        source_id: p.source_id,
        analysis_table_name: p.analysis_table_name,
        profile_status: p.profile_status,
        schema_signature: p.schema_signature,
      }));
      return result;
    });
  }

  async function fetchWorkspaceDataSources() {
    return withLoading(async () => {
      const result = await requestJSON("/api/data-sources", {
        defaultMessage: "加载工作区数据源失败",
      });
      if (!result.ok) return result;

      const data = result.data || {};
      workspaceDataSources.value = data.data_sources || [];
      return result;
    });
  }

  async function fetchSourceTypes() {
    return withLoading(async () => {
      const result = await requestJSON("/api/data-source-types", {
        defaultMessage: "加载数据源类型失败",
      });
      if (!result.ok) return result;

      sourceTypes.value = result.data?.source_types || [];
      return result;
    });
  }

  async function fetchProfileDetail(profileId) {
    if (!profileId) return { ok: false, error: "缺少画像 ID" };
    return withLoading(async () => {
      const result = await requestJSON(`/api/semantic-profiles/${profileId}`, {
        defaultMessage: "加载数据画像失败",
      });
      if (!result.ok) return result;

      const data = result.data || {};
      semanticProfileDetails.value[profileId] = data;
      return result;
    });
  }

  async function confirmProfile(profileId, scope, overrides, sessionId = "") {
    return requestJSON(`/api/semantic-profiles/${profileId}/confirm`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ session_id: sessionId, scope, overrides }),
      defaultMessage: "确认画像补丁失败",
    });
  }

  async function fetchWorkspaceSemanticAssets() {
    const result = await requestJSON("/api/semantic-assets", {
      defaultMessage: "加载工作区语义资产失败",
    });
    if (result.ok) {
      workspaceSemanticAssets.value = result.data?.assets || [];
    }
    return result;
  }

  async function deleteSemanticAsset(assetId, sessionId = "") {
    if (!assetId) return { ok: false, error: "缺少资产 ID" };
    const query = sessionId ? `?session_id=${encodeURIComponent(sessionId)}` : "";
    const result = await requestJSON(
      `/api/semantic-assets/${encodeURIComponent(assetId)}${query}`,
      {
        method: "DELETE",
        defaultMessage: "删除语义资产失败",
      },
    );
    if (result.ok) {
      workspaceSemanticAssets.value = workspaceSemanticAssets.value.filter(
        (asset) => asset.id !== assetId,
      );
      const nextDetails = { ...semanticProfileDetails.value };
      for (const [profileId, detail] of Object.entries(nextDetails)) {
        if (!detail) continue;
        nextDetails[profileId] = {
          ...detail,
          semantic_assets: (detail.semantic_assets || []).filter(
            (a) => a.id !== assetId,
          ),
          matched_semantic_assets: (
            detail.matched_semantic_assets || []
          ).filter((m) => (m?.asset?.id || m?.id) !== assetId),
        };
      }
      semanticProfileDetails.value = nextDetails;
    }
    return result;
  }

  async function createSQLSource(name, sourceType, config) {
    const { publicConfig, credential } = splitSQLConfig(config);
    const result = await requestJSON("/api/data-sources", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        name,
        source_type: sourceType,
        config: publicConfig,
        credential,
      }),
      defaultMessage: "创建数据源失败",
    });
    if (result.ok) {
      await fetchWorkspaceDataSources();
    }
    return result;
  }

  async function updateSQLSource(sourceId, name, config) {
    const { publicConfig, credential } = splitSQLConfig(config);
    const payload = { name, config: publicConfig };
    if (credential.password) {
      payload.credential = credential;
    }
    const result = await requestJSON(`/api/data-sources/${sourceId}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
      defaultMessage: "更新数据源失败",
    });
    if (result.ok) {
      await fetchWorkspaceDataSources();
    }
    return result;
  }

  async function deleteWorkspaceSource(sourceId) {
    const result = await requestJSON(`/api/data-sources/${sourceId}`, {
      method: "DELETE",
      defaultMessage: "删除数据源失败",
    });
    if (result.ok) {
      await fetchWorkspaceDataSources();
    }
    return result;
  }

  async function testConnection(sourceId) {
    try {
      const result = await requestJSON(`/api/data-sources/${sourceId}/test`, {
        method: "POST",
        defaultMessage: "请求失败",
      });
      return result.data;
    } catch (e) {
      return { success: false, error: e.message || "请求失败" };
    }
  }

  async function fetchSourceCatalog(sourceId) {
    return requestJSON(`/api/data-sources/${sourceId}/catalog`, {
      defaultMessage: "加载可绑定对象失败",
    });
  }

  async function discoverSourceObjects({
    sourceId = "",
    sourceType,
    config,
    credential,
  } = {}) {
    const { publicConfig, credential: splitCred } = splitSQLConfig(config);
    const effectiveCred = credential ?? splitCred;
    const payload = {
      source_type: sourceType,
      config: publicConfig,
    };
    if (sourceId) {
      payload.source_id = sourceId;
    }
    if (effectiveCred?.password) {
      payload.credential = effectiveCred;
    }
    return requestJSON("/api/data-sources/discover", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
      defaultMessage: "探测数据库对象失败",
    });
  }

  async function importFromSource(
    sourceId,
    sessionId,
    schemaName,
    objectName,
    worksheet = "",
  ) {
    const result = await requestJSON(`/api/data-sources/${sourceId}/import`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        session_id: sessionId,
        schema_name: schemaName,
        object_name: objectName,
        worksheet,
      }),
      defaultMessage: "导入数据失败",
    });
    if (result.ok) {
      await fetchSessionSources(sessionId);
      return result.data;
    }
    return result;
  }

  async function removeSessionSource(sessionId, sourceId, sourceObjectKey) {
    const params = new URLSearchParams({
      source_object_key: sourceObjectKey || "",
    });
    const result = await requestJSON(
      `/api/sessions/${sessionId}/sources/${sourceId}?${params.toString()}`,
      {
        method: "DELETE",
        defaultMessage: "移除会话数据源失败",
      },
    );
    if (result.ok) {
      await fetchSessionSources(sessionId);
    }
    return result;
  }

  function splitSQLConfig(config = {}) {
    const password = config?.password || "";
    const publicConfig = {
      host: config?.host,
      port: config?.port,
      database_name: config?.database_name,
      username: config?.username,
      allowlist: config?.allowlist,
    };
    if (config?.security_mode_field && config?.security_mode) {
      publicConfig[config.security_mode_field] = config.security_mode;
    }
    return {
      publicConfig,
      credential: { password },
    };
  }

  function getAuthHeaders() {
    let token = "";
    try {
      token = useAgentStore().token || "";
    } catch {
      token = "";
    }
    if (!token) {
      token = localStorage.getItem("oda_token") || "";
    }
    return token ? { Authorization: `Bearer ${token}` } : {};
  }

  async function readResponseError(res, defaultMessage) {
    const body = await res.text().catch(() => "");
    return formatHttpErrorText(body, res.status, defaultMessage || "请求失败");
  }

  async function requestJSON(
    url,
    { defaultMessage, headers = {}, ...options } = {},
  ) {
    let res;
    try {
      res = await fetch(url, {
        credentials: "include",
        ...options,
        headers: { ...getAuthHeaders(), ...headers },
      });
    } catch (e) {
      const error = e.message || "网络请求失败";
      lastError.value = error;
      throw new Error(error);
    }
    if (!res.ok) {
      if (res.status === 401) {
        useAgentStore().logout();
      }
      const error = await readResponseError(res, defaultMessage);
      lastError.value = error;
      throw new Error(error);
    }
    return { ok: true, data: await readResponseJSON(res) };
  }

  async function withLoading(operation) {
    loadingCount += 1;
    loading.value = true;
    lastError.value = "";
    try {
      const result = await operation();
      if (result?.ok === false) {
        lastError.value = result.error || "请求失败";
      }
      return result;
    } finally {
      loadingCount = Math.max(0, loadingCount - 1);
      loading.value = loadingCount > 0;
    }
  }

  function openModal() {
    modalOpen.value = true;
  }

  function closeModal() {
    modalOpen.value = false;
  }

  function setModalOpen(val) {
    modalOpen.value = Boolean(val);
  }

  function enqueuePendingWorksheet(item) {
    if (!item?.sourceId) return;
    pendingWorksheets.value = [...pendingWorksheets.value, item];
  }

  function shiftPendingWorksheet() {
    if (pendingWorksheets.value.length === 0) return;
    pendingWorksheets.value = pendingWorksheets.value.slice(1);
  }

  function removePendingBySourceId(sourceId) {
    if (!sourceId) return;
    pendingWorksheets.value = pendingWorksheets.value.filter(
      (p) => p.sourceId !== sourceId,
    );
    pendingAgents.value = pendingAgents.value.filter(
      (p) => p.sourceId !== sourceId,
    );
  }

  function enqueuePendingAgent(item) {
    if (!item?.sourceId) return;
    pendingAgents.value = [...pendingAgents.value, item];
  }

  function shiftPendingAgent() {
    if (pendingAgents.value.length === 0) return;
    pendingAgents.value = pendingAgents.value.slice(1);
  }

  function cancelUpload() {
    if (activeUploadXHR) {
      activeUploadXHR.abort();
      activeUploadXHR = null;
    }
  }

  async function uploadFile(sessionId, file) {
    const formData = new FormData();
    formData.append("file", file);
    const url = `/api/upload?session_id=${encodeURIComponent(sessionId)}`;
    uploadProgress.value = { active: true, filename: file.name, percent: 0 };

    try {
      const useFetchFallback =
        typeof XMLHttpRequest === "undefined" ||
        typeof globalThis.fetch?.mock === "object";
      if (useFetchFallback) {
        const res = await fetch(url, {
          method: "POST",
          credentials: "include",
          headers: getAuthHeaders(),
          body: formData,
        });
        if (!res.ok) {
          if (res.status === 401) {
            useAgentStore().logout();
          }
          throw new Error(await readResponseError(res, "上传失败"));
        }
        uploadProgress.value = { active: true, filename: file.name, percent: 100 };
        return await readResponseJSON(res);
      }

      return await new Promise((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        activeUploadXHR = xhr;
        xhr.open("POST", url);
        xhr.withCredentials = true;
        const auth = getAuthHeaders();
        if (auth.Authorization) {
          xhr.setRequestHeader("Authorization", auth.Authorization);
        }
        xhr.upload.onprogress = (event) => {
          if (event.lengthComputable && event.total > 0) {
            const percent = Math.min(
              100,
              Math.round((event.loaded / event.total) * 100),
            );
            uploadProgress.value = {
              active: true,
              filename: file.name,
              percent,
            };
          }
        };
        xhr.onload = () => {
          if (activeUploadXHR === xhr) activeUploadXHR = null;
          if (xhr.status === 401) {
            useAgentStore().logout();
          }
          if (xhr.status >= 200 && xhr.status < 300) {
            uploadProgress.value = {
              active: true,
              filename: file.name,
              percent: 100,
            };
            try {
              const text = xhr.responseText || "";
              resolve(text.trim() ? JSON.parse(text) : null);
            } catch {
              reject(new Error("上传响应格式无效"));
            }
          } else {
            reject(
              new Error(
                formatHttpErrorText(xhr.responseText, xhr.status, "上传失败"),
              ),
            );
          }
        };
        xhr.onerror = () => {
          if (activeUploadXHR === xhr) activeUploadXHR = null;
          reject(new Error("网络请求失败"));
        };
        xhr.onabort = () => {
          if (activeUploadXHR === xhr) activeUploadXHR = null;
          reject(new Error("已取消上传"));
        };
        xhr.send(formData);
      });
    } finally {
      uploadProgress.value = { active: false, filename: "", percent: 0 };
    }
  }

  async function readResponseJSON(res) {
    if (res.status === 204) return null;
    if (typeof res.text !== "function") {
      return typeof res.json === "function" ? await res.json() : null;
    }
    const body = await res.text();
    return body.trim() ? JSON.parse(body) : null;
  }

  function $reset() {
    cancelUpload();
    sessionSources.value = [];
    workspaceDataSources.value = [];
    semanticProfileSummaries.value = [];
    semanticProfileDetails.value = {};
    workspaceSemanticAssets.value = [];
    pendingWorksheets.value = [];
    pendingAgents.value = [];
    uploadProgress.value = { active: false, filename: "", percent: 0 };
    modalOpen.value = false;
    lastError.value = "";
    loadingCount = 0;
    loading.value = false;
  }

  return {
    sessionSources,
    workspaceDataSources,
    sourceTypes,
    semanticProfileSummaries,
    semanticProfileDetails,
    workspaceSemanticAssets,
    loading,
    lastError,
    modalOpen,
    pendingWorksheets,
    pendingAgents,
    uploadProgress,
    openModal,
    closeModal,
    setModalOpen,
    enqueuePendingWorksheet,
    shiftPendingWorksheet,
    enqueuePendingAgent,
    shiftPendingAgent,
    removePendingBySourceId,
    uploadFile,
    cancelUpload,
    fetchSessionSources,
    fetchWorkspaceDataSources,
    fetchSourceTypes,
    fetchProfileDetail,
    confirmProfile,
    fetchWorkspaceSemanticAssets,
    deleteSemanticAsset,
    createSQLSource,
    updateSQLSource,
    deleteWorkspaceSource,
    testConnection,
    fetchSourceCatalog,
    discoverSourceObjects,
    importFromSource,
    removeSessionSource,
    splitSQLConfig,
    $reset,
  };
});
