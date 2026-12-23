import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { CheckReport } from "../api";
import { HealthPanel } from "./HealthPanel";

function report(overrides: Partial<CheckReport> = {}): CheckReport {
  return {
    schema_version: 2,
    target: { kind: "local", name: "lab" },
    devkit_version: "dev",
    splice_version: "0.10.4",
    started_at: "2026-12-06T10:00:00Z",
    duration_ms: 400,
    overall: "unhealthy",
    summary: { passed: 1, failed: 1, warned: 0, skipped: 1 },
    results: [
      { id: "host.docker", suite: "host", name: "Docker", status: "pass", duration_ms: 3, message: "Docker 29.2.1 is running" },
      {
        id: "containers.healthy",
        suite: "containers",
        name: "Containers healthy",
        status: "fail",
        duration_ms: 40,
        message: "1 of 10 containers are not healthy",
        detail: "nginx: failed (exited, exit 0)",
        remediation: ["canton-devkit localnet logs lab --service nginx"],
      },
      { id: "participant.alpha.auth", suite: "participant", name: "alpha authentication", status: "skip", duration_ms: 0, message: "skipped because participant.alpha.ledger did not pass" },
    ],
    ...overrides,
  };
}

function stubFetch(bodies: CheckReport[]): string[] {
  const urls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation(async (url: string) => {
      urls.push(url);
      const body = bodies[Math.min(urls.length - 1, bodies.length - 1)];
      return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
    }),
  );
  return urls;
}

