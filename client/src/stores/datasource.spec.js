import { setActivePinia, createPinia } from "pinia";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { useDataSourceStore } from "./datasource";

global.localStorage = {
  getItem: () => "test-token",
  setItem: () => {},
  removeItem: () => {},
  clear: () => {},
};

describe("data source store", () => {
  beforeEach(() => {
    setActivePinia(createPinia());
  });

  afterEach(() => {
    global.fetch = undefined;
    vi.restoreAllMocks();
  });

  it("sends session_id when confirming a session-scoped semantic profile", async () => {
    const store = useDataSourceStore();
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ profile_id: "sp_1", profile_status: "confirmed" }),
    });
    global.fetch = fetchMock;

    const result = await store.confirmProfile(
      "sp_1",
      "session",
      { annotation: "user supplied" },
      "sess_1",
    );

    expect(result.ok).toBe(true);
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/semantic-profiles/sp_1/confirm",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          session_id: "sess_1",
          scope: "session",
          overrides: { annotation: "user supplied" },
        }),
      }),
    );
  });

  it("surfaces session source fetch failures instead of silently ignoring them", async () => {
    const store = useDataSourceStore();
    global.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 500,
      text: async () => "failed to get data sources\n",
    });

    await expect(store.fetchSessionSources("sess_1")).rejects.toThrow(
      "failed to get data sources",
    );

    expect(store.lastError).toBe("failed to get data sources");
    expect(store.sessionSources).toEqual([]);
  });

  it("derives semantic profile summaries from session source facts", async () => {
    const store = useDataSourceStore();
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      text: async () =>
        JSON.stringify({
          sources: [
            {
              source_id: "ds_1",
              analysis_table_name: "sales",
              profile_status: "profiled",
              profile_id: "sp_1",
              schema_signature: "sig_1",
            },
          ],
        }),
    });

    const result = await store.fetchSessionSources("sess_1");

    expect(result.ok).toBe(true);
    expect(store.semanticProfileSummaries).toEqual([
      {
        profile_id: "sp_1",
        source_id: "ds_1",
        analysis_table_name: "sales",
        profile_status: "profiled",
        schema_signature: "sig_1",
      },
    ]);
  });

  it("returns backend failure text when testing a connection fails", async () => {
    const store = useDataSourceStore();
    global.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 403,
      text: async () => "无权执行此操作",
    });

    const result = await store.testConnection("ds_1");

    expect(result).toEqual({ success: false, error: "无权执行此操作" });
  });

  it("creates SQL sources with separated public config and credential", async () => {
    const store = useDataSourceStore();
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce({
        ok: true,
        status: 201,
        text: async () => JSON.stringify({ id: "ds_1" }),
      })
      .mockResolvedValueOnce({
        ok: true,
        text: async () => JSON.stringify({ data_sources: [] }),
      });
    global.fetch = fetchMock;

    await store.createSQLSource("Analytics", "mysql_connection", {
      source_type: "mysql_connection",
      host: "db.example.com",
      port: 3306,
      database_name: "analytics",
      security_mode_field: "tls_mode",
      security_mode: "verify_identity",
      username: "reader",
      password: "secret",
      allowlist: [{ schema: "public", name: "orders", kind: "table" }],
    });

    const body = JSON.parse(fetchMock.mock.calls[0][1].body);
    expect(body).toEqual({
      name: "Analytics",
      source_type: "mysql_connection",
      config: {
        host: "db.example.com",
        port: 3306,
        database_name: "analytics",
        tls_mode: "verify_identity",
        username: "reader",
        allowlist: [{ schema: "public", name: "orders", kind: "table" }],
      },
      credential: { password: "secret" },
    });
    expect(JSON.stringify(body.config)).not.toContain("secret");
  });

  it("fetches connector source type specs", async () => {
    const store = useDataSourceStore();
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      text: async () =>
        JSON.stringify({
          source_types: [
            {
              source_type: "mysql_connection",
              label: "MySQL",
              category: "sql",
              configurable: true,
            },
          ],
        }),
    });

    const result = await store.fetchSourceTypes();

    expect(result.ok).toBe(true);
    expect(store.sourceTypes).toEqual([
      {
        source_type: "mysql_connection",
        label: "MySQL",
        category: "sql",
        configurable: true,
      },
    ]);
  });

  it("omits credential when updating SQL source without a new password", async () => {
    const store = useDataSourceStore();
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce({
        ok: true,
        text: async () => JSON.stringify({ id: "ds_1" }),
      })
      .mockResolvedValueOnce({
        ok: true,
        text: async () => JSON.stringify({ data_sources: [] }),
      });
    global.fetch = fetchMock;

    await store.updateSQLSource("ds_1", "Analytics", {
      host: "db.example.com",
      port: 5432,
      database_name: "analytics",
      security_mode_field: "ssl_mode",
      security_mode: "require",
      username: "reader",
      password: "",
      allowlist: [{ schema: "public", name: "orders", kind: "table" }],
    });

    const body = JSON.parse(fetchMock.mock.calls[0][1].body);
    expect(body.credential).toBeUndefined();
    expect(body.config.password).toBeUndefined();
    expect(body.config.ssl_mode).toBe("require");
  });

  it("tracks concurrent withLoading calls until all settle", async () => {
    const store = useDataSourceStore();
    let resolveFirst;
    let resolveSecond;
    global.fetch = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveSecond = resolve;
          }),
      );

    const p1 = store.fetchSessionSources("sess_1");
    const p2 = store.fetchWorkspaceDataSources();
    expect(store.loading).toBe(true);

    resolveFirst({ ok: true, text: async () => JSON.stringify({ sources: [] }) });
    await p1;
    expect(store.loading).toBe(true);

    resolveSecond({
      ok: true,
      text: async () => JSON.stringify({ data_sources: [] }),
    });
    await p2;
    expect(store.loading).toBe(false);
  });

  it("resets all state and queues on $reset", () => {
    const store = useDataSourceStore();
    store.sessionSources = [{ source_id: "ds_1" }];
    store.workspaceDataSources = [{ id: "ds_2" }];
    store.semanticProfileSummaries = [{ profile_id: "sp_1" }];
    store.semanticProfileDetails = { sp_1: { profile_id: "sp_1" } };
    store.enqueuePendingWorksheet({ sourceId: "s1", sheets: ["Sheet1"] });
    store.enqueuePendingAgent({ sourceId: "s2", filename: "a.xlsx" });
    store.openModal();
    store.lastError = "some error";

    store.$reset();

    expect(store.sessionSources).toEqual([]);
    expect(store.workspaceDataSources).toEqual([]);
    expect(store.semanticProfileSummaries).toEqual([]);
    expect(store.semanticProfileDetails).toEqual({});
    expect(store.pendingWorksheets).toEqual([]);
    expect(store.pendingAgents).toEqual([]);
    expect(store.modalOpen).toBe(false);
    expect(store.lastError).toBe("");
    expect(store.loading).toBe(false);
  });

  it("sanitizes HTML gateway error responses during file upload", async () => {
    const store = useDataSourceStore();
    global.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 502,
      text: async () => "<!DOCTYPE html><html><body>502 Bad Gateway</body></html>",
    });

    const file = new File(["a,b\n1,2\n"], "test.csv", { type: "text/csv" });
    await expect(store.uploadFile("sess_1", file)).rejects.toThrow(
      "上传失败 (HTTP 502)",
    );
  });

  it("loads and deletes workspace semantic assets while updating profile caches", async () => {
    const store = useDataSourceStore();
    store.semanticProfileDetails = {
      sp_1: {
        profile_id: "sp_1",
        semantic_assets: [{ id: "sa_1", asset_key: "sc_1" }],
        matched_semantic_assets: [
          {
            match_type: "column_overlap",
            overlap_ratio: 0.75,
            shared_columns: ["channel", "spend"],
            asset: { id: "sa_1", asset_key: "sc_1", asset_value_json: '{"note":"ok"}' },
          },
        ],
      },
    };
    global.fetch = vi
      .fn()
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        text: async () =>
          JSON.stringify({
            assets: [{ id: "sa_1", asset_key: "sc_1", asset_value_json: '{"note":"ok"}' }],
          }),
      })
      .mockResolvedValueOnce({
        ok: true,
        status: 204,
        text: async () => "",
      });

    const listRes = await store.fetchWorkspaceSemanticAssets();
    expect(listRes.ok).toBe(true);
    expect(store.workspaceSemanticAssets).toHaveLength(1);

    const delRes = await store.deleteSemanticAsset("sa_1", "sess_1");
    expect(delRes.ok).toBe(true);
    expect(store.workspaceSemanticAssets).toEqual([]);
    expect(store.semanticProfileDetails.sp_1.semantic_assets).toEqual([]);
    expect(store.semanticProfileDetails.sp_1.matched_semantic_assets).toEqual([]);

    store.workspaceSemanticAssets = [{ id: "sa_stale" }];
    store.$reset();
    expect(store.workspaceSemanticAssets).toEqual([]);
  });

  it("discovers upstream database objects without requiring allowlist", async () => {
    const store = useDataSourceStore();
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () =>
        JSON.stringify({
          objects: [
            { schema: "public", name: "orders", kind: "table" },
            { schema: "public", name: "v_sales", kind: "view" },
          ],
        }),
    });

    const result = await store.discoverSourceObjects({
      sourceId: "ds_1",
      sourceType: "postgres_connection",
      config: {
        host: "db.example.com",
        port: 5432,
        database_name: "analytics",
        username: "reader",
        password: "",
        security_mode_field: "ssl_mode",
        security_mode: "require",
        allowlist: [],
      },
    });

    expect(result.ok).toBe(true);
    expect(result.data.objects).toHaveLength(2);
    const [url, init] = global.fetch.mock.calls[0];
    expect(url).toBe("/api/data-sources/discover");
    expect(init.method).toBe("POST");
    const body = JSON.parse(init.body);
    expect(body.source_id).toBe("ds_1");
    expect(body.source_type).toBe("postgres_connection");
    expect(body.credential).toBeUndefined();
    expect(body.config.ssl_mode).toBe("require");
  });
});
