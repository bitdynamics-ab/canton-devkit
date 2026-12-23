// CreateLocalNetModal — per-component observability toggle tests.
//
// We exercise the four toggle states (none / prom only / graf only /
// both) and the "Grafana without Prometheus" warning that signposts
// the no-data-source mistake. The submit path is covered by inspecting
// the POST body sent to /api/instances — that's the contract with the
// backend's handleCreate handler.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { CreateLocalNetModal } from "./CreateLocalNetModal";

function Providers({ children }: { children: React.ReactNode }) {
  return <MemoryRouter>{children}</MemoryRouter>;
}

function stubFetch(captured: { lastPostBody?: unknown }) {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((rawUrl: string, init?: RequestInit) => {
      const url = typeof rawUrl === "string" ? rawUrl : (rawUrl as URL).toString();
      if (url === "/api/splice/versions" || url.startsWith("/api/splice/versions")) {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              schema_version: 2,
              versions: [
                {
                  tag: "0.6.12",
                  major: "0.6",
                  commit: "17fd29aad170e8f20074aa64624c4506177ea7bd",
                  status: "latest",
                  v2_capable: true,
                },
              ],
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

describe("CreateLocalNetModal run that failed", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it.each([
    ["wait_healthy", "CONTAINER_UNHEALTHY", "Failed to bring up demo"],
    ["provision", "PROVISION_FAILED", "demo is up, but not fully set up"],
    ["verify", "VERIFY_FAILED", "demo is up, but does not match its file"],
  ])("names what failed in %s", async (step, code, title) => {
    const sources: { onmessage: ((ev: MessageEvent) => void) | null }[] = [];
    vi.stubGlobal(
      "EventSource",
      class {
        onmessage: ((ev: MessageEvent) => void) | null = null;
        constructor() {
          sources.push(this);
        }
        close() {}
      } as unknown as typeof EventSource,
    );
    stubFetch({});
    render(
      <Providers>
        <CreateLocalNetModal open onClose={() => {}} />
      </Providers>,
    );
    fireEvent.change(await screen.findByPlaceholderText(/demo, pr-841/), { target: { value: "demo" } });
    const create = screen.getByRole("button", { name: /create localnet/i });
    await waitFor(() => expect(create).not.toBeDisabled());
    fireEvent.click(create);
    await waitFor(() => expect(sources).toHaveLength(1));
    act(() => {
      sources[0].onmessage?.({
        data: JSON.stringify({ kind: "step.failed", step, summary: "Failed", cause: "the cause", error_code: code }),
      } as MessageEvent);
    });
    expect(screen.getByText(title)).toBeInTheDocument();
  });
});

const VERSIONS = [
  { tag: "0.10.4", major: "0.10", commit: "04a06807513bf1526203ecd36403c0e603dfef2e", status: "latest", v2_capable: true },
  { tag: "0.10.99", major: "0.10", commit: "0123456789abcdef0123456789abcdef01234567", status: "available", v2_capable: true },
];

const BUILTIN_YAML = "version: 1\nvalidators:\n  - name: app-provider\n  - name: app-user\n";
const REMOTE_YAML = "version: 1\nremote:\n  user: deploy\n  host: 203.0.113.10\n";
const PACKAGES_YAML = "version: 1\npackages:\n  - dar: deps/app.dar\n";

type PlanBody = { yaml: string; base_dir?: string; instance?: string };

function configPlan({ yaml, base_dir, instance }: PlanBody) {
  const validator = (name: string) => ({ name, kind: "validator", origin: "upstream", synchronizers: [], ports: {}, host_ports: {} });
  const dar = /dar: (\S+)/.exec(yaml)?.[1];
  const path = dar && !dar.startsWith("/") && base_dir ? `${base_dir}/${dar}` : dar;
  const named = instance ?? /^name: (\S+)/m.exec(yaml)?.[1];
  return {
    ...(named ? { instance: named } : {}),
    splice_version: /^spliceVersion: (\S+)/m.exec(yaml)?.[1] ?? "0.10.4",
    digest: "sha256:abc",
    upstream_roles: [],
    upstream_equivalent: true,
    nodes: [{ ...validator("sv"), kind: "sv" }, validator("app-provider"), validator("app-user")],
    synchronizers: [{ name: "global", alias: "global", origin: "upstream", members: [] }],
    parties: [
      { node: "app-provider", hint: "bank", amulets: "100", synchronizers: ["global"] },
      { node: "app-provider", hint: "fund", amulets: "5", synchronizers: ["global"] },
      { node: "app-user", hint: "alice", synchronizers: ["global"] },
    ],
    users: [
      { node: "app-provider", id: "bank-app", primary_party: "bank", rights: [], parties: [] },
      { node: "app-user", id: "reader", rights: [], parties: [{ hint: "bob", rights: ["CanReadAs"] }] },
    ],
    packages: path ? [{ name: "app", source: "dar", path, dars: [], upload_to: [] }] : [],
    vetting: [],
    databases: [],
    memory: {
      min_bytes: 8_100_000_000,
      recommended_bytes: 12_100_000_000,
      base_min_bytes: 0,
      base_recommended_bytes: 0,
      generated_validators: 0,
      dedicated_synchronizers: 0,
      upstream_roles_off: 0,
    },
  };
}

function planReport(body: PlanBody) {
  const line = body.yaml.split("\n").findIndex((l) => l.includes("host:")) + 1;
  const remote = {
    path: "remote.host",
    line,
    column: 3,
    severity: "warning",
    code: "remote",
    message: "up runs a LocalNet on this machine only, not on 203.0.113.10; pass --ignore-remote to up to start this LocalNet here",
  };
  return { schema_version: 2, valid: true, issues: line > 0 ? [remote] : [], plan: configPlan(body) };
}

describe("CreateLocalNetModal from a config file", () => {
  type Answer = { status: number; body: object };
  type Source = { url: string; onmessage: ((ev: MessageEvent) => void) | null };
  let plans: PlanBody[];
  let probes: string[];
  let posts: { url: string; body?: Record<string, unknown> }[];
  let sources: Source[];
  let plan: (body: PlanBody) => object | Promise<object>;
  let preflight: object;
  let create: () => Answer | Promise<Answer>;
  let resume: () => Answer;

  const accepted = (name = "lab"): Answer => ({
    status: 202,
    body: { schema_version: 2, instance: name, events_url: `/api/instances/${name}/events` },
  });

  beforeEach(() => {
    plans = [];
    probes = [];
    posts = [];
    sources = [];
    plan = planReport;
    preflight = { schema_version: 2, ok: true, sections: [] };
    create = () => accepted();
    resume = () => accepted();
    vi.stubGlobal(
      "EventSource",
      class {
        onmessage: ((ev: MessageEvent) => void) | null = null;
        onerror: ((ev: Event) => void) | null = null;
        constructor(public url: string) {
          sources.push(this);
        }
        close() {}
      } as unknown as typeof EventSource,
    );
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        const body = init?.body ? JSON.parse(String(init.body)) : undefined;
        if (url.startsWith("/api/splice/versions")) return Response.json({ schema_version: 2, versions: VERSIONS });
        if (url.startsWith("/api/preflight")) {
          probes.push(url);
          return Response.json(preflight);
        }
        if (url === "/api/config/builtins") {
          return Response.json({ schema_version: 2, builtins: [{ name: "default", yaml: BUILTIN_YAML }] });
        }
        if (url === "/api/config/plan") {
          plans.push(body);
          return Response.json(await plan(body));
        }
        if (init?.method === "POST") {
          posts.push({ url, body });
          const answer = url === "/api/instances" ? await create() : resume();
          return Response.json(answer.body, { status: answer.status });
        }
        return new Response("nope", { status: 404 });
      }),
    );
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  const SLOW = { timeout: 3000 };
  const choose = (name: string) => userEvent.click(screen.getByRole("radio", { name }));
  const nameInput = () => screen.getByLabelText(/^name/i) as HTMLInputElement;
  const editor = () => screen.getByRole("textbox", { name: "LocalNet config YAML" }) as HTMLTextAreaElement;
  const folder = () => screen.queryByRole("textbox", { name: /^folder of the file/i }) as HTMLInputElement | null;
  const createButton = () => screen.getByRole("button", { name: /create localnet/i });
  const command = () => screen.getByText(/dpm localnet up \S+ --file/).textContent;
  const planned = () => screen.findByText("Validators", {}, SLOW);
  const row = (term: string) => screen.getByText(term).nextElementSibling?.textContent;
  const paste = (yaml: string) => fireEvent.change(editor(), { target: { value: yaml } });
  const upload = (yaml: string, name = "lab.yaml") =>
    userEvent.upload(document.querySelector('input[type="file"]') as HTMLInputElement, new File([yaml], name));

  const emit = (payload: object) =>
    act(() => {
      sources[sources.length - 1].onmessage?.({ data: JSON.stringify(payload) } as MessageEvent);
    });

  const modal = (instanceNames: string[] = []) => (
    <Providers>
      <CreateLocalNetModal open onClose={() => {}} onCreated={() => {}} instanceNames={instanceNames} />
    </Providers>
  );

  async function openForm(instanceNames?: string[]) {
    const { rerender } = render(modal(instanceNames));
    await waitFor(() => expect(screen.getByText(/dpm localnet up/)).toHaveTextContent("--version 0.10.4"));
    await choose("From a config file");
    await screen.findByRole("button", { name: "default" });
    return { register: (...names: string[]) => rerender(modal(names)) };
  }

  const problem = (issue: object) => ({ path: "", line: 1, column: 1, severity: "error", code: "invalid", message: "", ...issue });
  const invalid = (...issues: object[]) => ({ schema_version: 2, valid: false, issues: issues.map(problem) });
  const exists = (): Answer => ({ status: 409, body: { code: "INSTANCE_EXISTS", error: "instance lab already exists" } });

  function readLater(text: string, name: string) {
    let finish = () => {};
    const file = new File([text], name);
    file.text = () => new Promise((resolve) => (finish = () => resolve(text)));
    return { file, finish: () => act(async () => finish()) };
  }

  async function start() {
    const form = await openForm();
    await upload("version: 1\nname: lab\n");
    await planned();
    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    await waitFor(() => expect(sources).toHaveLength(1));
    return form;
  }

  it("plans a built-in file, then creates the instance from it", async () => {
    await openForm();
    await userEvent.type(nameInput(), "lab");
    expect(createButton()).toBeDisabled();
    expect(screen.queryByRole("radiogroup", { name: "Splice version" })).toBeNull();
    expect(screen.queryByText(/uncurated/i)).toBeNull();
    expect(screen.queryByRole("spinbutton")).toBeNull();
    expect(command()).toBe("dpm localnet up lab --file <file>");

    await userEvent.click(screen.getByRole("button", { name: "default" }));
    expect(editor().value).toBe(BUILTIN_YAML);
    expect(screen.getByText("Checking the file…")).toBeInTheDocument();
    await planned();
    expect(row("Splice")).toBe("0.10.4");
    expect(row("Validators")).toBe("2 · app-provider, app-user");
    expect(row("Synchronizers")).toBe("1 · global");
    expect(row("Parties")).toBe("4 · bank on app-provider, fund on app-provider, alice on app-user, bob on app-user");
    expect(row("Users")).toBe("2 · bank-app on app-provider, reader on app-user");
    expect(row("Wallets")).toBe("2 · bank-app on app-provider, fund on app-provider");
    expect(row("Packages")).toBe("none");
    expect(row("Memory")).toBe("Docker needs at least 8.1 GB, 12.1 GB recommended");
    expect(screen.queryByRole("button", { name: "Check again" })).toBeNull();
    expect(folder()).toBeNull();
    expect(command()).toBe("dpm localnet up lab --file default");
    expect(plans).toEqual([{ yaml: BUILTIN_YAML, instance: "lab" }]);

    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    await waitFor(() => expect(sources).toHaveLength(1));
    expect(posts).toEqual([{ url: "/api/instances", body: { name: "lab", config_yaml: BUILTIN_YAML } }]);
    emit({ kind: "done" });
    expect(screen.getByText("lab is ready")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  });

  it("checks this machine against the version and the memory of the plan", async () => {
    await openForm();
    probes = [];
    await userEvent.click(screen.getByRole("button", { name: "default" }));
    await planned();
    await waitFor(() =>
      expect(probes).toEqual(["/api/preflight?version=0.10.4&min_memory_bytes=8100000000&recommended_memory_bytes=12100000000"]),
    );
    expect(await screen.findByText(/host is ready for this localnet/i)).toBeInTheDocument();
  });

  it("asks for at least the memory of the Splice version", async () => {
    plan = (body) => {
      const report = planReport(body);
      const memory = {
        ...report.plan.memory,
        min_bytes: 7_400_000_000,
        recommended_bytes: 11_400_000_000,
        base_min_bytes: 8_000_000_000,
        base_recommended_bytes: 12_000_000_000,
      };
      return { ...report, plan: { ...report.plan, memory } };
    };
    await openForm();
    await upload("version: 1\nvalidators: 1\n");
    await planned();
    expect(row("Memory")).toBe("Docker needs at least 8.0 GB, 12.0 GB recommended");
  });

  it("keeps Create off when this machine has too little memory for the plan", async () => {
    await openForm();
    await userEvent.type(nameInput(), "lab");
    preflight = {
      schema_version: 2,
      ok: false,
      sections: [{ title: "Resources", checks: [{ label: "Docker memory", result: "fail", detail: "8.00 GB available, 9.70 GB required" }] }],
    };
    await userEvent.click(screen.getByRole("button", { name: "default" }));
    expect(await screen.findByRole("alert", {}, SLOW)).toHaveTextContent(/doesn't meet this LocalNet's requirements.*9\.70 GB required/i);
    expect(createButton()).toBeDisabled();
  });

  it("lists the problems of the file with their lines and keeps Create off", async () => {
    plan = () => ({
      schema_version: 2,
      valid: false,
      issues: [
        { path: "validators[0].name", line: 3, column: 5, severity: "error", code: "invalid", message: '"Alpha" must be lowercase; use "alpha"' },
        { path: "spliceVersion", line: 0, column: 0, severity: "warning", code: "unqualified", message: "no line" },
      ],
    });
    await openForm();
    await userEvent.type(nameInput(), "lab");
    await upload("version: 1\nvalidators:\n  - name: Alpha\n");
    const problems = await screen.findByRole("alert", {}, SLOW);
    expect(problems).toHaveTextContent('line 3:5 error: validators[0].name: "Alpha" must be lowercase; use "alpha"');
    expect(problems).toHaveTextContent("warning: spliceVersion: no line");
    expect(editor()).toBeInvalid();
    expect(editor()).toHaveAccessibleDescription(/must be lowercase/);
    expect(createButton()).toBeDisabled();
    fireEvent.submit(nameInput().form!);

    plan = planReport;
    paste("version: 1\nvalidators:\n  - name: alpha\n");
    await planned();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(editor()).toBeValid();
    expect(posts).toEqual([]);
  });

  it("asks for the folder only when the file has a relative path", async () => {
    await openForm();
    await userEvent.type(nameInput(), "lab");
    await upload(PACKAGES_YAML);
    await planned();
    expect(screen.getByRole("alert")).toHaveTextContent("deps/app.dar is a relative path");
    expect(createButton()).toBeDisabled();
    expect(command()).toBe("dpm localnet up lab --file ./lab.yaml");

    await userEvent.type(folder()!, "lab");
    expect(await screen.findByText("The folder of the file must be an absolute path.")).toBeInTheDocument();
    expect(createButton()).toBeDisabled();

    await userEvent.clear(folder()!);
    expect(folder()).toHaveFocus();
    await userEvent.type(folder()!, "/lab");
    await planned();
    expect(plans.at(-1)).toEqual({ yaml: PACKAGES_YAML, base_dir: "/lab", instance: "lab" });
    expect(command()).toBe("dpm localnet up lab --file /lab/lab.yaml");
    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({ name: "lab", config_yaml: PACKAGES_YAML, config_base_dir: "/lab" });
  });

  it.each([
    ["another file of the same name", () => upload("version: 1\nremote:\n  host: 203.0.113.20\nvalidators: 3\n", "localnet.yaml")],
    ["the same file", () => upload(`${REMOTE_YAML}packages:\n  - dar: deps/app.dar\n`, "localnet.yaml")],
    ["a built-in config", () => userEvent.click(screen.getByRole("button", { name: "default" }))],
  ])("forgets the folder and the answer about the remote block with %s", async (_, chooseNext) => {
    await openForm();
    await userEvent.type(nameInput(), "lab");
    await upload(`${REMOTE_YAML}packages:\n  - dar: deps/app.dar\n`, "localnet.yaml");
    await planned();
    await userEvent.type(folder()!, "/one");
    await userEvent.click(await screen.findByRole("checkbox", { name: "Start it on this machine" }, SLOW));
    await waitFor(() => expect(createButton()).toBeEnabled());
    expect(command()).toBe("dpm localnet up lab --file /one/localnet.yaml --ignore-remote");

    await chooseNext();
    expect(createButton()).toBeDisabled();
    expect(command()).not.toContain("/one");
    await planned();
    expect(folder()?.value ?? "").toBe("");
    for (const here of screen.queryAllByRole("checkbox", { name: "Start it on this machine" })) expect(here).not.toBeChecked();
  });

  it("does not ask for the folder of the file before", async () => {
    await openForm();
    await upload(PACKAGES_YAML);
    await planned();
    plan = () => invalid({ path: "validators", message: "must be at least 1" });
    await upload("version: 1\nvalidators: 0\n", "b.yaml");
    expect(await screen.findByRole("alert", {}, SLOW)).toHaveTextContent("validators: must be at least 1");
    expect(folder()).toBeNull();
  });

  it("checks a file again when it is chosen again", async () => {
    plan = () => invalid({ path: "packages[0].dar", message: "/w/app.dar not found" });
    await openForm();
    await upload("version: 1\npackages:\n  - dar: /w/app.dar\n");
    expect(await screen.findByRole("alert", {}, SLOW)).toHaveTextContent("/w/app.dar not found");
    plan = planReport;
    await upload("version: 1\npackages:\n  - dar: /w/app.dar\n");
    await planned();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(plans).toHaveLength(2);
  });

  it("checks the file again on request, with the same folder", async () => {
    await openForm();
    await upload(PACKAGES_YAML);
    await planned();
    plan = () => invalid({ path: "packages[0].dar", message: "/lab/deps/app.dar not found" });
    await userEvent.type(folder()!, "/lab");
    expect(await screen.findByText(/deps\/app.dar not found/, {}, SLOW)).toBeInTheDocument();
    plan = planReport;
    await userEvent.click(screen.getByRole("button", { name: "Check again" }));
    expect(screen.getByText("Checking the file…").parentElement).toHaveFocus();
    await planned();
    expect(folder()).toHaveValue("/lab");
    expect(plans.slice(-2)).toEqual([
      { yaml: PACKAGES_YAML, base_dir: "/lab" },
      { yaml: PACKAGES_YAML, base_dir: "/lab" },
    ]);
  });

  it("checks the file again once the server is back", async () => {
    plan = () => Promise.reject(new TypeError("Failed to fetch"));
    await openForm();
    await userEvent.click(screen.getByRole("button", { name: "default" }));
    expect(await screen.findByRole("alert", {}, SLOW)).toHaveTextContent("The file could not be checked.");
    plan = planReport;
    await userEvent.click(screen.getByRole("button", { name: "Check again" }));
    await planned();
  });

  it("ignores a late answer to an earlier text", async () => {
    let answerLate = () => {};
    plan = (body) =>
      body.yaml.includes("0.10.6")
        ? new Promise((resolve) => (answerLate = () => resolve(planReport(body))))
        : planReport(body);
    await openForm();
    paste("version: 1\nspliceVersion: 0.10.6\n");
    await waitFor(() => expect(plans).toHaveLength(1), SLOW);
    paste("version: 1\nspliceVersion: 0.10.4\n");
    await planned();
    await act(async () => answerLate());
    expect(row("Splice")).toBe("0.10.4");
  });

  it("shows each result of a check without a warning from React", async () => {
    const errors = vi.spyOn(console, "error").mockImplementation(() => {});
    plan = () => invalid({ path: "remote.host", message: "required" }, { path: "remote.user", message: "required" });
    await openForm();
    await upload("version: 1\nremote: {}\n");
    const problems = await screen.findByRole("alert", {}, SLOW);
    expect(problems).toHaveTextContent(/remote\.host: required.*remote\.user: required/);
    plan = planReport;
    paste("version: 1\n");
    await planned();
    paste("version: 1\nvalidators: 1\n");
    await planned();
    expect(errors).not.toHaveBeenCalled();
    errors.mockRestore();
  });

  it("follows the name in the file until you type one", async () => {
    await openForm();
    await upload("version: 1\nname: from-file\n");
    await waitFor(() => expect(nameInput()).toHaveValue("from-file"), SLOW);
    paste("version: 1\nname: renamed\n");
    await waitFor(() => expect(nameInput()).toHaveValue("renamed"), SLOW);

    await userEvent.clear(nameInput());
    await userEvent.type(nameInput(), "mine");
    paste("version: 1\nname: once-more\n");
    await waitFor(() => expect(plans.at(-1)).toEqual({ yaml: "version: 1\nname: once-more\n", instance: "mine" }), SLOW);
    await planned();
    expect(nameInput()).toHaveValue("mine");
  });

  it("shows a command for the text in the form", async () => {
    await openForm();
    await userEvent.type(nameInput(), "lab");
    await userEvent.click(screen.getByRole("button", { name: "default" }));
    expect(command()).toBe("dpm localnet up lab --file default");
    paste(`${BUILTIN_YAML}  - name: gamma\n`);
    expect(command()).toBe("dpm localnet up lab --file ./localnet.yaml");
    expect(screen.getByText("Save the text above as ./localnet.yaml first.")).toBeInTheDocument();

    await upload(BUILTIN_YAML, "init.yaml");
    expect(command()).toBe("dpm localnet up lab --file default");
    expect(screen.queryByText(/^Save the text above/)).toBeNull();

    await upload(`${BUILTIN_YAML}  - name: gamma\n`, "bob's lab.yaml");
    expect(command()).toBe("dpm localnet up lab --file './bob'\\''s lab.yaml'");
    expect(screen.queryByText(/^Save the text above/)).toBeNull();
    paste("version: 1\n");
    expect(screen.getByText("Save the text above as ./bob's lab.yaml first.")).toBeInTheDocument();
  });

  it.each([
    ["version: 1\n", "project", true],
    ["version: 1\npackages: project\n", "project", true],
    ['{"version": 1, "packages": "project"}', "project", true],
    ["version: 1\npackages:\n  - project: /work/app\n", "project", false],
    ["  version: 1\n  packages: [{project: /work/app}]\n", "project", false],
    ['{"version": 1, "packages": [{"project": "/work/app"}]}', "project", false],
    ['{"version": 1, "packages": [{"dar": "/work/app"}]}', "dar", false],
  ])("says where to run the command only for the current Daml project: %j", async (yaml, source, noted) => {
    plan = (body) => {
      const report = planReport(body);
      return { ...report, plan: { ...report.plan, packages: [{ name: "app", source, path: "/work/app", dars: [], upload_to: [] }] } };
    };
    await openForm();
    paste(yaml);
    await planned();
    expect(screen.queryAllByText(/^Run it in \/work\/app/)).toHaveLength(noted ? 1 : 0);
  });

  it("asks for another name when an instance has it, and does not blame the file", async () => {
    plan = (body) =>
      (body.instance ?? /^name: (\S+)/m.exec(body.yaml)?.[1]) === "lab"
        ? invalid({ path: "spliceVersion", message: "0.8.1 cannot be used with LocalNet config files" })
        : planReport(body);
    await openForm(["lab", "lab-2"]);
    await upload("version: 1\nname: lab\n");
    await planned();
    expect(nameInput()).toHaveValue("lab");
    expect(screen.getByRole("alert")).toHaveTextContent("instance lab already exists, pick another name");
    expect(screen.queryByText(/0\.8\.1/)).toBeNull();
    expect(screen.getByText(/^To use the file with lab instead, run `dpm localnet config apply lab --file <file>`/)).toBeInTheDocument();
    expect(createButton()).toBeDisabled();
    fireEvent.submit(nameInput().form!);

    await userEvent.type(nameInput(), "-3");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText(/^To use the file with/)).toBeNull();
    await waitFor(() => expect(plans.at(-1)).toEqual({ yaml: "version: 1\nname: lab\n", instance: "lab-3" }), SLOW);
    expect(createButton()).toBeEnabled();
    expect(posts).toEqual([]);
    expect(plans.every((p) => p.instance !== "lab")).toBe(true);
  });

  it("takes the name of a file in flow style, also when an instance has it", async () => {
    plan = (body) => {
      const report = planReport(body);
      return { ...report, plan: { ...report.plan, instance: body.instance ?? "lab" } };
    };
    const { register } = await openForm();
    await upload('{"version": 1, "name": "lab"}');
    await waitFor(() => expect(nameInput()).toHaveValue("lab"), SLOW);
    await waitFor(() => expect(createButton()).toBeEnabled());
    register("lab");
    expect(screen.getByRole("alert")).toHaveTextContent("instance lab already exists");
    await waitFor(() => expect(plans.at(-1)?.instance).toBe("lab-2"), SLOW);
    expect(nameInput()).toHaveValue("lab");
  });

  it("does not mind the names of other instances when it creates a plain LocalNet", async () => {
    await openForm(["demo"]);
    await choose("New LocalNet");
    await userEvent.type(nameInput(), "demo");
    await waitFor(() => expect(createButton()).toBeEnabled());
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("starts a file with a remote block here only when you say so", async () => {
    await openForm();
    await userEvent.type(nameInput(), "vps");
    await upload(REMOTE_YAML, "vps.yaml");
    const here = await screen.findByRole("checkbox", { name: "Start it on this machine" }, SLOW);
    expect(here.closest("label")).toHaveTextContent(/remote block of the file \(line 4\) names another host.*--ignore-remote on the CLI/);
    expect(screen.queryByText(/up runs a LocalNet on this machine only/)).toBeNull();
    expect(createButton()).toBeDisabled();
    expect(command()).toBe("dpm localnet up vps --file ./vps.yaml --ignore-remote");

    await userEvent.click(here);
    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({ name: "vps", config_yaml: REMOTE_YAML, ignore_remote: true });
  });

  it("sends the chosen options and shows them in the command", async () => {
    await openForm();
    await userEvent.type(nameInput(), "lab");
    await userEvent.click(screen.getByRole("button", { name: "default" }));
    await planned();
    await userEvent.click(screen.getByLabelText("Start the nodes only"));
    await userEvent.click(screen.getByLabelText("Enable Prometheus"));
    await userEvent.click(screen.getByLabelText("Enable Grafana"));
    await userEvent.selectOptions(screen.getByRole("combobox"), "per-instance");
    expect(command()).toBe(
      "dpm localnet up lab --file default --skip-provision --profile prometheus --profile grafana --observability-mode per-instance",
    );
    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({
      name: "lab",
      config_yaml: BUILTIN_YAML,
      skip_provision: true,
      profiles: ["prometheus", "grafana"],
      observability_mode: "per-instance",
    });
  });

  it("does not start a Splice version outside the catalogue", async () => {
    await openForm();
    probes = [];
    await upload("version: 1\nname: lab\nspliceVersion: 0.10.99\n");
    await planned();
    expect(screen.getByRole("alert")).toHaveTextContent(/not in the DevKit catalogue.*dpm localnet versions/);
    expect(command()).toBe("dpm localnet up lab --file ./lab.yaml --allow-uncurated");
    expect(createButton()).toBeDisabled();
    expect(probes).toEqual([]);
  });

  it("refuses a file that is too large before reading it", async () => {
    await openForm();
    await upload("x".repeat(256 * 1024 + 1), "big.yaml");
    expect(await screen.findByRole("alert")).toHaveTextContent("big.yaml is 257 KiB; LocalNet config files are limited to 256 KiB.");
    expect(editor()).toHaveValue("");
    await upload(BUILTIN_YAML);
    await planned();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says that a chosen file is empty", async () => {
    await openForm();
    await upload(" \n", "blank.yaml");
    expect(await screen.findByRole("alert")).toHaveTextContent("blank.yaml is empty.");
    expect(screen.getByText("Drop a localnet.yaml here or click to choose")).toBeInTheDocument();
    paste("version: 1\n");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps the file chosen last when an earlier one is read later", async () => {
    const slow = readLater("version: 1\nname: slow\n", "slow.yaml");
    await openForm();
    await userEvent.upload(document.querySelector('input[type="file"]') as HTMLInputElement, slow.file);
    await userEvent.click(screen.getByLabelText("Start the nodes only"));
    await upload("version: 1\nname: fast\n", "fast.yaml");
    await slow.finish();
    expect(editor()).toHaveValue("version: 1\nname: fast\n");
    expect(command()).toContain("--file ./fast.yaml --skip-provision");
  });

  it("keeps what was entered while a file was read", async () => {
    const slow = readLater("version: 1\nname: slow\n", "slow.yaml");
    await openForm();
    await userEvent.upload(document.querySelector('input[type="file"]') as HTMLInputElement, slow.file);
    await userEvent.type(nameInput(), "mine");
    await userEvent.click(screen.getByLabelText("Start the nodes only"));
    await slow.finish();
    expect(command()).toBe("dpm localnet up mine --file ./slow.yaml --skip-provision");
  });

  it("does not leave a running creation for a file that is read later", async () => {
    const slow = readLater("version: 1\nname: slow\n", "slow.yaml");
    await openForm();
    await userEvent.upload(document.querySelector('input[type="file"]') as HTMLInputElement, slow.file);
    await choose("New LocalNet");
    await userEvent.type(nameInput(), "lab");
    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    await waitFor(() => expect(sources).toHaveLength(1));
    await slow.finish();
    expect(screen.getByText("Bringing up · lab")).toBeInTheDocument();
  });

  it("leaves the request of a new LocalNet alone", async () => {
    await openForm();
    await upload(REMOTE_YAML);
    await userEvent.click(screen.getByLabelText("Start the nodes only"));
    await choose("New LocalNet");
    await userEvent.type(nameInput(), "demo");
    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({ name: "demo", version: "0.10.4" });
  });

  it("sends the same file again after a creation that failed early", async () => {
    await start();
    emit({ kind: "step.failed", step: "fetch_splice", summary: "Failed", cause: "no route to host" });
    expect(screen.getByRole("alert")).toHaveTextContent("Could not create lab: no route to host");
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(sources).toHaveLength(2));
    expect(posts).toHaveLength(2);
    expect(posts[1]).toEqual(posts[0]);
    expect(posts[0].body).toEqual({ name: "lab", config_yaml: "version: 1\nname: lab\n" });
    expect(screen.getByText("Bringing up · lab")).toBeInTheDocument();
  });

  it("starts the instance again when the failed creation left one", async () => {
    await start();
    emit({ kind: "step.failed", step: "provision", summary: "Failed", cause: "no DAR", error_code: "PROVISION_FAILED" });
    expect(screen.getByText("lab is up, but not fully set up")).toBeInTheDocument();
    create = exists;
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(sources).toHaveLength(2));
    expect(posts.map((p) => p.url)).toEqual(["/api/instances", "/api/instances", "/api/instances/lab/up"]);
    expect(posts[1]).toEqual(posts[0]);
    expect(posts[2].body).toEqual({});
  });

  it.each([
    [() => Promise.reject(new TypeError("Failed to fetch")), "The request did not reach the server"],
    [
      () => ({ status: 409, body: { code: "INSTANCE_CREATING", error: "instance lab is already being created" } }),
      "instance lab is already being created",
    ],
  ])("still starts the instance again after a refused second try: %#", async (refuse, refusal) => {
    const { register } = await start();
    emit({ kind: "step.failed", step: "provision", summary: "Failed", cause: "no DAR", error_code: "PROVISION_FAILED" });
    register("lab");
    create = refuse;
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(refusal);
    create = exists;
    await userEvent.click(createButton());
    await waitFor(() => expect(sources).toHaveLength(2));
    expect(posts.at(-1)?.url).toBe("/api/instances/lab/up");
  });

  it("does not start the instance of a failed creation from another file", async () => {
    const { register } = await start();
    emit({ kind: "step.failed", step: "provision", summary: "Failed", cause: "no DAR", error_code: "PROVISION_FAILED" });
    register("lab");
    await userEvent.click(screen.getByRole("button", { name: "Edit file" }));
    expect(createButton()).toBeEnabled();
    paste("version: 1\nname: lab\nvalidators: 3\n");
    await planned();
    expect(screen.getByRole("alert")).toHaveTextContent("instance lab already exists, pick another name");
    expect(createButton()).toBeDisabled();
    paste("version: 1\nname: lab\n");
    await planned();
    await waitFor(() => expect(createButton()).toBeEnabled());
  });

  it("says that the instance is up when only its progress was lost", async () => {
    await openForm();
    await upload("version: 1\nname: lab\n");
    await planned();
    await waitFor(() => expect(createButton()).toBeEnabled());
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await userEvent.click(createButton());
    await waitFor(() => expect(sources).toHaveLength(1));
    await act(async () => {
      vi.advanceTimersByTime(11_000);
    });
    create = exists;
    resume = () => ({
      status: 409,
      body: {
        code: "INSTANCE_RUNNING",
        error: "instance lab is already running",
        remediation: ["to restart, stop it first via POST /api/instances/lab/down"],
      },
    });
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/^instance lab is already running.*open lab from All instances/);
    expect(alert).not.toHaveTextContent("/api/");
  });

  it("does not provision on a second try with the nodes only", async () => {
    await openForm();
    await upload("version: 1\nname: lab\n");
    await planned();
    await userEvent.click(screen.getByLabelText("Start the nodes only"));
    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    await waitFor(() => expect(sources).toHaveLength(1));
    emit({ kind: "cancelled", reason: "user" });
    create = exists;
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(sources).toHaveLength(2));
    expect(posts.map((p) => p.url)).toEqual(["/api/instances", "/api/instances", "/api/instances/lab/up"]);
    expect(posts[2].body).toEqual({ skip_provision: true });
  });

  it("goes back to the file after a failure", async () => {
    await start();
    emit({ kind: "step.failed", step: "plan", summary: "Failed", cause: "the cause" });
    await userEvent.click(screen.getByRole("button", { name: "Edit file" }));
    expect(editor()).toHaveValue("version: 1\nname: lab\n");
    expect(nameInput()).toHaveValue("lab");
    await waitFor(() => expect(nameInput()).toHaveFocus());
    expect(createButton()).toBeEnabled();
    expect(plans).toHaveLength(1);
  });

  it.each([
    [
      () => ({ status: 409, body: { code: "INSTANCE_EXISTS", error: "instance lab already exists", remediation: ["dpm localnet down lab"] } }),
      /^instance lab already exists.*pick another name.*run `dpm localnet config apply lab --file <file>` if it is running, or `dpm localnet up lab --file \.\/lab\.yaml` if it is not/i,
    ],
    [
      () => ({ status: 409, body: { code: "INSTANCE_CREATING", error: "instance lab is already being created", remediation: ["open /api/instances/lab/events"] } }),
      /^instance lab is already being created.*try again once the operation on lab is done\.$/i,
    ],
    [
      () => ({ status: 413, body: { code: "REQUEST_TOO_LARGE", error: "request body too large", remediation: ["limited to 256 KiB"] } }),
      /^request body too large.*limited to 256 KiB.*use the CLI command below/i,
    ],
    [() => Promise.reject(new TypeError("Failed to fetch")), /^the request did not reach the server.*the form keeps the file/i],
  ])("keeps the file when the server refuses it: %#", async (answer, refusal) => {
    create = answer;
    await openForm();
    await upload("version: 1\nname: lab\n");
    await planned();
    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    expect(await screen.findByRole("alert")).toHaveTextContent(refusal);
    expect(editor()).toHaveValue("version: 1\nname: lab\n");
    await userEvent.type(nameInput(), "-2");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(createButton()).toBeEnabled();
  });

  it("shows the findings of the server's own check of this machine", async () => {
    const report = {
      schema_version: 2,
      ok: false,
      sections: [{ title: "Resources", checks: [{ label: "Disk space", result: "fail", detail: "disk is full" }] }],
    };
    await openForm();
    await upload("version: 1\nname: lab\n");
    await planned();
    await waitFor(() => expect(createButton()).toBeEnabled());
    const ordinary = globalThis.fetch;
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) =>
      url === "/api/instances" && init?.method === "POST"
        ? Promise.resolve(Response.json(report, { status: 422, headers: { "X-Preflight-Failed": "1" } }))
        : ordinary(url, init),
    );
    preflight = report;
    await userEvent.click(createButton());
    expect(await screen.findByRole("alert")).toHaveTextContent(/disk is full/);
    expect(createButton()).toBeDisabled();
  });

  it("ignores the answer to a request after the form was closed", async () => {
    let answer = (_: Answer) => {};
    create = () => new Promise<Answer>((resolve) => (answer = resolve));
    const modal = (open: boolean) => (
      <Providers>
        <CreateLocalNetModal open={open} onClose={() => {}} />
      </Providers>
    );
    const { rerender } = render(modal(true));
    await choose("From a config file");
    await upload("version: 1\nname: lab\n");
    await planned();
    await waitFor(() => expect(createButton()).toBeEnabled());
    await userEvent.click(createButton());
    expect(await screen.findByText(/if it accepts the file, All instances shows lab/)).toBeInTheDocument();
    rerender(modal(false));
    rerender(modal(true));
    await act(async () => answer(accepted()));
    expect(sources).toEqual([]);
    expect(nameInput()).toHaveValue("");
    await choose("From a config file");
    expect(editor()).toHaveValue("");
  });

  it("names the command of the file when the server sends no progress", async () => {
    await openForm();
    await upload("version: 1\nname: lab\n");
    await planned();
    await waitFor(() => expect(createButton()).toBeEnabled());
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await userEvent.click(createButton());
    await waitFor(() => expect(sources).toHaveLength(1));
    await act(async () => {
      vi.advanceTimersByTime(11_000);
    });
    expect(screen.getByRole("alert")).toHaveTextContent("To see why, run `dpm localnet up lab --file ./lab.yaml`.");
    expect(screen.getByRole("button", { name: "Try again" })).toBeEnabled();
  });
});
