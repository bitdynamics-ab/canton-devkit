import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { InstanceOverview } from "./InstanceOverview";
import { ConfirmHost } from "../components/ConfirmDialog";
import { CONFIG_YAML, configStatus, exportedConfig, stubEvents } from "../test/localnetConfig";

// Routes every fetch InstanceOverview fires. `cfg` tweaks the branches
// individual tests care about; everything else returns a sane running-
// instance default so mount never rejects on an unmocked call.
function setupFetch(
  cfg: {
    summary?: "off" | { tps: number };
    tx?: { status: number; body: unknown };
    instanceStatus?: string;
    containers?: unknown;
    participants?: Promise<string[]>;
    plain?: boolean;
  } = {},
) {
  const calls: { url: string; method: string; body?: unknown }[] = [];
  const json = (body: unknown, status = 200) =>
    Promise.resolve(
      new Response(typeof body === "string" ? body : JSON.stringify(body), {
        status,
        headers: { "Content-Type": "application/json" },
      }),
    );
  const spy = vi.fn().mockImplementation((url: string, init?: RequestInit) => {
    calls.push({ url, method: init?.method ?? "GET", body: init?.body ? JSON.parse(String(init.body)) : undefined });

    if (url.endsWith("/containers"))
      return json(cfg.containers ?? {
        schema_version: 2,
        instance: "demo",
        containers: [
          {
            name: "cdk-demo-sv-web-ui-1",
            service: "sv-web-ui",
            state: "restarting",
            status: "Restarting (2) 3 seconds ago",
          },
          {
            name: "cdk-demo-canton-1",
            service: "canton",
            state: "running",
            health: "healthy",
            status: "Up 9 minutes (healthy)",
          },
        ],
        healthy_count: 1,
        starting_count: 0,
        unhealthy_count: 0,
        restarting_count: 1,
        exited_count: 0,
      });

    if (url.endsWith("/check"))
      return json({
        schema_version: 2,
        target: { kind: "local", name: "demo" },
        devkit_version: "dev",
        splice_version: "0.6.4",
        started_at: "2026-07-27T08:46:00Z",
        duration_ms: 12,
        overall: "unhealthy",
        summary: { passed: 1, failed: 1, warned: 0, skipped: 0 },
        results: [
          { id: "host.docker", suite: "host", name: "Docker", status: "pass", duration_ms: 3, message: "Docker 29.2.1 is running" },
          {
            id: "registry.state",
            suite: "registry",
            name: "Instance record",
            status: "fail",
            duration_ms: 1,
            message: `the instance is ${cfg.instanceStatus ?? "running"}`,
            remediation: ["canton-devkit localnet up demo"],
          },
        ],
      });

    if (url.endsWith("/config/export")) return json(exportedConfig(cfg.plain ? "inferred" : "saved"));
    if (url.endsWith("/config")) return json(configStatus());
    if (url === "/api/config/plan") return json({ schema_version: 2, valid: false, issues: [] });

    if (url.includes("/metrics/summary")) {
      if (!cfg.summary || cfg.summary === "off")
        return json(
          { code: "OBSERVABILITY_PROFILE_OFF", error: "observability off" },
          409,
        );
      return json({
        schema_version: 2,
        instance: "demo",
        metrics: { ledger_tps_5m: cfg.summary.tps },
      });
    }
    if (url.includes("/metrics/range"))
      return json({
        status: "success",
        data: {
          resultType: "matrix",
          result: [{ metric: {}, values: [[1000, "1.2"], [1300, "12.9"]] }],
        },
      });

    if (url.endsWith("/participants") && cfg.participants)
      return cfg.participants.then((names) =>
        json({ schema_version: 2, default_participant: names[0], participants: names.map((n) => ({ name: n })) }),
      );

    if (url.endsWith("/jwt"))
      return json({
        schema_version: 2,
        token: "header.payload.signature",
        party: "alice::abc",
        audience: "https://canton.network.global",
        role: "app-provider",
        warning_dev_secret: "dev secret in use — DO NOT use in prod",
        expires_in_seconds: 86400,
      });

    if (url.includes("/app-config")) {
      if (url.includes("format=json"))
        return json({
          schema_version: 2,
          instance: "demo",
          vars: { CANTON_APP_USER_PARTY: "alice::abc" },
        });
      return json("CANTON_APP_PROVIDER_USER=ledger-api-user\n");
    }

    if (url.includes("/transactions")) {
      if (cfg.tx) return json(cfg.tx.body, cfg.tx.status);
      return json({
        schema_version: 2,
        instance: "demo",
        role: "app-provider",
        ledger_end: 1200,
        count: 1,
        transactions: [
          {
            kind: "transaction",
            offset: 1199,
            update_id: "u1199",
            record_time: "2026-05-30T15:42:12Z",
            event_count: 1,
            events: [
              { kind: "exercise", contract_id: "0x77c0bbbb", template: "abcd:Retail.Token:Token" },
            ],
          },
        ],
      });
    }

    if (url.includes("/observability"))
      return json({ schema_version: 2, instance: "demo", prometheus: true, grafana: true, enabled: true });

    if (
      url.endsWith("/stop") ||
      url.endsWith("/start") ||
      url.endsWith("/down") ||
      url.endsWith("/pause") ||
      url.endsWith("/resume")
    )
      return Promise.resolve(new Response(null, { status: 204 }));
    if (url.endsWith("/recreate"))
      return json({ schema_version: 2, instance: "demo", events_url: "/api/instances/demo/events" }, 202);

    if (/\/api\/instances\/[^/?]+(?:\?|$)/.test(url))
      return json({
        schema_version: 2,
        name: "demo",
        splice_version: "0.6.4",
        status: cfg.instanceStatus ?? "running",
        created_at: "2026-07-27T08:46:00Z",
        uptime: "9m",
        compose_project: "cdk-demo",
        docker_network: "cdk-demo_default",
        container_prefix: "cdk-demo",
        project_dir: "/x",
        data_dir: "/x/data",
        endpoints: [
          { key: "app_provider_grpc", label: "provider gRPC", url: "localhost:61246", scheme: "grpc" },
          { key: "validator_ui", label: "Validator UI", url: "localhost:61200", scheme: "http", reachability: "ok" },
          { key: "sv_ui", label: "SV UI", url: "localhost:61204", scheme: "http", reachability: "unreachable" },
        ],
      });

    return Promise.reject(new Error(`unmocked: ${init?.method ?? "GET"} ${url}`));
  });
  vi.stubGlobal("fetch", spy);
  return { calls };
}

