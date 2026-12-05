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
