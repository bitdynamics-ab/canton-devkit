// CreateLocalNetModal — per-component observability toggle tests.
//
// We exercise the four toggle states (none / prom only / graf only /
// both) and the "Grafana without Prometheus" warning that signposts
// the no-data-source mistake. The submit path is covered by inspecting
// the POST body sent to /api/instances — that's the contract with the
// backend's handleCreate handler.

import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { CreateLocalNetModal } from "./CreateLocalNetModal";

function Providers({ children }: { children: React.ReactNode }) {
  return <MemoryRouter>{children}</MemoryRouter>;
}

const DEFAULT_VERSIONS = [
  {
    tag: "0.6.12",
    major: "0.6",
    commit: "17fd29aad170e8f20074aa64624c4506177ea7bd",
    status: "latest",
    v2_capable: true,
    multi_sync: false,
  },
];

const MULTI_SYNC_VERSIONS = [
  {
    tag: "0.10.4",
    major: "0.10",
    commit: "0000000000000000000000000000000000000000",
    status: "latest",
    v2_capable: true,
    multi_sync: true,
  },
];

function stubFetch(captured: { lastPostBody?: unknown }, versions: unknown[] = DEFAULT_VERSIONS) {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((rawUrl: string, init?: RequestInit) => {
      const url = typeof rawUrl === "string" ? rawUrl : (rawUrl as URL).toString();
      if (url === "/api/splice/versions" || url.startsWith("/api/splice/versions")) {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              schema_version: 2,
              versions,
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          ),
        );
      }
      if (url.startsWith("/api/preflight")) {
        return Promise.resolve(
          new Response(JSON.stringify({ schema_version: 2, ok: true, sections: [] }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          }),
        );
      }
      if (url === "/api/instances" && init?.method === "POST") {
        captured.lastPostBody = JSON.parse(String(init.body));
        return Promise.resolve(
          new Response(
            JSON.stringify({
              schema_version: 2,
              instance: "demo",
              events_url: "/api/instances/demo/events",
            }),
            { status: 202, headers: { "Content-Type": "application/json" } },
          ),
        );
      }
      return Promise.resolve(new Response("nope", { status: 404 }));
    }),
  );
}

describe("CreateLocalNetModal observability toggles", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("renders separate Prometheus and Grafana checkboxes", async () => {
    stubFetch({});
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );
    // Both per-component labels must appear; the legacy single
    // "Enable observability" label must NOT (would mean the split
    // never landed).
    expect(await screen.findByLabelText("Enable Prometheus")).toBeInTheDocument();
    expect(screen.getByLabelText("Enable Grafana")).toBeInTheDocument();
    expect(screen.queryByText(/Enable observability/i)).toBeNull();
  });

  it("shows the Grafana-without-Prometheus warning only in that combo", async () => {
    stubFetch({});
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );
    const prom = (await screen.findByLabelText("Enable Prometheus")) as HTMLInputElement;
    const graf = screen.getByLabelText("Enable Grafana") as HTMLInputElement;

    // Initially: neither toggled, no warning.
    expect(screen.queryByText(/no data source/i)).toBeNull();

    // Grafana only → warning surfaces.
    fireEvent.click(graf);
    expect(screen.getByText(/no data source/i)).toBeInTheDocument();

    // Add Prometheus → warning clears.
    fireEvent.click(prom);
    expect(screen.queryByText(/no data source/i)).toBeNull();

    // Drop Grafana → warning stays absent (only relevant when graf
    // is on without prom).
    fireEvent.click(graf);
    expect(screen.queryByText(/no data source/i)).toBeNull();
  });

  it("submits per-component profiles in the POST body", async () => {
    const captured: { lastPostBody?: unknown } = {};
    stubFetch(captured);
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );
    const nameInput = await screen.findByPlaceholderText(/demo, pr-841/);
    fireEvent.change(nameInput, { target: { value: "demo" } });
    fireEvent.click(screen.getByLabelText("Enable Prometheus"));
    // Skip Grafana — verifies prometheus-only submits without grafana.

    const createBtn = await screen.findByRole("button", { name: /create localnet/i });
    await waitFor(() => expect(createBtn).not.toBeDisabled());
    fireEvent.click(createBtn);
    await waitFor(() => expect(captured.lastPostBody).toBeDefined());
    const body = captured.lastPostBody as { profiles?: string[] };
    expect(body.profiles).toEqual(["prometheus"]);
  });

  it("shows V2 as included and never submits the legacy alpha profile", async () => {
    const captured: { lastPostBody?: unknown } = {};
    stubFetch(captured);
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );

    expect(
      await screen.findByRole("status", { name: /token standard v2 included/i }),
    ).toHaveTextContent(/without an extra profile or alpha protocol/i);
    expect(screen.queryByLabelText(/enable token standard v2/i)).toBeNull();

    fireEvent.change(screen.getByPlaceholderText(/demo, pr-841/), {
      target: { value: "demo" },
    });
    const createBtn = screen.getByRole("button", { name: /create localnet/i });
    await waitFor(() => expect(createBtn).not.toBeDisabled());
    fireEvent.click(createBtn);
    await waitFor(() => expect(captured.lastPostBody).toBeDefined());
    const body = captured.lastPostBody as { profiles?: string[] };
    expect(body.profiles ?? []).not.toContain("tokens-v2");
  });
});

