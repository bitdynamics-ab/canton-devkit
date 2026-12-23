import { describe, expect, it } from "vitest";
import type { IncomingMessage, ServerResponse } from "node:http";
import { EventEmitter } from "node:events";
import { createMockRouter } from "./router.ts";

function mockReq(method: string, body = ""): IncomingMessage {
  const req = new EventEmitter() as IncomingMessage & EventEmitter;
  req.method = method;
  process.nextTick(() => {
    if (body) req.emit("data", Buffer.from(body));
    req.emit("end");
  });
  return req;
}

function mockRes(): ServerResponse & { status: number; headers: Record<string, string>; body: string } {
  const res = {
    status: 0,
    headers: {} as Record<string, string>,
    body: "",
    writeHead(status: number, headers?: Record<string, string>) {
      this.status = status;
      if (headers) Object.assign(this.headers, headers);
    },
    end(chunk?: string | Buffer) {
      if (chunk) this.body += String(chunk);
    },
    write(chunk: string) {
      this.body += chunk;
    },
    on() {
      return this;
    },
  };
  return res as ServerResponse & typeof res;
}

describe("mock router", () => {
  it("GET /api/version returns schema 2", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/version");
    expect(res.status).toBe(200);
    const body = JSON.parse(res.body);
    expect(body.schema_version).toBe(2);
  });

  it("GET /api/instances returns seeded demo instance", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/instances");
    const body = JSON.parse(res.body);
    expect(body.instances.some((i: { name: string }) => i.name === "demo")).toBe(true);
  });

  it("POST /api/instances returns 202 and adds instance", async () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(
      mockReq("POST", JSON.stringify({ name: "new-mock", version: "0.6.4" })),
      res,
      "/api/instances",
    );
    await new Promise((r) => setTimeout(r, 10));
    expect(res.status).toBe(202);
    const body = JSON.parse(res.body);
    expect(body.events_url).toContain("/api/instances/new-mock/events");

    const listRes = mockRes();
    router.handle(mockReq("GET"), listRes, "/api/instances");
    const list = JSON.parse(listRes.body);
    expect(list.instances.some((i: { name: string }) => i.name === "new-mock")).toBe(true);
  });

  it("lists the built-in LocalNet configs", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/config/builtins");
    expect(res.status).toBe(200);
    const { builtins } = JSON.parse(res.body) as { builtins: { name: string; yaml: string }[] };
    expect(builtins.map((b) => b.name)).toEqual(["default", "multi-sync"]);
    expect(builtins[1].yaml).toContain("app-synchronizer: {}");
  });

  it("plans a LocalNet config and creates an instance from it", async () => {
    const router = createMockRouter();
    const post = async (path: string, body: object) => {
      const res = mockRes();
      router.handle(mockReq("POST", JSON.stringify(body)), res, path);
      await new Promise((r) => setTimeout(r, 10));
      return res;
    };
    const plan = async (body: object) => JSON.parse((await post("/api/config/plan", body)).body);

    const planned = await plan({ yaml: "version: 1\nname: lab\n" });
    expect(planned).toMatchObject({ valid: true, issues: [], plan: { instance: "lab", splice_version: "0.10.4" } });
    expect((await plan({ yaml: "version: 1\nname: lab\n", instance: "other" })).plan.instance).toBe("other");

    const invalid = await plan({ yaml: "version: 1\nspliceVersion: 0.8.3\n" });
    expect(invalid.valid).toBe(false);
    expect(invalid.issues.map((i: { line: number }) => i.line)).toEqual([2, 4]);

    const remote = await plan({ yaml: "version: 1\nremote:\n  user: deploy\n  host: 203.0.113.10\n" });
    expect(remote.issues).toEqual([
      expect.objectContaining({ code: "remote", line: 4, column: 3, message: expect.stringContaining("not on 203.0.113.10") }),
    ]);

    const yaml = "version: 1\npackages:\n  - dar: deps/app.dar\n";
    expect((await plan({ yaml })).plan.packages[0].path).toBe("deps/app.dar");
    expect((await plan({ yaml, base_dir: "/lab" })).plan.packages[0].path).toBe("/lab/deps/app.dar");

    expect((await post("/api/instances", { name: "lab", config_yaml: yaml, config_base_dir: "/lab" })).status).toBe(202);
    const list = mockRes();
    router.handle(mockReq("GET"), list, "/api/instances");
    expect(JSON.parse(list.body).instances).toContainEqual(expect.objectContaining({ name: "lab", splice_version: "0.10.4" }));
  });

  it("serves the config of an instance and its verify report", () => {
    const router = createMockRouter();
    const read = (method: string, path: string) => {
      const res = mockRes();
      router.handle(mockReq(method), res, `/api/instances/${path}`);
      return res;
    };
    const status = JSON.parse(read("GET", "demo/config").body);
    expect(status.instance).toBe("demo");
    expect(status.plan.synchronizers.map((s: { alias: string }) => s.alias)).toEqual(["global", "settlement"]);
    expect(status.last_verify.overall).toBe("healthy");

    const report = JSON.parse(read("POST", "demo/config/verify").body);
    expect(report.overall).toBe("unhealthy");
    expect(report.results.find((r: { status: string }) => r.status === "fail").id).toBe("declared.vetting.gate-assets.alpha.settlement");
    expect(read("POST", "demo/config/verify?format=junit").body).toContain("<testsuites");

    expect(read("GET", "localnet-1/config").status).toBe(409);
    expect(JSON.parse(read("GET", "localnet-1/config/export").body)).toMatchObject({ instance: "localnet-1", basis: "inferred" });
  });

  it("exports the config of an instance and applies a changed one", async () => {
    const router = createMockRouter();
    const post = async (path: string, body: object) => {
      const res = mockRes();
      router.handle(mockReq("POST", JSON.stringify(body)), res, path);
      await new Promise((r) => setTimeout(r, 10));
      return { status: res.status, body: JSON.parse(res.body) };
    };
    const exported = () => {
      const res = mockRes();
      router.handle(mockReq("GET"), res, "/api/instances/demo/config/export");
      return JSON.parse(res.body);
    };
    const changes = async (yaml: string) => (await post("/api/config/plan", { yaml, instance: "demo" })).body.changes;

    const { yaml, basis } = exported();
    expect(basis).toBe("saved");
    expect(yaml).toContain("name: demo");
    expect(await changes(yaml)).toMatchObject({ instance: "demo", basis: "saved", class: "none", items: [] });
    expect((await changes(`${yaml}  - name: gamma\n`)).class).toBe("restart");
    expect((await changes(`${yaml}    parties: [carol]\n`)).class).toBe("provision");
    expect((await changes("version: 1\nname: demo\n")).class).toBe("recreate");

    const edited = `${yaml}  - name: gamma\n`;
    const applied = await post("/api/instances/demo/config/apply", { yaml: edited, apply_restart: true });
    expect(applied).toMatchObject({ status: 202, body: { events_url: "/api/instances/demo/events" } });
    expect(exported().yaml).toBe(edited);
    expect(router.store.progressQueues.get("demo")?.at(-1)).toMatchObject({ kind: "done", operation: "up" });
  });

  it("unmatched route returns 404 envelope", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/unknown-endpoint");
    expect(res.status).toBe(404);
    const body = JSON.parse(res.body);
    expect(body.code).toBe("NOT_FOUND");
  });

  it("GET /api/tokens/identity returns roles for the requested instance", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/tokens/identity?instance=demo&role=app-provider");
    expect(res.status).toBe(200);
    const body = JSON.parse(res.body);
    expect(body.schema_version).toBe(2);
    expect(body.instance).toBe("demo");
    expect(body.available_roles).toContain("app-user");
    expect(body.current_role).toBe("app-provider");
  });

  it("GET /api/instances/{name}/participants returns the participant topology", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/instances/localnet-1/participants");
    expect(res.status).toBe(200);
    const body = JSON.parse(res.body);
    expect(body.instance).toBe("localnet-1");
    expect(body.default_participant).toBe("app-provider");
    expect(body.participants.map((p: { name: string }) => p.name)).toEqual(["app-provider", "app-user", "sv"]);
    expect(body.participants[2]).toMatchObject({ ui_port_key: "sv_ui", has_wallet_ui: true, has_ans: false });
  });

  it("GET /api/instances/{name}/check returns a check report", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/instances/localnet-1/check");
    expect(res.status).toBe(200);
    const body = JSON.parse(res.body);
    expect(body.target).toEqual({ kind: "local", name: "localnet-1" });
    expect(body.overall).toBe("degraded");
    expect(body.results.some((r: { status: string }) => r.status === "warn")).toBe(true);

    const junit = mockRes();
    router.handle(mockReq("GET"), junit, "/api/instances/localnet-1/check?format=junit");
    expect(junit.body).toContain("<testsuites");
  });

  it("GET /api/tokens/identity honours ?participant=", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/tokens/identity?instance=demo&participant=sv");
    expect(JSON.parse(res.body).current_role).toBe("sv");
  });

  it("GET /api/tokens/allocations returns the seeded list", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/tokens/allocations?instance=demo");
    expect(res.status).toBe(200);
    const body = JSON.parse(res.body);
    expect(Array.isArray(body.allocations)).toBe(true);
    expect(typeof body.aliases).toBe("object");
  });

  it("GET /api/tokens/transfers returns the pending offers list", () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/tokens/transfers?instance=demo");
    expect(res.status).toBe(200);
    const body = JSON.parse(res.body);
    expect(Array.isArray(body.pending_transfers)).toBe(true);
    expect(typeof body.aliases).toBe("object");
  });

  it("POST /api/tokens/identity does not fall through to the token-detail route", () => {
    // The generic /api/tokens/{symbol} regex must not swallow /identity.
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("GET"), res, "/api/tokens/identity");
    const body = JSON.parse(res.body);
    expect(body.available_roles).toBeDefined();
    expect(body.symbol).toBeUndefined();
  });

  it("POST /api/tokens returns a full TokenRef", async () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(
      mockReq("POST", JSON.stringify({ name: "RTK", symbol: "RTK", decimals: 6, initial_supply: "1000", issuer: "alice::abc" })),
      res,
      "/api/tokens?instance=demo",
    );
    await new Promise((r) => setTimeout(r, 10));
    expect(res.status).toBe(201);
    const body = JSON.parse(res.body);
    expect(body.symbol).toBe("RTK");
    expect(body.issuer_party).toBe("alice::abc");
    expect(body.instrument_id).toBe("RTK");
  });

  it("POST /api/tokens/demo returns the DemoResult shape", async () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("POST", "{}"), res, "/api/tokens/demo?instance=demo");
    await new Promise((r) => setTimeout(r, 10));
    expect(res.status).toBe(201);
    const body = JSON.parse(res.body);
    expect(body.token.symbol).toBeDefined();
    expect(body.issuer.party_id).toBeDefined();
    expect(body.holder).toBeDefined();
    expect(body.seeded).toBe(true);
  });

  it("POST /api/tokens/{symbol}/allocate returns an allocation id", async () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(mockReq("POST", "{}"), res, "/api/tokens/DEMO/allocate?instance=demo");
    expect(res.status).toBe(200);
    const body = JSON.parse(res.body);
    expect(body.allocation_id).toBeDefined();
  });

  it("POST /api/tokens/allocations/{id}/withdraw and /cancel return 204", () => {
    const router = createMockRouter();
    for (const action of ["withdraw", "cancel"]) {
      const res = mockRes();
      router.handle(
        mockReq("POST", "{}"),
        res,
        `/api/tokens/allocations/00allocation1/${action}?instance=demo`,
      );
      expect(res.status).toBe(204);
    }
  });

  it("POST /api/tokens/{symbol}/transfer returns transfer_instruction_id + settled", async () => {
    const router = createMockRouter();
    const res = mockRes();
    router.handle(
      mockReq("POST", JSON.stringify({ from: "bob", to: "alice", amount: "100" })),
      res,
      "/api/tokens/RTK/transfer?instance=demo",
    );
    expect(res.status).toBe(201);
    const body = JSON.parse(res.body);
    expect(body.transfer_instruction_id).toBe("tx-mock-1");
    expect(body.settled).toBe(false);
  });
});
