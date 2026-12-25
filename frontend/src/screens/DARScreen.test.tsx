import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { InstanceSelectionProvider } from "../shell/useInstanceSelection";
import { DARScreen } from "./DARScreen";

afterEach(() => {
  vi.unstubAllGlobals();
  FakeEventSource.last = null;
});

function stubFetch(handlers: Record<string, unknown>) {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((url: string, init?: RequestInit) => {
      const key = Object.keys(handlers)
        .filter((k) => url.startsWith(k))
        .sort((a, b) => b.length - a.length)[0];
      if (!key) {
        return Promise.resolve(
          new Response(JSON.stringify({ error: "no stub for " + url }), {
            status: 404,
            headers: { "Content-Type": "application/json" },
          }),
        );
      }
      const val = handlers[key];
      const body =
        typeof val === "function"
          ? (val as (u: string, i?: RequestInit) => unknown)(url, init)
          : val;
      if (body instanceof Promise) return body;
      if (body instanceof Response) return Promise.resolve(body);
      return Promise.resolve(
        new Response(JSON.stringify(body), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      );
    }),
  );
}

class FakeEventSource {
  static last: FakeEventSource | null = null;
  url: string;
  listeners: Record<string, (e: MessageEvent) => void> = {};
  constructor(url: string) {
    this.url = url;
    FakeEventSource.last = this;
  }
  addEventListener(name: string, fn: (e: MessageEvent) => void) {
    this.listeners[name] = fn;
  }
  close() {}
  fire(name: string, data: unknown) {
    const fn = this.listeners[name];
    if (fn) fn({ data: JSON.stringify(data) } as MessageEvent);
  }
}

function stubXHR(resp: { status: number; responseText: string }) {
  const handle = { sendCount: 0 };
  class FakeXHR {
    status = 0;
    responseText = "";
    private loadFns: Array<() => void> = [];
    upload = { addEventListener: (_: string, __: (e: unknown) => void) => {} };
    open(_method: string, _url: string) {}
    addEventListener(name: string, fn: () => void) {
      if (name === "load") this.loadFns.push(fn);
    }
    send(_body?: unknown) {
      handle.sendCount++;
      this.status = resp.status;
      this.responseText = resp.responseText;
      queueMicrotask(() => this.loadFns.forEach((fn) => fn()));
    }
  }
  vi.stubGlobal("XMLHttpRequest", FakeXHR as unknown as typeof XMLHttpRequest);
  return handle;
}

function darFile(name: string): File {
  return new File([new Uint8Array([1, 2, 3])], name, {
    type: "application/octet-stream",
  });
}

function oversizeDarFile(name: string, size: number): File {
  const f = darFile(name);
  Object.defineProperty(f, "size", { value: size });
  return f;
}

function withProviders(ui: React.ReactElement) {
  return (
    <MemoryRouter>
      <InstanceSelectionProvider>{ui}</InstanceSelectionProvider>
    </MemoryRouter>
  );
}

const fakeDAR = {
  schema_version: 2,
  instance: "demo",
  role: "app-provider",
  dars: [
    { main: "a".repeat(64), name: "demo-pkg", version: "1.0.0" },
    { main: "b".repeat(64), name: "other-pkg", version: "0.1.0" },
  ],
};