describe("CreateLocalNetModal multi-sync option", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("submits the multi-sync profile and shows it in the CLI line", async () => {
    const captured: { lastPostBody?: unknown } = {};
    stubFetch(captured, MULTI_SYNC_VERSIONS);
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );
    const option = (await screen.findByLabelText("Add an app-synchronizer")) as HTMLInputElement;
    await waitFor(() => expect(option).not.toBeDisabled());
    fireEvent.change(screen.getByPlaceholderText(/demo, pr-841/), {
      target: { value: "demo" },
    });
    fireEvent.click(option);
    expect(screen.getByText(/dpm localnet up --name demo/)).toHaveTextContent(
      "--profile multi-sync",
    );

    const createBtn = screen.getByRole("button", { name: /create localnet/i });
    await waitFor(() => expect(createBtn).not.toBeDisabled());
    fireEvent.click(createBtn);
    await waitFor(() => expect(captured.lastPostBody).toBeDefined());
    const body = captured.lastPostBody as { profiles?: string[] };
    expect(body.profiles).toEqual(["multi-sync"]);
  });

  it("disables the option on Splice versions without the profile", async () => {
    const captured: { lastPostBody?: unknown } = {};
    stubFetch(captured);
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );
    const option = (await screen.findByLabelText("Add an app-synchronizer")) as HTMLInputElement;
    await waitFor(() => expect(option).toBeDisabled());
    expect(screen.getByText(/has no multi-sync profile/)).toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText(/demo, pr-841/), {
      target: { value: "demo" },
    });
    const createBtn = screen.getByRole("button", { name: /create localnet/i });
    await waitFor(() => expect(createBtn).not.toBeDisabled());
    fireEvent.click(createBtn);
    await waitFor(() => expect(captured.lastPostBody).toBeDefined());
    const body = captured.lastPostBody as { profiles?: string[] };
    expect(body.profiles ?? []).not.toContain("multi-sync");
  });
});

const BUILTIN_YAML = "version: 1\nspliceVersion: 0.10.4\nvalidators:\n  - name: app-provider\n  - name: app-user\n";
const REMOTE_YAML = "version: 1\nspliceVersion: 0.10.4\nremote:\n  host: 203.0.113.10\n  user: deploy\n";
const REMOTE_WARNING = "up runs a LocalNet on this machine only, not on 203.0.113.10; to run this topology there, follow docs/remote-vps-walkthrough.md";