function urls(calls: { url: string; method: string }[]) {
  return calls.map((c) => c.url);
}

describe("InstanceOverview — header + actions", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("renders the header fields and the Running pill", async () => {
    setupFetch();
    render(<InstanceOverview name="demo" statusHint="running" ports="61200-61250" />);
    await waitFor(() => expect(screen.getByText(/Splice 0.6.4/)).toBeInTheDocument());
    expect(screen.getByRole("heading", { name: "demo" })).toBeInTheDocument();
    expect(screen.getByText("Running")).toBeInTheDocument();
    expect(screen.getByText(/ports 61200-61250/)).toBeInTheDocument();
  });

  it("Stop posts to /stop (not /down) on a running instance", async () => {
    const { calls } = setupFetch();
    const onChanged = vi.fn();
    render(<InstanceOverview name="demo" statusHint="running" onChanged={onChanged} />);
    const stopBtn = await screen.findByRole("button", { name: /^Stop$/ });
    fireEvent.click(stopBtn);
    await waitFor(() =>
      expect(urls(calls).some((u) => u.endsWith("/api/instances/demo/stop"))).toBe(true),
    );
    expect(urls(calls).some((u) => u.endsWith("/down"))).toBe(false);
    await waitFor(() => expect(onChanged).toHaveBeenCalled());
  });

  it("Start posts to /start on a stopped instance", async () => {
    const { calls } = setupFetch({ instanceStatus: "stopped" });
    render(<InstanceOverview name="demo" statusHint="stopped" />);
    const startBtn = await screen.findByRole("button", { name: /^Start$/ });
    fireEvent.click(startBtn);
    await waitFor(() =>
      expect(urls(calls).some((u) => u.endsWith("/api/instances/demo/start"))).toBe(true),
    );
  });

  it("Recreate routes through confirm and posts to /recreate", async () => {
    const { calls } = setupFetch();
    render(
      <>
        <InstanceOverview name="demo" statusHint="running" />
        <ConfirmHost />
      </>,
    );
    fireEvent.click(await screen.findByRole("button", { name: /recreate/i }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: /recreate/i }));
    await waitFor(() =>
      expect(urls(calls).some((u) => u.endsWith("/api/instances/demo/recreate"))).toBe(true),
    );
  });

  it("Down routes through confirm and posts to /down", async () => {
    const { calls } = setupFetch({ instanceStatus: "stopped" });
    render(
      <>
        <InstanceOverview name="demo" statusHint="stopped" />
        <ConfirmHost />
      </>,
    );
    fireEvent.click(await screen.findByRole("button", { name: /^Down$/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: /^Down$/ }));
    await waitFor(() =>
      expect(urls(calls).some((u) => u.endsWith("/api/instances/demo/down"))).toBe(true),
    );
  });

  it("Remove confirms volume deletion and sends DELETE", async () => {
    const { calls } = setupFetch({ instanceStatus: "stopped" });
    render(
      <>
        <InstanceOverview name="demo" statusHint="stopped" />
        <ConfirmHost />
      </>,
    );
    fireEvent.click(await screen.findByRole("button", { name: /^Remove instance$/ }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/Docker volumes, ledger data/i)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: /remove permanently/i }));
    await waitFor(() =>
      expect(
        calls.some(
          (c) => c.url.endsWith("/api/instances/demo") && c.method === "DELETE",
        ),
      ).toBe(true),
    );
  });

  it("Remove on a running instance offers to stop it and forces the DELETE", async () => {
    const { calls } = setupFetch();
    render(
      <>
        <InstanceOverview name="demo" statusHint="running" />
        <ConfirmHost />
      </>,
    );
    fireEvent.click(await screen.findByRole("button", { name: /^Remove instance$/ }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/Stops demo, then deletes/i)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: /^stop and remove$/i }));
    await waitFor(() =>
      expect(
        calls.some(
          (c) => c.url.endsWith("/api/instances/demo?force=true") && c.method === "DELETE",
        ),
      ).toBe(true),
    );
  });
});