describe("DARScreen", () => {
  it("replaces the loading label with an accessible error state", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    stubFetch({
      "/api/instances/demo/dar": () =>
        new Response(
          JSON.stringify({ code: "INTERNAL", error: "list dars" }),
          {
            status: 502,
            headers: { "Content-Type": "application/json" },
          },
        ),
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
    });

    render(withProviders(<DARScreen />));

    expect(await screen.findByRole("alert")).toHaveTextContent("list dars");
    expect(screen.getByText("could not load packages on demo")).toBeInTheDocument();
    expect(screen.queryByText("loading…")).not.toBeInTheDocument();
  });

  it("offers the instance's participants for viewing and vetting", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      "/api/instances/demo/participants": {
        schema_version: 2,
        instance: "demo",
        default_participant: "app-provider",
        participants: [
          { name: "app-provider", kind: "validator", builtin: true, default: true, ports: {}, has_wallet_ui: true, has_ans: true },
          { name: "alpha", kind: "validator", builtin: false, default: false, ports: {}, has_wallet_ui: false, has_ans: false },
        ],
      },
      "/api/instances/demo/dar": fakeDAR,
    });

    render(withProviders(<DARScreen />));

    const viewing = await screen.findByRole("group", { name: "Viewing participant" });
    await waitFor(() => expect(viewing).toHaveTextContent("alpha"));
    expect(viewing).not.toHaveTextContent("app-user");
    await waitFor(() =>
      expect(screen.getByRole("checkbox", { name: "vet on upload — alpha" })).toHaveAttribute("aria-checked", "true"),
    );
    expect(screen.queryByRole("checkbox", { name: "vet on upload — sv" })).not.toBeInTheDocument();
  });

  it("renders the watch-mode indicator with the Idle badge by default", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      "/api/instances/demo/dar": fakeDAR,
    });

    render(withProviders(<DARScreen />));

    await waitFor(() =>
      expect(screen.getByText(/demo-pkg/i)).toBeInTheDocument(),
    );
    expect(screen.getByText(/Idle/i)).toBeInTheDocument();
    expect(screen.getByText(/dpm localnet dar watch/)).toBeInTheDocument();
  });

  it("flips the watch badge to Watching after a watch_started SSE event", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      "/api/instances/demo/dar": fakeDAR,
    });

    render(withProviders(<DARScreen />));
    await waitFor(() =>
      expect(screen.getByText(/demo-pkg/i)).toBeInTheDocument(),
    );

    const es = await vi.waitFor(() => {
      const latest = FakeEventSource.last;
      if (!latest?.url.startsWith("/api/dar/watch/events")) {
        throw new Error("dar watch stream not subscribed yet");
      }
      return latest;
    });
    es.fire("message", {
      instance: "demo",
      event: "watch_started",
      at: Math.floor(Date.now() / 1000),
      detail: "/proj",
    });

    await waitFor(() =>
      expect(screen.getByText(/Watching/i)).toBeInTheDocument(),
    );
  });

  it("shows the partial-upload banner when one participant fails", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      "/api/instances/demo/dar": fakeDAR,
    });
    stubXHR({
      status: 200,
      responseText: JSON.stringify({
        schema_version: 2,
        instance: "demo",
        total_uploaded: 1,
        results: [
          { role: "app-user", ok: true, dar_ids: ["id1"], count: 1 },
          { role: "sv", ok: false, count: 0, error: "participant_admin port not recorded for role sv" },
        ],
      }),
    });

    const user = userEvent.setup();
    const { container } = render(withProviders(<DARScreen />));
    await waitFor(() =>
      expect(screen.getByText(/demo-pkg/i)).toBeInTheDocument(),
    );

    const fileInput = container.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    await user.upload(fileInput, darFile("app.dar"));

    await waitFor(() =>
      expect(screen.getByText(/Partial upload/i)).toBeInTheDocument(),
    );
    expect(screen.getByText(/1\/2 participants succeeded/i)).toBeInTheDocument();
    expect(
      screen.getByText(/port not recorded for role sv/i),
    ).toBeInTheDocument();
  });

  it("shows the success banner when every participant succeeds", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      "/api/instances/demo/dar": fakeDAR,
    });
    stubXHR({
      status: 200,
      responseText: JSON.stringify({
        schema_version: 2,
        instance: "demo",
        total_uploaded: 3,
        results: [
          { role: "app-user", ok: true, dar_ids: ["id1"], count: 1 },
          { role: "app-provider", ok: true, dar_ids: ["id2"], count: 1 },
          { role: "sv", ok: true, dar_ids: ["id3"], count: 1 },
        ],
      }),
    });

    const user = userEvent.setup();
    const { container } = render(withProviders(<DARScreen />));
    await waitFor(() =>
      expect(screen.getByText(/demo-pkg/i)).toBeInTheDocument(),
    );
    const fileInput = container.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    await user.upload(fileInput, darFile("app.dar"));

    await waitFor(() =>
      expect(screen.getByText(/Uploaded 3 packages/i)).toBeInTheDocument(),
    );
    expect(screen.queryByText(/Partial upload/i)).not.toBeInTheDocument();
  });

  it("rejects an over-cap file client-side before any upload starts", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      "/api/instances/demo/dar": fakeDAR,
    });
    const sent = stubXHR({ status: 200, responseText: "{}" });

    const user = userEvent.setup();
    const { container } = render(withProviders(<DARScreen />));
    await waitFor(() =>
      expect(screen.getByText(/demo-pkg/i)).toBeInTheDocument(),
    );
    const fileInput = container.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    await user.upload(fileInput, oversizeDarFile("huge.dar", 65 * 1024 * 1024));

    await waitFor(() =>
      expect(screen.getByText(/per-file cap is 64 MiB/i)).toBeInTheDocument(),
    );
    expect(sent.sendCount).toBe(0);
  });

  it("renders REAL per-participant vetting dots in the package list, not a hardcoded badge", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    const mainA = "a".repeat(64);
    const mainB = "b".repeat(64);
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      [`/api/instances/demo/dar/${mainA}/vetting`]: {
        schema_version: 2,
        instance: "demo",
        main: mainA,
        participants: [
          { role: "app-user", vetted: true },
          { role: "app-provider", vetted: false },
          { role: "sv", vetted: true },
        ],
      },
      [`/api/instances/demo/dar/${mainB}/vetting`]: {
        schema_version: 2,
        instance: "demo",
        main: mainB,
        participants: [
          { role: "app-user", vetted: false },
          { role: "app-provider", vetted: false },
          { role: "sv", error: "port not recorded" },
        ],
      },
      "/api/instances/demo/dar": fakeDAR,
    });

    render(withProviders(<DARScreen />));
    await waitFor(() =>
      expect(screen.getByText(/demo-pkg/i)).toBeInTheDocument(),
    );

    await waitFor(() => {
      expect(screen.getByTitle("app-user: vetted")).toBeInTheDocument();
    });
    expect(
      screen.getAllByTitle("app-provider: not vetted").length,
    ).toBeGreaterThanOrEqual(2);
    expect(screen.getByTitle("app-user: not vetted")).toBeInTheDocument();
    expect(screen.getByTitle(/sv: port not recorded/i)).toBeInTheDocument();
  });

  it("keeps vetting results that arrive after the viewing participant changes", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    let release!: () => void;
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const vettingFor = (main: string) => () =>
      held.then(
        () =>
          new Response(
            JSON.stringify({
              schema_version: 2,
              instance: "demo",
              main,
              participants: [
                { role: "app-provider", participant: "app-provider", vetted: true },
                { role: "app-user", participant: "app-user", vetted: true },
                { role: "sv", participant: "sv", vetted: false },
              ],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          ),
      );
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      [`/api/instances/demo/dar/${"a".repeat(64)}/vetting`]: vettingFor("a".repeat(64)),
      [`/api/instances/demo/dar/${"b".repeat(64)}/vetting`]: vettingFor("b".repeat(64)),
      "/api/instances/demo/dar": fakeDAR,
    });

    render(withProviders(<DARScreen />));
    await screen.findByText("demo-pkg");
    const viewing = screen.getByRole("group", { name: "Viewing participant" });
    await userEvent.click(within(viewing).getByRole("button", { name: "app-user" }));
    await waitFor(() =>
      expect(within(viewing).getByRole("button", { name: "app-user" })).toHaveAttribute("aria-pressed", "true"),
    );
    await screen.findByText("demo-pkg");
    release();

    await waitFor(() => expect(screen.getAllByTitle("sv: not vetted")).toHaveLength(2));
    expect(screen.getAllByTitle("app-user: vetted")).toHaveLength(2);
  });

  it("drops vetting results that arrive after a refresh", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    let release!: () => void;
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const calls: Record<string, number> = {};
    const vettingBody = (main: string, vetted: boolean) =>
      new Response(
        JSON.stringify({
          schema_version: 2,
          instance: "demo",
          main,
          participants: [{ role: "app-user", participant: "app-user", vetted }],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    const vettingFor = (main: string) => () => {
      calls[main] = (calls[main] ?? 0) + 1;
      if (calls[main] === 1) return held.then(() => vettingBody(main, false));
      return vettingBody(main, true);
    };
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      [`/api/instances/demo/dar/${"a".repeat(64)}/vetting`]: vettingFor("a".repeat(64)),
      [`/api/instances/demo/dar/${"b".repeat(64)}/vetting`]: vettingFor("b".repeat(64)),
      "/api/instances/demo/dar": fakeDAR,
    });

    render(withProviders(<DARScreen />));
    await screen.findByText("demo-pkg");
    await userEvent.click(screen.getByRole("button", { name: "Refresh package list" }));
    await waitFor(() => expect(screen.getAllByTitle("app-user: vetted")).toHaveLength(2));
    release();
    await held;
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(screen.getAllByTitle("app-user: vetted")).toHaveLength(2);
    expect(screen.queryByTitle("app-user: not vetted")).not.toBeInTheDocument();
  });

  it("loads per-participant vetting state when a row is selected", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    const vetURL = `/api/instances/demo/dar/${"a".repeat(64)}/vetting`;
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      "/api/instances/demo/dar": fakeDAR,
      [vetURL]: {
        schema_version: 2,
        instance: "demo",
        main: "a".repeat(64),
        participants: [
          { role: "app-user", vetted: true },
          { role: "app-provider", vetted: false },
          { role: "sv", vetted: true },
        ],
      },
      [`/api/instances/demo/dar/${"a".repeat(64)}/inspect`]: {
        schema_version: 2,
        instance: "demo",
        role: "app-user",
        main: "a".repeat(64),
        sha256: "deadbeef",
        packages: [],
      },
    });

    const user = userEvent.setup();
    render(withProviders(<DARScreen />));
    await waitFor(() =>
      expect(screen.getByText(/demo-pkg/i)).toBeInTheDocument(),
    );
    await user.click(screen.getByText(/demo-pkg/i));

    await waitFor(() => {
      expect(screen.getAllByText(/app-user/i).length).toBeGreaterThan(0);
    });
    const switches = screen.getAllByRole("switch");
    expect(switches.length).toBeGreaterThanOrEqual(3);
  });
});