describe("HealthPanel", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("leads with what failed and how to fix it", async () => {
    const urls = stubFetch([report()]);
    render(<HealthPanel name="lab" command="dpm localnet check" />);
    expect(await screen.findByText("1 of 10 containers are not healthy")).toBeInTheDocument();
    expect(screen.getByText("unhealthy")).toBeInTheDocument();
    expect(screen.getByText("nginx: failed (exited, exit 0)")).toBeInTheDocument();
    expect(screen.getByText("→ canton-devkit localnet logs lab --service nginx")).toBeInTheDocument();
    expect(screen.queryByTestId("check-host.docker")).toBeNull();
    expect(screen.getByText("dpm localnet check lab")).toBeInTheDocument();
    expect(urls[0]).toBe("/api/instances/lab/check");

    await userEvent.click(screen.getByRole("button", { name: "Show 2 passing or skipped" }));
    expect(screen.getByTestId("check-host.docker")).toHaveTextContent("Docker 29.2.1 is running");
  });

  it("runs again on demand and can be scoped to some checks", async () => {
    const healthy = report({
      overall: "healthy",
      summary: { passed: 1, failed: 0, warned: 0, skipped: 0 },
      results: [report().results[0]],
    });
    const urls = stubFetch([report(), healthy]);
    render(<HealthPanel name="lab" only={["participant.alpha", "ui.*"]} title="Participants" />);
    await screen.findByText("1 of 10 containers are not healthy");
    await userEvent.click(screen.getByRole("button", { name: /Run checks/ }));
    await waitFor(() => expect(screen.getByText("Every check passed.")).toBeInTheDocument());
    expect(urls).toEqual(["/api/instances/lab/check?only=participant.alpha%2Cui.*", "/api/instances/lab/check?only=participant.alpha%2Cui.*"]);
    expect(screen.getByRole("region", { name: "Participants" })).toBeInTheDocument();
  });

  it("downloads the report as JUnit XML", async () => {
    const urls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation(async (url: string) => {
        urls.push(url);
        return url.includes("format=junit")
          ? new Response("<testsuites/>", { status: 200, headers: { "Content-Type": "application/xml" } })
          : new Response(JSON.stringify(report()), { status: 200, headers: { "Content-Type": "application/json" } });
      }),
    );
    const created = vi.fn().mockReturnValue("blob:junit");
    vi.stubGlobal("URL", Object.assign(URL, { createObjectURL: created, revokeObjectURL: vi.fn() }));
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      expect(this.download).toBe("lab-check.xml");
      expect(this.getAttribute("href")).toBe("blob:junit");
    });
    render(<HealthPanel name="lab" only={["participant.alpha", "ui.*"]} />);
    await screen.findByText("1 of 10 containers are not healthy");
    await userEvent.click(screen.getByRole("button", { name: /JUnit/ }));
    await waitFor(() => expect(click).toHaveBeenCalledTimes(1));
    click.mockRestore();
    expect(urls[1]).toBe("/api/instances/lab/check?format=junit&only=participant.alpha%2Cui.*");
    expect(await (created.mock.calls[0][0] as Blob).text()).toBe("<testsuites/>");
  });

  it("says when the JUnit report cannot be downloaded", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation(async (url: string) =>
        url.includes("format=junit")
          ? new Response(JSON.stringify({ code: "INTERNAL", error: "run the checks" }), { status: 500, headers: { "Content-Type": "application/json" } })
          : new Response(JSON.stringify(report()), { status: 200, headers: { "Content-Type": "application/json" } }),
      ),
    );
    render(<HealthPanel name="lab" />);
    await screen.findByText("1 of 10 containers are not healthy");
    await userEvent.click(screen.getByRole("button", { name: /JUnit/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The JUnit report could not be downloaded: run the checks");
  });

  it("says when the checks cannot run", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify({ error: "run the checks: boom" }), { status: 500, headers: { "Content-Type": "application/json" } })),
    );
    render(<HealthPanel name="lab" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("The checks could not run");
  });

  it("names the way out that came with the error", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ code: "INTERNAL", error: "run the checks", remediation: ["Run `canton-devkit localnet doctor`"] }), {
          status: 500,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );
    render(<HealthPanel name="lab" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("The checks could not run: run the checks: Run `canton-devkit localnet doctor`");
  });

  it("waits for a click when it does not run by itself", async () => {
    const urls = stubFetch([report()]);
    render(<HealthPanel name="lab" auto={false} />);
    expect(screen.getByText("Not run yet")).toBeInTheDocument();
    expect(urls).toEqual([]);
    await userEvent.click(screen.getByRole("button", { name: /Run checks/ }));
    expect(await screen.findByText("1 of 10 containers are not healthy")).toBeInTheDocument();
    expect(urls).toEqual(["/api/instances/lab/check"]);
  });

  it("starts from the last report and runs other checks in its place", async () => {
    const urls = stubFetch([]);
    const run = vi.fn().mockResolvedValue(report({ summary: { passed: 5, failed: 0, warned: 0, skipped: 0 } }));
    const { rerender } = render(<HealthPanel name="lab" auto={false} last={report()} run={run} runLabel="Verify again" />);
    expect(screen.getByText(`1 passed · 1 failed · 1 skipped · last run ${new Date("2026-12-06T10:00:00Z").toLocaleString()}`)).toBeInTheDocument();
    expect(screen.getByText("1 of 10 containers are not healthy")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Verify again" }));
    expect(await screen.findByText("5 passed")).toBeInTheDocument();
    expect(run).toHaveBeenCalledWith("lab");
    expect(urls).toEqual([]);

    rerender(<HealthPanel name="lab" auto={false} last={report()} run={run} runLabel="Verify again" disabled />);
    expect(screen.getByRole("button", { name: "Verify again" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "JUnit" })).toBeDisabled();
  });

  it("keeps the focus on the button and announces the result", async () => {
    let answer = (_: CheckReport) => {};
    const run = vi.fn(() => new Promise<CheckReport>((resolve) => (answer = resolve)));
    render(<HealthPanel name="lab" auto={false} run={run} runLabel="Verify" />);
    const button = screen.getByRole("button", { name: "Verify" });
    button.focus();
    await userEvent.keyboard("{Enter}{Enter}");
    expect(screen.getByRole("status")).toHaveTextContent("Running checks…");
    expect(button).toHaveAttribute("aria-disabled", "true");
    expect(run).toHaveBeenCalledTimes(1);

    answer(report());
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("1 passed · 1 failed · 1 skipped"));
    expect(button).toHaveFocus();
  });
});