function topologyPlan(splice = "0.10.4", instance?: string) {
  return {
    ...(instance ? { instance } : {}),
    splice_version: splice,
    digest: "sha256:abc",
    upstream_roles: [],
    upstream_equivalent: true,
    nodes: [
      { name: "sv", kind: "sv", origin: "upstream", synchronizers: [], ports: {}, host_ports: {} },
      { name: "app-provider", kind: "validator", origin: "upstream", synchronizers: [], ports: {}, host_ports: {} },
      { name: "app-user", kind: "validator", origin: "upstream", synchronizers: [], ports: {}, host_ports: {} },
    ],
    synchronizers: [{ name: "global", alias: "global", origin: "upstream", members: [] }],
    parties: [],
    users: [],
    packages: [],
    vetting: [],
    databases: [],
    memory: { min_bytes: 8 * 1024 ** 3, recommended_bytes: 12 * 1024 ** 3, base_min_bytes: 0, base_recommended_bytes: 0, generated_validators: 0, dedicated_synchronizers: 0, upstream_roles_off: 0 },
  };
}

interface TopologyCapture {
  lastPostBody?: Record<string, unknown>;
  plans: Array<{ yaml: string; base_dir?: string }>;
  preflight: string[];
}

function stubTopologyFetch(captured: TopologyCapture, invalid = false, instance?: string) {
  const json = (body: unknown, status = 200) =>
    Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((url: string, init?: RequestInit) => {
      if (url.startsWith("/api/splice/versions")) return json({ schema_version: 2, versions: MULTI_SYNC_VERSIONS });
      if (url.startsWith("/api/preflight")) {
        captured.preflight.push(url);
        return json({ schema_version: 2, ok: true, sections: [] });
      }
      if (url === "/api/topology/builtins") return json({ schema_version: 2, builtins: [{ name: "default", yaml: BUILTIN_YAML }] });
      if (url === "/api/topology/plan") {
        captured.plans.push(JSON.parse(String(init?.body)));
        if (invalid) {
          return json({
            schema_version: 2,
            valid: false,
            issues: [{ path: "validators[0].name", line: 4, column: 5, severity: "error", code: "invalid", message: '"Alpha" must be lowercase; use "alpha"' }],
          });
        }
        const remote = String(JSON.parse(String(init?.body)).yaml).includes("remote:");
        const issues = remote
          ? [{ path: "remote.host", line: 4, column: 3, severity: "warning", code: "remote", message: REMOTE_WARNING }]
          : [];
        return json({ schema_version: 2, valid: true, issues, plan: topologyPlan("0.10.4", instance) });
      }
      if (url === "/api/instances" && init?.method === "POST") {
        captured.lastPostBody = JSON.parse(String(init.body));
        return json({ schema_version: 2, instance: "lab", events_url: "/api/instances/lab/events" }, 202);
      }
      return Promise.resolve(new Response("nope", { status: 404 }));
    }),
  );
}