describe("InstanceOverview — monitoring gate", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("shows the metrics-off strip and enables monitoring", async () => {
    const { calls } = setupFetch({ summary: "off" });
    render(<InstanceOverview name="demo" statusHint="running" />);
    await waitFor(() =>
      expect(screen.getByText(/metrics not collected/i)).toBeInTheDocument(),
    );
    const enable = screen.getByRole("button", { name: /enable monitoring/i });
    fireEvent.click(enable);
    await waitFor(() =>
      expect(
        calls.some(
          (c) => c.url.endsWith("/api/instances/demo/observability") && c.method === "POST",
        ),
      ).toBe(true),
    );
  });

  it("renders the throughput read-out when monitoring is on", async () => {
    setupFetch({ summary: { tps: 12.9 } });
    render(<InstanceOverview name="demo" statusHint="running" />);
    await waitFor(() => expect(screen.getByText("12.9")).toBeInTheDocument());
    expect(screen.queryByText(/metrics not collected/i)).not.toBeInTheDocument();
  });
});

describe("InstanceOverview — token", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("asks for a token once it knows the participants of the instance", async () => {
    let answer: (names: string[]) => void = () => {};
    const { calls } = setupFetch({ participants: new Promise((resolve) => (answer = resolve)) });
    render(<InstanceOverview name="demo" statusHint="running" />);
    const copy = await screen.findByRole("button", { name: "Copy token" });
    await screen.findByText("provider gRPC");
    expect(copy).toBeDisabled();
    await act(async () => answer(["alpha", "beta"]));
    await waitFor(() => expect(copy).toBeEnabled());
    expect(calls.filter((c) => c.url.endsWith("/jwt")).map((c) => c.body)).toEqual([
      { role: "alpha", audience: "https://canton.network.global" },
    ]);
  });
});

