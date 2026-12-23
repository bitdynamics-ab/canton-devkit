import type { IncomingMessage, ServerResponse } from "node:http";
import {
  jsonResponse,
  noContent,
  notFound,
  parseJsonBody,
  readRequestBody,
  textResponse,
} from "./http.ts";
import {
  DEFAULT_INSTANCE,
  SCHEMA_VERSION,
  createStore,
  findInstanceSummary,
  instanceNames,
  removeInstance,
  setInstanceStatus,
  upsertInstanceSummary,
  type JsonRecord,
  type MockStore,
} from "./store.ts";
import {
  handleContractsStreamSse,
  handleDarWatchSse,
  handleInstanceProgressSse,
  queueApplyProgress,
  queueCreateProgress,
} from "./sse.ts";

export type MockRouter = ReturnType<typeof createMockRouter>;

export function createMockRouter(fixtureDir?: string) {
  const store = createStore(fixtureDir);
  return {
    store,
    handle(req: IncomingMessage, res: ServerResponse, rawUrl: string): boolean {
      const url = new URL(rawUrl, "http://127.0.0.1");
      const path = url.pathname;
      const method = (req.method ?? "GET").toUpperCase();

      if (path === "/healthz" && method === "GET") {
        textResponse(res, 200, "ok");
        return true;
      }

      if (path === "/api/version" && method === "GET") {
        jsonResponse(res, 200, store.version);
        return true;
      }

      if (path === "/events" && method === "GET") {
        // Global hub — minimal keepalive-only stream.
        res.writeHead(200, {
          "Content-Type": "text/event-stream",
          "Cache-Control": "no-cache",
        });
        const timer = setInterval(() => res.write(": keepalive\n\n"), 30000);
        res.on("close", () => clearInterval(timer));
        return true;
      }

      if (path === "/api/instances" && method === "GET") {
        jsonResponse(res, 200, store.instances);
        return true;
      }

      if (path === "/api/instances" && method === "POST") {
        void handleCreateInstance(req, res, store);
        return true;
      }

      if (path === "/api/instances/restore" && method === "POST") {
        void handleRestore(req, res, store);
        return true;
      }

      const instMatch = path.match(/^\/api\/instances\/([^/]+)(\/.*)?$/);
      if (instMatch) {
        const name = decodeURIComponent(instMatch[1]);
        const rest = instMatch[2] ?? "";
        if (handleInstanceRoute(req, res, store, name, rest, method, url)) return true;
      }

      if (path === "/api/config/builtins" && method === "GET") {
        jsonResponse(res, 200, store.configBuiltins);
        return true;
      }

      if (path === "/api/config/plan" && method === "POST") {
        void handleConfigPlan(req, res, store);
        return true;
      }

      if (path === "/api/doctor" && method === "GET") {
        jsonResponse(res, 200, store.doctor);
        return true;
      }

      if (path === "/api/preflight" && method === "GET") {
        jsonResponse(res, 200, store.preflight);
        return true;
      }

      if (path === "/api/splice/versions" && method === "GET") {
        jsonResponse(res, 200, store.spliceVersions);
        return true;
      }

      if (path === "/api/skills" && method === "GET") {
        jsonResponse(res, 200, store.skills);
        return true;
      }

      if (path === "/api/skills/install" && method === "POST") {
        jsonResponse(res, 200, {
          schema_version: SCHEMA_VERSION,
          installed: ["improve-e2e-tests"],
        });
        return true;
      }

      if (path === "/api/dar/watch/publish" && method === "POST") {
        noContent(res);
        return true;
      }

      if (path === "/api/dar/watch/events" && method === "GET") {
        const instance = url.searchParams.get("instance") ?? DEFAULT_INSTANCE;
        const dar = url.searchParams.get("dar") ?? "token-dar";
        handleDarWatchSse(res, instance, dar);
        return true;
      }

      if (path.startsWith("/api/tokens")) {
        if (handleTokensRoute(req, res, store, path, method, url)) return true;
      }

      if (path.startsWith("/api/parties")) {
        if (handlePartiesRoute(req, res, store, path, method, url)) return true;
      }

      notFound(res);
      return true;
    },
  };
}

async function handleCreateInstance(
  req: IncomingMessage,
  res: ServerResponse,
  store: MockStore,
): Promise<void> {
  const body = parseJsonBody<{ name?: string; version?: string; config_yaml?: string }>(await readRequestBody(req));
  const planned = body?.config_yaml ? String((store.configPlan.plan as JsonRecord).splice_version) : "0.6.4";
  acceptCreate(res, store, body?.name ?? `mock-${Date.now()}`, body?.version ?? planned);
}