describe("CreateLocalNetModal from a topology file", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("plans the file, then creates the instance from it", async () => {
    const captured: TopologyCapture = { plans: [], preflight: [] };
    stubTopologyFetch(captured);
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );
    fireEvent.change(screen.getByPlaceholderText(/demo, pr-841/), { target: { value: "lab" } });
    fireEvent.click(screen.getByRole("radio", { name: "From a topology file" }));
    expect(screen.queryByLabelText("Add an app-synchronizer")).toBeNull();

    fireEvent.click(await screen.findByRole("button", { name: "default" }));
    expect((screen.getByLabelText("Topology YAML") as HTMLTextAreaElement).value).toBe(BUILTIN_YAML);
    expect(await screen.findByText(/Splice 0\.10\.4 · 2 validators \(app-provider, app-user\)/, {}, { timeout: 2000 })).toBeInTheDocument();
    expect(screen.getByText(/needs 8\.0 GB of Docker memory, 12\.0 GB recommended/)).toBeInTheDocument();
    await waitFor(() => expect(captured.preflight.some((u) => u.includes("0.10.4"))).toBe(true));

    fireEvent.change(screen.getByPlaceholderText(/folder\/of\/localnet\.yaml/), { target: { value: "relative/dir" } });
    expect(await screen.findByText("The project folder must be an absolute path.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /create localnet/i })).toBeDisabled();
    fireEvent.change(screen.getByPlaceholderText(/folder\/of\/localnet\.yaml/), { target: { value: "/Users/dev/lab" } });
    fireEvent.click(screen.getByLabelText(/Verify the running instance/));

    expect(screen.getByText(/dpm localnet up --name lab/)).toHaveTextContent("--topology default --skip-verify");
    const createBtn = screen.getByRole("button", { name: /create localnet/i });
    await waitFor(() => expect(createBtn).not.toBeDisabled(), { timeout: 2000 });
    expect(captured.plans.at(-1)).toEqual({ yaml: BUILTIN_YAML, base_dir: "/Users/dev/lab" });
    fireEvent.click(createBtn);
    await waitFor(() => expect(captured.lastPostBody).toBeDefined());
    expect(captured.lastPostBody).toEqual({
      name: "lab",
      topology_yaml: BUILTIN_YAML,
      topology_base_dir: "/Users/dev/lab",
      skip_verify: true,
    });
  });

  it("takes the instance name from the file when the name is empty", async () => {
    const captured: TopologyCapture = { plans: [], preflight: [] };
    stubTopologyFetch(captured, false, "m1review");
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );
    fireEvent.click(screen.getByRole("radio", { name: "From a topology file" }));
    fireEvent.change(screen.getByLabelText("Topology YAML"), { target: { value: "version: 1\nname: m1review\nspliceVersion: 0.10.4\n" } });
    const nameInput = screen.getByPlaceholderText(/demo, pr-841/) as HTMLInputElement;
    await waitFor(() => expect(nameInput.value).toBe("m1review"), { timeout: 2000 });

    fireEvent.change(nameInput, { target: { value: "other" } });
    fireEvent.change(screen.getByLabelText("Topology YAML"), { target: { value: "version: 1\nname: m1review\nspliceVersion: 0.10.4\n# edited\n" } });
    await waitFor(() => expect(captured.plans).toHaveLength(2), { timeout: 2000 });
    expect(nameInput.value).toBe("other");
  });

  it("creates from a file with a remote block only when this machine is its host", async () => {
    const captured: TopologyCapture = { plans: [], preflight: [] };
    stubTopologyFetch(captured);
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );
    fireEvent.change(screen.getByPlaceholderText(/demo, pr-841/), { target: { value: "vps" } });
    fireEvent.click(screen.getByRole("radio", { name: "From a topology file" }));
    fireEvent.change(screen.getByLabelText("Topology YAML"), { target: { value: REMOTE_YAML } });
    expect(await screen.findByText(/remote\.host: up runs a LocalNet on this machine only, not on 203\.0\.113\.10/, {}, { timeout: 2000 })).toBeInTheDocument();
    const here = screen.getByLabelText(/this machine is the host in the file's remote block/);
    const createBtn = screen.getByRole("button", { name: /create localnet/i });
    expect(screen.getByText(/dpm localnet up --name vps/)).not.toHaveTextContent("--ignore-remote");

    fireEvent.click(here);
    await waitFor(() => expect(createBtn).not.toBeDisabled(), { timeout: 2000 });
    expect(screen.getByText(/dpm localnet up --name vps/)).toHaveTextContent("--topology <file> --ignore-remote");
    fireEvent.click(here);
    expect(createBtn).toBeDisabled();
    fireEvent.click(here);
    expect(createBtn).not.toBeDisabled();

    fireEvent.click(createBtn);
    await waitFor(() => expect(captured.lastPostBody).toBeDefined());
    expect(captured.lastPostBody).toEqual({ name: "vps", topology_yaml: REMOTE_YAML, ignore_remote: true });
  });

  it("lists the file's problems and keeps Create disabled", async () => {
    const captured: TopologyCapture = { plans: [], preflight: [] };
    stubTopologyFetch(captured, true);
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} />
      </Providers>,
    );
    fireEvent.change(screen.getByPlaceholderText(/demo, pr-841/), { target: { value: "lab" } });
    fireEvent.click(screen.getByRole("radio", { name: "From a topology file" }));
    fireEvent.change(screen.getByLabelText("Topology YAML"), { target: { value: "version: 1\nvalidators:\n  - name: Alpha\n" } });
    expect(await screen.findByText("Fix the file before creating the instance", {}, { timeout: 2000 })).toBeInTheDocument();
    expect(screen.getByText(/validators\[0\]\.name: "Alpha" must be lowercase/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /create localnet/i })).toBeDisabled();
    expect(captured.preflight).toEqual([]);
  });
});