describe("InstanceOverview — endpoints + containers", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("shows real reachability and a neutral dash for unprobed schemes", async () => {
    setupFetch();
    render(<InstanceOverview name="demo" statusHint="running" />);
    // provider gRPC has no reachability → em-dash, never "reachable".
    const grpcRow = (await screen.findByText("provider gRPC")).closest("div")!;
    expect(within(grpcRow).getByText("—")).toBeInTheDocument();
    expect(within(grpcRow).queryByText("reachable")).not.toBeInTheDocument();
    // The unreachable SV UI drives the stale-overlay footer.
    expect(screen.getByText(/not serving HTTP/i)).toBeInTheDocument();
  });

  it("derives the Up column from docker's status string", async () => {
    setupFetch();
    render(<InstanceOverview name="demo" statusHint="running" />);
    // "Restarting (2) …" → attempt count; "Up 9 minutes …" → duration.
    expect(await screen.findByText("2 attempts")).toBeInTheDocument();
    expect(screen.getByText("9 minutes")).toBeInTheDocument();
    expect(screen.getByText("1 of 2 healthy")).toBeInTheDocument();
  });

  it("shows a completed one-shot as settled, not failed", async () => {
    setupFetch({
      containers: {
        schema_version: 2,
        instance: "demo",
        containers: [
          {
            name: "cdk-demo-multi-sync-startup-1",
            service: "multi-sync-startup",
            state: "exited",
            status: "Exited (0) 2 minutes ago",
            exit_code: 0,
            one_shot: true,
            verdict: "completed",
          },
          {
            name: "cdk-demo-canton-1",
            service: "canton",
            state: "running",
            health: "healthy",
            status: "Up 9 minutes (healthy)",
            exit_code: 0,
            verdict: "ready",
          },
        ],
        healthy_count: 1,
        starting_count: 0,
        unhealthy_count: 0,
        restarting_count: 0,
        exited_count: 0,
        completed_count: 1,
      },
    });
    render(<InstanceOverview name="demo" statusHint="running" />);
    expect(await screen.findByText("completed")).toBeInTheDocument();
    expect(screen.getByText("2 of 2 healthy")).toBeInTheDocument();
    const services = screen
      .getAllByRole("button", { name: /^View logs for / })
      .map((b) => b.getAttribute("aria-label"));
    expect(services).toEqual([
      "View logs for cdk-demo-canton-1",
      "View logs for cdk-demo-multi-sync-startup-1",
    ]);
  });
});

describe("InstanceOverview — health", () => {
  afterEach(() => vi.unstubAllGlobals());

  const checksRun = (calls: { url: string }[]) => calls.filter((c) => c.url === "/api/instances/demo/check").length;

  it.each(["running", "partial", "failed", "paused"])("checks a %s instance by itself", async (instanceStatus) => {
    const { calls } = setupFetch({ instanceStatus });
    render(<InstanceOverview name="demo" statusHint={instanceStatus} />);
    const card = await screen.findByRole("region", { name: "Health" });
    expect(await within(card).findByText(`the instance is ${instanceStatus}`)).toBeInTheDocument();
    expect(within(card).getByText("→ canton-devkit localnet up demo")).toBeInTheDocument();
    expect(within(card).getByText("dpm localnet check demo")).toBeInTheDocument();
    expect(checksRun(calls)).toBe(1);
  });

  it("checks a stopped instance on request only", async () => {
    const { calls } = setupFetch({ instanceStatus: "stopped" });
    render(<InstanceOverview name="demo" statusHint="stopped" />);
    const card = await screen.findByRole("region", { name: "Health" });
    await screen.findByText(/Splice 0.6.4/);
    expect(checksRun(calls)).toBe(0);
    await userEvent.click(within(card).getByRole("button", { name: /Run checks/ }));
    expect(await within(card).findByText("the instance is stopped")).toBeInTheDocument();
  });
});

describe("InstanceOverview — JWT + app config", () => {
  beforeEach(() => {
    Object.defineProperty(navigator, "clipboard", {
      writable: true,
      configurable: true,
      value: { writeText: vi.fn().mockResolvedValue(undefined) },
    });
  });
  afterEach(() => vi.unstubAllGlobals());

  it("renders the raw token split into parts and copies the full token", async () => {
    setupFetch();
    render(<InstanceOverview name="demo" statusHint="running" />);
    await waitFor(() => {
      expect(screen.getByText("header")).toBeInTheDocument();
      expect(screen.getByText("payload")).toBeInTheDocument();
      expect(screen.getByText("signature")).toBeInTheDocument();
    });
    await userEvent.click(screen.getByRole("button", { name: /copy token/i }));
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith("header.payload.signature");
  });

  it("fetches env config on mount and switches to json", async () => {
    const { calls } = setupFetch();
    render(<InstanceOverview name="demo" statusHint="running" />);
    await waitFor(() =>
      expect(urls(calls).some((u) => u.includes("app-config?format=env"))).toBe(true),
    );
    const appConfig = screen.getByText("App config").closest("section")!;
    await userEvent.click(within(appConfig).getByRole("button", { name: "json" }));
    await waitFor(() =>
      expect(urls(calls).some((u) => u.includes("app-config?format=json"))).toBe(true),
    );
    await waitFor(() =>
      expect(appConfig.querySelector("pre")?.textContent).toContain("alice::abc"),
    );
  });
});