async function handleConfigPlan(
  req: IncomingMessage,
  res: ServerResponse,
  store: MockStore,
): Promise<void> {
  const body = parseJsonBody<{ yaml?: string; base_dir?: string; instance?: string }>(await readRequestBody(req));
  const yaml = body?.yaml ?? "";
  if (/^spliceVersion:\s*0\.8\./m.test(yaml)) {
    jsonResponse(res, 200, store.configPlanInvalid);
    return;
  }
  const report = structuredClone(store.configPlan);
  const plan = report.plan as JsonRecord;
  const instance = body?.instance ?? /^name:[ \t]*(\S+)/m.exec(yaml)?.[1];
  if (instance) plan.instance = instance;
  const relative = /^[ \t]*(?:- )?(?:dar|project):[ \t]*([^/\s]\S*)/m.exec(yaml)?.[1];
  if (relative) {
    (plan.packages as JsonRecord[])[0].path = body?.base_dir ? `${body.base_dir}/${relative}` : relative;
  }
  report.issues = remoteIssues(yaml);
  if (body?.instance) report.changes = configChanges(store, body.instance, yaml);
  jsonResponse(res, 200, report);
}

function exportedConfig(store: MockStore, name: string): JsonRecord {
  if (name === DEFAULT_INSTANCE) return store.configExport;
  const version = findInstanceSummary(store, name)?.splice_version;
  return {
    schema_version: SCHEMA_VERSION,
    instance: name,
    basis: "inferred",
    yaml: `version: 1\nname: ${name}\nspliceVersion: ${version}\nvalidators:\n  - name: app-provider\n  - name: app-user\n`,
  };
}

function configChanges(store: MockStore, name: string, yaml: string): JsonRecord {
  const { basis, yaml: exported } = exportedConfig(store, name);
  const lines = (text: string) => text.split("\n").map((l) => l.trim()).filter(Boolean);
  const before = lines(String(exported));
  const after = lines(yaml);
  const items = [
    ...before
      .filter((l) => !after.includes(l))
      .map((l) => ({ class: "recreate", path: "validators", before: l, reason: `removes ${l}` })),
    ...after
      .filter((l) => !before.includes(l))
      .map((l) => ({ class: l.startsWith("- name:") ? "restart" : "provision", path: "validators", after: l, reason: `adds ${l}` })),
  ];
  const highest = ["recreate", "restart", "provision"].find((c) => items.some((i) => i.class === c));
  return { instance: name, basis, class: highest ?? "none", items };
}

async function handleConfigApply(
  req: IncomingMessage,
  res: ServerResponse,
  store: MockStore,
  name: string,
): Promise<void> {
  const body = parseJsonBody<{ yaml?: string; apply_restart?: boolean; recreate?: boolean }>(await readRequestBody(req));
  if (body?.yaml && name === DEFAULT_INSTANCE) store.configExport.yaml = body.yaml;
  queueApplyProgress(store, name, body?.apply_restart || body?.recreate ? "up" : "apply");
  jsonResponse(res, 202, {
    schema_version: SCHEMA_VERSION,
    instance: name,
    events_url: `/api/instances/${encodeURIComponent(name)}/events`,
  });
}

function remoteIssues(yaml: string): JsonRecord[] {
  const lines = yaml.split("\n");
  const block = lines.findIndex((l) => /^remote:[ \t]*$/.test(l));
  if (block < 0) return [];
  const end = lines.findIndex((l, i) => i > block && /^\S/.test(l));
  const line = lines.findIndex((l, i) => i > block && (end < 0 || i < end) && /^[ \t]+host:[ \t]*\S/.test(l));
  if (line < 0) return [];
  const host = lines[line].trim().replace(/^host:[ \t]*/, "");
  return [
    {
      path: "remote.host",
      line: line + 1,
      column: lines[line].indexOf("host:") + 1,
      severity: "warning",
      code: "remote",
      message: `up runs a LocalNet on this machine only, not on ${host}; pass --ignore-remote to up to start this LocalNet here`,
    },
  ];
}

function acceptCreate(res: ServerResponse, store: MockStore, name: string, version: string): void {
  upsertInstanceSummary(store, {
    name,
    status: "creating",
    splice_version: version,
    ports: "",
    started_ago: "just now",
  });
  queueCreateProgress(store, name);
  jsonResponse(res, 202, {
    schema_version: SCHEMA_VERSION,
    instance: name,
    events_url: `/api/instances/${encodeURIComponent(name)}/events`,
  });
}

