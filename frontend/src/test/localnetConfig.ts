import { act } from "@testing-library/react";
import { vi } from "vitest";
import type {
  CheckReport,
  CheckResult,
  LocalNetConfigChanges,
  LocalNetConfigExportResponse,
  LocalNetConfigPlan,
  LocalNetConfigStatusResponse,
  LocalNetConfigNode,
} from "../api";

export const CONFIG_YAML = "version: 1\nname: lab\nvalidators:\n  - name: alpha\n  - name: beta\n";

const node = (name: string, synchronizers: string[]): LocalNetConfigNode => ({
  name,
  kind: "validator",
  origin: "generated",
  synchronizers: synchronizers.map((synchronizer) => ({ synchronizer, priority: 0 })),
  ports: {},
  host_ports: { ledger: 21501, admin: 21502, json: 21575 },
});

export const CONFIG_PLAN: LocalNetConfigPlan = {
  instance: "lab",
  splice_version: "0.11.0",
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
  memory: {
    min_bytes: 0,
    recommended_bytes: 0,
    base_min_bytes: 0,
    base_recommended_bytes: 0,
    generated_validators: 2,
    dedicated_synchronizers: 1,
    upstream_roles_off: 2,
  },
};

export function exportedConfig(basis: LocalNetConfigExportResponse["basis"] = "saved", yaml = CONFIG_YAML): LocalNetConfigExportResponse {
  return { schema_version: 2, instance: "lab", basis, yaml };
}

export function configStatus(change: Partial<LocalNetConfigStatusResponse> = {}): LocalNetConfigStatusResponse {
  return { schema_version: 2, instance: "lab", status: "running", source: "/Users/dev/lab/localnet.yaml", plan: CONFIG_PLAN, ...change };
}

export function configChanges(
  cls: LocalNetConfigChanges["class"],
  basis: LocalNetConfigChanges["basis"] = "saved",
): LocalNetConfigChanges {
  const item = {
    none: null,
    provision: { path: "validators.beta.parties.bob", reason: "adds party bob" },
    restart: { path: "validators.gamma", reason: "adds validator gamma" },
    recreate: { path: "validators.beta", reason: "removes validator beta" },
  }[cls];
  return { instance: "lab", basis, class: cls, items: item ? [{ class: cls, ...item }] : [] };
}

export function declaredResult(id: string, status: CheckResult["status"], message: string): CheckResult {
  return { id, suite: "declared", name: id, status, duration_ms: 1, message };
}

export function verifyReport(results: CheckResult[], started_at = "2026-12-06T10:00:00Z"): CheckReport {
  const failed = results.filter((r) => r.status === "fail").length;
  return {
    schema_version: 2,
    target: { kind: "local", name: "lab" },
    devkit_version: "dev",
    splice_version: "0.11.0",
    started_at,
    duration_ms: 200,
    overall: failed ? "unhealthy" : "healthy",
    summary: { passed: results.length - failed, failed, warned: 0, skipped: 0 },
    results,
  };
}

export interface Call {
  url: string;
  method: string;
  body?: unknown;
}

export function stubApi(answer: (url: string, body: unknown) => unknown): Call[] {
  const calls: Call[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation(async (url: string, init?: RequestInit) => {
      const body = init?.body ? (JSON.parse(String(init.body)) as unknown) : undefined;
      calls.push({ url, method: init?.method ?? "GET", ...(body === undefined ? {} : { body }) });
      const reply = answer(url, body);
      return reply instanceof Response ? reply : new Response(JSON.stringify(reply), { status: 200 });
    }),
  );
  return calls;
}

export const problem = (status: number, code: string, error: string, remediation?: string[]) =>
  new Response(JSON.stringify({ code, error, remediation }), { status });

export const accepted = () =>
  new Response(JSON.stringify({ schema_version: 2, instance: "lab", events_url: "/api/instances/lab/events" }), { status: 202 });

export interface FakeStream {
  url: string;
  closed: boolean;
  emit: (...events: object[]) => void;
}

export function stubEvents(): FakeStream[] {
  const streams: FakeStream[] = [];
  vi.stubGlobal(
    "EventSource",
    class {
      onmessage: ((ev: MessageEvent) => void) | null = null;
      onerror: ((ev: Event) => void) | null = null;
      readyState = 1;
      stream: FakeStream;
      constructor(url: string) {
        let id = 0;
        this.stream = {
          url,
          closed: false,
          emit: (...events) =>
            act(() => {
              for (const event of events) {
                this.onmessage?.({ data: JSON.stringify({ operation: "apply", ...event }), lastEventId: String(++id) } as MessageEvent);
              }
            }),
        };
        streams.push(this.stream);
      }
      close() {
        this.stream.closed = true;
      }
    },
  );
  return streams;
}
