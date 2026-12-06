import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { CheckReport, CheckResult, TopologyStatusResponse } from "../api";
import { TopologyPanel } from "./TopologyPanel";

function result(id: string, status: CheckResult["status"], message: string): CheckResult {
  return { id, suite: "declared", name: id, status, duration_ms: 1, message };
}

function report(results: CheckResult[]): CheckReport {
  const failed = results.filter((r) => r.status === "fail").length;
  return {
    schema_version: 2,
    target: { kind: "local", name: "lab" },
    devkit_version: "dev",
    splice_version: "0.10.4",
    started_at: "2026-12-06T10:00:00Z",
    duration_ms: 200,
    overall: failed ? "unhealthy" : "healthy",
    summary: { passed: results.length - failed, failed, warned: 0, skipped: 0 },
    results,
  };
}

const node = (name: string, syncs: string[]) => ({
  name,
  kind: "validator" as const,
  origin: "generated" as const,
  synchronizers: syncs.map((synchronizer) => ({ synchronizer, priority: 0 })),
  ports: {},
  host_ports: { ledger: 21501, admin: 21502, json: 21575 },
});

function status(last?: CheckReport): TopologyStatusResponse {
  return {
    schema_version: 2,
    instance: "lab",
    status: "running",
    source: "/Users/dev/lab/lab.yaml",
    plan: {
      splice_version: "0.10.4",
      digest: "sha256:837a45d643571c777036106f7f6933a4",
      upstream_roles: [],
      upstream_equivalent: false,
      nodes: [node("alpha", ["global", "settlement"]), node("beta", ["global"])],
      synchronizers: [
        { name: "global", alias: "global", origin: "upstream", members: ["alpha", "beta"] },
        { name: "settlement", alias: "settlement", origin: "generated", members: ["alpha"] },
      ],
      parties: [{ node: "alpha", hint: "issuer", amulets: "1000", synchronizers: ["global", "settlement"] }],
      users: [{ node: "alpha", id: "issuer-app", primary_party: "issuer", rights: ["CanReadAs"], parties: [] }],
      packages: [{ name: "gate-assets", source: "project", path: "/Users/dev/lab/gate-assets", dars: [], upload_to: ["alpha", "beta"] }],
      vetting: [
        { package: "gate-assets", node: "alpha", synchronizer: "global" },
        { package: "gate-assets", node: "beta", synchronizer: "global" },
        { package: "gate-assets", node: "alpha", synchronizer: "settlement" },
      ],
      databases: [],
      memory: { min_bytes: 0, recommended_bytes: 0, base_min_bytes: 0, base_recommended_bytes: 0, generated_validators: 2, dedicated_synchronizers: 1, upstream_roles_off: 2 },
    },
    last_verify: last,
  };
}

const FRESH = report([
  result("registry.state", "pass", "running, schema 2"),
  result("declared.connection.alpha.settlement", "pass", "connected to settlement"),
  result("declared.party.alpha.issuer", "pass", "issuer::1220 on global, settlement"),
  result("declared.vetting.gate-assets.alpha.settlement", "fail", "1 of 30 packages are not vetted on settlement"),
]);

function stub(statusBody: TopologyStatusResponse, verifyBody: CheckReport): Array<{ url: string; method: string; body?: string }> {
  const calls: Array<{ url: string; method: string; body?: string }> = [];
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation(async (url: string, init?: RequestInit) => {
      calls.push({ url, method: init?.method ?? "GET", ...(init?.body ? { body: String(init.body) } : {}) });
      const body = url.endsWith("/verify") ? verifyBody : statusBody;
      return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
    }),
  );
  return calls;
}