async function handleRestore(
  req: IncomingMessage,
  res: ServerResponse,
  store: MockStore,
): Promise<void> {
  await readRequestBody(req);
  const name = `restored-${Date.now()}`;
  upsertInstanceSummary(store, {
    name,
    status: "running",
    splice_version: "0.6.4",
    ports: "",
    started_ago: "just now",
  });
  jsonResponse(res, 200, { name, restored: true });
}

function handleInstanceRoute(
  req: IncomingMessage,
  res: ServerResponse,
  store: MockStore,
  name: string,
  rest: string,
  method: string,
  url: URL,
): boolean {
  if (rest === "" && method === "GET") {
    if (!findInstanceSummary(store, name)) {
      notFound(res);
      return true;
    }
    const detail = structuredClone(store.instanceDetail);
    detail.name = name;
    jsonResponse(res, 200, detail);
    return true;
  }

  if (rest === "" && method === "DELETE") {
    removeInstance(store, name);
    noContent(res);
    return true;
  }

  if (rest === "/events" && method === "GET") {
    handleInstanceProgressSse(res, store, name);
    return true;
  }

  if (rest === "/config" && method === "GET") {
    if (name === DEFAULT_INSTANCE) jsonResponse(res, 200, store.configStatus);
    else {
      jsonResponse(res, 409, { code: "INSTANCE_EXISTS", error: `${name}: the instance was not created from a LocalNet config` });
    }
    return true;
  }

  if (rest === "/config/export" && method === "GET") {
    jsonResponse(res, 200, exportedConfig(store, name));
    return true;
  }

  if (rest === "/config/verify" && method === "POST") {
    if (url.searchParams.get("format") === "junit") textResponse(res, 200, "<testsuites></testsuites>\n");
    else jsonResponse(res, 200, store.configVerify);
    return true;
  }

  if (rest === "/config/apply" && method === "POST") {
    void handleConfigApply(req, res, store, name);
    return true;
  }

  if (rest === "/up" && method === "DELETE") {
    noContent(res);
    return true;
  }

  if (rest === "/up" && method === "POST") {
    setInstanceStatus(store, name, "running");
    queueCreateProgress(store, name);
    jsonResponse(res, 202, {
      schema_version: SCHEMA_VERSION,
      instance: name,
      events_url: `/api/instances/${encodeURIComponent(name)}/events`,
    });
    return true;
  }

  if (rest === "/recreate" && method === "POST") {
    setInstanceStatus(store, name, "creating");
    queueCreateProgress(store, name);
    jsonResponse(res, 202, {
      schema_version: SCHEMA_VERSION,
      instance: name,
      events_url: `/api/instances/${encodeURIComponent(name)}/events`,
    });
    return true;
  }

  if (rest === "/start" && method === "POST") {
    setInstanceStatus(store, name, "running");
    noContent(res);
    return true;
  }

  if (
    (rest === "/stop" || rest === "/down" || rest === "/pause") &&
    method === "POST"
  ) {
    setInstanceStatus(store, name, rest === "/pause" ? "paused" : "stopped");
    noContent(res);
    return true;
  }

  if (rest === "/resume" && method === "POST") {
    setInstanceStatus(store, name, "running");
    noContent(res);
    return true;
  }

  if (rest === "/observability" && method === "POST") {
    jsonResponse(res, 200, {
      schema_version: SCHEMA_VERSION,
      instance: name,
      prometheus: true,
      grafana: true,
      enabled: true,
      prometheus_ui: "http://127.0.0.1:9090",
      grafana_ui: "http://127.0.0.1:3000",
    });
    return true;
  }

  if (rest === "/containers" && method === "GET") {
    const body = structuredClone(store.containers);
    body.instance = name;
    jsonResponse(res, 200, body);
    return true;
  }

  const logsMatch = rest.match(/^\/containers\/([^/]+)\/logs$/);
  if (logsMatch && method === "GET") {
    const container = decodeURIComponent(logsMatch[1]);
    textResponse(
      res,
      200,
      `[mock] logs for ${container}\n2026-05-30T10:00:00Z INFO  participant started\n`,
    );
    return true;
  }

  const restartMatch = rest.match(/^\/containers\/([^/]+)\/restart$/);
  if (restartMatch && method === "POST") {
    noContent(res);
    return true;
  }

  if (rest === "/participants" && method === "GET") {
    const body = structuredClone(store.participants);
    body.instance = name;
    jsonResponse(res, 200, body);
    return true;
  }

  if (rest === "/check" && method === "GET") {
    if (url.searchParams.get("format") === "junit") {
      textResponse(res, 200, '<?xml version="1.0" encoding="UTF-8"?>\n<testsuites name="canton-devkit check"></testsuites>\n');
      return true;
    }
    const body = structuredClone(store.check);
    body.target = { kind: "local", name };
    jsonResponse(res, 200, body);
    return true;
  }

  if (rest === "/jwt" && method === "POST") {
    jsonResponse(res, 200, {
      schema_version: SCHEMA_VERSION,
      token: "mock.jwt.token",
      party: "alice::abc",
      audience: "https://canton.network.global",
      role: "app-user",
      participant: "app-user",
      warning_dev_secret: "LocalNet HS256 secret — dev only",
      expires_in_seconds: 3600,
    });
    return true;
  }

  if (rest === "/app-config" && method === "GET") {
    const format = url.searchParams.get("format") ?? "json";
    if (format === "env") {
      textResponse(
        res,
        200,
        "CANTON_PARTICIPANT_URL=http://127.0.0.1:60475\nCANTON_APP_USER_JWT=mock.jwt.token\n",
      );
      return true;
    }
    if (format === "yaml") {
      textResponse(
        res,
        200,
        "participant_url: http://127.0.0.1:60475\napp_user_jwt: mock.jwt.token\n",
      );
      return true;
    }
    jsonResponse(res, 200, {
      schema_version: SCHEMA_VERSION,
      instance: name,
      vars: {
        CANTON_PARTICIPANT_URL: "http://127.0.0.1:60475",
        CANTON_APP_USER_JWT: "mock.jwt.token",
      },
    });
    return true;
  }

  if (rest === "/contracts" && method === "GET") {
    const body = structuredClone(store.contracts);
    body.instance = name;
    jsonResponse(res, 200, body);
    return true;
  }

  if (rest === "/contracts/stream" && method === "GET") {
    handleContractsStreamSse(res);
    return true;
  }

  const contractDetailMatch = rest.match(/^\/contracts\/([^/]+)$/);
  if (contractDetailMatch && method === "GET") {
    const detail = structuredClone(store.contractDetail);
    if (detail.contract && typeof detail.contract === "object") {
      (detail.contract as Record<string, unknown>).contract_id = decodeURIComponent(
        contractDetailMatch[1],
      );
    }
    jsonResponse(res, 200, detail);
    return true;
  }

  if (rest === "/transactions" && method === "GET") {
    const body = structuredClone(store.transactions);
    body.instance = name;
    jsonResponse(res, 200, body);
    return true;
  }

  const txReplayMatch = rest.match(/^\/transactions\/([^/]+)\/replay$/);
  if (txReplayMatch && method === "GET") {
    const replay = structuredClone(store.txReplay);
    replay.update_id = decodeURIComponent(txReplayMatch[1]);
    jsonResponse(res, 200, replay);
    return true;
  }

  if (rest === "/dar" && method === "GET") {
    const body = structuredClone(store.dar);
    body.instance = name;
    jsonResponse(res, 200, body);
    return true;
  }

  if (rest === "/dar" && method === "POST") {
    void readRequestBody(req).then(() => {
      jsonResponse(res, 200, {
        schema_version: SCHEMA_VERSION,
        uploaded: [{ id: "new-dar", name: "uploaded", version: "1.0.0" }],
      });
    });
    return true;
  }

  const darInspectMatch = rest.match(/^\/dar\/([^/]+)\/inspect$/);
  if (darInspectMatch && method === "GET") {
    const body = structuredClone(store.darInspect);
    body.main = decodeURIComponent(darInspectMatch[1]);
    jsonResponse(res, 200, body);
    return true;
  }

  if (rest === "/dar/diff" && method === "GET") {
    jsonResponse(res, 200, {
      schema_version: SCHEMA_VERSION,
      added: [],
      removed: [],
      changed: [],
    });
    return true;
  }

  const darVettingGetMatch = rest.match(/^\/dar\/([^/]+)\/vetting$/);
  if (darVettingGetMatch && method === "GET") {
    const body = structuredClone(store.darVetting);
    body.main = decodeURIComponent(darVettingGetMatch[1]);
    jsonResponse(res, 200, body);
    return true;
  }

  const darVettingPostMatch = rest.match(/^\/dar\/([^/]+)\/vetting\/([^/]+)$/);
  if (darVettingPostMatch && method === "POST") {
    jsonResponse(res, 200, {
      schema_version: SCHEMA_VERSION,
      instance: DEFAULT_INSTANCE,
      main: decodeURIComponent(darVettingPostMatch[1]),
      role: decodeURIComponent(darVettingPostMatch[2]),
      participant: decodeURIComponent(darVettingPostMatch[2]),
      vetted: true,
    });
    return true;
  }

  if (rest === "/metrics/summary" && method === "GET") {
    const body = structuredClone(store.metricsSummary);
    body.instance = name;
    jsonResponse(res, 200, body);
    return true;
  }

  if (rest === "/metrics/range" && method === "GET") {
    jsonResponse(res, 200, store.metricsRange);
    return true;
  }

  if (rest === "/metrics" && method === "GET") {
    jsonResponse(res, 200, { status: "success", data: { result: [] } });
    return true;
  }

  const snapshotMatch = rest === "/snapshot" && method === "POST";
  if (snapshotMatch) {
    void readRequestBody(req).then(() => {
      res.writeHead(200, {
        "Content-Type": "application/gzip",
        "Content-Disposition": `attachment; filename="${name}-snapshot.tar.gz"`,
      });
      res.end(Buffer.from("mock-snapshot"));
    });
    return true;
  }

  return false;
}

