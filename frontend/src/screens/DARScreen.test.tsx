// DARScreen vitest. Exercises the package tree, vetting panel, and
// watch indicator integrations. Follows the same
// render-with-stubbed-fetch pattern as TokensScreen.test.tsx.

import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { InstanceSelectionProvider } from "../shell/useInstanceSelection";
import { DARScreen } from "./DARScreen";

afterEach(() => vi.unstubAllGlobals());

// stubFetch is a tiny dispatcher matching URLs to canned JSON. The
// DAR screen mounts inside InstanceSelectionProvider, which itself
// fetches /api/instances on mount; we have to handle that or the
// provider gets stuck in its loading state and the DAR screen
// renders the "no instance" empty state.
function stubFetch(handlers: Record<string, unknown>) {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((url: string, init?: RequestInit) => {
      // Longest-prefix-match so e.g. /api/instances/demo/dar wins
      // over /api/instances when both are registered.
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
      // Allow per-handler to discriminate by method via callable form.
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

// EventSource is not implemented in jsdom; stub it so the watch
// indicator's useEffect doesn't blow up the test runtime. The fake
// captures the most recent listener so individual tests can fire
// synthetic events into the component.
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
  close() {
    /* no-op */
  }
  fire(name: string, data: unknown) {
    const fn = this.listeners[name];
    if (fn) fn({ data: JSON.stringify(data) } as MessageEvent);
  }
}

// stubXHR replaces XMLHttpRequest with a fake that resolves send()
// with a canned status + body. uploadDARs() uses XHR (for progress),
// not fetch, so the fetch stub above can't intercept it. Returns a
// handle whose sendCount lets a test assert send() was (or wasn't)
// reached.
function stubXHR(resp: { status: number; responseText: string }) {
  const handle = { sendCount: 0, bodies: [] as unknown[] };
  class FakeXHR {
    status = 0;
    responseText = "";
    private loadFns: Array<() => void> = [];
    upload = { addEventListener: (_: string, __: (e: unknown) => void) => {} };
    open(_method: string, _url: string) {
      /* no-op */
    }
    addEventListener(name: string, fn: () => void) {
      if (name === "load") this.loadFns.push(fn);
    }
    send(body?: unknown) {
      handle.sendCount++;
      handle.bodies.push(body);
      this.status = resp.status;
      this.responseText = resp.responseText;
      // Fire load asynchronously so the Promise in uploadDARs settles
      // on a later microtask, like a real request.
      queueMicrotask(() => this.loadFns.forEach((fn) => fn()));
    }
  }
  vi.stubGlobal("XMLHttpRequest", FakeXHR as unknown as typeof XMLHttpRequest);
  return handle;
}

// darFile builds a small valid-named .dar File for the upload input.
function darFile(name: string): File {
  return new File([new Uint8Array([1, 2, 3])], name, {
    type: "application/octet-stream",
  });
}

// oversizeDarFile builds a .dar File whose reported size exceeds the
// client cap without allocating the bytes — jsdom derives size from
// content, so we override the size getter directly.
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
    expect(screen.queryByRole("checkbox", { name: /vet on synchronizer/ })).not.toBeInTheDocument();
  });

  it("vets on the synchronizers ticked in the upload bar", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    const participant = (name: string, synchronizers: string[]) => ({
      name,
      kind: "validator",
      builtin: true,
      default: name === "app-provider",
      ports: {},
      has_wallet_ui: true,
      has_ans: true,
      synchronizers,
    });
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
        participants: [participant("app-provider", ["global", "app-synchronizer"]), participant("sv", ["global"])],
      },
      "/api/instances/demo/dar": fakeDAR,
    });
    const xhr = stubXHR({
      status: 200,
      responseText: JSON.stringify({
        schema_version: 2,
        instance: "demo",
        total_uploaded: 1,
        results: [{ role: "app-provider", ok: true, dar_ids: ["id1"], count: 1, synchronizers: ["app-synchronizer"] }],
      }),
    });

    const user = userEvent.setup();
    const { container } = render(withProviders(<DARScreen />));
    const global = () => screen.findByRole("checkbox", { name: "vet on synchronizer — global" });
    const app = () => screen.findByRole("checkbox", { name: "vet on synchronizer — app-synchronizer" });
    expect(await global()).toHaveAttribute("aria-checked", "true");
    expect(await app()).toHaveAttribute("aria-checked", "true");
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;

    await user.upload(fileInput, darFile("all.dar"));
    await waitFor(() => expect(xhr.sendCount).toBe(1));
    expect((xhr.bodies[0] as FormData).getAll("synchronizers")).toEqual([]);

    await user.click(await global());
    await user.upload(fileInput, darFile("app.dar"));
    await waitFor(() => expect(xhr.sendCount).toBe(2));
    expect((xhr.bodies[1] as FormData).getAll("synchronizers")).toEqual(["app-synchronizer"]);
    expect(await screen.findByText(/1 package · app-synchronizer/)).toBeInTheDocument();

    await user.click(await app());
    await user.upload(fileInput, darFile("none.dar"));
    expect(await screen.findByText(/select at least one synchronizer/)).toBeInTheDocument();
    expect(xhr.sendCount).toBe(2);
  });

  it("renders the watch-mode indicator with the Idle badge by default", async () => {
    // Replace EventSource before the screen mounts so its useEffect
    // picks up the stub.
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

    // Wait for the package list to render, then assert the watch
    // card defaults to Idle.
    await waitFor(() =>
      expect(screen.getByText(/demo-pkg/i)).toBeInTheDocument(),
    );
    expect(screen.getByText(/Idle/i)).toBeInTheDocument();
    // The card shows the suggested CLI command.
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

    // Fire a watch_started event into the latest EventSource.
    const es = FakeEventSource.last!;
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
    // uploadDARs uses XMLHttpRequest; stub it so send() resolves with a
    // 200 partial-failure envelope (one role ok, one role failed) —
    // the backend's documented partial-success shape.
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

    // The partial banner (role="alert") names the X/Y participant
    // count and surfaces the failing role's error.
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
    // The success banner uses role=status; the partial alert must NOT
    // be present.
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
    // If the client gate works, XHR.send must never be called — fail
    // loudly if it is.
    const sent = stubXHR({ status: 200, responseText: "{}" });

    const user = userEvent.setup();
    const { container } = render(withProviders(<DARScreen />));
    await waitFor(() =>
      expect(screen.getByText(/demo-pkg/i)).toBeInTheDocument(),
    );
    const fileInput = container.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    // 65 MiB — just over the 64 MiB client cap (mirrors darUploadMax).
    await user.upload(fileInput, oversizeDarFile("huge.dar", 65 * 1024 * 1024));

    await waitFor(() =>
      expect(screen.getByText(/per-file cap is 64 MiB/i)).toBeInTheDocument(),
    );
    expect(sent.sendCount).toBe(0);
  });

  it("renders REAL per-participant vetting dots in the package list, not a hardcoded badge", async () => {
    // Each row's column must reflect the real GET …/vetting response
    // per participant, not a static badge.
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    const mainA = "a".repeat(64);
    const mainB = "b".repeat(64);
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      // The vetting URLs are longer than the list URL, so the
      // longest-prefix matcher routes them here first.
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

    // Row A: app-user vetted. The cell carries a per-participant title
    // attribute we can assert on (real state, not a static label).
    await waitFor(() => {
      expect(screen.getByTitle("app-user: vetted")).toBeInTheDocument();
    });
    // app-provider is NOT vetted on either row — the exact case the
    // old hardcoded "vetted" badge got wrong. Both rows render it.
    expect(
      screen.getAllByTitle("app-provider: not vetted").length,
    ).toBeGreaterThanOrEqual(2);
    // Row B: app-user is unvetted (distinct from row A's vetted state),
    // proving the cell is per-row real data, not a constant.
    expect(screen.getByTitle("app-user: not vetted")).toBeInTheDocument();
    // Row B: a participant that couldn't be probed surfaces its error,
    // not a false "vetted".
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

  it("shows vetting per participant and synchronizer and toggles the cell clicked", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    const main = "a".repeat(64);
    const vetURL = `/api/instances/demo/dar/${main}/vetting`;
    const posted: unknown[] = [];
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      "/api/instances/demo/dar": fakeDAR,
      [vetURL]: (_url: string, init?: RequestInit) => {
        if (init?.method === "POST") {
          posted.push(JSON.parse(String(init.body)));
          return { schema_version: 2, instance: "demo", main, role: "app-provider", participant: "app-provider", vetted: true, dry_run: false, changes: [{ synchronizer: "global", added: [{ package_id: main, name: "demo-pkg", version: "1.0.0" }] }] };
        }
        return {
          schema_version: 2,
          instance: "demo",
          main,
          participants: [
            { role: "app-provider", participant: "app-provider", synchronizer: "app-synchronizer", vetted: true },
            { role: "app-provider", participant: "app-provider", synchronizer: "global", vetted: posted.length > 0 },
            { role: "sv", participant: "sv", synchronizer: "global", vetted: true },
          ],
        };
      },
      [`/api/instances/demo/dar/${main}/inspect`]: {
        schema_version: 2,
        instance: "demo",
        role: "app-provider",
        main,
        sha256: "deadbeef",
        packages: [],
      },
    });

    const user = userEvent.setup();
    render(withProviders(<DARScreen />));
    await waitFor(() =>
      expect(screen.getByTitle("app-provider@app-synchronizer: vetted")).toBeInTheDocument(),
    );
    expect(screen.getByTitle("app-provider@global: not vetted")).toBeInTheDocument();
    expect(screen.getByText("prov@app-synchronizer")).toBeInTheDocument();

    await user.click(screen.getByText(/demo-pkg/i));
    const toggle = await screen.findByRole("switch", { name: "toggle vetting on app-provider@global" });
    expect(screen.getByRole("switch", { name: "toggle vetting on app-provider@app-synchronizer" })).toBeChecked();
    await user.click(toggle);
    await waitFor(() => expect(posted).toEqual([{ vetted: true, synchronizer: "global" }]));
    await waitFor(() =>
      expect(screen.getByTitle("app-provider@global: vetted")).toBeInTheDocument(),
    );
    expect(screen.getByRole("switch", { name: "toggle vetting on app-provider@global" })).toBeChecked();
  });

  it("previews a vetting change without applying it, then applies it on one synchronizer", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    const main = "a".repeat(64);
    const vetURL = `/api/instances/demo/dar/${main}/vetting`;
    const posted: Record<string, unknown>[] = [];
    const vetted: Record<string, boolean> = { "app-synchronizer": false, global: true };
    let reads = 0;
    stubFetch({
      "/api/version": { name: "canton-devkit", schema_version: 2 },
      "/api/instances": {
        schema_version: 2,
        instances: [{ name: "demo", status: "running" }],
      },
      "/api/instances/demo/dar": fakeDAR,
      [vetURL]: (_url: string, init?: RequestInit) => {
        if (init?.method === "POST") {
          const body = JSON.parse(String(init.body)) as { vetted: boolean; synchronizer: string; dry_run?: boolean };
          posted.push(body);
          const pkgs = [
            { package_id: main, name: "demo-pkg", version: "1.0.0" },
            { package_id: "d".repeat(64), name: "dep-lib", version: "0.1.0" },
          ];
          const change =
            vetted[body.synchronizer] === body.vetted ? {} : body.vetted ? { added: pkgs } : { removed: [pkgs[0]] };
          if (!body.dry_run) vetted[body.synchronizer] = body.vetted;
          return { schema_version: 2, instance: "demo", main, role: "app-provider", participant: "app-provider", vetted: body.vetted, dry_run: Boolean(body.dry_run), changes: [{ synchronizer: body.synchronizer, ...change }] };
        }
        reads++;
        return {
          schema_version: 2,
          instance: "demo",
          main,
          participants: [
            { role: "app-provider", participant: "app-provider", synchronizer: "app-synchronizer", vetted: vetted["app-synchronizer"] },
            { role: "app-provider", participant: "app-provider", synchronizer: "global", vetted: vetted.global },
            { role: "sv", participant: "sv", vetted: true },
          ],
        };
      },
      [`/api/instances/demo/dar/${main}/inspect`]: {
        schema_version: 2,
        instance: "demo",
        role: "app-provider",
        main,
        sha256: "deadbeef",
        packages: [],
      },
    });

    const user = userEvent.setup();
    render(withProviders(<DARScreen />));
    await waitFor(() => expect(screen.getByTitle("sv@?: vetted")).toBeInTheDocument());

    await user.click(screen.getByText(/demo-pkg/i));
    await user.click(await screen.findByRole("button", { name: "preview vet on app-provider@app-synchronizer" }));
    const card = await screen.findByRole("region", { name: "vetting preview" });
    expect(within(card).getByText("app-provider@app-synchronizer")).toBeInTheDocument();
    expect(within(card).getByText("+ demo-pkg 1.0.0")).toBeInTheDocument();
    expect(within(card).getByText("+ dep-lib 0.1.0")).toBeInTheDocument();
    expect(posted).toEqual([{ vetted: true, synchronizer: "app-synchronizer", dry_run: true }]);
    const readsAfterPreview = reads;
    expect(screen.getByRole("switch", { name: "toggle vetting on app-provider@app-synchronizer" })).not.toBeChecked();

    await user.click(within(card).getByRole("button", { name: "Apply" }));
    await waitFor(() =>
      expect(screen.getByRole("switch", { name: "toggle vetting on app-provider@app-synchronizer" })).toBeChecked(),
    );
    expect(posted[1]).toEqual({ vetted: true, synchronizer: "app-synchronizer" });
    expect(reads).toBeGreaterThan(readsAfterPreview);
    expect(vetted.global).toBe(true);
    expect(screen.queryByRole("region", { name: "vetting preview" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "preview unvet on app-provider@global" }));
    const unvet = await screen.findByRole("region", { name: "vetting preview" });
    expect(within(unvet).getByText("− demo-pkg 1.0.0")).toBeInTheDocument();
    await user.click(within(unvet).getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByRole("region", { name: "vetting preview" })).not.toBeInTheDocument();
    expect(vetted.global).toBe(true);

    vetted.global = false;
    await user.click(screen.getByRole("button", { name: "preview unvet on app-provider@global" }));
    const stale = await screen.findByRole("region", { name: "vetting preview" });
    expect(within(stale).getByText("No change: already unvetted here.")).toBeInTheDocument();
    expect(within(stale).getByRole("button", { name: "Apply" })).toBeDisabled();
    expect(posted).toHaveLength(4);
    expect(posted.slice(2).every((b) => b.dry_run === true)).toBe(true);
  });

  it("filters the vetting cells to one synchronizer through the API", async () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    const main = "a".repeat(64);
    const vetURL = `/api/instances/demo/dar/${main}/vetting`;
    const participant = (name: string, synchronizers: string[]) => ({
      name,
      kind: "validator",
      builtin: true,
      default: name === "app-provider",
      ports: {},
      has_wallet_ui: true,
      has_ans: true,
      synchronizers,
    });
    const requested: string[] = [];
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
        participants: [participant("app-provider", ["global", "app-synchronizer"])],
      },
      "/api/instances/demo/dar": fakeDAR,
      [vetURL]: (url: string) => {
        requested.push(url);
        const only = new URL(url, "http://x").searchParams.getAll("synchronizer");
        const rows = [
          { role: "app-provider", participant: "app-provider", synchronizer: "app-synchronizer", vetted: false },
          { role: "app-provider", participant: "app-provider", synchronizer: "global", vetted: true },
        ].filter((r) => only.length === 0 || only.includes(r.synchronizer));
        return { schema_version: 2, instance: "demo", main, participants: rows };
      },
      [`/api/instances/demo/dar/${main}/inspect`]: {
        schema_version: 2,
        instance: "demo",
        role: "app-provider",
        main,
        sha256: "deadbeef",
        packages: [],
      },
    });

    const user = userEvent.setup();
    render(withProviders(<DARScreen />));
    await waitFor(() => expect(screen.getByText("prov@app-synchronizer")).toBeInTheDocument());

    const filter = screen.getByRole("group", { name: "Synchronizer filter" });
    await user.click(within(filter).getByRole("button", { name: "global" }));
    await waitFor(() => expect(screen.queryByText("prov@app-synchronizer")).not.toBeInTheDocument());
    expect(screen.getByTitle("app-provider@global: vetted")).toBeInTheDocument();
    expect(requested.some((u) => u.endsWith(`${vetURL}?synchronizer=global`))).toBe(true);

    await user.click(screen.getByText(/demo-pkg/i));
    expect(await screen.findByRole("switch", { name: "toggle vetting on app-provider@global" })).toBeChecked();
    expect(screen.queryByRole("switch", { name: "toggle vetting on app-provider@app-synchronizer" })).not.toBeInTheDocument();

    await user.click(within(filter).getByRole("button", { name: "All synchronizers" }));
    await waitFor(() => expect(screen.getByText("prov@app-synchronizer")).toBeInTheDocument());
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
      // The inspect endpoint is also fired by the package tree
      // when a row is selected. Stub it to a minimal payload so
      // the tree renders without throwing.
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
    // Click the row to open the inspect drawer.
    await user.click(screen.getByText(/demo-pkg/i));

    // The vetting panel should appear with three rows.
    await waitFor(() => {
      expect(screen.getAllByText(/app-user/i).length).toBeGreaterThan(0);
    });
    // At least one switch is rendered (the vetting toggles).
    const switches = screen.getAllByRole("switch");
    // Three vetting switches + three "vet on upload" switches = 6 minimum.
    expect(switches.length).toBeGreaterThanOrEqual(3);
  });
});
