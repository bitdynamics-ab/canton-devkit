import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { TopologyChanges, TopologyPlan } from "../api";
import { TopologyChange, applyActionFor, applyCommand } from "./TopologyChange";

const PLAN: TopologyPlan = {
  splice_version: "0.10.4",
  digest: "sha256:abc",
  upstream_roles: [],
  upstream_equivalent: false,
  nodes: [
    {
      name: "alpha",
      kind: "validator",
      origin: "generated",
      synchronizers: [{ synchronizer: "global", priority: 0 }],
      ports: {},
      host_ports: {},
    },
  ],
  synchronizers: [{ name: "global", alias: "global", origin: "upstream", members: ["alpha"] }],
  parties: [{ node: "alpha", hint: "issuer", synchronizers: ["global"] }],
  users: [],
  packages: [],
  vetting: [],
  databases: [],
  memory: { min_bytes: 0, recommended_bytes: 0, base_min_bytes: 0, base_recommended_bytes: 0, generated_validators: 1, dedicated_synchronizers: 0, upstream_roles_off: 2 },
};

const YAML = "version: 1\nname: lab\n";

function changes(cls: TopologyChanges["class"], basis: TopologyChanges["basis"] = "saved"): TopologyChanges {
  const items =
    cls === "none"
      ? []
      : [{ class: cls, path: cls === "provision" ? "parties.alpha.bob" : "validators.beta", reason: cls === "provision" ? "allocates bob" : "adds validator beta" }];
  return { instance: "lab", basis, class: cls, items };
}

type Call = { url: string; method: string; body?: string };