describe("TopologyPanel", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("verifies a running instance and marks each declared cell with the result", async () => {
    const calls = stub(status(), FRESH);
    render(<TopologyPanel name="lab" running />);

    expect(await screen.findByText("/Users/dev/lab/lab.yaml")).toBeInTheDocument();
    expect(screen.getByText("plan 837a45d64357")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Topology file" })).toBeInTheDocument();
    await screen.findByText("1 of 30 packages are not vetted on settlement", { selector: "span" });

    expect(within(screen.getByTestId("vetting-gate-assets-alpha-settlement")).getByLabelText("not met")).toBeInTheDocument();
    expect(within(screen.getByTestId("vetting-gate-assets-alpha-global")).getByLabelText("declared, not verified yet")).toBeInTheDocument();
    expect(screen.queryByTestId("vetting-gate-assets-beta-settlement")).toBeNull();
    expect(within(screen.getByTestId("connection-alpha-settlement")).getByLabelText("met")).toBeInTheDocument();
    expect(within(screen.getByTestId("connection-beta-settlement")).getByLabelText("not declared")).toBeInTheDocument();

    expect(calls).toEqual([
      { url: "/api/instances/lab/topology", method: "GET" },
      { url: "/api/instances/lab/topology/verify", method: "POST", body: "{}" },
    ]);
    expect(screen.getByText("dpm localnet topology verify lab")).toBeInTheDocument();

    await userEvent.click(screen.getByLabelText("Fail on vetting the file does not declare"));
    await waitFor(() => expect(calls).toHaveLength(3));
    expect(calls[2].body).toBe('{"strict_vetting":true}');
    expect(screen.getByText("dpm localnet topology verify --strict-vetting lab")).toBeInTheDocument();
  });

  it("keeps a vetting cell the file does not declare marked as not declared unless verify warns", async () => {
    const undeclared = status();
    undeclared.plan = { ...undeclared.plan!, vetting: undeclared.plan!.vetting.filter((c) => c.node !== "beta") };
    const cellId = "declared.vetting.gate-assets.beta.global";

    stub(undeclared, report([result(cellId, "pass", "not vetted on global, as declared")]));
    const { unmount } = render(<TopologyPanel name="lab" running />);
    const quiet = await screen.findByTestId("vetting-gate-assets-beta-global");
    await waitFor(() => expect(within(quiet).getByLabelText("not declared")).toHaveAttribute("title", "not vetted on global, as declared"));
    unmount();
    vi.unstubAllGlobals();

    stub(undeclared, report([result(cellId, "warn", "vetted on global, which the topology does not declare")]));
    render(<TopologyPanel name="lab" running />);
    const vetted = await screen.findByTestId("vetting-gate-assets-beta-global");
    await waitFor(() => expect(within(vetted).getByLabelText("warning")).toBeInTheDocument());
  });

  it("shows the last verify of a stopped instance without running the checks", async () => {
    const calls = stub(status(report([result("declared.connection.alpha.settlement", "pass", "connected to settlement")])), FRESH);
    render(<TopologyPanel name="lab" running={false} />);
    expect(await screen.findByText("Start lab to verify it against the topology.")).toBeInTheDocument();
    expect(screen.getByText(/Last verify 2026-12-06T10:00:00Z: healthy · 1 passed, 0 failed/)).toBeInTheDocument();
    expect(within(screen.getByTestId("connection-alpha-settlement")).getByLabelText("met")).toBeInTheDocument();
    await waitFor(() => expect(calls).toHaveLength(1));
  });

  it("says when the topology cannot be read", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ error: "read the topology" }), { status: 500, headers: { "Content-Type": "application/json" } }),
      ),
    );
    render(<TopologyPanel name="lab" running />);
    expect(await screen.findByRole("alert")).toHaveTextContent("The topology could not be read: read the topology");
  });

  it("offers a plain instance its topology file", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ error: "lab was not created from a topology file" }), { status: 409, headers: { "Content-Type": "application/json" } }),
      ),
    );
    render(<TopologyPanel name="lab" running />);
    expect(await screen.findByText(/lab was not created from a topology file\. Download the file that describes it/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Download YAML" })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});