function handleTokensRoute(
  _req: IncomingMessage,
  res: ServerResponse,
  store: MockStore,
  path: string,
  method: string,
  url: URL,
): boolean {
  if (path === "/api/tokens" && method === "GET") {
    jsonResponse(res, 200, store.tokens);
    return true;
  }

  if (path === "/api/tokens/matrix" && method === "GET") {
    jsonResponse(res, 200, store.tokensMatrix);
    return true;
  }

  if (path === "/api/tokens" && method === "POST") {
    void readRequestBody(_req).then((raw) => {
      const body = parseJsonBody<{
        name?: string;
        symbol?: string;
        decimals?: number;
        initial_supply?: string;
        issuer?: string;
      }>(raw);
      const symbol = body?.symbol ?? "NEW";
      const issuer = body?.issuer ?? "alice::abc";
      const ref = {
        name: body?.name ?? "New Token",
        symbol,
        decimals: body?.decimals ?? 6,
        initial_supply: body?.initial_supply ?? "0",
        issuer_party: issuer,
        instrument_id: symbol,
        created_at: new Date().toISOString(),
        status: "recorded",
      };
      const instruments = (store.tokens.instruments as unknown[]) ?? [];
      instruments.push({ ...ref, admin: issuer, generation: "v2", on_ledger: true });
      store.tokens.instruments = instruments;
      jsonResponse(res, 201, ref);
    });
    return true;
  }

  if (path === "/api/tokens/demo" && method === "POST") {
    void readRequestBody(_req).then((raw) => {
      const body = parseJsonBody<{ symbol?: string; initial_supply?: string; decimals?: number }>(raw);
      const symbol = body?.symbol ?? "DEMO";
      const initialSupply = body?.initial_supply ?? "1000000";
      const decimals = body?.decimals ?? 6;
      const issuerPartyId = "dso::demo";
      const holderPartyId = "app_user_demo-localparty-1::mock";
      const issuer = {
        alias: "demo-issuer",
        party_id: issuerPartyId,
        role: "app-provider",
        is_local: true,
        created_at: new Date().toISOString(),
      };
      const holder = {
        alias: "app-user",
        party_id: holderPartyId,
        role: "app-user",
        is_local: true,
        created_at: new Date().toISOString(),
      };
      const ref = {
        name: symbol,
        symbol,
        decimals,
        initial_supply: initialSupply,
        issuer_party: issuerPartyId,
        instrument_id: symbol,
        created_at: new Date().toISOString(),
        status: "recorded",
      };
      const instruments = (store.tokens.instruments as unknown[]) ?? [];
      if (!instruments.some((i) => (i as { symbol?: string }).symbol === symbol)) {
        instruments.push({ ...ref, admin: issuerPartyId, generation: "v2", on_ledger: true });
      }
      store.tokens.instruments = instruments;
      jsonResponse(res, 201, { token: ref, issuer, holder, seeded: true });
    });
    return true;
  }

  if (path === "/api/tokens/identity" && method === "GET") {
    const instance = url.searchParams.get("instance") ?? DEFAULT_INSTANCE;
    const identity = structuredClone(store.tokenIdentity) as {
      schema_version: number;
      instance: string;
      available_roles?: string[];
      current_role?: string;
    };
    identity.instance = instance;
    identity.available_roles = identity.available_roles ?? ["app-provider", "app-user", "sv"];
    identity.current_role =
      url.searchParams.get("participant") ?? url.searchParams.get("role") ?? identity.current_role ?? "app-provider";
    jsonResponse(res, 200, identity);
    return true;
  }

  if (path === "/api/tokens/allocations" && method === "GET") {
    jsonResponse(res, 200, store.tokenAllocations);
    return true;
  }

  if (path === "/api/tokens/transfers" && method === "GET") {
    jsonResponse(res, 200, store.tokenTransfers);
    return true;
  }

  const symbolMatch = path.match(/^\/api\/tokens\/([^/]+)(\/.*)?$/);
  if (!symbolMatch) return false;
  const symbol = decodeURIComponent(symbolMatch[1]);
  const sub = symbolMatch[2] ?? "";

  if (sub === "/allocate" && method === "POST") {
    jsonResponse(res, 200, { schema_version: SCHEMA_VERSION, allocation_id: "00allocation-mock" });
    return true;
  }

  const allocationActionMatch = path.match(/^\/api\/tokens\/allocations\/([^/]+)\/(withdraw|cancel)$/);
  if (allocationActionMatch && method === "POST") {
    noContent(res);
    return true;
  }

  if (sub === "" && method === "GET") {
    jsonResponse(res, 200, {
      schema_version: SCHEMA_VERSION,
      symbol,
      instrument_id: symbol,
      admin: "alice::abc",
    });
    return true;
  }

  if (sub === "/summary" && method === "GET") {
    jsonResponse(res, 200, store.tokenSummary);
    return true;
  }

  if (sub === "/activity" && method === "GET") {
    jsonResponse(res, 200, store.tokenActivity);
    return true;
  }

  if (sub === "/holdings" && method === "GET") {
    jsonResponse(res, 200, store.tokenHoldings);
    return true;
  }

  if (sub === "/transfer" && method === "POST") {
    if (url.searchParams.get("plan") === "1") {
      jsonResponse(res, 200, {
        schema_version: SCHEMA_VERSION,
        plan: {
          instrument: symbol,
          from: "bob",
          amount: "100",
          inputs: [{ contract_id: "00abc123", amount: "100.0" }],
          total_input: "100.0",
          change: "0.0",
          sufficient: true,
        },
      });
      return true;
    }
    jsonResponse(res, 201, {
      schema_version: SCHEMA_VERSION,
      transfer_instruction_id: "tx-mock-1",
      settled: false,
    });
    return true;
  }

  if (
    (sub === "/mint" || sub === "/burn" || sub === "/faucet") &&
    method === "POST"
  ) {
    jsonResponse(res, sub === "/mint" ? 201 : 200, {
      schema_version: SCHEMA_VERSION,
      symbol,
      amount: "100",
    });
    return true;
  }

  const acceptMatch = path.match(/^\/api\/tokens\/transfers\/([^/]+)\/accept$/);
  if (acceptMatch && method === "POST") {
    jsonResponse(res, 200, { schema_version: SCHEMA_VERSION, accepted: true });
    return true;
  }

  return false;
}