function stub(planned: TopologyChanges, basis: TopologyChanges["basis"] = "saved"): Call[] {
  const calls: Call[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation(async (url: string, init?: RequestInit) => {
      calls.push({ url, method: init?.method ?? "GET", ...(init?.body ? { body: String(init.body) } : {}) });
      const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
      if (url.endsWith("/topology/export")) return json({ schema_version: 2, instance: "lab", basis, yaml: YAML });
      if (url === "/api/topology/plan") return json({ schema_version: 2, valid: true, issues: [], plan: PLAN, changes: planned });
      if (url.endsWith("/topology/apply")) {
        return new Response(JSON.stringify({ schema_version: 2, instance: "lab", events_url: "/api/instances/lab/events" }), {
          status: 202,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response("{}", { status: 404 });
    }),
  );
  return calls;
}

const sources: { onmessage: ((ev: MessageEvent) => void) | null }[] = [];

function emit(payload: object) {
  act(() => {
    sources[sources.length - 1].onmessage?.({ data: JSON.stringify(payload) } as MessageEvent);
  });
}

async function openEditor() {
  await userEvent.click(screen.getByRole("button", { name: "Change the topology…" }));
  expect(await screen.findByLabelText("Topology YAML")).toHaveValue(YAML);
}

function applied(calls: Call[]) {
  return calls.filter((c) => c.url === "/api/instances/lab/topology/apply").map((c) => JSON.parse(c.body ?? "{}"));
}

describe("applyActionFor", () => {
  it("picks the action the change class needs", () => {
    expect(applyActionFor(changes("none"))).toBe("apply");
    expect(applyActionFor(changes("provision"))).toBe("apply");
    expect(applyActionFor(changes("restart"))).toBe("restart");
    expect(applyActionFor(changes("recreate"))).toBe("recreate");
    expect(applyActionFor(changes("provision", "inferred"))).toBe("restart");
    expect(applyActionFor(changes("recreate", "inferred"))).toBe("recreate");
  });

  it("names the CLI command for each action", () => {
    expect(applyCommand("lab", "apply")).toBe("dpm localnet topology apply lab -f <file>");
    expect(applyCommand("lab", "apply", "funding")).toBe("dpm localnet topology apply lab -f <file> --phase funding");
    expect(applyCommand("lab", "restart")).toBe("dpm localnet up lab -f <file> --apply-restart");
    expect(applyCommand("lab", "recreate")).toBe("dpm localnet up lab -f <file> --recreate");
  });
});

describe("TopologyChange", () => {
  beforeEach(() => {
    sources.length = 0;
    vi.stubGlobal(
      "EventSource",
      class {
        onmessage: ((ev: MessageEvent) => void) | null = null;
        onerror: ((ev: Event) => void) | null = null;
        constructor() {
          sources.push(this);
        }
        close() {}
      } as unknown as typeof EventSource,
    );
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("plans the edited file against the instance and applies its provisioning changes", async () => {
    const calls = stub(changes("provision"));
    const onApplied = vi.fn();
    render(<TopologyChange name="lab" running source="/Users/dev/lab/lab.yaml" topology onApplied={onApplied} />);
    await openEditor();
    expect(screen.getByPlaceholderText("/path/to/the/folder/of/localnet.yaml")).toHaveValue("/Users/dev/lab");

    const list = await screen.findByRole("list", { name: "Changes" });
    expect(within(list).getByText(/parties\.alpha\.bob: allocates bob/)).toBeInTheDocument();
    const plan = calls.find((c) => c.url === "/api/topology/plan");
    expect(JSON.parse(plan?.body ?? "{}")).toEqual({ yaml: YAML, base_dir: "/Users/dev/lab", instance: "lab" });
    expect(screen.queryByLabelText("Provisioning phase")).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(applied(calls)).toEqual([{ yaml: YAML, base_dir: "/Users/dev/lab" }]));
    expect(await screen.findByText(/Applying/)).toBeInTheDocument();

    emit({ operation: "apply", kind: "done" });
    expect(await screen.findByText("Applied and verified.")).toBeInTheDocument();
    expect(onApplied).toHaveBeenCalledTimes(1);
  });

  it("shows why an apply failed", async () => {
    stub(changes("provision"));
    render(<TopologyChange name="lab" running topology onApplied={() => {}} />);
    await openEditor();
    await screen.findByRole("list", { name: "Changes" });
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(sources).toHaveLength(1));
    emit({ operation: "apply", kind: "step.failed", step: "verify", summary: "1 declared check is not met", cause: "declared.party.alpha.bob" });
    expect(await screen.findByText("1 declared check is not met")).toBeInTheDocument();
    expect(screen.getByText("declared.party.alpha.bob")).toBeInTheDocument();
  });

  it("asks a stopped instance to start before provisioning changes", async () => {
    const calls = stub(changes("provision"));
    render(<TopologyChange name="lab" running={false} topology onApplied={() => {}} />);
    await openEditor();
    expect(await screen.findByText("Start lab to apply these changes.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    expect(applied(calls)).toEqual([]);
  });

  it("recreates the containers only after the user confirms", async () => {
    const calls = stub(changes("restart"));
    render(<TopologyChange name="lab" running={false} topology onApplied={() => {}} />);
    await openEditor();
    const button = await screen.findByRole("button", { name: "Apply and restart" });
    expect(button).toBeDisabled();
    expect(screen.getByText("dpm localnet up lab -f <file> --apply-restart")).toBeInTheDocument();

    await userEvent.click(screen.getByLabelText("Recreate lab's containers to apply this file; the ledger data is kept"));
    await userEvent.click(button);
    await waitFor(() => expect(applied(calls)).toEqual([{ yaml: YAML, apply_restart: true }]));
  });

  it("deletes the ledger data only after the user confirms a recreate", async () => {
    const calls = stub(changes("recreate"));
    render(<TopologyChange name="lab" running topology onApplied={() => {}} />);
    await openEditor();
    const button = await screen.findByRole("button", { name: "Recreate" });
    expect(button).toBeDisabled();
    await userEvent.click(screen.getByLabelText("Delete lab's ledger data and create it again from this file"));
    await userEvent.click(button);
    await waitFor(() => expect(applied(calls)).toEqual([{ yaml: YAML, recreate: true }]));
  });

  it("re-runs one provisioning phase when the file has no changes", async () => {
    const calls = stub(changes("none"));
    render(<TopologyChange name="lab" running topology onApplied={() => {}} />);
    await openEditor();
    expect(await screen.findByText("No changes against lab.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled();

    await userEvent.selectOptions(screen.getByLabelText("Provisioning phase"), "funding");
    expect(screen.getByText("dpm localnet topology apply lab -f <file> --phase funding")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Run again" }));
    await waitFor(() => expect(applied(calls)).toEqual([{ yaml: YAML, phase: "funding" }]));
  });

  it("moves a plain instance to a topology file with a restart", async () => {
    const calls = stub(changes("none", "inferred"), "inferred");
    render(<TopologyChange name="lab" running onApplied={() => {}} />);
    await openEditor();
    expect(screen.getByPlaceholderText("/path/to/the/folder/of/localnet.yaml")).toHaveValue("");
    const button = await screen.findByRole("button", { name: "Apply and restart" });
    expect(screen.queryByLabelText("Provisioning phase")).toBeNull();
    await userEvent.click(screen.getByLabelText("Recreate lab's containers to apply this file; the ledger data is kept"));
    await userEvent.click(button);
    await waitFor(() => expect(applied(calls)).toEqual([{ yaml: YAML, apply_restart: true }]));
  });

  it("downloads the instance's topology file", async () => {
    const calls = stub(changes("none"));
    const created = vi.fn().mockReturnValue("blob:lab");
    const revoked = vi.fn();
    vi.stubGlobal("URL", Object.assign(URL, { createObjectURL: created, revokeObjectURL: revoked }));
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      expect(this.download).toBe("lab.yaml");
      expect(this.getAttribute("href")).toBe("blob:lab");
    });
    render(<TopologyChange name="lab" running topology onApplied={() => {}} />);
    await userEvent.click(screen.getByRole("button", { name: "Download YAML" }));
    await waitFor(() => expect(click).toHaveBeenCalledTimes(1));
    expect(revoked).toHaveBeenCalledWith("blob:lab");
    expect(calls).toEqual([{ url: "/api/instances/lab/topology/export", method: "GET" }]);
  });

  it("says when the topology cannot be exported", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify({ error: "instance lab not registered" }), { status: 404, headers: { "Content-Type": "application/json" } })),
    );
    render(<TopologyChange name="lab" running topology onApplied={() => {}} />);
    await userEvent.click(screen.getByRole("button", { name: "Change the topology…" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The topology file could not be exported: instance lab not registered");
  });
});