describe("InstanceOverview — fetch lifecycle", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("shows the error line when the instance fetch fails", async () => {
    setupFetch();
    // setupFetch already stubbed every other endpoint (containers, jwt,
    // app-config, ...) with a sane running-instance shape; wrap it so
    // only the exact /api/instances/{name} GET 404s.
    const base = globalThis.fetch;
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string, init?: RequestInit) => {
        if (/\/api\/instances\/[^/?]+(?:\?|$)/.test(url)) {
          return Promise.resolve(
            new Response(
              JSON.stringify({ code: "INSTANCE_NOT_FOUND", error: "instance ghost not found" }),
              { status: 404, headers: { "Content-Type": "application/json" } },
            ),
          );
        }
        return base(url, init);
      }),
    );

    render(<InstanceOverview name="ghost" statusHint="running" />);
    await waitFor(() => {
      expect(screen.getByText(/instance ghost not found/i)).toBeInTheDocument();
    });
  });

  it("re-fetches when the name prop changes", async () => {
    // Without the useEffect dep on `name`, the first instance would stick forever.
    setupFetch();
    const base = globalThis.fetch;
    let i = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string, init?: RequestInit) => {
        if (/\/api\/instances\/[^/?]+(?:\?|$)/.test(url)) {
          i++;
          const which = i === 1 ? "demo" : "hubble";
          return Promise.resolve(
            new Response(
              JSON.stringify({
                schema_version: 2,
                name: which,
                splice_version: i === 1 ? "0.6.4" : "0.6.3",
                status: "stopped",
                created_at: "2026-05-25T10:00:00Z",
                compose_project: `cdk-${which}`,
                docker_network: `cdk-${which}_default`,
                container_prefix: `cdk-${which}`,
                project_dir: `/x/${which}`,
                data_dir: `/x/${which}/data`,
              }),
              { status: 200, headers: { "Content-Type": "application/json" } },
            ),
          );
        }
        return base(url, init);
      }),
    );

    const { rerender } = render(<InstanceOverview name="demo" statusHint="stopped" />);
    await waitFor(() => {
      expect(screen.getByText(/Splice 0.6.4/)).toBeInTheDocument();
    });
    rerender(<InstanceOverview name="hubble" statusHint="stopped" />);
    await waitFor(() => {
      expect(screen.getByText(/Splice 0.6.3/)).toBeInTheDocument();
    });
  });

  it("keeps the details while it reads an instance whose status changed outside the page", async () => {
    setupFetch({ instanceStatus: "partial" });
    const { rerender } = render(<InstanceOverview name="demo" statusHint="partial" />);
    expect(await screen.findByText(/Splice 0\./)).toBeInTheDocument();

    const base = globalThis.fetch;
    const pending = vi.fn(() => new Promise<Response>(() => {}));
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string, init?: RequestInit) =>
        /\/api\/instances\/[^/?]+(?:\?|$)/.test(url) ? pending() : base(url, init),
      ),
    );
    rerender(<InstanceOverview name="demo" statusHint="running" />);
    await waitFor(() => expect(pending).toHaveBeenCalled());
    expect(screen.getByText(/Splice 0\./)).toBeInTheDocument();
  });

  it("uses a neutral error banner for non-stop action failures", async () => {
    setupFetch({ instanceStatus: "stopped" });
    // setupFetch already stubbed a full running-instance fetch; wrap it so
    // only /start diverges to a failure, exercising the generic (non-stop)
    // action-error path.
    const base = globalThis.fetch;
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string, init?: RequestInit) => {
        if (typeof url === "string" && url.endsWith("/start")) {
          return Promise.resolve(
            new Response(JSON.stringify({ code: "START_FAILED", error: "boom" }), {
              status: 500,
              headers: { "Content-Type": "application/json" },
            }),
          );
        }
        return base(url, init);
      }),
    );

    render(<InstanceOverview name="demo" statusHint="stopped" />);

    const startBtn = await screen.findByRole("button", { name: /^Start$/ });
    fireEvent.click(startBtn);

    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent("Action failed: boom");
    });
    expect(screen.getByRole("alert")).not.toHaveTextContent("Stop failed");
  });
});