function handlePartiesRoute(
  req: IncomingMessage,
  res: ServerResponse,
  store: MockStore,
  path: string,
  method: string,
  _url: URL,
): boolean {
  if (path === "/api/parties" && method === "GET") {
    jsonResponse(res, 200, store.parties);
    return true;
  }

  if (path === "/api/parties" && method === "POST") {
    void readRequestBody(req).then((raw) => {
      const body = parseJsonBody<{ alias?: string }>(raw);
      const party = {
        alias: body?.alias ?? "new-party",
        party_id: `${body?.alias ?? "new"}::mock`,
        role: "app-user",
        is_local: true,
        created_at: new Date().toISOString(),
      };
      const list = (store.parties.parties as unknown[]) ?? [];
      list.push(party);
      store.parties.parties = list;
      jsonResponse(res, 201, { schema_version: SCHEMA_VERSION, ...party });
    });
    return true;
  }

  const deleteMatch = path.match(/^\/api\/parties\/([^/]+)$/);
  if (deleteMatch && method === "DELETE") {
    const alias = decodeURIComponent(deleteMatch[1]);
    store.parties.parties = ((store.parties.parties as { alias: string }[]) ?? []).filter(
      (p) => p.alias !== alias,
    );
    noContent(res);
    return true;
  }

  return false;
}

export { instanceNames };