describe("InstanceOverview — tabs", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("shows ledger events after opening the Activity tab", async () => {
    setupFetch();
    render(<InstanceOverview name="demo" statusHint="running" />);
    await userEvent.click(await screen.findByRole("button", { name: "Activity" }));
    expect(await screen.findByText("exercise")).toBeInTheDocument();
    expect(screen.getByText("Retail.Token:Token")).toBeInTheDocument();
  });

  it("Activity tab surfaces the party-JWT hint", async () => {
    setupFetch({
      tx: { status: 503, body: { code: "EXPLORER_NEEDS_PARTY_JWT", error: "jwt lacks party rights" } },
    });
    render(<InstanceOverview name="demo" statusHint="running" />);
    await userEvent.click(await screen.findByRole("button", { name: "Activity" }));
    expect(await screen.findByText(/party-rights JWT/i)).toBeInTheDocument();
  });

  it("Snapshots tab renders the backup/restore panel", async () => {
    setupFetch();
    render(<InstanceOverview name="demo" statusHint="running" />);
    await userEvent.click(await screen.findByRole("button", { name: "Snapshots" }));
    expect(await screen.findByRole("button", { name: /download snapshot/i })).toBeInTheDocument();
  });

  it("Config tab keeps an edited file while another tab is open", async () => {
    stubEvents();
    const { calls } = setupFetch();
    render(<InstanceOverview name="demo" statusHint="running" />);
    await screen.findByText(/Splice 0.6.4/);
    expect(urls(calls)).not.toContain("/api/instances/demo/config/export");

    await userEvent.click(screen.getByRole("button", { name: "Config" }));
    expect(await screen.findByLabelText("LocalNet config YAML")).toHaveValue(CONFIG_YAML);
    expect(screen.getByRole("region", { name: "Verify against the LocalNet config" })).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("LocalNet config YAML"), { target: { value: "version: 1\n" } });

    await userEvent.click(screen.getByRole("button", { name: "Snapshots" }));
    await userEvent.click(screen.getByRole("button", { name: "Config" }));
    expect(await screen.findByLabelText("LocalNet config YAML")).toHaveValue("version: 1\n");
  });

  function configPage(name: string) {
    return (
      <>
        <InstanceOverview name={name} statusHint="stopped" initialTab="config" />
        <ConfirmHost />
      </>
    );
  }
  const configEditor = () => screen.findByLabelText("LocalNet config YAML");

  it("Config tab keeps the edit of each instance while the user is elsewhere", async () => {
    stubEvents();
    setupFetch({ instanceStatus: "stopped" });
    const { rerender, unmount } = render(configPage("demo"));
    fireEvent.change(await configEditor(), { target: { value: "version: 1\n" } });
    rerender(configPage("lab"));
    expect(await configEditor()).toHaveValue(CONFIG_YAML);
    unmount();

    const again = render(configPage("demo"));
    expect(await configEditor()).toHaveValue("version: 1\n");
    await userEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    again.unmount();
    render(configPage("demo"));
    expect(await configEditor()).toHaveValue(CONFIG_YAML);
  });

  it("Config tab forgets the edit of a removed instance", async () => {
    stubEvents();
    setupFetch({ instanceStatus: "stopped" });
    render(configPage("demo"));
    fireEvent.change(await configEditor(), { target: { value: "version: 1\n" } });
    await userEvent.click(screen.getByRole("button", { name: "Remove instance" }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Remove permanently" }));
    await waitFor(() => expect(screen.getByLabelText("LocalNet config YAML")).toHaveValue(CONFIG_YAML));
  });

  it("Config tab follows an instance that is stopped and started outside the page", async () => {
    stubEvents();
    const instance = { instanceStatus: "running" };
    const { calls } = setupFetch(instance);
    const { rerender } = render(<InstanceOverview name="demo" statusHint="running" initialTab="config" />);
    expect(await screen.findByRole("button", { name: "Apply again" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Verify" })).toBeEnabled();

    const loads = () => urls(calls).filter((u) => u.endsWith("/config/export")).length;
    const before = loads();
    instance.instanceStatus = "stopped";
    rerender(<InstanceOverview name="demo" statusHint="stopped" initialTab="config" />);
    await waitFor(() => expect(screen.getByRole("button", { name: "Apply again" })).toBeDisabled());
    expect(screen.getByRole("button", { name: "Verify" })).toBeDisabled();
    await waitFor(() => expect(loads()).toBe(before + 1));

    instance.instanceStatus = "running";
    rerender(<InstanceOverview name="demo" statusHint="running" initialTab="config" />);
    await waitFor(() => expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled());
  });

  it("Config tab offers a plain instance its exported file", async () => {
    stubEvents();
    setupFetch({ plain: true });
    render(<InstanceOverview name="demo" statusHint="running" initialTab="config" />);
    expect(await screen.findByText(/demo was not created from a LocalNet config/)).toBeInTheDocument();
    expect(screen.getByLabelText("LocalNet config YAML")).toHaveValue(CONFIG_YAML);
  });
});
